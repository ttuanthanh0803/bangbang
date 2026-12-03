package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var deadpoolSlots = map[int]int{0: 344100, 1: 344201, 2: 344301, 10: 344101}

type deadpoolMark struct {
	targetID         int
	targetGeneration int
	version          int
}

type deadpoolRebirth struct {
	end arena.Deadline
}

type deadpoolPush struct {
	targetID         int
	targetGeneration int
	power            *apd.Decimal
	previous         arena.Deadline
	end              arena.Deadline
	motion           *arena.MotionState
	wall             bool
	hits             map[arena.ActorGenKey]bool
}

// DeadpoolBehavior implements tank 10000070 (Deadpool).
type DeadpoolBehavior struct {
	arena.BaseBehavior
	ready   *deadpoolMark
	rebirth *deadpoolRebirth
	mark    *deadpoolMark
}

// NewDeadpoolBehavior constructs a Deadpool tank behavior.
func NewDeadpoolBehavior() arena.TankBehavior {
	return &DeadpoolBehavior{}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (t *DeadpoolBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether Deadpool is in Space/E follow-up ready or rebirth stasis.
func (t *DeadpoolBehavior) IsReady() bool { return t.ready != nil || t.rebirth != nil }

func (t *DeadpoolBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range deadpoolSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot.
func (t *DeadpoolBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	sk, ok := deadpoolSlots[slot]
	if !ok {
		return nil
	}
	end := self.CooldownEnd(slot)
	if slot == 1 && t.mark != nil && self.HasBuff(344212, nowMS) {
		sk = 344202
		end = 0
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), -1, uint64(max64(0, end)), 0, uint32(self.ID))
	return &pkt
}

func (t *DeadpoolBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	follow := slot == 1 && t.mark != nil && self.HasBuff(344212, nowMS)
	sk := deadpoolSlots[slot]
	end := self.CooldownEnd(slot)
	if follow {
		sk = 344202
		end = 0
	}
	emitCooldownSlot(a, self, sk, slot, -1, max64(0, end), 0, changed)
}

func (t *DeadpoolBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.ready = nil
	t.rebirth = nil
	t.mark = nil
	t.syncCooldownSlots(self)
	t.emitCD(a, self, 1, true, nowMS)
}

func (t *DeadpoolBehavior) AttrBonus(a *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	if attr == 4 {
		if b, ok := self.BuffByTemplate(344112, nowMS); ok {
			return decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(b.Stacks)), "0.05")
		}
	}
	return pycompat.DecimalFromInt(0)
}

func (t *DeadpoolBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.rebirth != nil {
		return 0, true
	}
	return 0, false
}

func (t *DeadpoolBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.rebirth != nil || (t.ready != nil && action == "attack") || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *DeadpoolBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	if t.rebirth == nil {
		return false
	}
	src, ok := a.Actor(spec.SourceID)
	return ok && src.Camp != self.Camp
}

func (t *DeadpoolBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.rebirth != nil
}

func (t *DeadpoolBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return t.rebirth != nil
}

func (t *DeadpoolBehavior) DamageImmune(a *arena.Arena, self, src *arena.TankActor, opts arena.DamageOptions, nowMS int64) bool {
	return t.rebirth != nil
}

func (t *DeadpoolBehavior) HealBlocked(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return t.rebirth != nil
}

