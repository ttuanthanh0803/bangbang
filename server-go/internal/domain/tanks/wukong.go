package tanks

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var wukongSlots = map[int]int{0: 310100, 1: 310201, 2: 310301, 10: 310401}

type wukongCast struct {
	slot       int
	skill      int
	dest       geometry.Point
	power      *apd.Decimal
	generation int
	objects    []uint32
}

// WukongBehavior implements tank 10000036 (Wukong).
type WukongBehavior struct {
	arena.BaseBehavior
	borrowed bool
	ready    *wukongCast
	vanish   *wukongCast
}

// NewWukongBehavior constructs a Wukong tank behavior.
func NewWukongBehavior() arena.TankBehavior {
	return &WukongBehavior{}
}

func (t *WukongBehavior) HandlesSlot0Cast() bool { return true }

func (t *WukongBehavior) IsReady() bool { return t.ready != nil }

// SetBorrowedMode suppresses Wukong's passive empower when piloted by Kakashi's borrowed E.
func (t *WukongBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot,
// overriding slot 0 with 310121 while empower buff 310111 is active.
func (t *WukongBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	skill, ok := wukongSlots[slot]
	if !ok {
		return nil
	}
	if slot == 0 && !t.borrowed && self.HasBuff(310111, nowMS) {
		skill = 310121
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
	return &pkt
}

func (t *WukongBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	skill := wukongSlots[slot]
	if slot == 0 && !t.borrowed && self.HasBuff(310111, nowMS) {
		skill = 310121
	}
	emitCooldownSlot(a, self, skill, slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (t *WukongBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.ready = nil
	t.vanish = nil
	applyBuffIDs(a, self, self, nowMS, 310101)
	t.emitCD(a, self, 0, true, nowMS)
}

func (t *WukongBehavior) empower(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		return
	}
	applyBuffIDs(a, self, self, nowMS, 310111, 310112)
	t.emitCD(a, self, 0, true, nowMS)
}

func (t *WukongBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && buff.TemplateID == 310111 {
		removeBuffIDs(a, self, nowMS, 310112)
		if !t.borrowed {
			t.emitCD(a, self, 0, true, nowMS)
		}
	}
}

func (t *WukongBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil || t.vanish != nil {
		return 0, true
	}
	return 0, false
}

func (t *WukongBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.vanish != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *WukongBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return t.vanish != nil
}

func (t *WukongBehavior) DamageImmune(a *arena.Arena, self, src *arena.TankActor, opts arena.DamageOptions, nowMS int64) bool {
	return t.vanish != nil
}

func (t *WukongBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	if t.vanish == nil {
		return false
	}
	src, ok := a.Actor(spec.SourceID)
	if ok {
		return src.Camp != self.Camp
	}
	return spec.Harmful
}

func (t *WukongBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.vanish != nil
}

func (t *WukongBehavior) OnSkillDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, _ arena.DamageOptions, nowMS int64) {
	if !self.Alive || !hit.Applied || hit.Result.PotentialDamage == nil || hit.Result.PotentialDamage.Sign() <= 0 || !self.HasBuff(310204, nowMS) {
		return
	}
	removeBuffIDs(a, self, nowMS, 310204)
	for _, slot := range []int{1, 10} {
		rem := max64(0, self.CooldownEnd(slot)-nowMS)
		skillID := wukongSlots[slot]
		if t.borrowed {
			if cs, ok := self.Cooldowns.Get(slot); ok && cs.SkillID != 0 {
				skillID = cs.SkillID
			}
		}
		self.SetCooldown(slot, skillID, nowMS+pycompat.Round(float64(rem)*0.75))
		if t.borrowed {
			a.EmitPacket(self.CooldownPacket(a, slot, nowMS))
		} else {
			t.emitCD(a, self, slot, false, nowMS)
		}
	}
	self.AddBuffShield(a, 310223, decMulStr(a.DecCtx, self.MaxHP, "0.25"), self, 0, false, nowMS)
}

func (t *WukongBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(t.ready.skill)))
		t.ready = nil
	}
	if !self.Alive && t.vanish != nil {
		for _, id := range t.vanish.objects {
			a.RemoveObject(id, false)
		}
		t.vanish = nil
	}
	self.SyncSpeed(a, nowMS)
}

