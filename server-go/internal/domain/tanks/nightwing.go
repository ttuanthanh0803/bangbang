package tanks

import (
	"math"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var nightWingSlots = map[int]int{0: 390100, 1: 390201, 2: 390301, 10: 390401}
var nightWingSlotOrder = []int{0, 1, 2, 10}

type nwDodgeKey struct {
	sourceID int
	ctxID    uint32
}

type nwMark struct {
	count      int
	end        arena.Deadline
	generation int
	version    int
}

type nwWound struct {
	targetID         int
	targetGeneration int
	generation       int
	power            *apd.Decimal
	end              arena.Deadline
	previous         arena.Deadline
	nextTickAt       arena.Deadline
	distance         float64
	version          int
	dotVersion       int
}

type nwCast struct {
	slot             int
	skill            int
	dest             geometry.Point
	power            *apd.Decimal
	origin           geometry.Point
	generation       int
	targetID         int
	targetGeneration int
	version          int
	end              arena.Deadline
}

// NightWingBehavior implements tank 10000114 (NightWing).
type NightWingBehavior struct {
	arena.BaseBehavior
	borrowed       bool
	rCount         int
	rNextCharge    arena.Deadline
	ready          *nwCast
	channel        *nwCast
	marks          map[arena.ActorGenKey]*nwMark
	wounds         map[arena.ActorGenKey]*nwWound
	dodgeRolls     *pycompat.OrderedMap[nwDodgeKey, bool]
	passiveReadyAt arena.Deadline
}

// NewNightWingBehavior constructs a NightWing tank behavior.
func NewNightWingBehavior() arena.TankBehavior {
	return &NightWingBehavior{
		rCount:     2,
		marks:      make(map[arena.ActorGenKey]*nwMark),
		wounds:     make(map[arena.ActorGenKey]*nwWound),
		dodgeRolls: pycompat.NewOrderedMap[nwDodgeKey, bool](16),
	}
}

// SetBorrowedMode isolates Kakashi's borrowed E from NightWing's passive marks, distance scaling, and +5 MP.
func (t *NightWingBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

func (t *NightWingBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *NightWingBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *NightWingBehavior) Init(a *arena.Arena, self *arena.TankActor) {
	a.RegisterDeadline(&t.rNextCharge, &t.passiveReadyAt)
}

func (t *NightWingBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	sk, ok := nightWingSlots[slot]
	if !ok {
		return nil
	}
	if slot == 0 && self.HasBuff(390204, nowMS) {
		sk = 390221
	}
	cnt := int8(-1)
	var next int64
	if slot == 10 {
		cnt = int8(t.rCount)
		next = t.rNextCharge.AtMS
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), cnt, uint64(max64(0, self.CooldownEnd(slot))), uint64(max64(0, next)), uint32(self.ID))
	return &pkt
}

func (t *NightWingBehavior) syncRCharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	cs, ok := self.Cooldowns.Get(10)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 10, SkillID: 390401}
		self.Cooldowns.Set(10, cs)
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Available = t.rCount
	if t.rNextCharge.Active {
		cs.NextCharge.Set(t.rNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (t *NightWingBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	if t.borrowed || (a.ActiveCaster == self && !changed && a.CurrentSlot == slot) {
		return
	}
	sk := nightWingSlots[slot]
	if slot == 0 && self.HasBuff(390204, nowMS) {
		sk = 390221
	}
	cnt := -1
	var next int64
	if slot == 10 {
		cnt = t.rCount
		next = t.rNextCharge.AtMS
	}
	emitCooldownSlot(a, self, sk, slot, int8(cnt), self.CooldownEnd(slot), next, changed)
}

// AddResource implements arena.ResourceProvider matching NightWingActions._resource.
func (t *NightWingBehavior) AddResource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	t.resource(a, self, delta, nowMS)
}

func (t *NightWingBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if t.borrowed {
		self.AddMP(a, delta, false)
		return
	}
	if self.NoelBoxID != 0 {
		return
	}
	next := self.MP + delta
	if next < 0 {
		next = 0
	} else if next > 100 {
		next = 100
	}
	if next != self.MP {
		self.MP = next
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	}
}

func (t *NightWingBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.rNextCharge, &t.passiveReadyAt)
	if !t.borrowed {
		self.MaxMP = 100
	}
	self.MP = 100
	t.ready, t.channel = nil, nil
	t.marks = make(map[arena.ActorGenKey]*nwMark)
	t.dodgeRolls = pycompat.NewOrderedMap[nwDodgeKey, bool](16)
	t.passiveReadyAt.Clear()
	if self.Cooldowns != nil {
		for _, s := range nightWingSlotOrder {
			sk := nightWingSlots[s]
			cs, ok := self.Cooldowns.Get(s)
			if !ok {
				self.Cooldowns.Set(s, &arena.CooldownSlot{Slot: s, SkillID: sk})
			} else if cs.SkillID == 0 {
				cs.SkillID = sk
			}
		}
	}
	t.syncRCharge(self)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	t.emitCD(a, self, 0, true, nowMS)
	applyBuffIDs(a, self, self, nowMS, 390101, 390102, 390103, 390104)
	t.stepEnergy(a, self.ID, self.Generation, nowMS+3000)
}

