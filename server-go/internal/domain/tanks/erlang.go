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

var erlangSlots = map[int]int{0: 361100, 1: 361201, 2: 361301, 10: 361401}

type erlangReady struct {
	slot       int
	skill      int
	dest       geometry.Point
	power      *apd.Decimal
	dog        *arena.FlightProjectile
	phase      int
	generation int
}

// ErlangBehavior ports server/domain/actions/erlang_actions.py (10000087).
type ErlangBehavior struct {
	arena.BaseBehavior
	cat      *gamedata.Catalog
	dog      *arena.FlightProjectile
	ready    *erlangReady
	phase    int
	phaseEnd arena.Deadline
	phaseGap arena.Deadline
}

func newErlangBehavior(cat *gamedata.Catalog) *ErlangBehavior {
	return &ErlangBehavior{cat: cat, phase: 1}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (e *ErlangBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether Erlang is in 50ms/100ms ready windup.
func (e *ErlangBehavior) IsReady() bool { return e.ready != nil }

func (e *ErlangBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := erlangSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (e *ErlangBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	skill := erlangSlots[slot]
	end := self.CooldownEnd(slot)
	if slot == 1 && e.dog != nil && self.HasBuff(361201, nowMS) {
		skill = 361801
		end = 0
	}
	if slot == 2 && e.phase > 1 {
		if e.phase == 2 {
			skill = 361601
		} else {
			skill = 361701
		}
		end = e.phaseGap.AtMS
	}
	emitCooldownSlot(a, self, skill, slot, -1, end, 0, changed)
}

func (e *ErlangBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	skill, ok := erlangSlots[slot]
	if !ok {
		return nil
	}
	end := self.CooldownEnd(slot)
	if slot == 1 && e.dog != nil && self.HasBuff(361201, nowMS) {
		skill = 361801
		end = 0
	}
	if slot == 2 && e.phase > 1 {
		if e.phase == 2 {
			skill = 361601
		} else {
			skill = 361701
		}
		end = e.phaseGap.AtMS
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(end), 0, uint32(self.ID))
	return &pkt
}

func (e *ErlangBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&e.phaseEnd, &e.phaseGap)
	e.dog = nil
	e.ready = nil
	e.phase = 1
	e.phaseEnd.Clear()
	e.phaseGap.Clear()
	e.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 361101, 361102)
	e.emitCD(a, self, 1, true, nowMS)
	e.emitCD(a, self, 2, true, nowMS)
}

func (e *ErlangBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	cast := e.ready
	e.ready = nil
	if cast != nil && cast.slot == 2 {
		e.phase = 1
		e.phaseEnd.Clear()
		e.phaseGap.Clear()
		if self.CooldownEnd(2) < nowMS+500 {
			self.SetCooldown(2, 361301, nowMS+500)
		}
		removeBuffIDs(a, self, nowMS, 361303, 361603)
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(cast.skill)))
		e.emitCD(a, self, 2, true, nowMS)
		e.emitCD(a, self, 2, false, nowMS)
		return
	}
	if cast != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 361801))
	}
}

func (e *ErlangBehavior) OnControl(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if e.ready == nil || buff == nil {
		return
	}
	eff := buff.EffectType
	if row := buffRow(e.cat, buff.TemplateID); row != nil {
		eff = rowInt(row, "nEffectType", eff)
	}
	if eff == 30 || eff == 35 || eff == 66 {
		e.Interrupt(a, self, "control", nowMS)
	}
}

func (e *ErlangBehavior) dropDog(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	e.dog = nil
	self.RemoveBuffByTemplate(a, 361201, nowMS)
	e.emitCD(a, self, 1, true, nowMS)
	e.emitCD(a, self, 1, false, nowMS)
}

func (e *ErlangBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if e.dog != nil {
		active := false
		for _, p := range a.ActiveProjectiles() {
			if p == e.dog {
				active = true
				break
			}
		}
		if !self.Alive || nowMS >= e.dog.Finish.AtMS || !active {
			e.dropDog(a, self, nowMS)
		}
	}
	if e.phase > 1 && (!self.Alive || !e.phaseEnd.Active || nowMS >= e.phaseEnd.AtMS) {
		e.phase = 1
		e.phaseEnd.Clear()
		removeBuffIDs(a, self, nowMS, 361303, 361603)
		e.emitCD(a, self, 2, true, nowMS)
		e.emitCD(a, self, 2, false, nowMS)
	}
}

