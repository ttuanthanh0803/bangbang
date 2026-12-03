package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var darkKnightSlots = map[int]int{0: 305100, 1: 305201, 2: 305301, 10: 305401}

type dkPoison struct {
	targetID         int
	targetGeneration int
	generation       int
	end              arena.Deadline
	count            int
	buff             int
	version          int
	pen              *apd.Decimal
}

type dkChannel struct {
	vec   geometry.Point
	power *apd.Decimal
	pen   *apd.Decimal
	end   arena.Deadline
}

// DarkKnightBehavior implements tank 10000030 (Dark Knight).
type DarkKnightBehavior struct {
	arena.BaseBehavior
	channel   *dkChannel
	poisons   map[arena.ActorGenKey]*dkPoison
	impactPen *apd.Decimal
}

// NewDarkKnightBehavior constructs a DarkKnight tank behavior.
func NewDarkKnightBehavior() arena.TankBehavior {
	return &DarkKnightBehavior{
		poisons: make(map[arena.ActorGenKey]*dkPoison),
	}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (t *DarkKnightBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether DarkKnight is channeling R (305401).
func (t *DarkKnightBehavior) IsReady() bool { return t.channel != nil }

func (t *DarkKnightBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := darkKnightSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot.
func (t *DarkKnightBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := darkKnightSlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *DarkKnightBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, _ int64) {
	t.syncCooldownSlots(self)
}

func (t *DarkKnightBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	emitCooldownSlot(a, self, darkKnightSlots[slot], slot, -1, self.CooldownEnd(slot), 0, false)
}

func (t *DarkKnightBehavior) AttrBonus(a *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	if attr == 34 {
		if t.impactPen != nil {
			return t.impactPen
		}
		if self.HasBuff(305201, nowMS) {
			return pycompat.MustDecimal("0.25")
		}
	}
	return pycompat.DecimalFromInt(0)
}

func (t *DarkKnightBehavior) dealWithPen(a *arena.Arena, self, target *arena.TankActor, raw, pen *apd.Decimal, basic, periodic bool, nowMS int64) {
	t.impactPen = pen
	defer func() { t.impactPen = nil }()
	_, _ = self.Damage(a, target, raw, arena.DamageOptions{
		School:   combatmath.SchoolPhysical,
		Basic:    basic,
		Periodic: periodic,
	}, nowMS)
}

func (t *DarkKnightBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	_, ok32 := self.BuffTypes(a, nowMS)[32]
	return self.HasBuff(305202, nowMS) && !ok32
}

func (t *DarkKnightBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && buff.TemplateID == 305202 {
		removeBuffIDs(a, self, nowMS, 305201, 305203, 305204, 305205)
		self.SetCooldown(1, 305201, nowMS+self.SkillCooldown(a, 8000, 1))
		t.emitCD(a, self, 1)
	}
}

func (t *DarkKnightBehavior) OnDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if hit.Applied && hit.Result.HPLoss != nil && hit.Result.HPLoss.Sign() > 0 {
		self.RemoveBuffByTemplate(a, 305202, nowMS)
	}
}

func (t *DarkKnightBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.channel != nil {
		t.channel = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 305401))
		removeBuffIDs(a, self, nowMS, 305401, 305402, 305403, 305404)
	}
	if !self.Alive {
		self.RemoveBuffByTemplate(a, 305202, nowMS)
	}
}

func (t *DarkKnightBehavior) OnControl(a *arena.Arena, self, source *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	et := rowInt(buffRow(a.Catalog, buff.TemplateID), "nEffectType", buff.EffectType)
	if et == 30 || et == 35 || et == 66 {
		t.Interrupt(a, self, "control", nowMS)
	}
}