func (t *NightWingBehavior) stepEnergy(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepEnergy(ar, ownerID, gen, dueMS+3000)
		t.resource(ar, cur, 10, dueMS)
	})
}

func (t *NightWingBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *NightWingBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *NightWingBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	_, ok32 := self.BuffTypes(a, nowMS)[32]
	return (self.HasBuff(390201, nowMS) || self.HasBuff(390304, nowMS)) && !ok32
}

func (t *NightWingBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	if buff.TemplateID == 390201 {
		removeBuffIDs(a, self, nowMS, 390202, 390203)
	}
	if buff.TemplateID == 390204 {
		t.emitCD(a, self, 0, true, nowMS)
	}
}

func (t *NightWingBehavior) breakStealth(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for _, tmpl := range []int{390201, 390304} {
		if self.HasBuff(tmpl, nowMS) {
			self.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
}

func (t *NightWingBehavior) OnDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if hit.Applied && hit.Result.HPLoss != nil && hit.Result.HPLoss.Sign() > 0 {
		t.breakStealth(a, self, nowMS)
	}
}

func (t *NightWingBehavior) BlockHit(a *arena.Arena, self, source *arena.TankActor, amount *apd.Decimal, opts arena.DamageOptions, nowMS int64) bool {
	if amount == nil || amount.Sign() <= 0 || opts.Periodic {
		return false
	}
	sharedCtx := a.DamageContextID != 0 && !opts.Reflected && source != nil && a.ActiveCaster == source
	var key nwDodgeKey
	if sharedCtx {
		key = nwDodgeKey{sourceID: source.ID, ctxID: a.DamageContextID}
		if t.dodgeRolls != nil {
			if cached, ok := t.dodgeRolls.Get(key); ok {
				return cached
			}
		}
	}
	dodged := (!t.passiveReadyAt.Active || nowMS >= t.passiveReadyAt.AtMS) && a.RNG.Float64() < 0.25
	if sharedCtx {
		if t.dodgeRolls == nil {
			t.dodgeRolls = pycompat.NewOrderedMap[nwDodgeKey, bool](16)
		}
		t.dodgeRolls.Set(key, dodged)
		if t.dodgeRolls.Len() > 256 {
			t.dodgeRolls.Delete(t.dodgeRolls.Keys()[0])
		}
	}
	if !dodged {
		return false
	}
	t.passiveReadyAt.Set(nowMS + 500)
	applyBuffIDs(a, self, self, nowMS, 390131)
	return true
}

func (t *NightWingBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for t.rNextCharge.Active && nowMS >= t.rNextCharge.AtMS {
		if t.rCount < 2 {
			t.rCount++
		}
		if t.rCount < 2 {
			t.rNextCharge.Set(t.rNextCharge.AtMS + self.SkillCooldown(a, 8000, -1))
		} else {
			t.rNextCharge.Clear()
		}
		t.syncRCharge(self)
		t.emitCD(a, self, 10, false, nowMS)
	}
}

func (t *NightWingBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(t.ready.skill)))
		t.ready = nil
	}
	if !self.Alive {
		t.channel = nil
	}
	self.SyncSpeed(a, nowMS)
}