func (t *DeadpoolBehavior) OnBeforeCommitHP(a *arena.Arena, self *arena.TankActor, hp *apd.Decimal, nowMS int64) (*apd.Decimal, bool) {
	if self.Alive && hp.Sign() == 0 && self.HasBuff(344101, nowMS) && t.rebirth == nil {
		self.PrepareDisplacement(a, nowMS, false, false)
		t.Interrupt(a, self, "rebirth", nowMS)
		removeBuffIDs(a, self, nowMS, 344101)
		self.Cleanse(a, nowMS)
		self.Position = intPoint(self.PositionAt(nowMS))
		self.Motion = nil
		self.ForcedUntil.Set(nowMS)
		rb := &deadpoolRebirth{}
		rb.end.Set(nowMS + 1000)
		a.RegisterDeadline(&rb.end)
		t.rebirth = rb
		applyBuffIDs(a, self, self, nowMS, 344103, 344104)
		ownerID := self.ID
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.rebirth != rb || !cur.Alive {
				return
			}
			t.rebirth = nil
			removeBuffIDs(ar, cur, dueMS, 344103, 344104)
			cur.CommitHP(ar, decMulStr(ar.DecCtx, cur.MaxHP, "0.5"), cur, false, dueMS)
			applyBuffIDs(ar, cur, cur, dueMS, 344106, 344108, 344109, 344110, 344111, 344112, 344113)
			id := ar.AddObject(344107, cur.Camp, cur.ID, intPoint(cur.PositionAt(dueMS)))
			ar.Queue(dueMS+1000, func(a2 *arena.Arena, eMS int64) {
				a2.RemoveObject(id, false)
			})
			cur.SyncSpeed(ar, dueMS)
		})
		emitMoveScene(a, self, self.Position, 0, 5)
		self.SyncSpeed(a, nowMS)
		return pycompat.DecimalFromInt(1), true
	}
	if t.rebirth != nil && hp.Cmp(self.HP) < 0 {
		return self.HP, true
	}
	return hp, false
}

func (t *DeadpoolBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready == nil {
		return
	}
	t.ready = nil
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 344202))
}

func (t *DeadpoolBehavior) OnControl(a *arena.Arena, self, source *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if t.ready != nil && buff != nil {
		et := buff.EffectType
		if et == 0 {
			et = rowInt(buffRow(a.Catalog, buff.TemplateID), "nEffectType", 0)
		}
		if et == 30 || et == 35 || et == 66 {
			t.Interrupt(a, self, "control", nowMS)
		}
	}
}

func (t *DeadpoolBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && buff.TemplateID == 344212 {
		t.mark = nil
		t.emitCD(a, self, 1, true, nowMS)
	}
}

func (t *DeadpoolBehavior) markedTarget(a *arena.Arena, nowMS int64) *arena.TankActor {
	if t.mark == nil {
		return nil
	}
	tgt, ok := a.Actor(t.mark.targetID)
	if ok && tgt.Alive && tgt.Generation == t.mark.targetGeneration && tgt.HasBuff(344211, nowMS) && tgt.BuffVersion(344211) == t.mark.version {
		return tgt
	}
	return nil
}

func (t *DeadpoolBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.mark != nil && t.markedTarget(a, nowMS) == nil {
		if !self.RemoveBuffByTemplate(a, 344212, nowMS) {
			t.mark = nil
			t.emitCD(a, self, 1, true, nowMS)
		}
	}
	if t.ready != nil && self.SkillSealed(a, 1, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
}

func (t *DeadpoolBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.SkillTemplate != 344201 || !self.Alive || proj.SourceGeneration != self.Generation {
		return
	}
	applyBuffIDs(a, self, target, nowMS, 344211)
	if target.HasBuff(344211, nowMS) && target.BuffSource(344211) == self.ID {
		t.mark = &deadpoolMark{
			targetID:         target.ID,
			targetGeneration: target.Generation,
			version:          target.BuffVersion(344211),
		}
		applyBuffIDs(a, self, self, nowMS, 344212)
		t.emitCD(a, self, 1, true, nowMS)
	}
}

func (t *DeadpoolBehavior) pushTarget(a *arena.Arena, self, target *arena.TankActor, start geometry.Point, power *apd.Decimal, nowMS int64) {
	if !target.Alive || target.CCImmune(a, false, nowMS) {
		return
	}
	cur := target.PositionAt(nowMS)
	pos := ptFromInt(target.PeekStopPosition(a, nowMS))
	dir := geometry.Point{X: pos.X - start.X, Y: pos.Y - start.Y}
	if dir.X == 0 && dir.Y == 0 {
		dir.X = 1
	}
	dest := aimedPoint(pos, geometry.Point{X: pos.X + dir.X, Y: pos.Y + dir.Y}, 480, true)
	wallFrac, hasWall := a.Map.WallContact(pos, dest, 36, nil, false)
	if hasWall {
		dest = geometry.PointAt(pos, dest, math.Max(0, wallFrac-0.00001))
	}
	requested := dest
	if pos != cur {
		target.Position = intPoint(pos)
		target.Motion = nil
	}
	if target.Behavior != nil {
		target.Behavior.Interrupt(a, target, "push", nowMS)
	}
	if pos != cur {
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(target.ID), int16(pos.X), int16(pos.Y)))
	}
	dur := target.SetMotion(a, pos, dest, 720, 8, 1, nowMS)
	target.ForcedUntil.Set(nowMS + dur)
	cast := &deadpoolPush{
		targetID:         target.ID,
		targetGeneration: target.Generation,
		power:            power,
		motion:           target.Motion,
		wall:             hasWall || (target.Motion != nil && geometry.Dist(requested, target.Motion.Dest) > 0.1),
		hits:             make(map[arena.ActorGenKey]bool),
	}
	cast.previous.Set(nowMS)
	cast.end.Set(nowMS + dur)
	a.RegisterDeadline(&cast.previous, &cast.end)
	t.stepPush(a, self.ID, cast, nowMS+min64(20, dur))
	applyBuffDur(a, self, target, 344303, dur, nowMS)
	if target.Motion != nil {
		emitMoveScene(a, target, intPoint(target.Motion.Dest), 720, 1)
	}
}

