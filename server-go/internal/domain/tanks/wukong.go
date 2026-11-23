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
	ready  *wukongCast
	vanish *wukongCast
}

// NewWukongBehavior constructs a Wukong tank behavior.
func NewWukongBehavior() arena.TankBehavior {
	return &WukongBehavior{}
}

func (t *WukongBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	skill := wukongSlots[slot]
	if slot == 0 && self.HasBuff(310111, nowMS) {
		skill = 310121
	}
	emitCooldownSlot(a, self, skill, slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (t *WukongBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	applyBuffIDs(a, self, self, nowMS, 310101)
	t.emitCD(a, self, 0, true, nowMS)
}

func (t *WukongBehavior) empower(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	applyBuffIDs(a, self, self, nowMS, 310111, 310112)
	t.emitCD(a, self, 0, true, nowMS)
}

func (t *WukongBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && buff.TemplateID == 310111 {
		removeBuffIDs(a, self, nowMS, 310112)
		t.emitCD(a, self, 0, true, nowMS)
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
	return ok && src.Camp != self.Camp
}

func (t *WukongBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.vanish != nil
}

func (t *WukongBehavior) OnSkillDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, _ arena.DamageOptions, nowMS int64) {
	if !self.Alive || !hit.Applied || hit.Result.PotentialDamage.Sign() <= 0 || !self.HasBuff(310204, nowMS) {
		return
	}
	removeBuffIDs(a, self, nowMS, 310204)
	for _, slot := range []int{1, 10} {
		rem := max64(0, self.CooldownEnd(slot)-nowMS)
		self.SetCooldown(slot, wukongSlots[slot], nowMS+pycompat.Round(float64(rem)*0.75))
		t.emitCD(a, self, slot, false, nowMS)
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
	if self.HasBuff(310211, nowMS) && self.Motion != nil {
		start = ptFromInt(self.MoveDestination(a, self.Motion.Start, self.PositionAt(nowMS), nowMS))
		self.Position = intPoint(start)
		self.Motion = nil
		self.ForcedUntil.Clear()
		removeBuffIDs(a, self, nowMS, 310211)
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 20000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+skillCooldown(a, baseCD))
	t.emitCD(a, self, slot, false, nowMS)
	if slot == 0 && !self.HasBuff(310111, nowMS) {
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
		body := self.PrepareDisplacement(a, nowMS, false, false)
		self.Position = body
		self.Motion = nil
		cast := &wukongCast{slot: slot, skill: skill, dest: dest, power: power, generation: self.Generation}
		t.ready = cast
		a.Queue(nowMS+delay, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive {
				return
			}
			t.ready = nil
			curStart := cur.PositionAt(dueMS)
			emitSkillScene(ar, cur, cast.skill, curStart, cast.dest, 0)
			var targets []*arena.TankActor
			if cast.slot == 0 {
				targets = coneEnemyTargets(ar, cur, curStart, cast.dest, 192, 180, dueMS)
			} else {
				targets = areaEnemyTargets(ar, cur, curStart, 216, dueMS)
			}
			for _, tgt := range targets {
				mult := "1.77"
				var ls *apd.Decimal
				if cast.slot == 0 {
					mult = "2"
					ls = pycompat.MustDecimal("0.25")
				}
				_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, cast.power, mult), arena.DamageOptions{
					School:    combatmath.SchoolPhysical,
					SkillID:   cast.skill,
					Basic:     cast.slot == 0,
					Lifesteal: ls,
				}, dueMS)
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
		self.SyncSpeed(a, nowMS)
		return true
	}
	if slot == 1 {
		intended := aimedPoint(start, dest, 384, true)
		body := ptFromInt(self.PrepareDisplacement(a, nowMS, false, false))
		dur := self.SetMotion(a, body, intended, 960, 0, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		if self.Motion != nil {
			emitSkillScene(a, self, 310201, start, self.Motion.Dest, 0)
			emitMoveScene(a, self, intPoint(self.Motion.Dest), 960, 3)
		}
		applyBuffIDs(a, self, self, nowMS, 310202, 310203, 310204)
		applyBuffDur(a, self, self, 310211, dur, nowMS)
		t.empower(a, self, nowMS)
		return true
	}
	blinkDest := ptFromInt(self.BlinkDestination(a, start, aimedPoint(start, dest, 264, false), nowMS))
	self.Position = intPoint(blinkDest)
	self.Motion = nil
	cast := &wukongCast{slot: 2, dest: blinkDest, power: power, generation: self.Generation}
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
		if !ok || t.vanish != cast || !cur.Alive {
			return
		}
		t.vanish = nil
		removeBuffIDs(ar, cur, dueMS, 310302)
		for _, tgt := range areaEnemyTargets(ar, cur, cast.dest, 192, dueMS) {
			dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "4.87"), combatmath.SchoolPhysical, 310301, dueMS)
			applyBuffIDs(ar, cur, tgt, dueMS, 310312)
		}
		t.empower(ar, cur, dueMS)
		cur.SyncSpeed(ar, dueMS)
	})
	applyBuffIDs(a, self, self, nowMS, 310302)
	self.SyncSpeed(a, nowMS)
	return true
}
