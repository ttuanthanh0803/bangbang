package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var mikasaSlots = map[int]int{0: 352100, 1: 352201, 2: 352301, 10: 352401}

type mikasaHook struct {
	generation int
	power      *apd.Decimal
}

type mikasaDash struct {
	end        arena.Deadline
	previous   arena.Deadline
	generation int
	hits       map[arena.ActorGenKey]bool
	power      *apd.Decimal
	bullet     uint32
}

type mikasaReady struct {
	dest geometry.Point
}

// MikasaBehavior implements tank 10000078 (Mikasa).
type MikasaBehavior struct {
	arena.BaseBehavior
	eCount          int
	spaceCount      int
	eNextCharge     arena.Deadline
	spaceNextCharge arena.Deadline
	ready           *mikasaReady
	hook            *mikasaHook
	dash            *mikasaDash
	reload          bool
}

// NewMikasaBehavior constructs a Mikasa tank behavior.
func NewMikasaBehavior() arena.TankBehavior {
	return &MikasaBehavior{
		eCount:     3,
		spaceCount: 3,
	}
}

func (t *MikasaBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *MikasaBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *MikasaBehavior) syncChargeSlot(self *arena.TankActor, slot int) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	cs, ok := self.Cooldowns.Get(slot)
	if !ok {
		cs = &arena.CooldownSlot{Slot: slot, SkillID: mikasaSlots[slot]}
		self.Cooldowns.Set(slot, cs)
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 3}
	}
	cs.Charges.Maximum = 3
	if slot == 1 {
		cs.Charges.Available = t.eCount
		if t.eNextCharge.Active {
			cs.NextCharge.Set(t.eNextCharge.AtMS)
		} else {
			cs.NextCharge.Clear()
		}
	} else if slot == 2 {
		cs.Charges.Available = t.spaceCount
		if t.spaceNextCharge.Active {
			cs.NextCharge.Set(t.spaceNextCharge.AtMS)
		} else {
			cs.NextCharge.Clear()
		}
	}
}

func (t *MikasaBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range mikasaSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	t.syncChargeSlot(self, 1)
	t.syncChargeSlot(self, 2)
}

func (t *MikasaBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sid, ok := mikasaSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var next int64
	switch slot {
	case 1:
		cnt = int8(t.eCount)
		if t.eNextCharge.Active {
			next = t.eNextCharge.AtMS
		}
	case 2:
		cnt = int8(t.spaceCount)
		if t.spaceNextCharge.Active {
			next = t.spaceNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), cnt, uint64(max64(0, self.CooldownEnd(slot))), uint64(max64(0, next)), uint32(self.ID))
	return &pkt
}

func (t *MikasaBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if pkt := t.CooldownPacket(a, self, slot, 0); pkt != nil {
		a.EmitPacket(*pkt)
	}
}

// ReduceENextCharge implements arena.ENextChargeReducer for Guild skill 3300.
func (t *MikasaBehavior) ReduceENextCharge(_ *arena.Arena, self *arena.TankActor, deltaMS, nowMS int64) bool {
	if t.eNextCharge.Active {
		t.eNextCharge.Set(max64(nowMS, t.eNextCharge.AtMS-deltaMS))
	}
	t.syncChargeSlot(self, 1)
	return true
}

// AddResource implements arena.ResourceProvider.
func (t *MikasaBehavior) AddResource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	t.resource(a, self, delta, nowMS)
}

func (t *MikasaBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, _ int64) {
	if self.NoelBoxID != 0 {
		return
	}
	maxMP := rowInt(self.Stats, "iMp", 150)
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

func (t *MikasaBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.eNextCharge, &t.spaceNextCharge)
	self.MP = rowInt(self.Stats, "iMp", 150)
	t.hook = nil
	t.dash = nil
	t.ready = nil
	t.reload = false
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 352101)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	t.stepEnergy(a, self.ID, self.Generation, nowMS+1000)
}

