package tanks

import (
	"bytes"
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/protocol"
)

var lubuSlots = map[int]int{0: 349100, 1: 349201, 2: 349301, 10: 349401}

type lubuReady struct {
	slot       int
	skill      int
	start      geometry.Point
	dest       geometry.Point
	power      *apd.Decimal
	generation int
	object     uint32
}

// LuBuBehavior implements tank 10000075 (Lu Bu).
type LuBuBehavior struct {
	arena.BaseBehavior
	ready          *lubuReady
	borrowed       bool
	suppressCastCD bool
}

// NewLuBuBehavior constructs a LuBu tank behavior.
func NewLuBuBehavior() arena.TankBehavior {
	return &LuBuBehavior{}
}

func (t *LuBuBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *LuBuBehavior) IsReady() bool {
	return t.ready != nil
}

// SetBorrowedMode suppresses Lu Bu's passive empower and cooldown emissions when piloted by Kakashi's borrowed E.
func (t *LuBuBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

// AddResource implements arena.ResourceProvider for external MP grants/drains.
func (t *LuBuBehavior) AddResource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	t.resource(a, self, delta, nowMS)
}

func (t *LuBuBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	if t.suppressCastCD {
		t.suppressCastCD = false
		return nil
	}
	if _, ok := lubuSlots[slot]; !ok {
		return nil
	}
	second := slot == 1 && self.HasBuff(349204, nowMS)
	enhanced := slot == 0 && !t.borrowed && self.HasBuff(349111, nowMS)
	sk := lubuSlots[slot]
	end := self.CooldownEnd(slot)
	if second {
		sk = 349211
		end = 0
	} else if enhanced {
		sk = 349121
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), -1, uint64(max64(0, end)), 0, uint32(self.ID))
	return &pkt
}

func (t *LuBuBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil || t.borrowed {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := lubuSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (t *LuBuBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	if t.borrowed {
		return
	}
	second := slot == 1 && self.HasBuff(349204, nowMS)
	enhanced := slot == 0 && self.HasBuff(349111, nowMS)
	sk := lubuSlots[slot]
	end := self.CooldownEnd(slot)
	if second {
		sk = 349211
		end = 0
	} else if enhanced {
		sk = 349121
	}
	emitCooldownSlot(a, self, sk, slot, -1, end, 0, changed)
}

func (t *LuBuBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if t.borrowed {
		if !self.Alive {
			return
		}
		if rp, ok := self.Behavior.(arena.ResourceProvider); ok && self.Behavior != arena.TankBehavior(t) {
			rp.AddResource(a, self, delta, nowMS)
			return
		}
		self.AddMP(a, delta, false)
		return
	}
	if self.NoelBoxID != 0 {
		return
	}
	maxMP := rowInt(self.Stats, "iMp", 100)
	old := self.MP
	next := old + delta
	if next < 0 {
		next = 0
	} else if next > maxMP {
		next = maxMP
	}
	self.MP = next
	if next != old {
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(next)})
	}
}

func (t *LuBuBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		return
	}
	t.ready = nil
	t.suppressCastCD = false
	self.MP = rowInt(self.Stats, "iMp", 100)
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 349101)
	t.emitCD(a, self, 0, true, nowMS)
	t.emitCD(a, self, 1, true, nowMS)
	t.stepRegen(a, self.ID, self.Generation, nowMS+5000)
}

func (t *LuBuBehavior) stepRegen(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		if ar.Finished() {
			return
		}
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepRegen(ar, ownerID, gen, dueMS+5000)
		t.resource(ar, cur, 10, dueMS)
	})
}

func (t *LuBuBehavior) empower(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		return
	}
	self.AddBuffShield(a, 349112, decMulStr(a.DecCtx, self.MaxHP, "0.15"), self, 0, false, nowMS)
	applyBuffIDs(a, self, self, nowMS, 349111, 349113, 349114)
	t.emitCD(a, self, 0, true, nowMS)
}

func (t *LuBuBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	templateID := buff.TemplateID
	if templateID == 349111 && !t.borrowed {
		removeBuffIDs(a, self, nowMS, 349113, 349114)
		t.emitCD(a, self, 0, true, nowMS)
	}
	if templateID == 349204 {
		t.emitCD(a, self, 1, true, nowMS)
	}
}

func (t *LuBuBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *LuBuBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *LuBuBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.ready != nil && t.ready.slot == 2
}

func (t *LuBuBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	if t.ready == nil || t.ready.slot != 2 {
		return false
	}
	src, ok := a.Actor(spec.SourceID)
	return ok && src.Camp != self.Camp
}

func (t *LuBuBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return t.ready != nil && t.ready.slot == 2
}

func (t *LuBuBehavior) DamageImmune(a *arena.Arena, self, src *arena.TankActor, opts arena.DamageOptions, nowMS int64) bool {
	return t.ready != nil && t.ready.slot == 2
}

