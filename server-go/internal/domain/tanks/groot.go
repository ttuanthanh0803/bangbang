package tanks

import (
	"math"
	"slices"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var grootSlots = map[int]int{0: 416100, 1: 416201, 2: 416301, 10: 416401}

type grootLoanKey struct {
	sourceGen int
	targetID  int
	targetGen int
}

type grootLoan struct {
	sourceGen        int
	base             [4]*apd.Decimal
	values           [4]*apd.Decimal
	stacks           int
	end              arena.Deadline
	armorBuff        int
	attackBuff       int
	targetArmorBuff  int
	targetAttackBuff int
}

type grootDrain struct {
	power      *apd.Decimal
	end        arena.Deadline
	generation int
}

type grootStep struct {
	end  arena.Deadline
	dist float64
}

type grootMark struct {
	pos      geometry.Point
	end      arena.Deadline
	previous arena.Deadline
	steps    []grootStep
	stage    int
	done     bool
}

type grootField struct {
	id    uint32
	pos   geometry.Point
	power *apd.Decimal
	end   arena.Deadline
	marks map[arena.ActorGenKey]*grootMark
}

// GrootBehavior implements tank 10000002 (Groot).
type GrootBehavior struct {
	arena.BaseBehavior
	self           *arena.TankActor
	decCtx         *pycompat.DecimalContext
	passiveReadyAt arena.Deadline
	drain          *grootDrain
	fields         map[uint32]*grootField
	loans          map[grootLoanKey]*grootLoan
}

// NewGrootBehavior constructs a Groot tank behavior.
func NewGrootBehavior() arena.TankBehavior {
	return &GrootBehavior{
		fields: make(map[uint32]*grootField),
		loans:  make(map[grootLoanKey]*grootLoan),
	}
}

// ShiftDeadlines shifts unregistered per-step movement mark deadlines during Arena.ShiftAll.
func (t *GrootBehavior) ShiftDeadlines(deltaMS int64) {
	for _, f := range t.fields {
		for _, m := range f.marks {
			for i := range m.steps {
				m.steps[i].end.Shift(deltaMS)
			}
		}
	}
}

// Update prunes expired stat loans matching TankActions.update.
func (t *GrootBehavior) Update(_ *arena.Arena, _ *arena.TankActor, nowMS int64) {
	for k, l := range t.loans {
		if l.end.AtMS <= nowMS {
			delete(t.loans, k)
		}
	}
}

func (t *GrootBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *GrootBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := grootSlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *GrootBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range grootSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (t *GrootBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	emitCooldownSlot(a, self, grootSlots[slot], slot, -1, self.CooldownEnd(slot), 0, false)
}

func (t *GrootBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.self = self
	t.decCtx = a.DecCtx
	a.RegisterDeadline(&t.passiveReadyAt)
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 416101)
}

func grootLoanIndex(statKey string) int {
	switch statKey {
	case "iAttack":
		return 0
	case "iEgAtk":
		return 1
	case "iArmor":
		return 2
	case "iEgArmor":
		return 3
	default:
		return -1
	}
}

func (t *GrootBehavior) sortedLoanKeys() []grootLoanKey {
	keys := make([]grootLoanKey, 0, len(t.loans))
	for k := range t.loans {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b grootLoanKey) int {
		if a.sourceGen != b.sourceGen {
			if a.sourceGen < b.sourceGen {
				return -1
			}
			return 1
		}
		if a.targetID != b.targetID {
			if a.targetID < b.targetID {
				return -1
			}
			return 1
		}
		if a.targetGen < b.targetGen {
			return -1
		}
		if a.targetGen > b.targetGen {
			return 1
		}
		return 0
	})
	return keys
}