func (t *MikasaBehavior) stepEnergy(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepEnergy(ar, ownerID, gen, dueMS+1000)
		t.resource(ar, cur, 5, dueMS)
	})
}

func (t *MikasaBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil || t.hook != nil {
		return 0, true
	}
	return 0, false
}

func (t *MikasaBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.hook != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *MikasaBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.dash != nil || self.HasBuff(352404, nowMS)
}

func (t *MikasaBehavior) endReload(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if !t.reload {
		return
	}
	t.reload = false
	self.SetCooldown(10, 352401, nowMS+self.SkillCooldown(a, 7000, 10))
	removeBuffIDs(a, self, nowMS, 352404, 352405, 352407)
	t.emitCD(a, self, 10)
}

func (t *MikasaBehavior) cleanseAll(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	self.Cleanse(a, nowMS)
	for _, b := range self.Buffs.Values() {
		src, ok := a.Actor(b.SourceID)
		if ok && src.Camp != self.Camp {
			et := rowInt(buffRow(a.Catalog, b.TemplateID), "nEffectType", 0)
			if et == 30 || et == 35 || et == 36 || et == 39 || et == 62 || et == 66 {
				self.RemoveBuffByTemplate(a, b.TemplateID, nowMS)
			}
		}
	}
}

func (t *MikasaBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && buff.TemplateID == 352406 {
		t.endReload(a, self, nowMS)
	}
}

func (t *MikasaBehavior) removeHookLine(a *arena.Arena) {
	if t.dash != nil && t.dash.bullet != 0 {
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, t.dash.bullet)
		t.dash.bullet = 0
	}
}