func (t *NightWingBehavior) OnControl(a *arena.Arena, self, source *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	et := rowInt(buffRow(a.Catalog, buff.TemplateID), "nEffectType", 0)
	if et == 30 || et == 35 || et == 66 {
		t.Interrupt(a, self, "control", nowMS)
	}
}

func (t *NightWingBehavior) mark(a *arena.Arena, self, tgt *arena.TankActor, power *apd.Decimal, gen int, nowMS int64) {
	if !tgt.Alive {
		return
	}
	key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
	old := t.marks[key]
	valid := old != nil && old.generation == gen && old.end.AtMS > nowMS && tgt.BuffVersion(390110+old.count) == old.version
	cnt := 1
	if valid {
		cnt = old.count + 1
	}
	for tmpl := 390111; tmpl <= 390114; tmpl++ {
		if tgt.BuffSource(tmpl) == self.ID {
			tgt.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	if cnt < 5 {
		applyBuffIDs(a, self, tgt, nowMS, 390110+cnt)
		if tgt.HasBuff(390110+cnt, nowMS) {
			m := &nwMark{count: cnt, generation: gen, version: tgt.BuffVersion(390110 + cnt)}
			m.end.Set(nowMS + 3000)
			a.RegisterDeadline(&m.end)
			t.marks[key] = m
		}
		return
	}
	delete(t.marks, key)
	applyBuffIDs(a, self, tgt, nowMS, 390115)
	applyBuffDur(a, self, tgt, 390117, 3000, nowMS)
	if !tgt.HasBuff(390115, nowMS) {
		return
	}
	w := t.wounds[key]
	if w != nil && w.generation == gen && nowMS < w.end.AtMS && tgt.BuffVersion(390115) == w.version+1 {
		w.end.Set(nowMS + 3000)
		w.power = power
		w.version = tgt.BuffVersion(390115)
		w.dotVersion = tgt.BuffVersion(390117)
		return
	}
	w = &nwWound{
		targetID:         tgt.ID,
		targetGeneration: tgt.Generation,
		generation:       gen,
		power:            power,
		version:          tgt.BuffVersion(390115),
		dotVersion:       tgt.BuffVersion(390117),
	}
	w.end.Set(nowMS + 3000)
	w.previous.Set(nowMS)
	w.nextTickAt.Set(nowMS + 1000)
	a.RegisterDeadline(&w.end, &w.previous, &w.nextTickAt)
	t.wounds[key] = w
	t.stepWound(a, self.ID, w, nowMS+20)
}

func (t *NightWingBehavior) stepWound(a *arena.Arena, ownerID int, w *nwWound, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		tgt, okT := ar.Actor(w.targetID)
		key := arena.ActorGenKey{ID: w.targetID, Generation: w.targetGeneration}
		if !ok || t.wounds[key] != w || !okT || !tgt.Alive || tgt.Generation != w.targetGeneration || tgt.BuffVersion(390115) != w.version || tgt.BuffVersion(390117) != w.dotVersion {
			if t.wounds[key] == w {
				delete(t.wounds, key)
			}
			return
		}
		if tgt.Motion != nil {
			b := max64(w.previous.AtMS, tgt.Motion.Begin.AtMS)
			e := min64(dueMS, tgt.Motion.End.AtMS)
			if e > b {
				w.distance += geometry.Dist(tgt.PositionAt(b), tgt.PositionAt(e))
			}
		}
		w.previous.Set(dueMS)
		cnt := int(w.distance / 100.0)
		w.distance -= float64(100 * cnt)
		for i := 0; i < cnt; i++ {
			_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, w.power, "0.5"), arena.DamageOptions{
				School:   combatmath.SchoolTrue,
				SkillID:  390115,
				Periodic: true,
			}, dueMS)
		}
		if dueMS >= w.nextTickAt.AtMS {
			w.nextTickAt.Set(w.nextTickAt.AtMS + 1000)
			_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, w.power, "0.5"), arena.DamageOptions{
				School:   combatmath.SchoolPhysical,
				SkillID:  390115,
				Periodic: true,
			}, dueMS)
		}
		if dueMS >= w.end.AtMS {
			delete(t.wounds, key)
		} else {
			t.stepWound(ar, ownerID, w, min64(dueMS+20, w.end.AtMS))
		}
	})
}

