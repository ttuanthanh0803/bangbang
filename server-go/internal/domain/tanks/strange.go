package tanks

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var strangeSlots = map[int]int{0: 357100, 1: 357201, 2: 357301, 10: 357401}

type strangeCast struct {
	slot       int
	skill      int
	begin      arena.Deadline
	dest       geometry.Point
	power      *apd.Decimal
	generation int
	targetID   int
}

type strangeShadowRef struct {
	id    int
	begin arena.Deadline
	end   arena.Deadline
}

type strangeReveal struct {
	end        arena.Deadline
	generation int
}

type strangeMark struct {
	end        arena.Deadline
	generation int
}

type strangeField struct {
	end arena.Deadline
}

type strangeShadowBehavior struct {
	arena.BaseBehavior
	stats   map[string]string
	hp      *apd.Decimal
	maxHP   *apd.Decimal
	ownerID int
}

func (s *strangeShadowBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	self.NPCTemplateID = 357201
	if s.stats != nil {
		self.Stats = s.stats
	}
	if s.maxHP != nil {
		var cp apd.Decimal
		cp.Set(s.maxHP)
		self.MaxHP = &cp
	}
	if s.hp != nil {
		var cp apd.Decimal
		cp.Set(s.hp)
		self.HP = &cp
		if self.MaxHP != nil && self.HP.Cmp(self.MaxHP) > 0 {
			var mcp apd.Decimal
			mcp.Set(self.MaxHP)
			self.HP = &mcp
		}
	}
	self.LastSpeed = 0
	self.RespawnDelayMS = 0
	for _, slot := range []int{0, 1, 2, 10} {
		self.Cooldowns.Delete(slot)
	}
	pos := self.PositionAt(nowMS)
	hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
	maxHPCeil, _ := a.DecCtx.CeilInt64(self.MaxHP)
	a.EmitPacket(arena.EncodeSpawnObject(
		a.SceneID,
		uint32(self.ID),
		357201,
		int16(pycompat.Round(pos.X)),
		int16(pycompat.Round(pos.Y)),
		int32(hpCeil),
		uint8(self.Camp),
		int32(maxHPCeil),
		uint32(s.ownerID),
	))
}

func (s *strangeShadowBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	return 0, true
}

func (s *strangeShadowBehavior) OnDeath(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, _ int64) {
	a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
}

// StrangeBehavior implements tank 10000083 (Doctor Strange).
type StrangeBehavior struct {
	arena.BaseBehavior
	ready       *strangeCast
	shadow      *strangeShadowRef
	reveal      *strangeReveal
	shieldPower *apd.Decimal
	rMarks      map[arena.ActorGenKey]*strangeMark
	borrowed    bool
}

// NewStrangeBehavior constructs a Doctor Strange tank behavior.
func NewStrangeBehavior() arena.TankBehavior {
	return &StrangeBehavior{
		shieldPower: pycompat.DecimalFromInt(0),
		rMarks:      make(map[arena.ActorGenKey]*strangeMark),
	}
}

// SetBorrowedMode suppresses Strange's independent passives and direct slot CD emission when piloted by Kakashi's borrowed E.
func (t *StrangeBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

func (t *StrangeBehavior) HandlesSlot0Cast() bool { return true }

func (t *StrangeBehavior) IsReady() bool { return t.ready != nil }

func (t *StrangeBehavior) skill(a *arena.Arena, self *arena.TankActor, slot int, nowMS int64) int {
	if slot == 0 && self.HasBuff(357406, nowMS) {
		return 357411
	}
	if slot == 1 && t.shadow != nil {
		return 357211
	}
	return strangeSlots[slot]
}

// CooldownPacket returns the active cooldown packet for slot, overriding slot 0
// with 357411 while 357406 is active and slot 1 with 357211 while shadow is active.
func (t *StrangeBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	if _, ok := strangeSlots[slot]; !ok {
		return nil
	}
	endMS := self.CooldownEnd(slot)
	if slot == 1 && t.shadow != nil {
		endMS = t.shadow.begin.AtMS + 1000
	}
	pkt := arena.EncodeCooldown(uint32(t.skill(nil, self, slot, nowMS)), uint8(slot), -1, uint64(endMS), 0, uint32(self.ID))
	return &pkt
}

func (t *StrangeBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	if t.borrowed {
		return
	}
	if a.ActiveCaster == self && !changed && slot == a.CurrentSlot && a.DamageContextID != 0 {
		return
	}
	endMS := self.CooldownEnd(slot)
	if slot == 1 && t.shadow != nil {
		endMS = t.shadow.begin.AtMS + 1000
	}
	emitCooldownSlot(a, self, t.skill(a, self, slot, nowMS), slot, -1, endMS, 0, changed)
}

func (t *StrangeBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		return
	}
	t.ready, t.shadow, t.reveal = nil, nil, nil
	t.shieldPower = pycompat.DecimalFromInt(0)
	t.rMarks = make(map[arena.ActorGenKey]*strangeMark)
	t.emitCD(a, self, 0, true, nowMS)
	t.emitCD(a, self, 1, true, nowMS)
	applyBuffIDs(a, self, self, nowMS, 357101, 357102, 357103)
}