func (t *DarkKnightBehavior) poison(a *arena.Arena, self, target *arena.TankActor, gen int, pen *apd.Decimal, nowMS int64) {
	if !target.Alive || (target.Behavior != nil && target.Behavior.RejectBuff(a, target, arena.BuffSpec{TemplateID: 305100, EffectType: 60, SourceID: self.ID}, nowMS)) {
		return
	}
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	dot := t.poisons[key]
	valid := dot != nil && dot.end.AtMS > nowMS && target.BuffVersion(dot.buff) == dot.version
	count := 1
	if valid {
		count = dot.count + 1
		if count > 3 {
			count = 3
		}
	}
	for _, tmpl := range []int{305100, 305101, 305102} {
		if target.BuffSource(tmpl) == self.ID {
			target.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	tmpl := 305099 + count
	applyBuffIDs(a, self, target, nowMS, tmpl)
	if !target.HasBuff(tmpl, nowMS) {
		return
	}
	if !valid {
		dot = &dkPoison{
			targetID:         target.ID,
			targetGeneration: target.Generation,
			generation:       gen,
		}
		a.RegisterDeadline(&dot.end)
		t.poisons[key] = dot
		t.stepPoison(a, self.ID, dot, nowMS+1000)
	}
	dot.end.Set(nowMS + 3000)
	dot.count = count
	dot.buff = tmpl
	dot.version = target.BuffVersion(tmpl)
	dot.pen = pen
	applyBuffIDs(a, self, target, nowMS, 305112)
}

func (t *DarkKnightBehavior) stepPoison(a *arena.Arena, ownerID int, dot *dkPoison, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok {
			return
		}
		key := arena.ActorGenKey{ID: dot.targetID, Generation: dot.targetGeneration}
		tgt, okT := ar.Actor(dot.targetID)
		if t.poisons[key] != dot || !okT || !tgt.Alive || tgt.Generation != dot.targetGeneration || tgt.BuffVersion(dot.buff) != dot.version || dueMS > dot.end.AtMS {
			if t.poisons[key] == dot {
				delete(t.poisons, key)
			}
			return
		}
		raw := decMul(ar.DecCtx, decMulStr(ar.DecCtx, tgt.MaxHP, "0.01"), pycompat.DecimalFromInt(int64(dot.count)))
		t.dealWithPen(ar, cur, tgt, raw, dot.pen, false, true, dueMS)
		if dueMS < dot.end.AtMS {
			t.stepPoison(ar, ownerID, dot, dueMS+1000)
		} else {
			delete(t.poisons, key)
		}
	})
}

func (t *DarkKnightBehavior) dartHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, pen *apd.Decimal, nowMS int64) {
	raw := proj.Raw
	for i := 0; i < len(proj.HitsGen)-1; i++ {
		raw = decMulStr(a.DecCtx, raw, "0.5")
	}
	t.dealWithPen(a, self, target, raw, pen, true, false, nowMS)
	t.poison(a, self, target, proj.SourceGeneration, pen, nowMS)
}

func (t *DarkKnightBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 305411 && proj.SkillTemplate != 305100 {
		return false
	}
	pen, _ := proj.Context.(*apd.Decimal)
	if pen == nil {
		pen = pycompat.DecimalFromInt(0)
	}
	piercingStep(a, self, proj, nowMS, proj.SkillTemplate == 305411, 36.0, func(target *arena.TankActor) {
		t.dartHit(a, self, target, proj, pen, nowMS)
	})
	return true
}

