package tanks

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var transformerSlots = map[int]int{0: 324100, 1: 324201, 2: 324301, 10: 324401}

type transformerCast struct {
	slot       int
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

// TransformerBehavior implements tank 10000049 (Transformer).
type TransformerBehavior struct {
	arena.BaseBehavior
	ready       *transformerCast
	rCount      int
	rNextCharge arena.Deadline
}

// NewTransformerBehavior constructs a Transformer tank behavior.
func NewTransformerBehavior() arena.TankBehavior {
	return &TransformerBehavior{
		rCount: 2,
	}
}

func (t *TransformerBehavior) Init(a *arena.Arena, self *arena.TankActor) {
	a.RegisterDeadline(&t.rNextCharge)
}

func (t *TransformerBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	cnt := -1
	var next int64
	if slot == 10 {
		cnt = t.rCount
		next = t.rNextCharge.AtMS
	}
	emitCooldownSlot(a, self, transformerSlots[slot], slot, int8(cnt), self.CooldownEnd(slot), next, false)
}

func (t *TransformerBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	applyBuffIDs(a, self, self, nowMS, 324101)
}

func (t *TransformerBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *TransformerBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *TransformerBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready == nil {
		return
	}
	slot := t.ready.slot
	t.ready = nil
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(transformerSlots[slot])))
	self.SyncSpeed(a, nowMS)
}

func (t *TransformerBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.ready != nil && self.SkillSealed(a, t.ready.slot, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
	if t.rNextCharge.Active && nowMS >= t.rNextCharge.AtMS {
		for t.rCount < 2 && nowMS >= t.rNextCharge.AtMS {
			t.rCount++
			if t.rCount < 2 {
				t.rNextCharge.Set(t.rNextCharge.AtMS + skillCooldown(a, 6000))
			} else {
				t.rNextCharge.Clear()
			}
		}
		t.emitCD(a, self, 10)
	}
}

func (t *TransformerBehavior) passive(a *arena.Arena, self *arena.TankActor, gen int, nowMS int64) {
	if self.Alive && gen == self.Generation {
		applyBuffIDs(a, self, self, nowMS, 324111, 324112)
	}
}

func (t *TransformerBehavior) reaction(a *arena.Arena, self, target *arena.TankActor, slot, gen int, nowMS int64) {
	other := 324203
	if slot == 1 {
		other = 324402
	}
	if !target.HasBuff(other, nowMS) || target.BuffSource(other) != self.ID {
		return
	}
	removeBuffIDs(a, target, nowMS, other)
	applyBuffIDs(a, self, target, nowMS, 324411)
	dealSchoolDamage(a, self, target, decMulStr(a.DecCtx, target.MaxHP, "0.15"), combatmath.SchoolEnergy, 324411, nowMS)
	applyBuffIDs(a, self, target, nowMS, 324413)
}

func (t *TransformerBehavior) hit(a *arena.Arena, self, target *arena.TankActor, slot int, power *apd.Decimal, gen int, nowMS int64) {
	mult := "1.92"
	if slot == 1 {
		mult = "2.12"
	}
	dealSchoolDamage(a, self, target, decMulStr(a.DecCtx, power, mult), combatmath.SchoolEnergy, transformerSlots[slot], nowMS)
	t.reaction(a, self, target, slot, gen, nowMS)
	if slot == 1 {
		applyBuffIDs(a, self, target, nowMS, 324202, 324203)
	} else {
		applyBuffIDs(a, self, target, nowMS, 324402, 324403, 324404)
	}
	if slot == 10 && self.Alive && gen == self.Generation {
		self.SetCooldown(1, 324201, max64(nowMS, self.CooldownEnd(1)-1200))
		if t.rNextCharge.Active {
			t.rNextCharge.Set(max64(nowMS, t.rNextCharge.AtMS-900))
		}
		t.emitCD(a, self, 1)
		t.emitCD(a, self, 10)
	}
	t.passive(a, self, gen, nowMS)
}

func (t *TransformerBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.SkillTemplate != 324201 {
		return
	}
	pos := target.PositionAt(nowMS)
	for _, enemy := range areaEnemyTargets(a, self, pos, 144, nowMS) {
		t.hit(a, self, enemy, 1, proj.Power, proj.SourceGeneration, nowMS)
	}
}

func (t *TransformerBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 324401 {
		return false
	}
	piercingStep(a, self, proj, nowMS, true, 84.0, func(target *arena.TankActor) {
		t.hit(a, self, target, 10, proj.Power, proj.SourceGeneration, nowMS)
	})
	return true
}

func (t *TransformerBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := transformerSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !a.Map.Inside(dest) || (slot != 2 && start == dest) || (slot == 10 && t.rCount == 0) {
		return false
	}
	if slot == 2 && geometry.Dist(start, dest) > 960 {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 20000, 10: 3000}[slot]
	self.SetCooldown(slot, skillID, nowMS+skillCooldown(a, baseCD))
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 324100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		t.emitCD(a, self, 0)
		return true
	}
	if slot == 10 {
		t.rCount--
		if !t.rNextCharge.Active {
			t.rNextCharge.Set(nowMS + skillCooldown(a, 6000))
		}
	}
	body := self.PrepareDisplacement(a, nowMS, false, false)
	self.Position = body
	self.Motion = nil
	cast := &transformerCast{slot: slot, dest: dest, power: power, generation: self.Generation}
	t.ready = cast
	ownerID := self.ID
	a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != cast || !cur.Alive {
			return
		}
		t.ready = nil
		curStart := cur.PositionAt(dueMS)
		emitSkillScene(ar, cur, transformerSlots[cast.slot], curStart, cast.dest, 0)
		if cast.slot == 2 {
			id := ar.AddObject(324301, cur.Camp, cur.ID, intPoint(cast.dest))
			ar.Queue(dueMS+1000, func(a2 *arena.Arena, bMS int64) {
				a2.RemoveObject(id, true)
				c2, ok2 := a2.Actor(ownerID)
				if !ok2 {
					return
				}
				for _, tgt := range areaEnemyTargets(a2, c2, cast.dest, 192, bMS) {
					raw := decAdd(a2.DecCtx, decMulStr(a2.DecCtx, cast.power, "2.5"), decMulStr(a2.DecCtx, tgt.MaxHP, "0.15"))
					if tgt.HasBuff(324413, bMS) && tgt.BuffSource(324413) == c2.ID {
						raw = decMulStr(a2.DecCtx, raw, "1.5")
					}
					dealSchoolDamage(a2, c2, tgt, raw, combatmath.SchoolEnergy, 324301, bMS)
					applyBuffIDs(a2, c2, tgt, bMS, 324313)
					t.passive(a2, c2, cast.generation, bMS)
				}
			})
		} else {
			cur.Shoot(ar, cast.dest, arena.ShootOptions{
				SkillTemplate: transformerSlots[cast.slot],
				School:        combatmath.SchoolEnergy,
				Raw:           pycompat.DecimalFromInt(0),
				Start:         &curStart,
				ThroughWalls:  true,
				Power:         cast.power,
			}, dueMS)
		}
		cur.SyncSpeed(ar, dueMS)
	})
	t.emitCD(a, self, slot)
	emitSkillReadyScene(a, self, skillID, start, dest, 0)
	self.SyncSpeed(a, nowMS)
	return true
}
