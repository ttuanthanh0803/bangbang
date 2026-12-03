package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var hulkSlots = map[int]int{0: 308100, 1: 308501, 2: 308601, 10: 308401}

type hulkCast struct {
	dest       geometry.Point
	power      *apd.Decimal
	generation int
	warning    uint32
}

// HulkBehavior implements tank 10000034 (Hulk).
type HulkBehavior struct {
	arena.BaseBehavior
	ready *hulkCast
	jump  *hulkCast
}

// NewHulkBehavior constructs a Hulk tank behavior.
func NewHulkBehavior() arena.TankBehavior {
	return &HulkBehavior{}
}

func (t *HulkBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *HulkBehavior) IsReady() bool {
	return t.ready != nil || t.jump != nil
}

func (t *HulkBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := hulkSlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *HulkBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := hulkSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (t *HulkBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	emitCooldownSlot(a, self, hulkSlots[slot], slot, -1, self.CooldownEnd(slot), 0, false)
}

func (t *HulkBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.syncCooldownSlots(self)
	t.stepRegen(a, self.ID, self.Generation, nowMS+3000)
	applyBuffIDs(a, self, self, nowMS, 308101, 308102)
}

func (t *HulkBehavior) stepRegen(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepRegen(ar, ownerID, gen, dueMS+3000)
		_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, cur.MaxHP, "0.06"), cur, dueMS)
	})
}

func (t *HulkBehavior) AttrBonus(a *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	if attr == 21 && self.HasBuff(308102, nowMS) && self.MaxHP != nil && self.MaxHP.Sign() > 0 {
		ratio := new(apd.Decimal)
		_ = a.DecCtx.Quo(ratio, decSub(a.DecCtx, self.MaxHP, self.HP), self.MaxHP)
		return decMulStr(a.DecCtx, ratio, "0.5")
	}
	return pycompat.DecimalFromInt(0)
}

func (t *HulkBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil || t.jump != nil {
		return 0, true
	}
	return 0, false
}

func (t *HulkBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.jump != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *HulkBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	cast := t.ready
	if cast == nil {
		cast = t.jump
	}
	if cast == nil {
		return
	}
	t.ready = nil
	t.jump = nil
	self.Position = intPoint(self.PositionAt(nowMS))
	self.Motion = nil
	self.ForcedUntil.Set(nowMS)
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 308501))
	a.RemoveObject(cast.warning, false)
	removeBuffIDs(a, self, nowMS, 308502)
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(self.ID),
		X:         int16(self.Position.X),
		Y:         int16(self.Position.Y),
		Speed:     0,
		Direction: 8,
		Kind:      5,
	})
	self.SyncSpeed(a, nowMS)
}

func (t *HulkBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.ready != nil && self.SkillSealed(a, 1, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
}

func (t *HulkBehavior) OnBasicDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, nowMS int64) {
	if !self.Alive || !self.HasBuff(308601, nowMS) {
		return
	}
	missing := decSub(a.DecCtx, self.MaxHP, self.HP)
	_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, missing, "0.03"), self, nowMS)
	for _, slot := range []int{1, 10} {
		rem := max64(0, self.CooldownEnd(slot)-nowMS)
		self.SetCooldown(slot, hulkSlots[slot], nowMS+pycompat.Round(float64(rem)*0.9))
		t.emitCD(a, self, slot)
	}
	applyBuffIDs(a, self, self, nowMS, 308631, 308641)
}

func (t *HulkBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := hulkSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 1) && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 10000, 2: 25000, 10: 6000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 308100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 0)
		}
		return true
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	ownerID := self.ID
	if slot == 1 {
		d := geometry.Dist(start, dest)
		jumpDest := ptFromInt(self.MoveDestination(a, start, geometry.PointAt(start, dest, math.Min(1.0, 408.0/d)), nowMS))
		warnID := a.AddObject(308521, self.Camp, self.ID, intPoint(jumpDest))
		body := self.PrepareDisplacement(a, nowMS, false, false)
		self.Position = body
		self.Motion = nil
		cast := &hulkCast{dest: jumpDest, power: power, generation: self.Generation, warning: warnID}
		t.ready = cast
		a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive {
				return
			}
			t.ready = nil
			t.jump = cast
			curStart := cur.PositionAt(dueMS)
			finalDest := ptFromInt(cur.MoveDestination(ar, curStart, cast.dest, dueMS))
			spd := float64(pycompat.Round(geometry.Dist(curStart, finalDest) * 2))
			if spd < 1 {
				spd = 1
			}
			dur := cur.SetMotion(ar, curStart, finalDest, spd, 8, 4, dueMS)
			cur.ForcedUntil.Set(dueMS + dur)
			if cur.Motion != nil {
				emitSkillScene(ar, cur, 308501, curStart, cur.Motion.Dest, 0)
				destPt := intPoint(cur.Motion.Dest)
				ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
					Owner:     uint32(cur.ID),
					X:         int16(destPt.X),
					Y:         int16(destPt.Y),
					Speed:     int16(spd),
					Direction: 8,
					Kind:      4,
				})
			}
			ar.Queue(dueMS+dur, func(a2 *arena.Arena, landMS int64) {
				c2, ok2 := a2.Actor(ownerID)
				if !ok2 || t.jump != cast || !c2.Alive {
					return
				}
				pos := c2.PositionAt(landMS)
				t.jump = nil
				c2.Position = intPoint(pos)
				c2.Motion = nil
				c2.ForcedUntil.Set(landMS)
				a2.RemoveObject(cast.warning, false)
				expID := a2.AddObject(308522, c2.Camp, c2.ID, c2.Position)
				a2.Queue(landMS+416, func(a3 *arena.Arena, expMS int64) {
					a3.RemoveObject(expID, false)
				})
				for _, tgt := range a2.ActorsInOrder() {
					if tgt.Alive && tgt.Camp != c2.Camp && geometry.Dist(pos, tgt.PositionAt(landMS)) <= 168 {
						dealSchoolDamage(a2, c2, tgt, decMulStr(a2.DecCtx, cast.power, "1.55"), combatmath.SchoolPhysical, 308501, landMS)
						applyBuffIDs(a2, c2, tgt, landMS, 308512)
					}
				}
				removeBuffIDs(a2, c2, landMS, 308502)
				c2.SyncSpeed(a2, landMS)
			})
			applyBuffDur(ar, cur, cur, 308502, dur, dueMS)
		})
		emitSkillReadyScene(a, self, 308501, start, jumpDest, 0)
		self.SyncSpeed(a, nowMS)
		return true
	}
	emitSkillScene(a, self, skillID, start, start, self.ID)
	if slot == 2 {
		ver := self.BuffVersion(308601) + 1
		gen := self.Generation
		for offset := int64(1000); offset <= 8000; offset += 1000 {
			a.Queue(nowMS+offset, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				if ok && cur.Alive && cur.Generation == gen && cur.BuffVersion(308601) == ver {
					_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, cur.MaxHP, "0.03"), cur, dueMS)
				}
			})
		}
		applyBuffIDs(a, self, self, nowMS, 308601, 308602, 308603, 308604)
	} else {
		for _, tgt := range a.ActorsInOrder() {
			if tgt.Alive && tgt.Camp != self.Camp && geometry.Dist(start, tgt.PositionAt(nowMS)) <= 192 {
				dealSchoolDamage(a, self, tgt, decMulStr(a.DecCtx, power, "1.63"), combatmath.SchoolPhysical, 308401, nowMS)
				applyBuffIDs(a, self, tgt, nowMS, 308402, 308403)
			}
		}
	}
	return true
}