func (t *StrangeBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	src, ok := a.Actor(spec.SourceID)
	et := spec.EffectType
	if et == 0 && a.Catalog != nil {
		et = rowInt(buffRow(a.Catalog, spec.TemplateID), "nEffectType", 0)
	}
	return ok && src.Camp != self.Camp && (et == 35 || et == 66)
}

func (t *StrangeBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *StrangeBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *StrangeBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(t.ready.skill)))
		t.ready = nil
	}
	if !self.Alive && t.shadow != nil {
		if clone, ok := a.Actor(t.shadow.id); ok && clone.Alive {
			clone.CommitHP(a, zeroDecimal(), clone, false, nowMS)
		}
		t.shadow = nil
	}
	self.SyncSpeed(a, nowMS)
}

func (t *StrangeBehavior) OnTargetDeath(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	delete(t.rMarks, arena.ActorGenKey{ID: target.ID, Generation: target.Generation})
	if t.shadow != nil && target.ID == t.shadow.id {
		t.shadow = nil
		removeBuffIDs(a, self, nowMS, 357205)
		t.emitCD(a, self, 1, true, nowMS)
	}
}

func (t *StrangeBehavior) grantShield(a *arena.Arena, self *arena.TankActor, gen int, power *apd.Decimal, nowMS int64) {
	if t.borrowed || !self.Alive || self.Generation != gen || a.Finished() {
		return
	}
	self.RemoveBuffByTemplate(a, 357111, nowMS)
	t.shieldPower = power
	self.AddBuffShield(a, 357111, decMulStr(a.DecCtx, self.MaxHP, "0.1"), self, -1, false, nowMS)
}

func (t *StrangeBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	if !t.borrowed && buff.TemplateID == 357111 && self.Alive && !a.Finished() {
		power := t.shieldPower
		t.shieldPower = pycompat.DecimalFromInt(0)
		pos := self.PositionAt(nowMS)
		for _, tgt := range areaEnemyTargets(a, self, pos, 144, nowMS) {
			dealSchoolDamage(a, self, tgt, decMulStr(a.DecCtx, power, "0.25"), combatmath.SchoolTrue, 357111, nowMS)
			if a.Finished() {
				return
			}
			cnt := 1
			if tgt.HasBuff(357132, nowMS) {
				for _, b := range tgt.Buffs.Values() {
					if b.TemplateID == 357132 {
						cnt = min(3, b.Stacks+1)
					}
				}
			}
			tgt.ApplyBuff(a, arena.BuffSpec{TemplateID: 357132, SourceID: self.ID, Stacks: cnt, HasStacks: true}, nowMS)
		}
		applyBuffIDs(a, self, self, nowMS, 357133)
	}
	if buff.TemplateID == 357406 {
		t.emitCD(a, self, 0, true, nowMS)
	}
}

func (t *StrangeBehavior) revealPulse(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed || !self.Alive || a.Finished() {
		return
	}
	applyBuffIDs(a, self, self, nowMS, 357121)
	if t.reveal != nil && t.reveal.end.AtMS > nowMS {
		t.reveal.end.Set(nowMS + 2000)
		return
	}
	rev := &strangeReveal{generation: self.Generation}
	rev.end.Set(nowMS + 2000)
	a.RegisterDeadline(&rev.end)
	t.reveal = rev
	t.stepReveal(a, self.ID, rev, nowMS)
}