func (t *GrootBehavior) StatLoanDelta(statKey string, nowMS int64) *apd.Decimal {
	idx := grootLoanIndex(statKey)
	if idx < 0 {
		return pycompat.DecimalFromInt(0)
	}
	total := pycompat.DecimalFromInt(0)
	for _, k := range t.sortedLoanKeys() {
		l := t.loans[k]
		if l.end.AtMS <= nowMS || l.values[idx] == nil {
			continue
		}
		if t.self != nil {
			if l.sourceGen != t.self.Generation {
				continue
			}
			reqBuff := l.attackBuff
			if idx == 2 || idx == 3 {
				reqBuff = l.armorBuff
			}
			if !t.self.HasBuff(reqBuff, nowMS) {
				continue
			}
		}
		total = decAdd(t.decCtx, total, l.values[idx])
	}
	return total
}

func (t *GrootBehavior) TargetStatLoanDelta(target *arena.TankActor, statKey string, nowMS int64) *apd.Decimal {
	idx := grootLoanIndex(statKey)
	if idx < 0 || target == nil {
		return nil
	}
	var total *apd.Decimal
	for _, k := range t.sortedLoanKeys() {
		if k.targetID != target.ID || k.targetGen != target.Generation {
			continue
		}
		l := t.loans[k]
		if l == nil || l.end.AtMS <= nowMS || l.values[idx] == nil {
			continue
		}
		reqBuff := l.targetAttackBuff
		if idx == 2 || idx == 3 {
			reqBuff = l.targetArmorBuff
		}
		if !target.HasBuff(reqBuff, nowMS) {
			continue
		}
		var neg apd.Decimal
		neg.Neg(l.values[idx])
		if total == nil {
			total = &neg
		} else {
			total = decAdd(t.decCtx, total, &neg)
		}
	}
	return total
}

func (t *GrootBehavior) OnDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if !self.Alive || !hit.Applied || hit.Result.HPLoss == nil || hit.Result.HPLoss.Sign() <= 0 || self.HP.Cmp(decMulStr(a.DecCtx, self.MaxHP, "0.8")) >= 0 || nowMS < t.passiveReadyAt.AtMS {
		return
	}
	t.passiveReadyAt.Set(nowMS + 10000)
	start := self.PositionAt(nowMS)
	emitSkillScene(a, self, 416111, start, start, self.ID)
	_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, "0.05"), self, nowMS)
	applyBuffDur(a, self, self, 416102, 3000, nowMS)
	self.Cleanse(a, nowMS)
	applyBuffIDs(a, self, self, nowMS, 416104)
	applyBuffDur(a, self, self, 416105, 3000, nowMS)
	ver := self.BuffVersion(416102)
	gen := self.Generation
	ownerID := self.ID
	for _, off := range []int64{1000, 2000, 3000} {
		a.Queue(nowMS+off, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if ok && cur.Alive && cur.Generation == gen && cur.BuffVersion(416102) == ver {
				_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, cur.MaxHP, "0.02"), cur, dueMS)
			}
		})
	}
}

func (t *GrootBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if self.Alive {
		return
	}
	if t.drain != nil {
		t.drain = nil
		self.SetCooldown(10, 416401, nowMS+self.SkillCooldown(a, 8000, 10))
		t.emitCD(a, self, 10)
	}
	ids := make([]uint32, 0, len(t.fields))
	for id := range t.fields {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		a.RemoveObject(id, false)
	}
	t.fields = make(map[uint32]*grootField)
}