func (t *LuBuBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready == nil {
		return
	}
	cast := t.ready
	t.ready = nil
	if cast.object != 0 {
		a.RemoveObject(cast.object, false)
	}
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(cast.skill)))
	self.SyncSpeed(a, nowMS)
}

func (t *LuBuBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.ready != nil && t.ready.slot != 2 && self.SkillSealed(a, 1, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
}

func (t *LuBuBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 349401 {
		piercingStep(a, self, proj, nowMS, true, geometry.TankContactRadius, func(target *arena.TankActor) {
			dealSchoolDamage(a, self, target, proj.Raw, combatmath.SchoolPhysical, 349401, nowMS)
			applyBuffIDs(a, self, target, nowMS, 349402)
			if self.Alive && self.Generation == proj.SourceGeneration {
				t.resource(a, self, 20, nowMS)
			}
		})
		return true
	}
	if proj.SkillTemplate != 349100 && proj.SkillTemplate != 349121 {
		return false
	}
	total := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/total)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/total))
	proj.Pos = end

	if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}

	var best *arena.TankActor
	bestF := math.Inf(1)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || tgt.IsUntargetable(a, nowMS) {
			continue
		}
		if f, ok := arena.ActorContact(start, end, tgt, proj.Previous.AtMS, nowMS, geometry.TankContactRadius); ok {
			if best == nil || f < bestF || (f == bestF && tgt.ID < best.ID) {
				bestF = f
				best = tgt
			}
		}
	}
	wallFrac, hasStaticWall := a.Map.WallContact(start, end, 0, nil, true)
	waterFrac := 2.0
	hasWaterWall := false
	if water := a.WaterWallRects(nowMS); len(water) > 0 {
		if wf, ok := geometry.RectContact(start, end, water, 0); ok {
			waterFrac = wf
			hasWaterWall = true
		}
	}
	waterStopped := hasWaterWall && (!hasStaticWall || waterFrac <= wallFrac)
	hasWall := hasStaticWall || hasWaterWall
	if hasWaterWall && (!hasStaticWall || waterFrac < wallFrac) {
		wallFrac = waterFrac
	}
	if best != nil && (!hasWall || bestF < wallFrac) {
		if self.ProjectileBlockedInArena(a, best, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		center := geometry.PointAt(start, end, bestF)
		rad := 96.0
		if proj.SkillTemplate == 349121 {
			rad = 120.0
		}
		landed := false
		for _, v := range a.ActorsInOrder() {
			if !v.Alive || v.Camp == self.Camp || !v.IsAreaTargetable(a, nowMS) {
				continue
			}
			if v.ID == best.ID || geometry.Dist(center, v.PositionAt(nowMS)) <= rad {
				out, _ := self.Damage(a, v, proj.Raw, arena.DamageOptions{
					School: combatmath.SchoolPhysical,
					Basic:  true,
				}, nowMS)
				if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
					landed = true
				}
			}
		}
		if self.Alive && self.Generation == proj.SourceGeneration {
			delta := 5
			if proj.SkillTemplate == 349121 {
				delta = 15
			}
			t.resource(a, self, delta, nowMS)
			if landed && proj.SkillTemplate == 349121 {
				for _, slot := range []int{1, 2, 10} {
					self.SetCooldown(slot, lubuSlots[slot], max64(nowMS, self.CooldownEnd(slot)-1000))
					t.emitCD(a, self, slot, false, nowMS)
				}
			}
		}
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		return true
	}
	if hasWall || nowMS >= proj.Finish.AtMS {
		a.UnregisterProjectile(proj.ID)
		if hasStaticWall && !waterStopped {
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		} else {
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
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

// reorderStopPackets mirrors Python _stop_packets: ready/scene updates precede
// a single authoritative StopMove, and all S1560 attr updates are emitted last.
func (t *LuBuBehavior) reorderStopPackets(a *arena.Arena, self *arena.TankActor, pos geometry.IntPoint) {
	pkts := a.FlushPackets()
	stopPkt := arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(pos.X), int16(pos.Y))
	var others, attrs []arena.Packet
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleAttrSync {
			attrs = append(attrs, p)
			continue
		}
		if p.MsgID == stopPkt.MsgID && bytes.Equal(p.Payload, stopPkt.Payload) {
			continue
		}
		others = append(others, p)
	}
	for _, p := range others {
		a.EmitPacket(p)
	}
	a.EmitPacket(stopPkt)
	for _, p := range attrs {
		a.EmitPacket(p)
	}
}