func (t *DeadpoolBehavior) stepPush(a *arena.Arena, ownerID int, cast *deadpoolPush, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok {
			return
		}
		tgt, okT := ar.Actor(cast.targetID)
		if !okT || !tgt.Alive || tgt.Generation != cast.targetGeneration {
			return
		}
		if tgt.Motion != cast.motion {
			removeBuffIDs(ar, tgt, dueMS, 344303)
			return
		}
		start := tgt.PositionAt(cast.previous.AtMS)
		end := tgt.PositionAt(dueMS)
		type contact struct {
			f float64
			a *arena.TankActor
		}
		var contacts []contact
		for _, other := range ar.ActorsInOrder() {
			if !other.Alive || other.Camp == cur.Camp || other.IsUntargetable(ar, dueMS) {
				continue
			}
			key := arena.ActorGenKey{ID: other.ID, Generation: other.Generation}
			if other.ID == tgt.ID || cast.hits[key] {
				continue
			}
			if f, okC := arena.ActorContact(start, end, other, cast.previous.AtMS, dueMS, 72.0); okC {
				contacts = append(contacts, contact{f: f, a: other})
			}
		}
		for i := 0; i < len(contacts); i++ {
			for j := i + 1; j < len(contacts); j++ {
				if contacts[j].f < contacts[i].f || (contacts[j].f == contacts[i].f && contacts[j].a.ID < contacts[i].a.ID) {
					contacts[i], contacts[j] = contacts[j], contacts[i]
				}
			}
		}
		for _, c := range contacts {
			key := arena.ActorGenKey{ID: c.a.ID, Generation: c.a.Generation}
			cast.hits[key] = true
			for _, v := range []*arena.TankActor{tgt, c.a} {
				dealSchoolDamage(ar, cur, v, decMulStr(ar.DecCtx, cast.power, "2.5"), combatmath.SchoolPhysical, 344301, dueMS)
				if ar.Finished() {
					return
				}
				if v.Alive {
					applyBuffIDs(ar, cur, v, dueMS, 344305)
				}
			}
			if !tgt.Alive || tgt.IsUntargetable(ar, dueMS) {
				return
			}
			tgt.Motion = cast.motion
			tgt.Position = intPoint(cast.motion.Dest)
			tgt.ForcedUntil.Set(cast.end.AtMS)
			emitMoveScene(ar, tgt, tgt.Position, 720, 1)
		}
		if dueMS >= cast.end.AtMS {
			tgt.Position = intPoint(end)
			tgt.Motion = nil
			tgt.ForcedUntil.Set(dueMS)
			removeBuffIDs(ar, tgt, dueMS, 344303)
			emitMoveScene(ar, tgt, tgt.Position, 0, 5)
			if cast.wall {
				dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "2.5"), combatmath.SchoolPhysical, 344301, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 344307)
			}
			return
		}
		cast.previous.Set(dueMS)
		t.stepPush(ar, ownerID, cast, min64(dueMS+20, cast.end.AtMS))
	})
}