func (t *GrootBehavior) borrow(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	key := grootLoanKey{sourceGen: self.Generation, targetID: target.ID, targetGen: target.Generation}
	old := t.loans[key]
	continuing := old != nil && old.end.AtMS > nowMS && self.HasBuff(416413, nowMS)
	var base [4]*apd.Decimal
	stacks := 1
	if continuing {
		base = old.base
		stacks = old.stacks + 1
		if stacks > 10 {
			stacks = 10
		}
	} else {
		base[0] = target.CombatStat(a, "iAttack", nowMS)
		base[1] = target.CombatStat(a, "iEgAtk", nowMS)
		base[2] = target.CombatStat(a, "iArmor", nowMS)
		base[3] = target.CombatStat(a, "iEgArmor", nowMS)
	}
	var vals [4]*apd.Decimal
	mult := decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(stacks)), "0.05")
	for i := 0; i < 4; i++ {
		vals[i] = decMul(a.DecCtx, base[i], mult)
	}
	applyBuffIDs(a, self, self, nowMS, 416412, 416413)
	applyBuffIDs(a, self, target, nowMS, 416415, 416416)
	loan := &grootLoan{
		sourceGen:        self.Generation,
		base:             base,
		values:           vals,
		stacks:           stacks,
		armorBuff:        416412,
		attackBuff:       416413,
		targetArmorBuff:  416415,
		targetAttackBuff: 416416,
	}
	loan.end.Set(nowMS + 2000)
	a.RegisterDeadline(&loan.end)
	t.loans[key] = loan
	// Also install negative loan on target via Buffs/StatLoanProvider if needed; target.StatLoans queries behavior.
	// Note: arena.go collects StatLoans from target.Behavior; for Groot target debuff, buffs 416415/416416 already exist or target's incoming loan is tracked if needed.
}

func (t *GrootBehavior) fieldTick(a *arena.Arena, self *arena.TankActor, field *grootField, nowMS int64) {
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || geometry.Dist(field.pos, tgt.PositionAt(nowMS)) > 264 {
			continue
		}
		if tgt.Camp == self.Camp {
			applyBuffIDs(a, self, tgt, nowMS, 416321, 416322, 416325)
		} else {
			tgt.StripDefenses(a, nowMS)
			applyBuffIDs(a, self, tgt, nowMS, 416323, 416324)
			key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			mark := field.marks[key]
			if mark == nil || mark.end.AtMS <= nowMS {
				mark = &grootMark{pos: tgt.PositionAt(nowMS)}
				mark.end.Set(nowMS + 2000)
				mark.previous.Set(nowMS)
				a.RegisterDeadline(&mark.end, &mark.previous)
				field.marks[key] = mark
				t.stepMark(a, self.ID, field, key, mark, nowMS+20)
			}
			mark.end.Set(nowMS + 2000)
		}
	}
}

func (t *GrootBehavior) stepMark(a *arena.Arena, ownerID int, field *grootField, key arena.ActorGenKey, mark *grootMark, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		tgt, okT := ar.Actor(key.ID)
		if !ok || !okT || !tgt.Alive || tgt.Generation != key.Generation || dueMS >= mark.end.AtMS || !tgt.HasBuff(416324, dueMS) || mark.done {
			return
		}
		pos := tgt.PositionAt(dueMS)
		var stepDL arena.Deadline
		stepDL.Set(dueMS)
		mark.steps = append(mark.steps, grootStep{end: stepDL, dist: geometry.Dist(mark.pos, pos)})
		kept := mark.steps[:0]
		total := 0.0
		for _, s := range mark.steps {
			if s.end.AtMS > dueMS-2000 {
				kept = append(kept, s)
				total += s.dist
			}
		}
		mark.steps = kept
		mark.pos = pos
		mark.previous.Set(dueMS)
		stage := int(total / 90.0)
		if stage > 3 {
			stage = 3
		}
		if stage != mark.stage {
			removeBuffIDs(ar, tgt, dueMS, 416341, 416342, 416343)
			if stage > 0 {
				applyBuffIDs(ar, cur, tgt, dueMS, 416340+stage)
			}
			mark.stage = stage
		}
		if total >= 360.0 {
			mark.done = true
			applyBuffIDs(ar, cur, tgt, dueMS, 416351, 416352)
			dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, tgt.HP, "0.25"), combatmath.SchoolTrue, 416301, dueMS)
		} else {
			t.stepMark(ar, ownerID, field, key, mark, min64(dueMS+20, mark.end.AtMS))
		}
	})
}