func (t *StrangeBehavior) stepReveal(a *arena.Arena, ownerID int, rev *strangeReveal, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.reveal != rev || !cur.Alive || cur.Generation != rev.generation {
			return
		}
		if dueMS >= rev.end.AtMS {
			t.reveal = nil
			return
		}
		pos := cur.PositionAt(dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			if tgt.Alive && tgt.Camp != cur.Camp && geometry.Dist(pos, tgt.PositionAt(dueMS)) <= 360 {
				applyBuffDur(ar, cur, tgt, 357141, min64(300, rev.end.AtMS-dueMS), dueMS)
			}
		}
		t.stepReveal(ar, ownerID, rev, min64(dueMS+250, rev.end.AtMS))
	})
}

func (t *StrangeBehavior) skillHit(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, gen int, power *apd.Decimal, skillID int, nowMS int64) {
	if !target.Alive || target.HasBuff(357402, nowMS) {
		return
	}
	dealSchoolDamage(a, self, target, raw, combatmath.SchoolEnergy, skillID, nowMS)
	t.grantShield(a, self, gen, power, nowMS)
}

func (t *StrangeBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 357401 && proj.SkillTemplate != 357411 {
		return false
	}
	piercingStep(a, self, proj, nowMS, false, 36.0, func(tgt *arena.TankActor) {
		if proj.SkillTemplate == 357401 {
			gen := proj.SourceGeneration
			power := proj.Power
			t.skillHit(a, self, tgt, proj.Raw, gen, power, 357401, nowMS)
			if !tgt.Alive {
				return
			}
			applyBuffIDs(a, self, tgt, nowMS, 357402)
			endMS := nowMS
			if tgt.HasBuff(357402, nowMS) {
				for _, b := range tgt.Buffs.Values() {
					if b.TemplateID == 357402 {
						endMS = b.End.AtMS
					}
				}
				id := a.AddObject(357405, self.Camp, self.ID, intPoint(tgt.PositionAt(nowMS)))
				a.Queue(endMS, func(ar *arena.Arena, _ int64) {
					ar.RemoveObject(id, false)
				})
			}
			if self.Alive && self.Generation == gen {
				applyBuffIDs(a, self, self, nowMS, 357406)
				t.emitCD(a, self, 0, true, nowMS)
			}
			key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			mark := &strangeMark{generation: gen}
			mark.end.Set(nowMS + 3000)
			a.RegisterDeadline(&mark.end)
			t.rMarks[key] = mark
			tID, tGen := tgt.ID, tgt.Generation
			a.Queue(endMS, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(self.ID)
				tgt2, okT := ar.Actor(tID)
				if !ok || !okT || !tgt2.Alive || tgt2.Generation != tGen {
					return
				}
				applyBuffDur(ar, cur, tgt2, 357403, 2000, dueMS)
				applyBuffDur(ar, cur, tgt2, 357404, max64(1, mark.end.AtMS-dueMS), dueMS)
			})
			return
		}
		key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
		mark := t.rMarks[key]
		enh := mark != nil && mark.end.AtMS > nowMS && mark.generation == proj.SourceGeneration && tgt.HasBuff(357404, nowMS)
		raw := proj.Raw
		if enh {
			raw = decMulStr(a.DecCtx, raw, "2")
		}
		_, _ = self.Damage(a, tgt, raw, arena.DamageOptions{
			School:  combatmath.SchoolEnergy,
			Basic:   true,
			SkillID: 357411,
		}, nowMS)
		if enh {
			delete(t.rMarks, key)
			tgt.RemoveBuffByTemplate(a, 357404, nowMS)
			if self.Alive && self.Generation == proj.SourceGeneration {
				_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, proj.Power, "1.5"), self, nowMS)
			}
		}
	})
	return true
}

func (t *StrangeBehavior) stepField(a *arena.Arena, ownerID int, id uint32, pos geometry.Point, power *apd.Decimal, gen int, field *strangeField, inside bool, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		if dueMS >= field.end.AtMS {
			ar.RemoveObject(id, false)
			return
		}
		cur, ok := ar.Actor(ownerID)
		if !ok {
			return
		}
		for _, tgt := range areaEnemyTargets(ar, cur, pos, 144, dueMS) {
			applyBuffIDs(ar, cur, tgt, dueMS, 357312)
		}
		inNow := cur.Alive && cur.Generation == gen && !cur.HasBuff(357402, dueMS) && geometry.Dist(pos, cur.PositionAt(dueMS)) <= 144
		if inNow && !inside {
			cPos := cur.PositionAt(dueMS)
			applyBuffIDs(ar, cur, cur, dueMS, 357311)
			for _, tgt := range areaEnemyTargets(ar, cur, cPos, 144, dueMS) {
				t.skillHit(ar, cur, tgt, decMulStr(ar.DecCtx, power, "1.67"), gen, power, 357301, dueMS)
				if ar.Finished() {
					return
				}
				applyBuffIDs(ar, cur, tgt, dueMS, 357322)
			}
			applyBuffIDs(ar, cur, cur, dueMS, 357323)
		}
		t.stepField(ar, ownerID, id, pos, power, gen, field, inNow, min64(dueMS+100, field.end.AtMS))
	})
}

