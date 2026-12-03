package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var thorSlots = map[int]int{0: 313100, 1: 313201, 2: 313301, 10: 313401}

type thorReady struct {
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

// ThorBehavior ports server/domain/actions/thor_actions.py (10000039).
type ThorBehavior struct {
	arena.BaseBehavior
	eCount      int
	eNextCharge arena.Deadline
	ready       *thorReady
	borrowed    bool
}

func newThorBehavior(_ *gamedata.Catalog) *ThorBehavior {
	return &ThorBehavior{eCount: 2}
}

func (t *ThorBehavior) HandlesSlot0Cast() bool { return true }

func (t *ThorBehavior) IsReady() bool { return t.ready != nil }

// SetBorrowedMode isolates borrowed E execution from Thor's passive and host charge slots.
func (t *ThorBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

// ShiftDeadlines shifts active deadlines for Kakashi borrowed-E donors (which skip OnSpawn registration).
func (t *ThorBehavior) ShiftDeadlines(deltaMS int64) {
	if t.borrowed && deltaMS != 0 {
		t.eNextCharge.Shift(deltaMS)
	}
}

// ReduceENextCharge implements arena.ENextChargeReducer for Guild skill 3300.
func (t *ThorBehavior) ReduceENextCharge(_ *arena.Arena, self *arena.TankActor, deltaMS, nowMS int64) bool {
	if t.eNextCharge.Active {
		t.eNextCharge.Set(max64(nowMS, t.eNextCharge.AtMS-deltaMS))
	}
	t.syncECharge(self)
	return true
}

func (t *ThorBehavior) syncECharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil || t.borrowed {
		return
	}
	cs, ok := self.Cooldowns.Get(1)
	if !ok || cs == nil {
		cs = &arena.CooldownSlot{Slot: 1, SkillID: thorSlots[1]}
		self.Cooldowns.Set(1, cs)
	} else if cs.SkillID == 0 {
		cs.SkillID = thorSlots[1]
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Maximum = 2
	cs.Charges.Available = t.eCount
	if t.eNextCharge.Active {
		cs.NextCharge.Set(t.eNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (t *ThorBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil || t.borrowed {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := thorSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok || cs == nil {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	t.syncECharge(self)
}

func (t *ThorBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if t.borrowed {
		return
	}
	if pkt := t.CooldownPacket(a, self, slot, 0); pkt != nil {
		a.EmitPacket(*pkt)
	}
}

func (t *ThorBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sid, ok := thorSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 1 {
		cnt = int8(t.eCount)
		if t.eNextCharge.Active {
			nextCharge = t.eNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

func (t *ThorBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		return
	}
	a.RegisterDeadline(&t.eNextCharge)
	t.syncCooldownSlots(self)
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 313101, SourceID: self.ID}, nowMS)
}

func (t *ThorBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.eNextCharge.Due(nowMS) {
		cd := self.SkillCooldown(a, 6000, -1)
		for t.eCount < 2 && t.eNextCharge.Due(nowMS) {
			t.eCount++
			t.eNextCharge.Set(t.eNextCharge.AtMS + cd)
		}
		if t.eCount >= 2 {
			t.eNextCharge.Clear()
		}
		t.syncECharge(self)
		t.emitCD(a, self, 1)
	}
}

func (t *ThorBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil
}

func (t *ThorBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready == nil {
		return
	}
	t.ready = nil
	self.SetCooldown(2, 313301, nowMS+self.SkillCooldown(a, 10000, 2))
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 313301))
	t.emitCD(a, self, 2)
}

func (t *ThorBehavior) hitTarget(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, periodic bool, nowMS int64) {
	gen := target.Generation
	out, _ := self.Damage(a, target, raw, arena.DamageOptions{
		School:   combatmath.SchoolEnergy,
		Periodic: periodic,
	}, nowMS)
	if t.borrowed || !out.Applied || out.Result.HPLoss == nil || out.Result.HPLoss.Sign() <= 0 || !target.Alive || target.Generation != gen {
		return
	}
	_, _ = self.Damage(a, target, decMulStr(a.DecCtx, target.MaxHP, "0.03"), arena.DamageOptions{
		School:   combatmath.SchoolTrue,
		Periodic: periodic,
	}, nowMS)
	if !target.Alive || target.HasBuff(313121, nowMS) {
		return
	}
	stage := 0
	if target.HasBuff(313132, nowMS) {
		stage = 2
	} else if target.HasBuff(313131, nowMS) {
		stage = 1
	}
	for _, tmpl := range []int{313131, 313132} {
		if target.HasBuff(tmpl, nowMS) {
			target.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	if stage == 2 {
		applyBuffIDs(a, self, target, nowMS, 313121, 313133)
	} else {
		applyBuffIDs(a, self, target, nowMS, 313131+stage)
	}
}

func (t *ThorBehavior) spawnField(a *arena.Arena, self *arena.TankActor, pos geometry.Point, power *apd.Decimal, nowMS int64) {
	ident := a.AddObject(313302, self.Camp, self.ID, intPoint(pos))
	ownerID := self.ID
	for _, off := range []int64{900, 1800, 2700, 3600} {
		a.Queue(nowMS+off, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			for _, tgt := range areaEnemyTargets(ar, cur, pos, 192, dueMS) {
				t.hitTarget(ar, cur, tgt, decMulStr(ar.DecCtx, power, "0.85"), true, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 313312)
			}
		})
	}
	a.Queue(nowMS+4000, func(ar *arena.Arena, _ int64) {
		ar.RemoveObject(ident, true)
	})
}

func (t *ThorBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 313201 && proj.SkillTemplate != 313211 && proj.SkillTemplate != 313301 {
		return false
	}
	prevMS := proj.Previous.AtMS
	chain := proj.SkillTemplate != 313301
	var start, end geometry.Point
	var candidates []*arena.TankActor
	if chain {
		tgt, ok := a.Actor(proj.TargetID)
		if !ok || !tgt.Alive || tgt.Generation != proj.TargetGeneration {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		start = proj.Pos
		dest := tgt.PositionAt(nowMS)
		dist := math.Max(1, geometry.Dist(start, dest))
		frac := math.Min(1.0, proj.Speed*float64(nowMS-prevMS)/1000.0/dist)
		end = geometry.PointAt(start, dest, frac)
		if dest != proj.End {
			sp, dp := intPoint(start), intPoint(dest)
			a.EmitPacket(arena.EncodeRetarget(proj.ID, int16(sp.X), int16(sp.Y), int16(dp.X), int16(dp.Y)))
			proj.End = dest
		}
		candidates = []*arena.TankActor{tgt}
	} else {
		denom := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
		start = geometry.PointAt(proj.Start, proj.End, float64(prevMS-proj.Begin.AtMS)/denom)
		end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/denom))
		for _, ac := range a.ActorsInOrder() {
			if ac.Alive && ac.Camp != self.Camp && !ac.IsUntargetable(a, nowMS) {
				candidates = append(candidates, ac)
			}
		}
	}
	var bestFrac float64
	var bestTgt *arena.TankActor
	for _, ac := range candidates {
		if f, ok := arena.ActorContact(start, end, ac, prevMS, nowMS, 36.0); ok {
			if bestTgt == nil || f < bestFrac || (f == bestFrac && ac.ID < bestTgt.ID) {
				bestFrac = f
				bestTgt = ac
			}
		}
	}
	if a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS) || (bestTgt != nil && self.ProjectileBlockedInArena(a, bestTgt, proj.Basic, nowMS)) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	if bestTgt != nil || nowMS >= proj.Finish.AtMS {
		f := 1.0
		if bestTgt != nil {
			f = bestFrac
		}
		pos := roundPoint(geometry.PointAt(start, end, f))
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		if !chain {
			for _, ac := range a.ActorsInOrder() {
				if ac.Alive && ac.Camp != self.Camp && geometry.Dist(pos, ac.PositionAt(nowMS)) <= 192 {
					t.hitTarget(a, self, ac, proj.Raw, false, nowMS)
				}
			}
			if self.Alive && self.Generation == proj.SourceGeneration {
				t.spawnField(a, self, pos, proj.Power, nowMS)
			}
		} else if bestTgt != nil {
			t.hitTarget(a, self, bestTgt, proj.Raw, false, nowMS)
			proj.RecordHit(bestTgt.ID)
			if len(proj.Hits) < 5 && self.Alive && self.Generation == proj.SourceGeneration {
				var nextTgt *arena.TankActor
				bestD := math.Inf(1)
				for _, ac := range a.ActorsInOrder() {
					if !ac.Alive || ac.Camp == self.Camp || proj.HasHit(ac.ID) || ac.IsUntargetable(a, nowMS) {
						continue
					}
					d := geometry.Dist(pos, ac.PositionAt(nowMS))
					if d <= 336 && (d < bestD || (d == bestD && (nextTgt == nil || ac.ID < nextTgt.ID))) {
						bestD = d
						nextTgt = ac
					}
				}
				if nextTgt != nil {
					nxtPos := nextTgt.PositionAt(nowMS)
					nextProj := self.Shoot(a, nxtPos, arena.ShootOptions{
						SkillTemplate: 313211,
						School:        combatmath.SchoolEnergy,
						Raw:           decMulStr(a.DecCtx, proj.Raw, "0.75"),
						Start:         &pos,
						Target:        nextTgt,
						Power:         proj.Power,
					}, nowMS)
					if nextProj != nil {
						nextProj.Hits = append([]int(nil), proj.Hits...)
					}
				}
			}
		}
		return true
	}
	proj.Pos = end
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

func (t *ThorBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := thorSlots[slot]
	if !ok {
		return false
	}
	if self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !a.Map.Inside(dest) || ((slot == 0 || slot == 2) && start == dest) {
		return false
	}
	var target *arena.TankActor
	if slot == 1 {
		if t.eCount == 0 {
			return false
		}
		target = findTargetActor(a, self, req.TargetID, 0, nowMS)
		if target == nil || geometry.Dist(start, target.PositionAt(nowMS)) > 600 {
			return false
		}
	}
	if slot == 10 && geometry.Dist(start, dest) > 600 {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 3000, 2: 25000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 313100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
	case 1:
		t.eCount--
		if !t.eNextCharge.Active {
			t.eNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
		t.syncECharge(self)
		self.Shoot(a, target.PositionAt(nowMS), arena.ShootOptions{
			SkillTemplate: 313201,
			School:        combatmath.SchoolEnergy,
			Raw:           decMulStr(a.DecCtx, power, "1.93"),
			Start:         &start,
			Target:        target,
			Power:         power,
		}, nowMS)
	case 2:
		cast := &thorReady{dest: dest, power: power, generation: self.Generation}
		t.ready = cast
		ownerID := self.ID
		a.Queue(nowMS+150, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive || cast.generation != cur.Generation {
				return
			}
			t.ready = nil
			cur.Shoot(ar, cast.dest, arena.ShootOptions{
				SkillTemplate: 313301,
				School:        combatmath.SchoolEnergy,
				Raw:           decMulStr(ar.DecCtx, cast.power, "1.7"),
				Power:         cast.power,
			}, dueMS)
		})
		emitSkillReadyScene(a, self, 313301, start, dest, 0)
	case 10:
		visID := a.AddObject(313401, self.Camp, self.ID, intPoint(dest))
		strikeID := a.AddObject(313402, self.Camp, self.ID, intPoint(dest))
		a.Queue(nowMS+500, func(ar *arena.Arena, _ int64) {
			ar.RemoveObject(visID, true)
		})
		ownerID, gen := self.ID, self.Generation
		a.Queue(nowMS+600, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(strikeID, true)
			cur, ok := ar.Actor(ownerID)
			if !ok || !cur.Alive || cur.Generation != gen {
				return
			}
			for _, tgt := range areaEnemyTargets(ar, cur, dest, 120, dueMS) {
				t.hitTarget(ar, cur, tgt, decMulStr(ar.DecCtx, power, "2.29"), false, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 313412)
			}
		})
	}
	return true
}

var _ = pycompat.Round