func (t *NightWingBehavior) hit(a *arena.Arena, self, tgt *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) {
	if t.borrowed {
		_, _ = self.Damage(a, tgt, proj.Raw, arena.DamageOptions{
			School:  combatmath.SchoolPhysical,
			Basic:   proj.Basic,
			SkillID: proj.SkillTemplate,
		}, nowMS)
		if proj.SkillTemplate == 390221 {
			applyBuffIDs(a, self, tgt, nowMS, 390222, 390223)
			if self.Alive {
				t.resource(a, self, 25, nowMS)
			}
		}
		return
	}
	cast, _ := proj.Context.(*nwCast)
	current := self.Alive && self.Generation == proj.SourceGeneration
	origin := proj.Start
	if cast != nil {
		origin = cast.origin
	}
	if self.Generation == proj.SourceGeneration {
		origin = self.PositionAt(nowMS)
	}
	d := geometry.Dist(origin, tgt.PositionAt(nowMS))
	one := pycompat.DecimalFromInt(1)
	var ratio apd.Decimal
	_ = a.DecCtx.Quo(&ratio, pycompat.MustDecimal(strconv.FormatFloat(d, 'f', -1, 64)), pycompat.DecimalFromInt(408))
	bonus := decSub(a.DecCtx, one, &ratio)
	factor := one
	if bonus.Sign() > 0 {
		factor = decAdd(a.DecCtx, one, bonus)
	}
	raw := decMul(a.DecCtx, proj.Raw, factor)
	if proj.SkillTemplate == 390311 && tgt.ID != proj.TargetID {
		raw = decMulStr(a.DecCtx, raw, "0.5")
	}
	out, _ := self.Damage(a, tgt, raw, arena.DamageOptions{
		School:  combatmath.SchoolPhysical,
		Basic:   proj.Basic,
		SkillID: proj.SkillTemplate,
	}, nowMS)
	lost := out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0
	if proj.Basic || lost {
		pwr := proj.Power
		if cast != nil {
			pwr = cast.power
		}
		t.mark(a, self, tgt, pwr, proj.SourceGeneration, nowMS)
		if current {
			t.resource(a, self, 5, nowMS)
		}
	}
	if proj.SkillTemplate == 390221 {
		applyBuffIDs(a, self, tgt, nowMS, 390222, 390223)
		if current {
			t.resource(a, self, 25, nowMS)
		}
	}
	if proj.SkillTemplate == 390401 || proj.SkillTemplate == 390411 {
		applyBuffIDs(a, self, tgt, nowMS, 390413)
		if lost && current {
			rem := max64(0, self.CooldownEnd(1)-nowMS)
			self.SetCooldown(1, 390201, nowMS+pycompat.Round(float64(rem)*0.9))
			t.emitCD(a, self, 1, false, nowMS)
		}
	}
	if proj.SkillTemplate == 390311 && current && cast != nil {
		_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, cast.power, "0.25"), self, nowMS)
	}
}