func (t *StrangeBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if _, ok := strangeSlots[slot]; !ok {
		return false
	}
	if self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) {
		return false
	}
	second := slot == 1 && t.shadow != nil
	cdEnd := self.CooldownEnd(slot)
	if second {
		cdEnd = t.shadow.begin.AtMS + 1000
	}
	if nowMS < cdEnd {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 10) && start == dest {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	if !second {
		baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 20000, 10: 6000}[slot]
		self.SetCooldown(slot, strangeSlots[slot], nowMS+self.SkillCooldown(a, baseCD, slot))
	}
	if slot == 0 {
		enh := self.HasBuff(357406, nowMS)
		if enh {
			self.RemoveBuffByTemplate(a, 357406, nowMS)
		}
		skill := 357100
		if enh {
			skill = 357411
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: skill,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Power:         power,
			Start:         &start,
		}, nowMS)
		t.emitCD(a, self, 0, false, nowMS)
		return true
	}
	if slot == 10 {
		t.revealPulse(a, self, nowMS)
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 357401,
			School:        combatmath.SchoolEnergy,
			Raw:           decMulStr(a.DecCtx, power, "1.44"),
			Power:         power,
			Start:         &start,
			ThroughWalls:  true,
		}, nowMS)
		t.emitCD(a, self, 10, false, nowMS)
		return true
	}
	ownerID := self.ID
	if slot == 2 {
		pos := aimedPoint(start, dest, 600, false)
		id := a.AddObject(357301, self.Camp, self.ID, intPoint(pos))
		gen := self.Generation
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(id, false)
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			for _, tgt := range areaEnemyTargets(ar, cur, pos, 144, dueMS) {
				t.skillHit(ar, cur, tgt, decMulStr(ar.DecCtx, power, "2.03"), gen, power, 357301, dueMS)
				if ar.Finished() {
					return
				}
			}
			for _, tgt := range areaEnemyTargets(ar, cur, pos, 144, dueMS) {
				applyBuffIDs(ar, cur, tgt, dueMS, 357303, 357304)
			}
			id2 := ar.AddObject(357305, cur.Camp, cur.ID, intPoint(pos))
			if cur.Alive && cur.Generation == gen {
				applyBuffIDs(ar, cur, cur, dueMS, 357306)
			}
			field := &strangeField{}
			field.end.Set(dueMS + 4000)
			ar.RegisterDeadline(&field.end)
			t.stepField(ar, ownerID, id2, pos, power, gen, field, false, dueMS)
		})
		t.emitCD(a, self, 2, false, nowMS)
		t.revealPulse(a, self, nowMS)
		return true
	}
	stoppedPos := self.PrepareDisplacement(a, nowMS, false, false)
	if self.Motion == nil {
		self.Position = stoppedPos
	} else {
		self.Position = req.Start
	}
	self.Motion = nil
	cast := &strangeCast{
		slot:       1,
		skill:      357201,
		dest:       dest,
		power:      power,
		generation: self.Generation,
	}
	if second {
		cast.skill = 357211
		cast.targetID = t.shadow.id
	}
	cast.begin.Set(nowMS)
	a.RegisterDeadline(&cast.begin)
	t.ready = cast
	a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		t.ready = nil
		cur.SyncSpeed(ar, dueMS)
		cStart := cur.PositionAt(dueMS)
		if cast.skill == 357211 {
			clone, okC := ar.Actor(cast.targetID)
			if !okC || !clone.Alive || t.shadow == nil || clone.ID != t.shadow.id {
				return
			}
			bDest := cur.BlinkDestination(ar, cStart, clone.PositionAt(dueMS), dueMS)
			emitSkillScene(ar, cur, 357211, cStart, ptFromInt(bDest), clone.ID)
			cur.Position = bDest
			cur.Motion = nil
			emitMoveScene(ar, cur, bDest, 0, 5)
			clone.CommitHP(ar, zeroDecimal(), clone, false, dueMS)
			removeBuffIDs(ar, cur, dueMS, 357205)
			t.revealPulse(ar, cur, dueMS)
			return
		}
		bDest := cur.BlinkDestination(ar, cStart, aimedPoint(cStart, cast.dest, 600, false), dueMS)
		shadowStats := make(map[string]string, len(cur.Stats)+8)
		for k, v := range cur.Stats {
			shadowStats[k] = v
		}
		for _, k := range []string{"iAttack", "iEgAtk", "iArmor", "iEgArmor", "iCentesis", "iEgCtsis"} {
			shadowStats[k] = cur.CombatStat(ar, k, dueMS).String()
		}
		shadowStats["iHp"] = cur.MaxHP.String()
		clone, err := ar.SpawnSummon(cur, arena.SummonConfig{
			TankID:     cur.TankID,
			Level:      cur.TankLevel,
			Camp:       cur.Camp,
			Position:   intPoint(cStart),
			DurationMS: 0,
			Name:       cur.Name,
			IsNPC:      true,
			Behavior: &strangeShadowBehavior{
				stats:   shadowStats,
				hp:      cur.HP,
				maxHP:   cur.MaxHP,
				ownerID: cur.ID,
			},
		}, dueMS)
		var sh *strangeShadowRef
		if err == nil && clone != nil {
			sh = &strangeShadowRef{id: clone.ID}
			sh.begin.Set(cast.begin.AtMS)
			sh.end.Set(cast.begin.AtMS + 5000)
			ar.RegisterDeadline(&sh.begin, &sh.end)
			t.shadow = sh
			applyBuffDur(ar, clone, clone, 357221, sh.end.AtMS-dueMS, dueMS)
			cID := clone.ID
			ar.Queue(sh.end.AtMS, func(a2 *arena.Arena, eMS int64) {
				if cl, ok2 := a2.Actor(cID); ok2 && cl.Alive {
					cl.CommitHP(a2, zeroDecimal(), cl, false, eMS)
				}
			})
		}
		cur.Position = bDest
		cur.Motion = nil
		emitMoveScene(ar, cur, bDest, 0, 5)
		emitSkillScene(ar, cur, 357201, cStart, ptFromInt(bDest), 0)
		for _, tgt := range areaEnemyTargets(ar, cur, ptFromInt(bDest), 144, dueMS) {
			t.skillHit(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "1.63"), cast.generation, cast.power, 357201, dueMS)
			if ar.Finished() {
				return
			}
		}
		if !cur.Alive || cur.Generation != cast.generation || ar.Finished() {
			return
		}
		for _, tgt := range areaEnemyTargets(ar, cur, ptFromInt(bDest), 96, dueMS) {
			applyBuffIDs(ar, cur, tgt, dueMS, 357204)
		}
		for _, tmpl := range []int{357205, 357206, 357207, 357208} {
			if tmpl == 357205 {
				if t.shadow != sh || sh == nil {
					continue
				}
				applyBuffDur(ar, cur, cur, 357205, sh.end.AtMS-dueMS, dueMS)
			} else {
				applyBuffIDs(ar, cur, cur, dueMS, tmpl)
			}
		}
		for tick := 1; tick <= 4; tick++ {
			ar.Queue(dueMS+int64(750*tick), func(a2 *arena.Arena, pMS int64) {
				c2, ok2 := a2.Actor(ownerID)
				if !ok2 || !c2.Alive || c2.Generation != cast.generation {
					return
				}
				pos := c2.PositionAt(pMS)
				emitSkillScene(a2, c2, 357221, pos, pos, 0)
				for _, tgt := range areaEnemyTargets(a2, c2, pos, 144, pMS) {
					raw := decMulStr(a2.DecCtx, cast.power, "0.5")
					if tgt.HasBuff(357312, pMS) && tgt.BuffSource(357312) == c2.ID {
						raw = decMulStr(a2.DecCtx, raw, "2")
					}
					t.skillHit(a2, c2, tgt, raw, cast.generation, cast.power, 357221, pMS)
					if a2.Finished() {
						return
					}
				}
			})
		}
		t.revealPulse(ar, cur, dueMS)
		t.emitCD(ar, cur, 1, true, dueMS)
	})
	emitSkillReadyScene(a, self, cast.skill, start, dest, cast.targetID)
	t.emitCD(a, self, 1, false, nowMS)
	self.SyncSpeed(a, nowMS)
	return true
}