func (e *ErlangBehavior) hitTarget(a *arena.Arena, self, target *arena.TankActor, raw, power *apd.Decimal, gen int, basic, heal bool, nowMS int64) {
	marked := target.HasBuff(361403, nowMS) && target.BuffSource(361403) == self.ID
	_, _ = self.Damage(a, target, raw, arena.DamageOptions{
		School: combatmath.SchoolPhysical,
		Basic:  basic,
	}, nowMS)
	current := self.Alive && self.Generation == gen
	if marked {
		dealSchoolDamage(a, self, target, decMulStr(a.DecCtx, power, "0.45"), combatmath.SchoolPhysical, 361403, nowMS)
		applyBuffIDs(a, self, target, nowMS, 361901)
		if current {
			_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, "0.015"), self, nowMS)
			rem := max64(0, self.CooldownEnd(1)-nowMS)
			self.SetCooldown(1, 361201, nowMS+pycompat.Round(float64(rem)*0.9))
			e.emitCD(a, self, 1, false, nowMS)
		}
	}
	applyBuffIDs(a, self, target, nowMS, 361111, 361112)
	if current {
		applyBuffIDs(a, self, self, nowMS, 361113, 361114)
		if heal {
			mult := "0.15"
			if target.NPCTemplateID != 0 || target.IsNPC || target.IsSummon || target.IsMapObject {
				mult = "0.075"
			}
			_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, decSub(a.DecCtx, self.MaxHP, self.HP), mult), self, nowMS)
		}
	}
}

func (e *ErlangBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 361501 && (!self.Alive || proj.SourceGeneration != self.Generation) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	if proj.SkillTemplate != 361100 && proj.SkillTemplate != 361501 && proj.SkillTemplate != 361701 {
		return false
	}
	pierce := proj.SkillTemplate != 361100
	piercingStep(a, self, proj, nowMS, pierce, 36.0, func(target *arena.TankActor) {
		raw := proj.Raw
		heal := false
		if proj.SkillTemplate == 361701 {
			if counts, ok := proj.Context.(map[arena.ActorGenKey]int); ok {
				key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
				idx := counts[key]
				counts[key] = idx + 1
				for i := 0; i < idx; i++ {
					raw = decMulStr(a.DecCtx, raw, "0.75")
				}
				heal = idx == 0
			}
		}
		e.hitTarget(a, self, target, raw, proj.Power, proj.SourceGeneration, proj.SkillTemplate == 361100, heal, nowMS)
	})
	if proj.SkillTemplate == 361501 {
		active := false
		for _, p := range a.ActiveProjectiles() {
			if p == proj {
				active = true
				break
			}
		}
		if nowMS >= proj.Finish.AtMS || !active {
			e.dropDog(a, self, nowMS)
		}
	}
	return true
}

func erlangAreaEnemies(a *arena.Arena, self *arena.TankActor, nowMS int64) []*arena.TankActor {
	var out []*arena.TankActor
	for _, tgt := range a.ActorsInOrder() {
		if tgt.Alive && tgt.Camp != self.Camp && tgt.IsAreaTargetable(a, nowMS) {
			out = append(out, tgt)
		}
	}
	return out
}

func (e *ErlangBehavior) queueLanding(a *arena.Arena, ownerID, tgtID, tgtGen, ver int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		tgt, ok := ar.Actor(tgtID)
		if !ok || !tgt.Alive || tgt.Generation != tgtGen {
			return
		}
		if tgt.HasBuff(361402, dueMS) {
			e.queueLanding(ar, ownerID, tgtID, tgtGen, ver, dueMS+20)
			return
		}
		if tgt.BuffVersion(361402) == ver {
			if owner, ok := ar.Actor(ownerID); ok {
				applyBuffIDs(ar, owner, tgt, dueMS, 361406)
			}
		}
	})
}