func (t *LuBuBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := lubuSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) {
		return false
	}
	second := slot == 1 && self.HasBuff(349204, nowMS)
	if !second && nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !a.Map.Inside(dest) || start == dest {
		return false
	}
	cost := 0
	if !second {
		cost = map[int]int{0: 0, 1: 30, 2: 50, 10: 20}[slot]
	}
	if self.MP < cost {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	if !second {
		baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 25000, 10: 6000}[slot]
		self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	}
	t.resource(a, self, -cost, nowMS)
	if !t.borrowed {
		t.emitCD(a, self, slot, false, nowMS)
		if a.ActiveCaster == self && a.CurrentSlot == slot && a.DamageContextID != 0 {
			t.suppressCastCD = true
		}
	}
	if slot == 0 {
		enhanced := self.HasBuff(349111, nowMS)
		if enhanced {
			removeBuffIDs(a, self, nowMS, 349111)
		}
		sk := 349100
		raw := power
		if enhanced {
			sk = 349121
			raw = decMulStr(a.DecCtx, power, "2")
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: sk,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           raw,
			Start:         &start,
		}, nowMS)
		return true
	}
	t.empower(a, self, nowMS)
	if second {
		removeBuffIDs(a, self, nowMS, 349204)
		emitSkillScene(a, self, 349211, start, dest, 0)
		for _, tgt := range coneEnemyTargets(a, self, start, dest, 168, 180, nowMS) {
			dealSchoolDamage(a, self, tgt, decMulStr(a.DecCtx, power, "1.58"), combatmath.SchoolPhysical, 349211, nowMS)
			_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, decSub(a.DecCtx, self.MaxHP, self.HP), "0.15"), self, nowMS)
		}
		return true
	}
	if slot == 10 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 349401,
			School:        combatmath.SchoolPhysical,
			Raw:           decMulStr(a.DecCtx, power, "1.84"),
			Start:         &start,
			ThroughWalls:  true,
		}, nowMS)
		return true
	}
	if slot == 1 {
		hadForced := self.Motion != nil && (self.Motion.Kind != 0 || (self.ForcedUntil.Active && self.ForcedUntil.AtMS > nowMS)) && self.Motion.End.AtMS > nowMS
		pos := self.PrepareDisplacement(a, nowMS, false, false)
		if hadForced && self.Motion == nil {
			self.Position = pos
		} else {
			self.Position = intPoint(start)
		}
	} else {
		self.Position = intPoint(start)
	}
	body := self.Position
	self.Motion = nil
	maxDist := 720.0
	if slot == 1 {
		maxDist = 240.0
	}
	bDest := ptFromInt(self.BlinkDestination(a, start, aimedPoint(start, dest, maxDist, false), nowMS))
	cast := &lubuReady{
		slot:       slot,
		skill:      skillID,
		start:      start,
		dest:       bDest,
		power:      power,
		generation: self.Generation,
	}
	t.ready = cast
	if slot == 2 {
		cast.object = a.AddObject(349311, self.Camp, self.ID, intPoint(bDest))
		applyBuffIDs(a, self, self, nowMS, 349302)
	}
	delay := int64(1000)
	if slot == 1 {
		delay = 50
	}
	ownerID := self.ID
	a.Queue(nowMS+delay, func(ar *arena.Arena, dueMS int64) {
		if ar.Finished() {
			return
		}
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		t.ready = nil
		cur.Position = cur.BlinkDestination(ar, cast.start, cast.dest, dueMS)
		cur.Motion = nil
		ar.EmitPacket(arena.EncodeStopMove(ar.SceneID, uint32(cur.ID), int16(cur.Position.X), int16(cur.Position.Y)))
		if cast.slot == 1 {
			emitSkillScene(ar, cur, 349201, cast.start, ptFromInt(cur.Position), 0)
		} else {
			ar.RemoveObject(cast.object, true)
			removeBuffIDs(ar, cur, dueMS, 349302)
		}
		rad := 192.0
		mult := "3.88"
		if cast.slot == 1 {
			rad = 168.0
			mult = "1.55"
		}
		landed := false
		for _, tgt := range areaEnemyTargets(ar, cur, ptFromInt(cur.Position), rad, dueMS) {
			out := dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, mult), combatmath.SchoolPhysical, cast.skill, dueMS)
			if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
				landed = true
			}
			if cast.slot == 1 {
				applyBuffIDs(ar, cur, tgt, dueMS, 349205, 349203)
			} else {
				applyBuffIDs(ar, cur, tgt, dueMS, 349322, 349323)
			}
		}
		if cast.slot == 1 && landed {
			applyBuffIDs(ar, cur, cur, dueMS, 349204)
			t.emitCD(ar, cur, 1, true, dueMS)
		}
		cur.SyncSpeed(ar, dueMS)
	})
	emitSkillReadyScene(a, self, skillID, start, bDest, 0)
	self.SyncSpeed(a, nowMS)
	t.reorderStopPackets(a, self, body)
	return true
}