func (t *GrootBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 416201 {
		return false
	}
	total := float64(proj.Finish.AtMS - proj.Begin.AtMS)
	start := geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/total)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/total))
	if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	wallFrac, hasWall := a.Map.WallContact(start, end, 0, nil, true)
	for _, tgt := range a.ActorsInOrder() {
		if tgt.Alive && tgt.Camp != self.Camp && self.ProjectileBlockedInArena(a, tgt, proj.Basic, nowMS) {
			if f, ok := arena.ActorContact(start, end, tgt, proj.Previous.AtMS, nowMS, geometry.TankContactRadius); ok && (!hasWall || f < wallFrac) {
				a.UnregisterProjectile(proj.ID)
				a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
				return true
			}
		}
	}
	if !hasWall && nowMS < proj.Finish.AtMS {
		proj.Previous.Set(nowMS)
		ownerID := self.ID
		a.Queue(min64(nowMS+20, proj.Finish.AtMS), func(ar *arena.Arena, dueMS int64) {
			if owner, ok := ar.Actor(ownerID); ok {
				owner.FlightStep(ar, proj, dueMS)
			} else {
				ar.UnregisterProjectile(proj.ID)
			}
		})
		return true
	}
	pos := end
	if hasWall {
		pos = geometry.PointAt(start, end, wallFrac)
	}
	a.UnregisterProjectile(proj.ID)
	a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
	for _, tgt := range a.ActorsInOrder() {
		if tgt.Alive && tgt.Camp != self.Camp && geometry.Dist(pos, tgt.PositionAt(nowMS)) <= 168 {
			dealSchoolDamage(a, self, tgt, proj.Raw, combatmath.SchoolEnergy, 416201, nowMS)
			applyBuffIDs(a, self, tgt, nowMS, 416202, 416203)
		}
	}
	id := a.AddObject(416204, self.Camp, self.ID, intPoint(pos))
	a.Queue(nowMS+800, func(ar *arena.Arena, dueMS int64) {
		ar.RemoveObject(id, false)
	})
	return true
}