func (t *WukongBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.ready != nil && self.SkillSealed(a, t.ready.slot, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
}

func (t *WukongBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := wukongSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 1 || slot == 2) && (start == dest || !a.Map.Inside(dest)) {
		return false
	}
	cancelledE := self.HasBuff(310211, nowMS) && self.Motion != nil
	if cancelledE {
		start = ptFromInt(self.MoveDestination(a, self.Motion.Start, self.PositionAt(nowMS), nowMS))
		self.Position = intPoint(start)
		self.Motion = nil
		self.ForcedUntil.Clear()
		removeBuffIDs(a, self, nowMS, 310211)
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 20000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if !t.borrowed && a.ActiveCaster != self {
		t.emitCD(a, self, slot, false, nowMS)
	}
	if slot == 0 && !self.HasBuff(310111, nowMS) {
		if cancelledE {
			stopPt := intPoint(start)
			a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(stopPt.X), int16(stopPt.Y)))
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 310100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		return true
	}
	ownerID := self.ID
	if slot == 0 || slot == 10 {
		skill := 310401
		delay := int64(100)
		if slot == 0 {
			skill = 310121
			delay = 10
			removeBuffIDs(a, self, nowMS, 310111)
		}
		hadForced := self.Motion != nil && (self.Motion.Kind != 0 || (self.ForcedUntil.Active && self.ForcedUntil.AtMS > nowMS)) && self.Motion.End.AtMS > nowMS
		body := self.PrepareDisplacement(a, nowMS, false, false)
		if !hadForced || self.Motion != nil {
			body = intPoint(start)
		}
		self.Position = body
		self.Motion = nil
		cast := &wukongCast{slot: slot, skill: skill, dest: dest, power: power, generation: self.Generation}
		t.ready = cast
		a.Queue(nowMS+delay, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive || cur.Generation != cast.generation || ar.Finished() {
				return
			}
			t.ready = nil
			curStart := cur.PositionAt(dueMS)
			emitSkillScene(ar, cur, cast.skill, curStart, cast.dest, 0)
			candidates := areaEnemyTargets(ar, cur, curStart, -1, dueMS)
			for _, tgt := range candidates {
				tgtPos := tgt.PositionAt(dueMS)
				var inside bool
				if cast.slot == 0 {
					inside = inCone(tgtPos, curStart, cast.dest, 192, 180)
				} else {
					inside = geometry.Dist(curStart, tgtPos) <= 216
				}
				if !inside {
					continue
				}
				mult := "1.77"
				var ls *apd.Decimal
				if cast.slot == 0 {
					mult = "2"
					ls = pycompat.MustDecimal("0.25")
				}
				_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, cast.power, mult), arena.DamageOptions{
					School:          combatmath.SchoolPhysical,
					SkillID:         cast.skill,
					Basic:           cast.slot == 0,
					CriticalHandled: cast.slot == 0,
					Lifesteal:       ls,
				}, dueMS)
				if ar.Finished() {
					break
				}
				if cast.slot == 0 {
					applyBuffIDs(ar, cur, tgt, dueMS, 310122, 310123)
				} else {
					applyBuffIDs(ar, cur, tgt, dueMS, 310402)
				}
			}
			if cast.slot == 10 {
				t.empower(ar, cur, dueMS)
			}
			cur.SyncSpeed(ar, dueMS)
		})
		emitSkillReadyScene(a, self, skill, start, dest, 0)
		prevSpeed := self.LastSpeed
		self.SyncSpeed(a, nowMS)
		if prevSpeed == 0 {
			a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(body.X), int16(body.Y)))
		}
		return true
	}
	if slot == 1 {
		intended := aimedPoint(start, dest, 384, true)
		hadForced := self.Motion != nil && (self.Motion.Kind != 0 || (self.ForcedUntil.Active && self.ForcedUntil.AtMS > nowMS)) && self.Motion.End.AtMS > nowMS
		body := ptFromInt(self.PrepareDisplacement(a, nowMS, false, false))
		if !hadForced || self.Motion != nil {
			body = start
		}
		dur := self.SetMotion(a, body, intended, 960, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		if self.Motion != nil {
			moveDest := intPoint(self.Motion.Dest)
			emitSkillScene(a, self, 310201, start, self.Motion.Dest, 0)
			a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner:     uint32(self.ID),
				X:         int16(moveDest.X),
				Y:         int16(moveDest.Y),
				Speed:     960,
				Direction: 8,
				Kind:      3,
			})
		}
		applyBuffIDs(a, self, self, nowMS, 310202, 310203, 310204)
		applyBuffDur(a, self, self, 310211, dur, nowMS)
		t.empower(a, self, nowMS)
		return true
	}
	blinkDest := ptFromInt(self.BlinkDestination(a, start, aimedPoint(start, dest, 264, false), nowMS))
	blinkDestInt := intPoint(blinkDest)
	self.Position = blinkDestInt
	self.Motion = nil
	cast := &wukongCast{slot: 2, dest: blinkDest, power: power, generation: self.Generation}
	prevSpeed := self.LastSpeed
	t.vanish = cast
	for _, spec := range []struct {
		tmpl int
		pos  geometry.Point
		life int64
	}{
		{310302, start, 360},
		{310304, blinkDest, 700},
		{310305, blinkDest, 1350},
	} {
		id := a.AddObject(spec.tmpl, self.Camp, self.ID, intPoint(spec.pos))
		cast.objects = append(cast.objects, id)
		objID := id
		a.Queue(nowMS+spec.life, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(objID, false)
		})
	}
	a.Queue(nowMS+700, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.vanish != cast || !cur.Alive || cur.Generation != cast.generation || ar.Finished() {
			return
		}
		t.vanish = nil
		removeBuffIDs(ar, cur, dueMS, 310302)
		candidates := areaEnemyTargets(ar, cur, cast.dest, -1, dueMS)
		for _, tgt := range candidates {
			if geometry.Dist(cast.dest, tgt.PositionAt(dueMS)) > 192 {
				continue
			}
			dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "4.87"), combatmath.SchoolPhysical, 310301, dueMS)
			if ar.Finished() {
				break
			}
			applyBuffIDs(ar, cur, tgt, dueMS, 310312)
		}
		t.empower(ar, cur, dueMS)
		cur.SyncSpeed(ar, dueMS)
	})
	applyBuffIDs(a, self, self, nowMS, 310302)
	self.SyncSpeed(a, nowMS)
	if prevSpeed == 0 {
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(blinkDestInt.X), int16(blinkDestInt.Y)))
	}
	return true
}