func (t *MikasaBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if self.Alive && t.dash != nil {
		return
	}
	if t.ready != nil {
		t.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 352401))
	}
	t.removeHookLine(a)
	t.hook = nil
	t.dash = nil
	self.Position = intPoint(self.PositionAt(nowMS))
	self.Motion = nil
	self.ForcedUntil.Set(nowMS)
	removeBuffIDs(a, self, nowMS, 352201, 352601)
	if !self.Alive {
		t.endReload(a, self, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *MikasaBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.eNextCharge.Active && nowMS >= t.eNextCharge.AtMS {
		for t.eCount < 3 && nowMS >= t.eNextCharge.AtMS {
			t.eCount++
			if t.eCount < 3 {
				t.eNextCharge.Set(t.eNextCharge.AtMS + self.SkillCooldown(a, 4000, -1))
			} else {
				t.eNextCharge.Clear()
			}
		}
		t.syncChargeSlot(self, 1)
		t.emitCD(a, self, 1)
	}
	if t.spaceNextCharge.Active && nowMS >= t.spaceNextCharge.AtMS {
		for t.spaceCount < 3 && nowMS >= t.spaceNextCharge.AtMS {
			t.spaceCount++
			if t.spaceCount < 3 {
				t.spaceNextCharge.Set(t.spaceNextCharge.AtMS + self.SkillCooldown(a, 4000, -1))
			} else {
				t.spaceNextCharge.Clear()
			}
		}
		t.syncChargeSlot(self, 2)
		t.emitCD(a, self, 2)
	}
}

func (t *MikasaBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.Basic && self.Alive && proj.SourceGeneration == self.Generation {
		t.resource(a, self, 5, nowMS)
	}
}

func (t *MikasaBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 352501 {
		return false
	}
	cast, ok := proj.Context.(*mikasaHook)
	if !ok || t.hook != cast || !self.Alive || proj.SourceGeneration != self.Generation {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	total := float64(proj.Finish.AtMS - proj.Begin.AtMS)
	start := geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/total)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/total))
	var bestFrac float64
	hasLatch := false
	if wf, okW := a.Map.WallContact(start, end, 0, nil, false); okW {
		bestFrac = wf
		hasLatch = true
	}
	if rf, okR := geometry.RectContact(start, end, a.WaterWallRects(nowMS), 0); okR {
		if !hasLatch || rf < bestFrac {
			bestFrac = rf
			hasLatch = true
		}
	}
	if hasLatch {
		latch := geometry.PointAt(start, end, bestFrac)
		t.hook = nil
		removeBuffIDs(a, self, nowMS, 352201)
		self.SyncSpeed(a, nowMS)
		origin := self.PositionAt(nowMS)
		dest := latch
		if hf, okH := a.Map.WallContact(origin, latch, 36, nil, false); okH {
			dest = geometry.PointAt(origin, latch, math.Max(0, hf-0.0001))
		}
		dur := self.SetMotion(a, origin, dest, 720, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		dash := &mikasaDash{
			generation: self.Generation,
			hits:       make(map[arena.ActorGenKey]bool),
			power:      cast.power,
			bullet:     proj.ID,
		}
		dash.previous.Set(nowMS)
		dash.end.Set(nowMS + dur)
		a.RegisterDeadline(&dash.previous, &dash.end)
		t.dash = dash
		t.stepDash(a, self.ID, dash, nowMS+min64(20, dur))
		applyBuffIDs(a, self, self, nowMS, 352502, 352504)
		applyBuffDur(a, self, self, 352601, dur, nowMS)
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		if self.Motion != nil {
			destPt := intPoint(self.Motion.Dest)
			a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner:     uint32(self.ID),
				X:         int16(destPt.X),
				Y:         int16(destPt.Y),
				Speed:     720,
				Direction: 8,
				Kind:      3,
			})
		}
		return true
	}
	if nowMS >= proj.Finish.AtMS {
		t.hook = nil
		removeBuffIDs(a, self, nowMS, 352201)
		self.SyncSpeed(a, nowMS)
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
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

func (t *MikasaBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := mikasaSlots[slot]
	if !ok || !self.Alive || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	if (slot != 10 && self.Blocked(a, "attack", nowMS)) || (slot == 10 && (t.reload || t.ready != nil)) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if ((slot == 0 || slot == 1 || slot == 10) && start == dest) || (slot == 1 && (t.eCount == 0 || self.MP < 50)) || (slot == 2 && t.spaceCount == 0) {
		return false
	}
	ownerID := self.ID
	switch slot {
	case 0:
		self.SetCooldown(0, 352100, nowMS+self.SkillCooldown(a, self.FireIntervalMS(a, nowMS), 0))
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 352100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           self.CombatStat(a, "iAttack", nowMS),
			Start:         &start,
			InverseArmor:  true,
		}, nowMS)
	case 1:
		t.eCount--
		if !t.eNextCharge.Active {
			t.eNextCharge.Set(nowMS + self.SkillCooldown(a, 4000, -1))
		}
		t.syncChargeSlot(self, 1)
		self.SetCooldown(1, 352201, nowMS+self.SkillCooldown(a, 1500, 1))
		t.resource(a, self, -50, nowMS)
		hook := &mikasaHook{generation: self.Generation, power: self.CombatStat(a, "iAttack", nowMS)}
		t.hook = hook
		applyBuffDur(a, self, self, 352201, 401, nowMS)
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 352501,
			School:        combatmath.SchoolPhysical,
			Raw:           zeroDecimal(),
			Start:         &start,
			Context:       hook,
		}, nowMS)
	case 2:
		t.spaceCount--
		if !t.spaceNextCharge.Active {
			t.spaceNextCharge.Set(nowMS + self.SkillCooldown(a, 4000, -1))
		}
		t.syncChargeSlot(self, 2)
		self.SetCooldown(2, 352301, nowMS+self.SkillCooldown(a, 1500, 2))
		emitSkillScene(a, self, 352301, start, start, 0)
		critical := self.HasBuff(352502, nowMS)
		power := self.CombatStat(a, "iAttack", nowMS)
		if critical {
			power = decMulStr(a.DecCtx, power, "2")
		}
		for _, tgt := range areaEnemyTargets(a, self, start, 144, nowMS) {
			stacks := 0
			if b, ok := tgt.BuffByTemplate(352302, nowMS); ok && b.SourceID == self.ID {
				stacks = b.Stacks
			}
			factor := decAdd(a.DecCtx, pycompat.DecimalFromInt(1), decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(stacks)), "0.25"))
			_, _ = self.Damage(a, tgt, decMul(a.DecCtx, power, factor), arena.DamageOptions{
				School:          combatmath.SchoolPhysical,
				SkillID:         352301,
				Lifesteal:       pycompat.MustDecimal("0.5"),
				InverseArmor:    true,
				CriticalDisplay: critical,
			}, nowMS)
			nextStacks := stacks + 1
			if nextStacks > 3 {
				nextStacks = 3
			}
			tgt.ApplyBuff(a, arena.BuffSpec{TemplateID: 352302, SourceID: self.ID, Stacks: nextStacks, HasStacks: true}, nowMS)
		}
	case 10:
		wasMoving := self.Motion != nil
		origin := self.PrepareDisplacement(a, nowMS, false, false)
		stopped := wasMoving && self.Motion == nil
		t.removeHookLine(a)
		t.hook = nil
		t.dash = nil
		removeBuffIDs(a, self, nowMS, 352201, 352601)
		t.cleanseAll(a, self, nowMS)
		if stopped {
			self.Position = origin
		} else {
			self.Position = req.Start
		}
		self.Motion = nil
		self.ForcedUntil.Set(nowMS)
		ready := &mikasaReady{dest: dest}
		t.ready = ready
		a.Queue(nowMS+150, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != ready || !cur.Alive {
				return
			}
			t.ready = nil
			cStart := cur.PositionAt(dueMS)
			cDest := aimedPoint(cStart, ready.dest, 336, true)
			dur := cur.SetMotion(ar, cStart, cDest, 960, 8, 3, dueMS)
			cur.ForcedUntil.Set(dueMS + dur)
			t.reload = true
			t.cleanseAll(ar, cur, dueMS)
			t.resource(ar, cur, 75, dueMS)
			applyBuffIDs(ar, cur, cur, dueMS, 352404, 352405, 352407)
			cur.AddBuffShield(ar, 352406, decMulStr(ar.DecCtx, cur.MaxHP, "0.25"), cur, 0, false, dueMS)
			if cur.Motion != nil {
				destPt := intPoint(cur.Motion.Dest)
				ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
					Owner:     uint32(cur.ID),
					X:         int16(destPt.X),
					Y:         int16(destPt.Y),
					Speed:     960,
					Direction: 8,
					Kind:      3,
				})
			}
			cur.SyncSpeed(ar, dueMS)
		})
		emitSkillReadyScene(a, self, skillID, start, dest, 0)
		self.SyncSpeed(a, nowMS)
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	return true
}

func (t *MikasaBehavior) stepDash(a *arena.Arena, ownerID int, dash *mikasaDash, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != dash || !cur.Alive {
			return
		}
		start := cur.PositionAt(dash.previous.AtMS)
		end := cur.PositionAt(dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			if dash.hits[key] {
				continue
			}
			if _, okC := arena.ActorContact(start, end, tgt, dash.previous.AtMS, dueMS, geometry.TankContactRadius); okC {
				dash.hits[key] = true
				_, _ = cur.Damage(ar, tgt, dash.power, arena.DamageOptions{
					School:       combatmath.SchoolPhysical,
					SkillID:      352501,
					InverseArmor: true,
				}, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 352602)
			}
		}
		if cur.Motion == nil || dueMS >= cur.Motion.End.AtMS || dueMS >= dash.end.AtMS {
			t.removeHookLine(ar)
			t.dash = nil
			removeBuffIDs(ar, cur, dueMS, 352601)
			return
		}
		dash.previous.Set(dueMS)
		t.stepDash(ar, ownerID, dash, min64(dueMS+20, dash.end.AtMS))
	})
}