func (t *GrootBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := grootSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	if slot == 10 && t.drain != nil {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 1 || slot == 2) && (!a.Map.Inside(dest) || (slot != 2 && start == dest)) {
		return false
	}
	if (slot == 1 && geometry.Dist(start, dest) > 480) || (slot == 2 && geometry.Dist(start, dest) > 360) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	var cdMS int64
	switch slot {
	case 0:
		cdMS = self.FireIntervalMS(a, nowMS)
	case 1:
		cdMS = self.SkillCooldown(a, 6000, 1)
	case 2:
		cdMS = self.SkillCooldown(a, 30000, 2)
	case 10:
		cdMS = 5000
	}
	self.SetCooldown(slot, skillID, nowMS+cdMS)
	ownerID := self.ID
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 416100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
	case 1:
		ab, _ := self.AttrBonus(a, []int{37}, nowMS).Float64()
		speed := float64(pycompat.Round(600.0 * (1.0 + ab)))
		dur := int64(pycompat.Round(geometry.Dist(start, dest) * 1000.0 / speed))
		if dur < 1 {
			dur = 1
		}
		id := a.NewObjectID(2)
		proj := &arena.FlightProjectile{
			ID:               id,
			Kind:             "bullet",
			OwnerID:          self.ID,
			SkillTemplate:    416201,
			Start:            start,
			End:              dest,
			Pos:              start,
			Speed:            speed,
			Raw:              decMulStr(a.DecCtx, power, "1.89"),
			School:           combatmath.SchoolEnergy,
			SourceGeneration: self.Generation,
		}
		proj.Begin.Set(nowMS)
		proj.Previous.Set(nowMS)
		proj.Finish.Set(nowMS + dur)
		a.RegisterProjectile(proj)
		emitFireScene(a, id, self, start, dest, int16(speed), 416201)
		a.Queue(nowMS+min64(20, dur), func(ar *arena.Arena, dueMS int64) {
			if owner, ok := ar.Actor(ownerID); ok {
				owner.FlightStep(ar, proj, dueMS)
			} else {
				ar.UnregisterProjectile(proj.ID)
			}
		})
	case 2:
		id := a.AddObject(416301, self.Camp, self.ID, intPoint(dest))
		f := &grootField{
			id:    id,
			pos:   dest,
			power: power,
			marks: make(map[arena.ActorGenKey]*grootMark),
		}
		f.end.Set(nowMS + 5000)
		a.RegisterDeadline(&f.end)
		t.fields[id] = f
		tok := id
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			fld, okF := t.fields[tok]
			if !ok || !okF {
				return
			}
			ar.RemoveObject(fld.id, true)
			fld.id = ar.AddObject(416311, cur.Camp, cur.ID, intPoint(fld.pos))
			for _, tgt := range ar.ActorsInOrder() {
				if !tgt.Alive || geometry.Dist(fld.pos, tgt.PositionAt(dueMS)) > 264 {
					continue
				}
				if tgt.Camp == cur.Camp {
					_, _ = tgt.RestoreHP(ar, decMulStr(ar.DecCtx, fld.power, "1.95"), cur, dueMS)
					applyBuffIDs(ar, cur, tgt, dueMS, 416313)
				} else {
					dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, fld.power, "2.47"), combatmath.SchoolEnergy, 416301, dueMS)
					tgt.StripDefenses(ar, dueMS)
					applyBuffIDs(ar, cur, tgt, dueMS, 416315)
				}
			}
			t.stepFieldTick(ar, ownerID, tok, dueMS)
		})
		emitSkillScene(a, self, 416301, start, dest, 0)
	case 10:
		drain := &grootDrain{power: power, generation: self.Generation}
		drain.end.Set(nowMS + 5000)
		a.RegisterDeadline(&drain.end)
		t.drain = drain
		emitSkillScene(a, self, 416401, start, start, self.ID)
		applyBuffIDs(a, self, self, nowMS, 416401, 416402, 416403)
		for off := int64(500); off <= 5000; off += 500 {
			a.Queue(nowMS+off, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				if !ok || t.drain != drain || !cur.Alive || drain.generation != cur.Generation {
					return
				}
				pos := cur.PositionAt(dueMS)
				emitSkillScene(ar, cur, 416411, pos, pos, cur.ID)
				for _, tgt := range ar.ActorsInOrder() {
					if tgt.Alive && tgt.Camp != cur.Camp && geometry.Dist(pos, tgt.PositionAt(dueMS)) <= 192 {
						out := dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, drain.power, "0.42"), combatmath.SchoolEnergy, 416401, dueMS)
						if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
							t.borrow(ar, cur, tgt, dueMS)
							_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, drain.power, "0.26"), cur, dueMS)
						}
					}
				}
				if dueMS == drain.end.AtMS {
					t.drain = nil
					removeBuffIDs(ar, cur, dueMS, 416403)
					applyBuffIDs(ar, cur, cur, dueMS, 416421)
					cur.SetCooldown(10, 416401, dueMS+cur.SkillCooldown(ar, 8000, 10))
					t.emitCD(ar, cur, 10)
				}
			})
		}
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	return true
}

func (t *GrootBehavior) stepFieldTick(a *arena.Arena, ownerID int, tok uint32, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		fld, okF := t.fields[tok]
		if !ok || !okF {
			return
		}
		if dueMS >= fld.end.AtMS {
			delete(t.fields, tok)
			ar.RemoveObject(fld.id, true)
			return
		}
		t.stepFieldTick(ar, ownerID, tok, min64(dueMS+500, fld.end.AtMS))
		t.fieldTick(ar, cur, fld, dueMS)
	})
}