func (t *DarkKnightBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := darkKnightSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (t.channel != nil && (slot == 0 || slot == 2 || slot == 10)) || ((slot == 0 || slot == 2 || slot == 10) && start == dest) {
		return false
	}
	pen := pycompat.DecimalFromInt(0)
	if self.HasBuff(305201, nowMS) {
		pen = pycompat.MustDecimal("0.25")
	}
	if slot != 1 {
		self.RemoveBuffByTemplate(a, 305202, nowMS)
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	ownerID := self.ID
	if slot == 1 {
		self.SetCooldown(1, 305201, math.MaxInt64)
		applyBuffIDs(a, self, self, nowMS, 305201, 305202, 305203, 305204, 305205)
		gen := self.Generation
		t.stepWarning(a, ownerID, gen, 1, nowMS+1000)
	} else {
		baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 2: 25000, 10: 6000}[slot]
		self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	}
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate:   305100,
			School:          combatmath.SchoolPhysical,
			Basic:           true,
			Raw:             decMulStr(a.DecCtx, power, "1.5"),
			Start:           &start,
			SpeedMultiplier: 1.5,
			Context:         pen,
		}, nowMS)
	case 10:
		ch := &dkChannel{
			vec:   geometry.Point{X: dest.X - start.X, Y: dest.Y - start.Y},
			power: power,
			pen:   pen,
		}
		ch.end.Set(nowMS + 1000)
		a.RegisterDeadline(&ch.end)
		t.channel = ch
		applyBuffIDs(a, self, self, nowMS, 305401, 305402, 305403, 305404)
		t.stepDart(a, ownerID, ch, 1, nowMS+50)
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
			if cur, ok := ar.Actor(ownerID); ok && t.channel == ch {
				t.Interrupt(ar, cur, "end", dueMS)
			}
		})
	case 2:
		for _, tgt := range a.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) || tgt.NPCTemplateID == 20006 || tgt.NPCTemplateID == 20017 ||
				!geometry.InCone(tgt.PositionAt(nowMS), start, dest, 240, 90) {
				continue
			}
			applyBuffIDs(a, self, tgt, nowMS, 305301)
			if !tgt.HasBuff(305301, nowMS) {
				continue
			}
			applyBuffIDs(a, self, tgt, nowMS, 305313, 305314)
			t.stepSpaceTick(a, ownerID, tgt.ID, tgt.Generation, tgt.BuffVersion(305301), power, pen, 1, nowMS+1000)
			t.poison(a, self, tgt, self.Generation, pen, nowMS)
		}
		back := aimedPoint(start, geometry.Point{X: 2*start.X - dest.X, Y: 2*start.Y - dest.Y}, 192, true)
		wasMoving := self.Motion != nil
		stoppedPos := ptFromInt(self.PrepareDisplacement(a, nowMS, false, false))
		origin := start
		if wasMoving && self.Motion == nil {
			origin = stoppedPos
		}
		dur := self.SetMotion(a, origin, back, 960, 8, 4, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		if self.Motion != nil {
			emitMoveScene(a, self, intPoint(self.Motion.Dest), 960, 4)
		}
	}
	if slot != 0 {
		emitSkillScene(a, self, skillID, start, dest, 0)
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	return true
}

func (t *DarkKnightBehavior) stepWarning(a *arena.Arena, ownerID, gen, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || cur.Generation != gen || !cur.HasBuff(305202, dueMS) {
			return
		}
		pos := cur.PositionAt(dueMS)
		emitSkillScene(ar, cur, 305221, pos, pos, 0)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			if geometry.Dist(pos, tgt.PositionAt(dueMS)) <= 480 {
				applyBuffIDs(ar, cur, tgt, dueMS, 305221)
			}
		}
		if idx < 4 {
			t.stepWarning(ar, ownerID, gen, idx+1, dueMS+1000)
		}
	})
}

func (t *DarkKnightBehavior) stepDart(a *arena.Arena, ownerID int, ch *dkChannel, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.channel != ch || !cur.Alive {
			return
		}
		pos := cur.PositionAt(dueMS)
		dest := geometry.Point{X: pos.X + ch.vec.X, Y: pos.Y + ch.vec.Y}
		cur.Shoot(ar, dest, arena.ShootOptions{
			SkillTemplate: 305411,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           ch.power,
			Start:         &pos,
			ThroughWalls:  true,
			Context:       ch.pen,
		}, dueMS)
		if idx < 5 {
			t.stepDart(ar, ownerID, ch, idx+1, dueMS+200)
		}
	})
}

func (t *DarkKnightBehavior) stepSpaceTick(a *arena.Arena, ownerID, targetID, targetGen, version int, power, pen *apd.Decimal, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok {
			return
		}
		tgt, okT := ar.Actor(targetID)
		if !okT || !tgt.Alive || tgt.Generation != targetGen || tgt.BuffVersion(305301) != version {
			return
		}
		t.dealWithPen(ar, cur, tgt, decMulStr(ar.DecCtx, power, "0.9"), pen, false, true, dueMS)
		if idx < 5 {
			t.stepSpaceTick(ar, ownerID, targetID, targetGen, version, power, pen, idx+1, dueMS+1000)
		}
	})
}
