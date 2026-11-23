package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var grootSlots = map[int]int{0: 416100, 1: 416201, 2: 416301, 10: 416401}

type grootLoan struct {
	base       [4]*apd.Decimal
	values     [4]*apd.Decimal
	stacks     int
	end        arena.Deadline
	armorBuff  int
	attackBuff int
}

type grootDrain struct {
	power      *apd.Decimal
	end        arena.Deadline
	generation int
}

type grootStep struct {
	endMS int64
	dist  float64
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
	decCtx         *pycompat.DecimalContext
	passiveReadyAt arena.Deadline
	drain          *grootDrain
	fields         map[uint32]*grootField
	loans          map[arena.ActorGenKey]*grootLoan
}

// NewGrootBehavior constructs a Groot tank behavior.
func NewGrootBehavior() arena.TankBehavior {
	return &GrootBehavior{
		fields: make(map[uint32]*grootField),
		loans:  make(map[arena.ActorGenKey]*grootLoan),
	}
}

func (t *GrootBehavior) Init(a *arena.Arena, self *arena.TankActor) {
	t.decCtx = a.DecCtx
	a.RegisterDeadline(&t.passiveReadyAt)
}

func (t *GrootBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	emitCooldownSlot(a, self, grootSlots[slot], slot, -1, self.CooldownEnd(slot), 0, false)
}

func (t *GrootBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	applyBuffIDs(a, self, self, nowMS, 416101)
}

func (t *GrootBehavior) StatLoanDelta(statKey string, nowMS int64) *apd.Decimal {
	idx := -1
	switch statKey {
	case "iAttack":
		idx = 0
	case "iEgAtk":
		idx = 1
	case "iArmor":
		idx = 2
	case "iEgArmor":
		idx = 3
	}
	if idx < 0 {
		return pycompat.DecimalFromInt(0)
	}
	total := pycompat.DecimalFromInt(0)
	for _, l := range t.loans {
		if l.end.AtMS > nowMS && l.values[idx] != nil {
			total = decAdd(t.decCtx, total, l.values[idx])
		}
	}
	return total
}

func (t *GrootBehavior) TargetStatLoanDelta(target *arena.TankActor, statKey string, nowMS int64) *apd.Decimal {
	idx := -1
	switch statKey {
	case "iAttack":
		idx = 0
	case "iEgAtk":
		idx = 1
	case "iArmor":
		idx = 2
	case "iEgArmor":
		idx = 3
	}
	if idx < 0 || target == nil {
		return nil
	}
	l := t.loans[arena.ActorGenKey{ID: target.ID, Generation: target.Generation}]
	if l == nil || l.end.AtMS <= nowMS || l.values[idx] == nil {
		return nil
	}
	neg := new(apd.Decimal)
	neg.Neg(l.values[idx])
	return neg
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
		startSlotCooldown(a, self, 416401, 10, 8000, nowMS)
	}
	for _, f := range t.fields {
		a.RemoveObject(f.id, false)
	}
	t.fields = make(map[uint32]*grootField)
}

func (t *GrootBehavior) borrow(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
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
		base:       base,
		values:     vals,
		stacks:     stacks,
		armorBuff:  416412,
		attackBuff: 416413,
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
			if sd, okS := tgt.Behavior.(interface{ StripDefenses(*arena.Arena, *arena.TankActor, int64) }); okS {
				sd.StripDefenses(a, tgt, nowMS)
			}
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
		mark.steps = append(mark.steps, grootStep{endMS: dueMS, dist: geometry.Dist(mark.pos, pos)})
		kept := mark.steps[:0]
		total := 0.0
		for _, s := range mark.steps {
			if s.endMS > dueMS-2000 {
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
	wallFrac, hasWall := a.Map.WallContact(start, end, 0, nil, false)
	for _, tgt := range a.ActorsInOrder() {
		if tgt.Alive && tgt.Camp != self.Camp && a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) {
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
	for _, tgt := range areaEnemyTargets(a, self, pos, 168, nowMS) {
		dealSchoolDamage(a, self, tgt, proj.Raw, combatmath.SchoolEnergy, 416201, nowMS)
		applyBuffIDs(a, self, tgt, nowMS, 416202, 416203)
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
		cdMS = skillCooldown(a, 6000)
	case 2:
		cdMS = skillCooldown(a, 30000)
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
					if sd, okS := tgt.Behavior.(interface{ StripDefenses(*arena.Arena, *arena.TankActor, int64) }); okS {
						sd.StripDefenses(ar, tgt, dueMS)
					}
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
				for _, tgt := range areaEnemyTargets(ar, cur, pos, 192, dueMS) {
					out := dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, drain.power, "0.42"), combatmath.SchoolEnergy, 416401, dueMS)
					if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
						t.borrow(ar, cur, tgt, dueMS)
						_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, drain.power, "0.26"), cur, dueMS)
					}
				}
				if dueMS == drain.end.AtMS {
					t.drain = nil
					removeBuffIDs(ar, cur, dueMS, 416403)
					applyBuffIDs(ar, cur, cur, dueMS, 416421)
					startSlotCooldown(ar, cur, 416401, 10, 8000, dueMS)
				}
			})
		}
	}
	t.emitCD(a, self, slot)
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