func (t *NightWingBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 390100 || proj.SkillTemplate == 390221 {
		piercingStep(a, self, proj, nowMS, false, 36.0, func(tgt *arena.TankActor) {
			t.hit(a, self, tgt, proj, nowMS)
		})
		return true
	}
	if proj.SkillTemplate != 390401 && proj.SkillTemplate != 390411 && proj.SkillTemplate != 390311 {
		return false
	}
	returning := proj.SkillTemplate == 390411
	homing := returning || proj.SkillTemplate == 390311
	var start, end geometry.Point
	var reached bool
	if homing {
		tgt, ok := a.Actor(proj.TargetID)
		if !ok || !tgt.Alive || tgt.Generation != proj.TargetGeneration {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		start = proj.Pos
		dest := tgt.PositionAt(nowMS)
		frac := math.Min(1.0, proj.Speed*float64(nowMS-proj.Previous.AtMS)/1000.0/math.Max(1.0, geometry.Dist(start, dest)))
		end = geometry.PointAt(start, dest, frac)
		if dest != proj.End {
			sp, dp := intPoint(start), intPoint(dest)
			a.EmitPacket(arena.EncodeRetarget(proj.ID, int16(sp.X), int16(sp.Y), int16(dp.X), int16(dp.Y)))
			proj.End = dest
		}
		proj.Pos = end
		reached = returning && geometry.Dist(end, dest) <= 1.0
	} else {
		total := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
		start = geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/total)
		end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/total))
		reached = nowMS >= proj.Finish.AtMS
	}
	if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	type nwContact struct {
		frac float64
		tgt  *arena.TankActor
	}
	var contacts []nwContact
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || tgt.IsUntargetable(a, nowMS) || hasGenKey(proj.HitsGen, tgt.ID, tgt.Generation) {
			continue
		}
		if h, okC := arena.ActorContact(start, end, tgt, proj.Previous.AtMS, nowMS, geometry.TankContactRadius); okC {
			contacts = append(contacts, nwContact{frac: h, tgt: tgt})
		}
	}
	for i := 0; i < len(contacts); i++ {
		for j := i + 1; j < len(contacts); j++ {
			if contacts[j].frac < contacts[i].frac || (contacts[j].frac == contacts[i].frac && contacts[j].tgt.ID < contacts[i].tgt.ID) {
				contacts[i], contacts[j] = contacts[j], contacts[i]
			}
		}
	}
	for _, c := range contacts {
		tgt := c.tgt
		if self.ProjectileBlockedInArena(a, tgt, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		proj.HitsGen = append(proj.HitsGen, arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation})
		t.hit(a, self, tgt, proj, nowMS)
		if proj.SkillTemplate == 390311 {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			return true
		}
	}
	if reached || nowMS >= proj.Finish.AtMS {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		if proj.SkillTemplate == 390401 && self.Alive && self.Generation == proj.SourceGeneration {
			cast, _ := proj.Context.(*nwCast)
			if cast != nil {
				rStart := ptFromInt(intPoint(end))
				self.Shoot(a, self.PositionAt(nowMS), arena.ShootOptions{
					SkillTemplate: 390411,
					School:        combatmath.SchoolPhysical,
					Raw:           decMulStr(a.DecCtx, cast.power, "0.3"),
					Start:         &rStart,
					Target:        self,
					ThroughWalls:  true,
					Context:       cast,
				}, nowMS)
			}
		}
		return true
	}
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

func (t *NightWingBehavior) stepTrace(a *arena.Arena, ownerID, gen, ver int, prev geometry.Point, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen || !cur.HasBuff(390203, dueMS) || cur.BuffVersion(390203) != ver {
			return
		}
		cPos := cur.PositionAt(dueMS)
		if cPos != prev {
			id := ar.AddObject(390211, cur.Camp, cur.ID, intPoint(cPos))
			ar.Queue(dueMS+500, func(a2 *arena.Arena, _ int64) {
				a2.RemoveObject(id, false)
				id2 := a2.AddObject(390212, cur.Camp, cur.ID, intPoint(cPos))
				a2.Queue(dueMS+1250, func(a3 *arena.Arena, _ int64) { a3.RemoveObject(id2, false) })
			})
		}
		t.stepTrace(ar, ownerID, gen, ver, cPos, dueMS+750)
	})
}

