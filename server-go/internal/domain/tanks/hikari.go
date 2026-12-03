package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
)

var hikariSlots = map[int]int{0: 382100, 1: 382201, 2: 382301, 10: 382401}

type hikariTemple struct {
	generation int
	maxHP      *apd.Decimal
}

// HikariBehavior ports server/domain/actions/hikari_actions.py (10000107).
type HikariBehavior struct {
	arena.BaseBehavior
	eCount      int
	eNextCharge arena.Deadline
	ready       *hikariTemple
	temple      *hikariTemple
	borrowed    bool
}

func newHikariBehavior(_ *gamedata.Catalog) *HikariBehavior {
	return &HikariBehavior{eCount: 2}
}

func (h *HikariBehavior) HandlesSlot0Cast() bool {
	return true
}

func (h *HikariBehavior) IsReady() bool {
	return h.ready != nil
}

// SetBorrowedMode suppresses independent passives and slot overwrites when piloted by Kakashi's borrowed E.
func (h *HikariBehavior) SetBorrowedMode(borrowed bool) {
	h.borrowed = borrowed
}

// ReduceENextCharge implements arena.ENextChargeReducer for Guild skill 3300.
func (h *HikariBehavior) ReduceENextCharge(_ *arena.Arena, self *arena.TankActor, deltaMS, nowMS int64) bool {
	if h.borrowed {
		return false
	}
	if h.eNextCharge.Active {
		h.eNextCharge.Set(max64(nowMS, h.eNextCharge.AtMS-deltaMS))
	}
	h.syncECharge(self)
	return true
}

