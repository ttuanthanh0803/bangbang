package tanks

import (
	"math"
	"sort"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

var mermaidSlots = map[int]int{0: 340100, 1: 340201, 2: 340301, 10: 340401}

type mermaidCast struct {
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

// MermaidBehavior implements tank 10000065 (Mermaid).
type MermaidBehavior struct {
	arena.BaseBehavior
	ready    *mermaidCast
	borrowed bool
}

// NewMermaidBehavior constructs a Mermaid tank behavior.
func NewMermaidBehavior() arena.TankBehavior {
	return &MermaidBehavior{}
}

func (t *MermaidBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *MermaidBehavior) IsReady() bool {
	return t.ready != nil
}

// SetBorrowedMode isolates borrowed E execution from Mermaid's passive mark/slow/reductions.
func (t *MermaidBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

func (t *MermaidBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sid, ok := mermaidSlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *MermaidBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range mermaidSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (t *MermaidBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	emitCooldownSlot(a, self, mermaidSlots[slot], slot, -1, self.CooldownEnd(slot), 0, false)
}

func (t *MermaidBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.ready = nil
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 340101)
}

func (t *MermaidBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.BaseBehavior.Blocked(a, self, action, nowMS) || t.ready != nil
}

func (t *MermaidBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *MermaidBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.ready != nil && self.SkillSealed(a, 2, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
}

func (t *MermaidBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready == nil {
		return
	}
	t.ready = nil
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 340301))
	self.SyncSpeed(a, nowMS)
}

func (t *MermaidBehavior) hit(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, nowMS int64) {
	if t.borrowed {
		dealSchoolDamage(a, self, target, raw, combatmath.SchoolEnergy, 340101, nowMS)
		return
	}
	marked := target.HasBuff(340103, nowMS) && target.BuffSource(340103) == self.ID
	out := dealSchoolDamage(a, self, target, raw, combatmath.SchoolEnergy, 340101, nowMS)
	if !out.Applied || out.Result.HPLoss == nil || out.Result.HPLoss.Sign() <= 0 {
		return
	}
	if marked && target.Alive {
		dealSchoolDamage(a, self, target, decMulStr(a.DecCtx, target.MaxHP, "0.1"), combatmath.SchoolTrue, 340101, nowMS)
	}
	applyBuffIDs(a, self, target, nowMS, 340102, 340103, 340104)
}

func (t *MermaidBehavior) burst(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, center geometry.Point, nowMS int64) {
	targets := areaEnemyTargets(a, self, center, 120, nowMS)
	for _, tgt := range targets {
		t.hit(a, self, tgt, proj.Raw, nowMS)
	}
	if len(targets) > 0 && self.Alive && proj.SourceGeneration == self.Generation {
		self.SetCooldown(10, 340401, max64(nowMS, self.CooldownEnd(10)-3000))
		self.AddBuffShield(a, 340403, decMulStr(a.DecCtx, proj.Power, "1.5"), self, 0, false, nowMS)
		t.emitCD(a, self, 10)
	}
}

func (t *MermaidBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 340301 && proj.SkillTemplate != 340401 {
		return false
	}
	total := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/total)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/total))
	wave := proj.SkillTemplate == 340301
	rad := 84.0
	if wave {
		rad = 156.0
	}
	type contact struct {
		f float64
		a *arena.TankActor
	}
	var contacts []contact
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || tgt.IsUntargetable(a, nowMS) || hasGenKey(proj.HitsGen, tgt.ID, tgt.Generation) {
			continue
		}
		if f, ok := arena.ActorContact(start, end, tgt, proj.Previous.AtMS, nowMS, rad); ok {
			contacts = append(contacts, contact{f: f, a: tgt})
		}
	}
	sort.SliceStable(contacts, func(i, j int) bool {
		if contacts[i].f != contacts[j].f {
			return contacts[i].f < contacts[j].f
		}
		return contacts[i].a.ID < contacts[j].a.ID
	})
	for _, c := range contacts {
		absorbed := false
		if ab, ok := c.a.Behavior.(arena.ProjectileAbsorber); ok {
			absorbed = ab.AbsorbProjectile(a, c.a, proj, start, end, proj.Previous.AtMS, nowMS)
		}
		if absorbed || self.ProjectileBlockedInArena(a, c.a, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		if !wave {
			center := ptFromInt(intPoint(geometry.PointAt(start, end, c.f)))
			t.burst(a, self, proj, center, nowMS)
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			return true
		}
		proj.HitsGen = append(proj.HitsGen, arena.ActorGenKey{ID: c.a.ID, Generation: c.a.Generation})
		t.hit(a, self, c.a, proj.Raw, nowMS)
		applyBuffIDs(a, self, c.a, nowMS, 340302)
	}
	if nowMS >= proj.Finish.AtMS {
		if !wave {
			t.burst(a, self, proj, proj.End, nowMS)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		} else {
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		}
		a.UnregisterProjectile(proj.ID)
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

func (t *MermaidBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := mermaidSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !a.Map.Inside(dest) || start == dest {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 25000, 10: 6000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	ownerID := self.ID
	switch slot {
	case 0, 10:
		raw := power
		if slot == 10 {
			raw = decMulStr(a.DecCtx, power, "2.05")
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: skillID,
			School:        combatmath.SchoolEnergy,
			Basic:         slot == 0,
			Raw:           raw,
			Start:         &start,
			Power:         power,
			ThroughWalls:  slot == 10,
		}, nowMS)
	case 1:
		dest = clampDistDest(start, dest, 600)
		camp := self.Camp
		id := a.AddObject(340201, camp, self.ID, intPoint(dest))
		a.Queue(nowMS+800, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(id, false)
			id2 := ar.AddObject(340202, camp, ownerID, intPoint(dest))
			ar.RemoveObject(id2, true)
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			for _, tgt := range areaEnemyTargets(ar, cur, dest, 120, dueMS) {
				t.hit(ar, cur, tgt, decMulStr(ar.DecCtx, power, "2.16"), dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 340212)
			}
		})
		emitSkillScene(a, self, 340201, start, dest, 0)
	case 2:
		cast := &mermaidCast{dest: dest, power: power, generation: self.Generation}
		t.ready = cast
		self.Position = self.PrepareDisplacement(a, nowMS, false, false)
		self.Motion = nil
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			if cur.SkillSealed(ar, 2, dueMS) {
				t.Interrupt(ar, cur, "sealed", dueMS)
				return
			}
			t.ready = nil
			cur.SyncSpeed(ar, dueMS)
			cStart := cur.PositionAt(dueMS)
			cur.Shoot(ar, cast.dest, arena.ShootOptions{
				SkillTemplate: 340301,
				School:        combatmath.SchoolEnergy,
				Raw:           decMulStr(ar.DecCtx, cast.power, "4.44"),
				Start:         &cStart,
				Power:         cast.power,
				ThroughWalls:  true,
			}, dueMS)
		})
		emitSkillReadyScene(a, self, 340301, start, dest, 0)
		self.SyncSpeed(a, nowMS)
	}
	if a.ActiveCaster != self && !t.borrowed {
		t.emitCD(a, self, slot)
	}
	return true
}