func (t *NightWingBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := nightWingSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	cost := map[int]int{0: 0, 1: 15, 2: 60, 10: 25}[slot]
	if ((slot == 0 || slot == 10) && start == dest) || self.MP < cost || (slot == 10 && t.rCount == 0) {
		return false
	}
	var target *arena.TankActor
	if slot == 2 {
		target = findTargetActor(a, self, req.TargetID, 0, nowMS)
		if target == nil || geometry.Dist(start, target.PositionAt(nowMS)) > 480 || !a.TeamVisible(self, target, nowMS) {
			return false
		}
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	t.resource(a, self, -cost, nowMS)
	t.breakStealth(a, self, nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 25000, 10: 4000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		enh := self.HasBuff(390204, nowMS)
		if enh {
			self.RemoveBuffByTemplate(a, 390204, nowMS)
		}
		sk := 390100
		mult := "0.5"
		if enh {
			sk = 390221
			mult = "0.75"
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: sk,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           decMulStr(a.DecCtx, power, mult),
			Power:         power,
			Start:         &start,
			Context:       &nwCast{power: power, origin: start},
		}, nowMS)
		t.emitCD(a, self, 0, false, nowMS)
		return true
	}
	if slot == 1 {
		applyBuffIDs(a, self, self, nowMS, 390201, 390202, 390203, 390204)
		t.stepTrace(a, self.ID, self.Generation, self.BuffVersion(390203), start, nowMS+500)
		emitSkillScene(a, self, 390201, start, start, 0)
		t.emitCD(a, self, 0, true, nowMS)
		t.emitCD(a, self, 1, false, nowMS)
		return true
	}
	self.Position = self.PrepareDisplacement(a, nowMS, false, false)
	self.Motion = nil
	if slot == 10 {
		t.rCount--
		if !t.rNextCharge.Active {
			t.rNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
		}
		t.syncRCharge(self)
		applyBuffIDs(a, self, self, nowMS, 390421)
	}
	cast := &nwCast{slot: slot, skill: skillID, dest: dest, power: power, origin: start, generation: self.Generation}
	if target != nil {
		cast.targetID = target.ID
		cast.targetGeneration = target.Generation
	}
	a.RegisterDeadline(&cast.end)
	t.ready = cast
	ownerID := self.ID
	a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		t.ready = nil
		cur.SyncSpeed(ar, dueMS)
		cStart := cur.PositionAt(dueMS)
		if cast.slot == 10 {
			ang := math.Atan2(cast.dest.Y-cStart.Y, cast.dest.X-cStart.X)
			for _, deg := range []float64{0, -30, 30} {
				rad := ang + deg*math.Pi/180.0
				aim := geometry.Point{X: float64(pycompat.Round(cStart.X + 408*math.Cos(rad))), Y: float64(pycompat.Round(cStart.Y + 408*math.Sin(rad)))}
				cur.Shoot(ar, aim, arena.ShootOptions{
					SkillTemplate: 390401,
					School:        combatmath.SchoolPhysical,
					Raw:           decMulStr(ar.DecCtx, cast.power, "0.15"),
					Start:         &cStart,
					ThroughWalls:  true,
					Context:       cast,
				}, dueMS)
			}
			return
		}
		tgt, okT := ar.Actor(cast.targetID)
		if !okT || !tgt.Alive || tgt.Generation != cast.targetGeneration {
			return
		}
		applyBuffIDs(ar, cur, tgt, dueMS, 390305)
		if !tgt.HasBuff(390305, dueMS) {
			return
		}
		cast.version = tgt.BuffVersion(390305)
		cast.end.Set(dueMS + 3000)
		t.channel = cast
		applyBuffIDs(ar, cur, cur, dueMS, 390301, 390302, 390303, 390304)
		for d := int64(250); d <= 3000; d += 250 {
			ar.Queue(dueMS+d, func(a2 *arena.Arena, gMS int64) {
				c2, ok2 := a2.Actor(ownerID)
				t2, okT2 := a2.Actor(cast.targetID)
				if !ok2 || t.channel != cast || !c2.Alive || c2.Generation != cast.generation || !okT2 || !t2.Alive || t2.Generation != cast.targetGeneration || t2.BuffVersion(390305) != cast.version {
					return
				}
				gStart := c2.PositionAt(gMS)
				c2.Shoot(a2, t2.PositionAt(gMS), arena.ShootOptions{
					SkillTemplate: 390311,
					School:        combatmath.SchoolPhysical,
					Raw:           decMulStr(a2.DecCtx, cast.power, "0.5"),
					Start:         &gStart,
					Target:        t2,
					ThroughWalls:  true,
					Context:       cast,
				}, gMS)
				if gMS >= cast.end.AtMS {
					t.channel = nil
				}
			})
		}
	})
	emitSkillReadyScene(a, self, skillID, start, dest, cast.targetID)
	t.emitCD(a, self, slot, false, nowMS)
	self.SyncSpeed(a, nowMS)
	return true
}