func (t *DeadpoolBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := deadpoolSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) {
		return false
	}
	follow := slot == 1 && t.mark != nil && self.HasBuff(344212, nowMS)
	if !follow && nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	ownerID := self.ID
	if follow {
		tgt := t.markedTarget(a, nowMS)
		if tgt == nil || (req.TargetID != 0 && req.TargetID != tgt.ID) || tgt.IsUntargetable(a, nowMS) || geometry.Dist(start, tgt.PositionAt(nowMS)) > 600 {
			return false
		}
		if !a.TeamVisible(self, tgt, nowMS) {
			return false
		}
		ready := &deadpoolMark{
			targetID:         t.mark.targetID,
			targetGeneration: t.mark.targetGeneration,
			version:          t.mark.version,
		}
		t.ready = ready
		a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != ready || !cur.Alive {
				return
			}
			t.ready = nil
			tgt2, okT := ar.Actor(ready.targetID)
			if !okT || !tgt2.Alive || tgt2.Generation != ready.targetGeneration || tgt2.IsUntargetable(ar, dueMS) || !tgt2.HasBuff(344211, dueMS) || tgt2.BuffVersion(344211) != ready.version {
				return
			}
			cStart := cur.PositionAt(dueMS)
			bDest := cur.BlinkDestination(ar, cStart, tgt2.PositionAt(dueMS), dueMS)
			cur.Position = bDest
			cur.Motion = nil
			cur.ForcedUntil.Set(dueMS)
			emitMoveScene(ar, cur, bDest, 0, 5)
			emitSkillScene(ar, cur, 344202, cStart, ptFromInt(bDest), tgt2.ID)
			dealSchoolDamage(ar, cur, tgt2, decMulStr(ar.DecCtx, decSub(ar.DecCtx, tgt2.MaxHP, tgt2.HP), "0.25"), combatmath.SchoolTrue, 344202, dueMS)
			applyBuffIDs(ar, cur, cur, dueMS, 344204)
			applyBuffIDs(ar, cur, tgt2, dueMS, 344205, 344207)
			applyBuffIDs(ar, cur, cur, dueMS, 344206)
		})
		removeBuffIDs(a, self, nowMS, 344212)
		emitSkillReadyScene(a, self, 344202, start, tgt.PositionAt(nowMS), tgt.ID)
		return true
	}
	if (slot == 0 || slot == 1) && start == dest {
		return false
	}
	var target *arena.TankActor
	if slot == 2 {
		tgt, okT := a.Actor(req.TargetID)
		if !okT || !tgt.Alive || tgt.Camp == self.Camp || tgt.IsUntargetable(a, nowMS) || geometry.Dist(start, tgt.PositionAt(nowMS)) > 168 {
			return false
		}
		if !a.TeamVisible(self, tgt, nowMS) {
			return false
		}
		target = tgt
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 15000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot, false, nowMS)
	}
	if slot == 0 || slot == 1 {
		raw := power
		if slot == 1 {
			raw = decMulStr(a.DecCtx, power, "1.85")
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: skillID,
			School:        combatmath.SchoolPhysical,
			Basic:         slot == 0,
			Raw:           raw,
			Start:         &start,
			ThroughWalls:  slot == 1,
		}, nowMS)
		return true
	}
	emitSkillScene(a, self, skillID, start, dest, req.TargetID)
	if slot == 10 {
		applyBuffIDs(a, self, self, nowMS, 344101)
		return true
	}
	dealSchoolDamage(a, self, target, decMulStr(a.DecCtx, power, "3.58"), combatmath.SchoolPhysical, 344301, nowMS)
	if a.Finished() {
		return true
	}
	t.pushTarget(a, self, target, start, power, nowMS)
	return true
}