func (e *ErlangBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := erlangSlots[slot]
	if !ok || !self.Alive || e.ready != nil || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) {
		return false
	}
	second := slot == 1 && e.dog != nil && self.HasBuff(361201, nowMS)
	phase := 1
	if slot == 2 && e.phaseEnd.Active && nowMS < e.phaseEnd.AtMS {
		phase = e.phase
	}
	cdEnd := self.CooldownEnd(slot)
	if slot == 2 && phase > 1 {
		cdEnd = e.phaseGap.AtMS
	}
	if !second && cdEnd > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 1 || slot == 2) && !second && start == dest {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	if slot == 0 {
		self.SetCooldown(0, skillID, nowMS+self.FireIntervalMS(a, nowMS))
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 361100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
			Power:         power,
		}, nowMS)
		if a.ActiveCaster != self {
			e.emitCD(a, self, 0, false, nowMS)
		}
		return true
	}
	if slot == 1 {
		if second {
			cast := &erlangReady{slot: 1, skill: 361801, dest: dest, power: power, dog: e.dog, generation: self.Generation}
			e.ready = cast
			ownerID := self.ID
			a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				if !ok || e.ready != cast || !cur.Alive {
					return
				}
				e.ready = nil
				if e.dog != cast.dog || dueMS >= cast.dog.Finish.AtMS {
					return
				}
				curStart := cur.PositionAt(dueMS)
				denom := float64(max64(1, cast.dog.Finish.AtMS-cast.dog.Begin.AtMS))
				pos := geometry.PointAt(cast.dog.Start, cast.dog.End, float64(dueMS-cast.dog.Begin.AtMS)/denom)
				blinkDest := cur.BlinkDestination(ar, curStart, pos, dueMS)
				cur.Position = blinkDest
				cur.Motion = nil
				pt := ptFromInt(blinkDest)
				emitMoveScene(ar, cur, blinkDest, 0, 5)
				emitSkillScene(ar, cur, 361801, pt, pt, 0)
				for _, tgt := range erlangAreaEnemies(ar, cur, dueMS) {
					if geometry.Dist(pt, tgt.PositionAt(dueMS)) > 192 {
						continue
					}
					e.hitTarget(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "2.29"), cast.power, cast.generation, false, false, dueMS)
				}
				applyBuffIDs(ar, cur, cur, dueMS, 361803)
			})
			self.RemoveBuffByTemplate(a, 361201, nowMS)
			emitSkillReadyScene(a, self, 361801, start, start, 0)
			e.emitCD(a, self, 1, true, nowMS)
			if a.ActiveCaster != self {
				e.emitCD(a, self, 1, false, nowMS)
			}
			return true
		}
		self.SetCooldown(1, 361201, nowMS+self.SkillCooldown(a, 8000, 1))
		e.dog = self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 361501,
			School:        combatmath.SchoolPhysical,
			Raw:           decMulStr(a.DecCtx, power, "1.12"),
			Start:         &start,
			Power:         power,
			ThroughWalls:  true,
		}, nowMS)
		applyBuffIDs(a, self, self, nowMS, 361201)
		e.emitCD(a, self, 1, true, nowMS)
		if a.ActiveCaster != self {
			e.emitCD(a, self, 1, false, nowMS)
		}
		return true
	}
	if slot == 10 {
		self.SetCooldown(10, 361401, nowMS+self.SkillCooldown(a, 6000, 10))
		emitSkillScene(a, self, 361401, start, start, 0)
		if a.ActiveCaster != self {
			e.emitCD(a, self, 10, false, nowMS)
		}
		for _, tgt := range erlangAreaEnemies(a, self, nowMS) {
			if geometry.Dist(start, tgt.PositionAt(nowMS)) > 192 {
				continue
			}
			e.hitTarget(a, self, tgt, decMulStr(a.DecCtx, power, "1.36"), power, self.Generation, false, false, nowMS)
			applyBuffIDs(a, self, tgt, nowMS, 361402)
			applyBuffDur(a, self, tgt, 361403, 5000, nowMS)
			if tgt.HasBuff(361402, nowMS) {
				e.queueLanding(a, self.ID, tgt.ID, tgt.Generation, tgt.BuffVersion(361402), nowMS+20)
			}
		}
		applyBuffDur(a, self, self, 361404, 5000, nowMS)
		applyBuffDur(a, self, self, 361405, 5000, nowMS)
		return true
	}
	if phase == 1 {
		self.SetCooldown(2, 361301, nowMS+self.SkillCooldown(a, 15000, 2))
	}
	removeBuffIDs(a, self, nowMS, 361303, 361603)
	if phase < 3 {
		sk := 361301
		if phase == 2 {
			sk = 361601
		}
		cast := &erlangReady{slot: 2, skill: sk, dest: dest, power: power, phase: phase, generation: self.Generation}
		e.ready = cast
		ownerID := self.ID
		a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || e.ready != cast || !cur.Alive {
				return
			}
			e.ready = nil
			curStart := cur.PositionAt(dueMS)
			emitSkillScene(ar, cur, cast.skill, curStart, cast.dest, 0)
			for _, tgt := range erlangAreaEnemies(ar, cur, dueMS) {
				if !geometry.InCone(tgt.PositionAt(dueMS), curStart, cast.dest, 192, 180) {
					continue
				}
				e.hitTarget(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "2"), cast.power, cast.generation, false, true, dueMS)
				applyBuffDur(ar, cur, tgt, 361305, 1500, dueMS)
			}
			e.phase = cast.phase + 1
			e.phaseEnd.Set(dueMS + 5000)
			e.phaseGap.Set(dueMS + 500)
			if e.phase == 2 {
				applyBuffIDs(ar, cur, cur, dueMS, 361303, 361304)
			} else {
				applyBuffIDs(ar, cur, cur, dueMS, 361603, 361304)
			}
			e.emitCD(ar, cur, 2, true, dueMS)
			e.emitCD(ar, cur, 2, false, dueMS)
		})
		emitSkillReadyScene(a, self, sk, start, dest, 0)
		if a.ActiveCaster != self {
			e.emitCD(a, self, 2, false, nowMS)
		}
		return true
	}
	e.phase = 1
	e.phaseEnd.Clear()
	ctx := make(map[arena.ActorGenKey]int)
	ang := math.Atan2(dest.Y-start.Y, dest.X-start.X)
	for _, off := range []float64{-15, 0, 15} {
		rad := ang + off*(math.Pi/180.0)
		end := geometry.Point{
			X: start.X + float64(pycompat.Round(600*math.Cos(rad))),
			Y: start.Y + float64(pycompat.Round(600*math.Sin(rad))),
		}
		self.Shoot(a, end, arena.ShootOptions{
			SkillTemplate: 361701,
			School:        combatmath.SchoolPhysical,
			Raw:           decMulStr(a.DecCtx, power, "2"),
			Start:         &start,
			Power:         power,
			ThroughWalls:  true,
			Context:       ctx,
		}, nowMS)
	}
	e.emitCD(a, self, 2, true, nowMS)
	if a.ActiveCaster != self {
		e.emitCD(a, self, 2, false, nowMS)
	}
	return true
}
