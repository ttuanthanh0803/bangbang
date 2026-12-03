package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
)

var chopperSlots = map[int]int{0: 304100, 1: 304201, 2: 304301, 10: 304401}

type chopperAura struct {
	generation int
	power      *apd.Decimal
	end        arena.Deadline
}

// ChopperBehavior implements tank 10000029 (Chopper).
type ChopperBehavior struct {
	arena.BaseBehavior
	skills      map[int]gamedata.Row
	rCount      int
	rNextCharge arena.Deadline
	shieldEpoch int
	aura        *chopperAura
}

// NewChopperBehavior constructs a Chopper tank behavior.
func NewChopperBehavior(cat *gamedata.Catalog) arena.TankBehavior {
	return &ChopperBehavior{
		skills: loadSlotsSkills(cat, chopperSlots),
		rCount: 2,
	}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (t *ChopperBehavior) HandlesSlot0Cast() bool { return true }

func (t *ChopperBehavior) syncRSlot(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	cs, ok := self.Cooldowns.Get(10)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 10, SkillID: chopperSlots[10]}
		self.Cooldowns.Set(10, cs)
	}
	if cs.SkillID == 0 {
		cs.SkillID = chopperSlots[10]
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Maximum = 2
	cs.Charges.Available = t.rCount
	if t.rNextCharge.Active {
		cs.NextCharge.Set(t.rNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (t *ChopperBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range chopperSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	t.syncRSlot(self)
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot, including R charge state on slot 10.
func (t *ChopperBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := chopperSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var next uint64
	if slot == 10 {
		cnt = int8(t.rCount)
		if t.rNextCharge.Active {
			next = uint64(t.rNextCharge.AtMS)
		}
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), cnt, uint64(max64(0, self.CooldownEnd(slot))), next, uint32(self.ID))
	return &pkt
}

func (t *ChopperBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	cnt := -1
	var next int64
	if slot == 10 {
		cnt = t.rCount
		if t.rNextCharge.Active {
			next = t.rNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, chopperSlots[slot], slot, int8(cnt), self.CooldownEnd(slot), next, false)
}

func (t *ChopperBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.rNextCharge)
	t.syncCooldownSlots(self)
	t.shieldEpoch++
	self.AddBuffShield(a, 304111, decMulStr(a.DecCtx, self.MaxHP, "0.25"), self, 0, false, nowMS)
}

func (t *ChopperBehavior) OnShieldBreak(a *arena.Arena, self *arena.TankActor, shieldID string, nowMS int64) {
	if shieldID != "304111" || !self.Alive {
		return
	}
	t.shieldEpoch++
	gen := self.Generation
	epoch := t.shieldEpoch
	ownerID := self.ID
	a.Queue(nowMS+15000, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if ok && cur.Alive && cur.Generation == gen && t.shieldEpoch == epoch {
			t.OnSpawn(ar, cur, dueMS)
		}
	})
	applyBuffIDs(a, self, self, nowMS, 304121)
}

func (t *ChopperBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if !self.Alive && t.aura != nil {
		t.aura.end.Clear()
		t.aura = nil
		self.SetCooldown(2, 304301, nowMS+self.SkillCooldown(a, 25000, 2))
		t.emitCD(a, self, 2)
	}
}

func (t *ChopperBehavior) OnDeath(a *arena.Arena, self, killer *arena.TankActor, nowMS int64) {
	if t.aura != nil {
		t.aura.end.Clear()
		t.aura = nil
	}
	t.shieldEpoch++
}

func (t *ChopperBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.rNextCharge.Active && nowMS >= t.rNextCharge.AtMS {
		for t.rCount < 2 && nowMS >= t.rNextCharge.AtMS {
			t.rCount++
			t.rNextCharge.Set(t.rNextCharge.AtMS + self.SkillCooldown(a, 8000, -1))
		}
		if t.rCount == 2 {
			t.rNextCharge.Clear()
		}
		t.syncRSlot(self)
		t.emitCD(a, self, 10)
	}
}

func (t *ChopperBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 304401 {
		return false
	}
	total := float64(proj.Finish.AtMS - proj.Begin.AtMS)
	start := geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/total)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/total))
	wallFrac, hasWall := a.Map.WallContact(start, end, 0, nil, false)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || proj.HasHit(tgt.ID) {
			continue
		}
		f, ok := arena.ActorContact(start, end, tgt, proj.Previous.AtMS, nowMS, 98+geometry.TankContactRadius)
		if !ok || (hasWall && f >= wallFrac) {
			continue
		}
		if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) || self.ProjectileBlockedInArena(a, tgt, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		proj.RecordHit(tgt.ID)
		applyBuffIDs(a, self, tgt, nowMS, 304401)
		if !tgt.CCImmune(a, false, nowMS) {
			gen := tgt.Generation
			origin := ptFromInt(tgt.PrepareDisplacement(a, nowMS, true, false))
			if a.Finished() {
				break
			}
			if tgt.Alive && tgt.Generation == gen {
				dx := proj.End.X - proj.Start.X
				dy := proj.End.Y - proj.Start.Y
				d := math.Hypot(dx, dy)
				dest := ptFromInt(a.Map.ClampTankPosition(geometry.Point{X: origin.X + dx/d*240, Y: origin.Y + dy/d*240}))
				if wf, okW := a.Map.WallContact(origin, dest, geometry.TankContactRadius, nil, false); okW {
					dest = geometry.PointAt(origin, dest, math.Max(0, wf-0.001))
				}
				dest = roundPoint(dest)
				dur := tgt.SetMotion(a, origin, dest, 480, 8, 3, nowMS)
				tgt.ForcedUntil.Set(nowMS + dur)
				if tgt.Motion != nil {
					emitMoveScene(a, tgt, intPoint(tgt.Motion.Dest), 480, 3)
				}
			}
		}
		dealSchoolDamage(a, self, tgt, proj.Raw, combatmath.SchoolEnergy, 304401, nowMS)
		if a.Finished() {
			break
		}
	}
	if hasWall || nowMS >= proj.Finish.AtMS {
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

func (t *ChopperBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := chopperSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	if (slot == 2 && t.aura != nil) || (slot == 10 && t.rCount == 0) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 10) && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	var target *arena.TankActor
	if slot == 1 {
		target = findAllyTargetActor(a, self, req.TargetID, 0, true, nowMS)
		if target == nil || geometry.Dist(start, target.PositionAt(nowMS)) > 480 {
			return false
		}
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 6000, 10: 4000}[slot]
	if slot == 0 || slot == 2 {
		self.SetCooldown(slot, skillID, nowMS+baseCD)
	} else {
		self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	}
	if slot == 0 || slot == 10 {
		raw := power
		if slot == 10 {
			t.rCount--
			if !t.rNextCharge.Active {
				t.rNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
			}
			t.syncRSlot(self)
			raw = decMulStr(a.DecCtx, power, "2.26")
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: skillID,
			School:        combatmath.SchoolEnergy,
			Basic:         slot == 0,
			Raw:           raw,
			Start:         &start,
		}, nowMS)
		if a.ActiveCaster != self {
			t.emitCD(a, self, slot)
		}
		return true
	}
	if slot == 1 {
		emitSkillScene(a, self, 304201, start, target.PositionAt(nowMS), target.ID)
		_, _ = target.RestoreHP(a, decMulStr(a.DecCtx, power, "2.6"), self, nowMS)
		applyBuffIDs(a, self, target, nowMS, 304202)
		if a.ActiveCaster != self {
			t.emitCD(a, self, slot)
		}
		return true
	}
	aura := &chopperAura{generation: self.Generation, power: power}
	aura.end.Set(nowMS + 6000)
	a.RegisterDeadline(&aura.end)
	t.aura = aura
	emitSkillScene(a, self, 304301, start, start, self.ID)
	applyBuffIDs(a, self, self, nowMS, 304301, 304302, 304303, 304304)
	ownerID := self.ID
	for offset := int64(500); offset <= 6000; offset += 500 {
		a.Queue(nowMS+offset, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.aura != aura || !cur.Alive || cur.Generation != aura.generation {
				return
			}
			curPos := cur.PositionAt(dueMS)
			for _, ally := range ar.ActorsInOrder() {
				if ally.Alive && ally.Camp == cur.Camp && geometry.Dist(curPos, ally.PositionAt(dueMS)) <= 300 {
					_, _ = ally.RestoreHP(ar, decMulStr(ar.DecCtx, aura.power, "0.7"), cur, dueMS)
					applyBuffIDs(ar, cur, ally, dueMS, 304312)
				}
			}
			if dueMS == aura.end.AtMS {
				aura.end.Clear()
				t.aura = nil
				cur.SetCooldown(2, 304301, dueMS+cur.SkillCooldown(ar, 25000, 2))
				t.emitCD(ar, cur, 2)
			}
		})
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	return true
}