func (h *HikariBehavior) syncECharge(self *arena.TankActor) {
	if h.borrowed || self == nil || self.Cooldowns == nil {
		return
	}
	cs, ok := self.Cooldowns.Get(1)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 1, SkillID: hikariSlots[1]}
		self.Cooldowns.Set(1, cs)
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Maximum = 2
	cs.Charges.Available = h.eCount
	if h.eNextCharge.Active {
		cs.NextCharge.Set(h.eNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (h *HikariBehavior) syncCooldownSlots(self *arena.TankActor) {
	if h.borrowed || self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := hikariSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	h.syncECharge(self)
}

func (h *HikariBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if h.borrowed {
		return
	}
	end := self.CooldownEnd(slot)
	if slot == 2 && h.temple != nil {
		end = 0
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 1 {
		cnt = int8(h.eCount)
		if h.eNextCharge.Active {
			nextCharge = h.eNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, hikariSlots[slot], slot, cnt, end, nextCharge, false)
}

func (h *HikariBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sid, ok := hikariSlots[slot]
	if !ok {
		return nil
	}
	end := self.CooldownEnd(slot)
	if slot == 2 && h.temple != nil {
		end = 0
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 1 {
		cnt = int8(h.eCount)
		if h.eNextCharge.Active {
			nextCharge = h.eNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), cnt, uint64(end), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

func (h *HikariBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if h.borrowed {
		return
	}
	a.RegisterDeadline(&h.eNextCharge)
	h.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 382101, 382102)
}

func (h *HikariBehavior) SpeedOverride(_ *arena.Arena, _ *arena.TankActor, _ int64) (float64, bool) {
	if h.ready != nil {
		return 0, true
	}
	return 0, false
}

func (h *HikariBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return h.ready != nil
}

func (h *HikariBehavior) inspire(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if h.borrowed {
		return
	}
	applyBuffIDs(a, self, self, nowMS, 382122, 382123)
	for _, tgt := range areaAllyTargets(a, self, self.PositionAt(nowMS), 432, true, nowMS) {
		applyBuffIDs(a, self, tgt, nowMS, 382121)
	}
}

func (h *HikariBehavior) impact(a *arena.Arena, self, target *arena.TankActor, power *apd.Decimal, ratio string, nowMS int64) {
	missing := decSub(a.DecCtx, target.MaxHP, target.HP)
	out := dealSchoolDamage(a, self, target, power, combatmath.SchoolEnergy, 0, nowMS)
	lost := out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0
	if target.Alive && ratio != "" {
		out2 := dealSchoolDamage(a, self, target, decMulStr(a.DecCtx, missing, ratio), combatmath.SchoolTrue, 0, nowMS)
		if out2.Applied && out2.Result.HPLoss != nil && out2.Result.HPLoss.Sign() > 0 {
			lost = true
		}
	}
	if lost && !h.borrowed {
		applyBuffIDs(a, self, target, nowMS, 382111, 382112, 382113)
	}
}

func (h *HikariBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if h.ready != nil {
		h.ready = nil
		self.SetCooldown(2, 382301, nowMS+self.SkillCooldown(a, 8000, 2))
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 382301))
		h.emitCD(a, self, 2)
		self.RemoveBuffByTemplate(a, 382322, nowMS)
	}
	if !self.Alive && h.temple != nil {
		h.endTemple(a, self, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (h *HikariBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if h.borrowed {
		return
	}
	if h.ready != nil && self.SkillSealed(a, 2, nowMS) {
		h.Interrupt(a, self, "sealed", nowMS)
	}
	for h.eNextCharge.Active && h.eNextCharge.AtMS <= nowMS {
		h.eCount = min(2, h.eCount+1)
		if h.eCount < 2 {
			h.eNextCharge.Set(h.eNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
		} else {
			h.eNextCharge.Clear()
		}
		h.syncECharge(self)
		h.emitCD(a, self, 1)
	}
}

func (h *HikariBehavior) endTemple(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if h.temple == nil {
		return
	}
	h.temple = nil
	self.SetCooldown(2, 382301, nowMS+self.SkillCooldown(a, 30000, 2))
	removeBuffIDs(a, self, nowMS, 382301, 382302, 382303, 382304)
	applyBuffIDs(a, self, self, nowMS, 382331)
	h.emitCD(a, self, 2)
}

func (h *HikariBehavior) pullTarget(a *arena.Arena, target *arena.TankActor, center geometry.Point, nowMS int64) {
	cur := target.PositionAt(nowMS)
	if cur == center || target.CCImmune(a, false, nowMS) {
		return
	}
	start := ptFromInt(target.PeekStopPosition(a, nowMS))
	dist := geometry.Dist(start, center)
	dest := start
	if dist > 0 {
		dest = geometry.PointAt(start, center, math.Min(1.0, 120.0/dist))
	}
	if start != cur {
		target.Position = intPoint(start)
		target.Motion = nil
	}
	if target.Behavior != nil {
		target.Behavior.Interrupt(a, target, "pull", nowMS)
	}
	if start != cur {
		sp := intPoint(start)
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(target.ID), int16(sp.X), int16(sp.Y)))
	}
	dur := target.SetMotion(a, start, dest, 360, 8, 1, nowMS)
	target.ForcedUntil.Set(nowMS + dur)
	if target.Motion != nil {
		emitMoveScene(a, target, intPoint(target.Motion.Dest), 360, 1)
	}
}

func (h *HikariBehavior) pulse(a *arena.Arena, self *arena.TankActor, cast *hikariTemple, idx int, nowMS int64) {
	center := self.PositionAt(nowMS)
	healRatio := "0.05"
	if idx == 1 {
		healRatio = "0.1"
	}
	for _, tgt := range areaAllyTargets(a, self, center, 432, true, nowMS) {
		tgt.Cleanse(a, nowMS)
		applyBuffIDs(a, self, tgt, nowMS, 382121)
		_, _ = tgt.RestoreHP(a, decMulStr(a.DecCtx, cast.maxHP, healRatio), self, nowMS)
	}
	for _, tgt := range areaEnemyTargets(a, self, center, 432, nowMS) {
		missing := decSub(a.DecCtx, tgt.MaxHP, tgt.HP)
		out := dealSchoolDamage(a, self, tgt, decMulStr(a.DecCtx, missing, healRatio), combatmath.SchoolTrue, 382301, nowMS)
		if a.Finished() {
			return
		}
		if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
			applyBuffIDs(a, self, tgt, nowMS, 382111, 382112, 382113)
		}
		applyBuffIDs(a, self, tgt, nowMS, 382605, 382606, 382607, 382608)
		if tgt.Alive {
			h.pullTarget(a, tgt, center, nowMS)
		}
	}
}

func (h *HikariBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 382100 {
		return false
	}
	if proj.SkillTemplate != 382201 {
		return false
	}
	prevMS := proj.Previous.AtMS
	beginMS := proj.Begin.AtMS
	finishMS := proj.Finish.AtMS
	denom := float64(max64(1, finishMS-beginMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(prevMS-beginMS)/denom)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-beginMS)/denom))
	var bestTgt *arena.TankActor
	bestFrac := math.Inf(1)
	for _, tgt := range a.ActorsInOrder() {
		if tgt.Alive && tgt.Camp != self.Camp && !tgt.IsUntargetable(a, nowMS) {
			if f, ok := arena.ActorContact(start, end, tgt, prevMS, nowMS, 72); ok {
				if bestTgt == nil || f < bestFrac || (f == bestFrac && tgt.ID < bestTgt.ID) {
					bestFrac = f
					bestTgt = tgt
				}
			}
		}
	}
	if bestTgt != nil {
		if a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS) || self.ProjectileBlockedInArena(a, bestTgt, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		center := roundPoint(geometry.PointAt(start, end, bestFrac))
		objID := a.AddObject(382201, self.Camp, self.ID, intPoint(center))
		a.Queue(nowMS+380, func(ar *arena.Arena, _ int64) { ar.RemoveObject(objID, false) })
		for _, tgt := range areaEnemyTargets(a, self, center, 168, nowMS) {
			h.impact(a, self, tgt, proj.Power, "0.05", nowMS)
			applyBuffIDs(a, self, tgt, nowMS, 382213, 382214)
		}
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		return true
	}
	if nowMS >= finishMS {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	proj.Previous.Set(nowMS)
	ownerID := self.ID
	a.Queue(min64(nowMS+20, finishMS), func(ar *arena.Arena, dueMS int64) {
		if owner, ok := ar.Actor(ownerID); ok {
			owner.FlightStep(ar, proj, dueMS)
		} else {
			ar.UnregisterProjectile(proj.ID)
		}
	})
	return true
}

func (h *HikariBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := hikariSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	if (slot == 1 && h.eCount == 0) || (slot == 2 && h.temple != nil) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot != 2 && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 3000, 2: 30000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot != 0 {
		h.inspire(a, self, nowMS)
	}
	ownerID := self.ID
	switch slot {
	case 0, 1:
		if slot == 1 {
			h.eCount--
			if !h.eNextCharge.Active {
				h.eNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
			}
			h.syncECharge(self)
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: skillID,
			School:        combatmath.SchoolEnergy,
			Basic:         slot == 0,
			Raw:           power,
			Start:         &start,
			Power:         power,
			ThroughWalls:  slot == 1,
		}, nowMS)
	case 10:
		if geometry.Dist(start, dest) > 600 {
			dest = clampDistDest(start, dest, 600)
		}
		objID := a.AddObject(382401, self.Camp, self.ID, intPoint(dest))
		a.Queue(nowMS+750, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(objID, false)
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			obj2 := ar.AddObject(382402, cur.Camp, cur.ID, intPoint(dest))
			ar.Queue(dueMS+550, func(ar2 *arena.Arena, _ int64) { ar2.RemoveObject(obj2, false) })
			for _, tgt := range areaEnemyTargets(ar, cur, dest, 168, dueMS) {
				h.impact(ar, cur, tgt, power, "", dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 382412)
				if tgt.Alive && tgt.HasBuff(382412, dueMS) {
					tgtID, tgtGen, ver := tgt.ID, tgt.Generation, tgt.BuffVersion(382412)
					for idx := 1; idx <= 3; idx++ {
						ar.Queue(dueMS+int64(1500*idx), func(ar2 *arena.Arena, tickMS int64) {
							t2, ok1 := ar2.Actor(tgtID)
							c2, ok2 := ar2.Actor(ownerID)
							if !ok1 || !ok2 || !t2.Alive || t2.Generation != tgtGen || !t2.HasBuff(382412, tickMS) || t2.BuffVersion(382412) != ver {
								return
							}
							missing := decSub(ar2.DecCtx, t2.MaxHP, t2.HP)
							out, _ := c2.Damage(ar2, t2, decMulStr(ar2.DecCtx, missing, "0.05"), arena.DamageOptions{
								School:   combatmath.SchoolTrue,
								Periodic: true,
							}, tickMS)
							if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
								applyBuffIDs(ar2, c2, t2, tickMS, 382111, 382112, 382113)
							}
							applyBuffIDs(ar2, c2, t2, tickMS, 382422)
						})
					}
				}
			}
		})
	case 2:
		body := self.PrepareDisplacement(a, nowMS, false, false)
		cast := &hikariTemple{generation: self.Generation, maxHP: cloneDec(self.MaxHP)}
		h.ready = cast
		self.Position = body
		self.Motion = nil
		for _, tgt := range areaEnemyTargets(a, self, start, 432, nowMS) {
			applyBuffIDs(a, self, tgt, nowMS, 382321)
		}
		applyBuffIDs(a, self, self, nowMS, 382322)
		emitSkillReadyScene(a, self, 382301, start, start, self.ID)
		self.SyncSpeed(a, nowMS)
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || h.ready != cast || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			if cur.SkillSealed(ar, 2, dueMS) {
				h.Interrupt(ar, cur, "sealed", dueMS)
				return
			}
			h.ready = nil
			h.temple = cast
			cur.SyncSpeed(ar, dueMS)
			pos := cur.PositionAt(dueMS)
			emitSkillScene(ar, cur, 382301, pos, pos, cur.ID)
			applyBuffIDs(ar, cur, cur, dueMS, 382301, 382302, 382303, 382304)
			h.pulse(ar, cur, cast, 1, dueMS)
			if ar.Finished() {
				return
			}
			h.queuePulse(ar, cur, cast, 2, dueMS+1500)
		})
	}
	if a.ActiveCaster != self {
		h.emitCD(a, self, slot)
	}
	return true
}

func (h *HikariBehavior) queuePulse(a *arena.Arena, self *arena.TankActor, cast *hikariTemple, idx int, atMS int64) {
	ownerID := self.ID
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || h.temple != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		h.pulse(ar, cur, cast, idx, dueMS)
		if ar.Finished() {
			return
		}
		if idx == 3 {
			h.endTemple(ar, cur, dueMS)
		} else {
			h.queuePulse(ar, cur, cast, idx+1, dueMS+1500)
		}
	})
}
