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

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to the
// generic physical basic attack when TransformerBehavior.Cast rejects slot 0.
func (t *TransformerBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *TransformerBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *TransformerBehavior) syncRCharge(self *arena.TankActor) {
	if cs, ok := self.Cooldowns.Get(10); ok && cs != nil {
		cs.Charges = &combatmath.Charges{Maximum: 2, Available: t.rCount}
		cs.NextCharge = t.rNextCharge
	}
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot, including
// R charge count and next refill deadline on slot 10.
func (t *TransformerBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := transformerSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var next uint64
	if slot == 10 {
		cnt = int8(t.rCount)
		if t.rNextCharge.Active {
			next = uint64(max64(0, t.rNextCharge.AtMS))
		}
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), cnt, uint64(max64(0, self.CooldownEnd(slot))), next, uint32(self.ID))
	return &pkt
}

func (t *TransformerBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if pkt := t.CooldownPacket(a, self, slot, 0); pkt != nil {
		a.EmitPacket(*pkt)
	}
}

func (t *TransformerBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.rNextCharge)
	t.syncRCharge(self)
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
	for t.rNextCharge.Active && nowMS >= t.rNextCharge.AtMS {
		if t.rCount < 2 {
			t.rCount++
		}
		if t.rCount < 2 {
			t.rNextCharge.Set(t.rNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
		} else {
			t.rNextCharge.Clear()
		}
		t.syncRCharge(self)
		t.emitCD(a, self, 10)
	}
}

func (t *TransformerBehavior) passive(a *arena.Arena, self *arena.TankActor, gen int, nowMS int64) {
	if self.TankID != 0 && self.TankID != 10000049 {
		return
	}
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
		t.syncRCharge(self)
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
	for _, enemy := range a.ActorsInOrder() {
		if !enemy.Alive || enemy.Camp == self.Camp || geometry.Dist(pos, enemy.PositionAt(nowMS)) > 144 {
			continue
		}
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
	var cdMS int64
	switch slot {
	case 0:
		cdMS = self.FireIntervalMS(a, nowMS)
	case 1:
		cdMS = self.SkillCooldown(a, 8000, 1)
	case 2:
		cdMS = self.SkillCooldown(a, 20000, 2)
	case 10:
		// Python skill_cooldown(3000, 10) exempts r_next_charge use-interval from CDR.
		cdMS = 3000
	}
	self.SetCooldown(slot, skillID, nowMS+cdMS)
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 324100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 0)
		}
		return true
	}
	if slot == 10 {
		t.rCount--
		if !t.rNextCharge.Active {
			t.rNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
		t.syncRCharge(self)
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
				for _, tgt := range a2.ActorsInOrder() {
					if !tgt.Alive || tgt.Camp == c2.Camp || geometry.Dist(cast.dest, tgt.PositionAt(bMS)) > 192 {
						continue
					}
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
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	emitSkillReadyScene(a, self, skillID, start, dest, 0)
	self.SyncSpeed(a, nowMS)
	return true
}
