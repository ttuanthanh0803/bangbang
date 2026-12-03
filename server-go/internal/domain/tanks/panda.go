package tanks

import (
	"math"
	"strings"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var pandaSlots = map[int]int{0: 301100, 1: 301201, 2: 301301, 10: 301401}

type pandaCast struct {
	slot             int
	power            *apd.Decimal
	generation       int
	dest             geometry.Point
	targetID         int
	targetGeneration int
	end              arena.Deadline
}

type pandaRoll struct {
	start      geometry.Point
	dest       geometry.Point
	began      arena.Deadline
	previous   arena.Deadline
	duration   int64
	hit        map[int]bool
	power      *apd.Decimal
	generation int
}

// PandaBehavior implements tank 10000003 (Panda).
type PandaBehavior struct {
	arena.BaseBehavior
	skills map[int]gamedata.Row
	ready  *pandaCast
	aura   *pandaCast
	roll   *pandaRoll
}

// NewPandaBehavior constructs a Panda tank behavior.
func NewPandaBehavior(cat *gamedata.Catalog) arena.TankBehavior {
	return &PandaBehavior{
		skills: loadSlotsSkills(cat, pandaSlots),
	}
}

func (t *PandaBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *PandaBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *PandaBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sk, ok := pandaSlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *PandaBehavior) OnSpawn(_ *arena.Arena, self *arena.TankActor, _ int64) {
	t.ready, t.aura, t.roll = nil, nil, nil
	if self.Cooldowns != nil {
		for s, sk := range pandaSlots {
			cs, ok := self.Cooldowns.Get(s)
			if !ok {
				self.Cooldowns.Set(s, &arena.CooldownSlot{Slot: s, SkillID: sk})
			} else if cs.SkillID == 0 {
				cs.SkillID = sk
			}
		}
	}
}

func pandaEmitMoveScene(a *arena.Arena, self *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(self.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func (t *PandaBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if a.ActiveCaster == self && a.CurrentSlot == slot {
		return
	}
	emitCooldownSlot(a, self, pandaSlots[slot], slot, -1, max64(0, self.CooldownEnd(slot)), 0, false)
}

func (t *PandaBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.BaseBehavior.Blocked(a, self, action, nowMS) || t.ready != nil
}

func (t *PandaBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil && (t.ready.slot != 1 || !self.Alive) {
		slot := t.ready.slot
		t.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(pandaSlots[slot])))
		if slot == 2 {
			self.SetCooldown(2, 301301, nowMS+self.SkillCooldown(a, 20000, 2))
			t.emitCD(a, self, 2)
		}
	}
	if t.roll != nil {
		t.roll = nil
		self.ForcedUntil.Set(nowMS)
		removeBuffIDs(a, self, nowMS, 301403)
	}
	if !self.Alive && t.aura != nil {
		t.aura = nil
		self.SetCooldown(2, 301301, nowMS+self.SkillCooldown(a, 20000, 2))
		t.emitCD(a, self, 2)
	}
}

func (t *PandaBehavior) OnDeath(a *arena.Arena, self, killer *arena.TankActor, nowMS int64) {
	t.ready = nil
	t.aura = nil
	t.roll = nil
}

func (t *PandaBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.SkillTemplate == 301100 && self.Alive && proj.SourceGeneration == self.Generation {
		_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, "0.01"), self, nowMS)
	}
}

func (t *PandaBehavior) OnDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if !self.Alive || t.aura == nil || nowMS >= t.aura.end.AtMS || opts.School != combatmath.SchoolEnergy || opts.Reflected || !hit.Applied || hit.Result.PotentialDamage == nil || hit.Result.PotentialDamage.Sign() <= 0 || source == nil || !source.Alive {
		return
	}
	attackerAP := opts.AttackerAP
	if attackerAP == nil {
		attackerAP = source.CombatStat(a, "iAttack", nowMS)
	}
	start := self.PositionAt(nowMS)
	self.Shoot(a, source.PositionAt(nowMS), arena.ShootOptions{
		SkillTemplate: 301331,
		School:        combatmath.SchoolPhysical,
		Raw:           decMulStr(a.DecCtx, attackerAP, "0.5"),
		Start:         &start,
		Target:        source,
		Reflected:     true,
		Lifesteal:     pycompat.DecimalFromInt(1),
	}, nowMS)
}

func (t *PandaBehavior) cleanse(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for _, b := range self.Buffs.Values() {
		row := buffRow(a.Catalog, b.TemplateID)
		et := rowInt(row, "nEffectType", 0)
		if strings.TrimSpace(row["iAspect"]) == "-1" || et == 30 || et == 36 {
			self.RemoveBuffByTemplate(a, b.TemplateID, nowMS)
		}
	}
}

func (t *PandaBehavior) spaceTarget(a *arena.Arena, self *arena.TankActor, targetID int, nowMS int64) *arena.TankActor {
	target := findTargetActor(a, self, targetID, skillRangeVal(t.skills[301301], 336), nowMS)
	if target == nil {
		return nil
	}
	types := target.BuffTypes(a, nowMS)
	if _, ok26 := types[26]; ok26 {
		if _, ok32 := types[32]; !ok32 {
			return nil
		}
	}
	return target
}

func (t *PandaBehavior) pullTarget(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	start := self.PositionAt(nowMS)
	cur := target.PositionAt(nowMS)
	if !target.Alive || target.CCImmune(a, false, nowMS) || geometry.Dist(start, cur) <= 72 {
		return
	}
	origin := ptFromInt(target.PeekStopPosition(a, nowMS))
	dist := geometry.Dist(start, origin)
	dest := origin
	if dist > 72 {
		dest = geometry.PointAt(start, origin, 72.0/dist)
	}
	if frac, ok := a.Map.WallContact(origin, dest, geometry.TankContactRadius, nil, false); ok {
		dest = geometry.PointAt(origin, dest, math.Max(0, frac-0.001))
	}
	target.Position = target.MoveDestination(a, origin, dest, nowMS)
	target.Motion = nil
	if target.Behavior != nil {
		target.Behavior.Interrupt(a, target, "pull", nowMS)
	}
	pandaEmitMoveScene(a, target, target.Position, 0, 5)
}

func (t *PandaBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := pandaSlots[slot]
	if !ok || !self.Alive || t.ready != nil || nowMS < self.CooldownEnd(slot) {
		return false
	}
	if slot != 1 && self.Blocked(a, "attack", nowMS) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	var target *arena.TankActor
	if slot == 2 {
		target = t.spaceTarget(a, self, req.TargetID, nowMS)
		if t.aura != nil || target == nil {
			return false
		}
		dest = target.PositionAt(nowMS)
	} else if (slot == 0 || slot == 10) && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	row := t.skills[skillID]
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCDDef := int64(6000)
	if slot == 1 {
		baseCDDef = 8000
	} else if slot == 2 {
		baseCDDef = 20000
	}
	baseCD := skillCDMS(row, baseCDDef)
	if slot == 0 {
		baseCD = self.FireIntervalMS(a, nowMS)
	}
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 301100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		t.emitCD(a, self, 0)
		return true
	}
	ownerID := self.ID
	if slot == 10 {
		d := geometry.Dist(start, dest)
		rollDest := geometry.PointAt(start, dest, 336.0/d)
		rollDest = ptFromInt(a.Map.ClampTankPosition(rollDest))
		body := ptFromInt(self.PrepareDisplacement(a, nowMS, false, false))
		if frac, ok := a.Map.WallContact(body, rollDest, geometry.TankContactRadius, nil, false); ok {
			rollDest = geometry.PointAt(body, rollDest, math.Max(0, frac-0.001))
		}
		rollDest = roundPoint(rollDest)
		dur := self.SetMotion(a, body, rollDest, 720, 8, 4, nowMS)
		finalDest := rollDest
		if self.Motion != nil {
			finalDest = self.Motion.Dest
		}
		self.ForcedUntil.Set(nowMS + dur)
		roll := &pandaRoll{
			start:      body,
			dest:       finalDest,
			duration:   dur,
			hit:        make(map[int]bool),
			power:      power,
			generation: self.Generation,
		}
		roll.began.Set(nowMS)
		roll.previous.Set(nowMS)
		a.RegisterDeadline(&roll.began, &roll.previous)
		t.roll = roll
		t.stepRoll(a, ownerID, roll, nowMS+min64(20, dur))
		pandaEmitMoveScene(a, self, intPoint(finalDest), 720, 4)
		emitSkillScene(a, self, 301401, start, finalDest, 0)
		t.emitCD(a, self, 10)
		applyBuffIDs(a, self, self, nowMS, 301403)
		return true
	}
	body := self.PrepareDisplacement(a, nowMS, false, false)
	self.Position = body
	self.Motion = nil
	if t.roll != nil {
		t.Interrupt(a, self, "cast", nowMS)
	}
	readyTime := rowInt64(row, "iReadyTime", 100)
	cast := &pandaCast{
		slot:       slot,
		power:      power,
		generation: self.Generation,
		dest:       dest,
	}
	a.RegisterDeadline(&cast.end)
	if slot == 2 {
		cast.targetID = target.ID
		cast.targetGeneration = target.Generation
		self.SetCooldown(2, 301301, nowMS+readyTime+5000+self.SkillCooldown(a, skillCDMS(row, 20000), 2))
	}
	t.ready = cast
	a.Queue(nowMS+readyTime, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		t.ready = nil
		curStart := cur.PositionAt(dueMS)
		if cast.slot == 1 {
			emitSkillScene(ar, cur, 301201, curStart, curStart, cur.ID)
			t.cleanse(ar, cur, dueMS)
			cur.AddBuffShield(ar, 301201, decMulStr(ar.DecCtx, cur.MaxHP, "0.15"), cur, 0, false, dueMS)
			for _, tgt := range areaEnemyTargets(ar, cur, curStart, 192, dueMS) {
				t.pullTarget(ar, cur, tgt, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 301204)
				dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "1.57"), combatmath.SchoolPhysical, 301201, dueMS)
				if ar.Finished() {
					break
				}
			}
			return
		}
		tgt := t.spaceTarget(ar, cur, cast.targetID, dueMS)
		if tgt == nil || tgt.Generation != cast.targetGeneration {
			cur.SetCooldown(2, 301301, dueMS+cur.SkillCooldown(ar, 20000, 2))
			ar.EmitPacket(arena.EncodeInterrupt(uint32(cur.ID), 301301))
			t.emitCD(ar, cur, 2)
			return
		}
		moveDest := cur.MoveDestination(ar, curStart, tgt.PositionAt(dueMS), dueMS)
		cur.Position = moveDest
		cur.Motion = nil
		cast.end.Set(dueMS + 5000)
		t.aura = cast
		pandaEmitMoveScene(ar, cur, moveDest, 0, 5)
		emitSkillScene(ar, cur, 301301, curStart, ptFromInt(moveDest), tgt.ID)
		applyBuffIDs(ar, cur, cur, dueMS, 301303, 301305, 301306)
		_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, cast.power, "2.33"), arena.DamageOptions{
			School:    combatmath.SchoolPhysical,
			SkillID:   301301,
			Lifesteal: pycompat.DecimalFromInt(1),
		}, dueMS)
		applyBuffIDs(ar, cur, tgt, dueMS, 301302)
		for offset := int64(250); offset <= 5000; offset += 250 {
			ar.Queue(dueMS+offset, func(a2 *arena.Arena, tMS int64) {
				c2, ok2 := a2.Actor(ownerID)
				if !ok2 || t.aura != cast || !c2.Alive {
					return
				}
				cPos := c2.PositionAt(tMS)
				for _, e := range areaEnemyTargets(a2, c2, cPos, 192, tMS) {
					_, _ = c2.Damage(a2, e, decMulStr(a2.DecCtx, cast.power, "0.25"), arena.DamageOptions{
						School:    combatmath.SchoolPhysical,
						SkillID:   301301,
						Lifesteal: pycompat.DecimalFromInt(1),
					}, tMS)
					applyBuffIDs(a2, c2, e, tMS, 301312)
				}
			})
		}
		ar.Queue(dueMS+5000, func(a2 *arena.Arena, tMS int64) {
			c2, ok2 := a2.Actor(ownerID)
			if !ok2 || t.aura != cast || !c2.Alive {
				return
			}
			t.aura = nil
			c2.SetCooldown(2, 301301, tMS+c2.SkillCooldown(a2, 20000, 2))
			t.emitCD(a2, c2, 2)
		})
	})
	pandaEmitMoveScene(a, self, intPoint(start), 0, 5)
	emitSkillReadyScene(a, self, skillID, start, dest, req.TargetID)
	t.emitCD(a, self, slot)
	return true
}

func (t *PandaBehavior) stepRoll(a *arena.Arena, ownerID int, roll *pandaRoll, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.roll != roll || !cur.Alive {
			return
		}
		frac := float64(roll.previous.AtMS-roll.began.AtMS) / float64(roll.duration)
		start := geometry.PointAt(roll.start, roll.dest, frac)
		end := cur.PositionAt(dueMS)
		for _, tgt := range areaEnemyTargets(ar, cur, end, -1, dueMS) {
			if roll.hit[tgt.ID] {
				continue
			}
			if _, ok := arena.ActorContact(start, end, tgt, roll.previous.AtMS, dueMS, geometry.TankContactRadius); ok {
				roll.hit[tgt.ID] = true
				applyBuffIDs(ar, cur, tgt, dueMS, 301411, 301412)
				dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, roll.power, "1.71"), combatmath.SchoolPhysical, 301401, dueMS)
			}
		}
		if dueMS >= roll.began.AtMS+roll.duration {
			t.roll = nil
			removeBuffIDs(ar, cur, dueMS, 301403)
			return
		}
		roll.previous.Set(dueMS)
		t.stepRoll(ar, ownerID, roll, min64(dueMS+20, roll.began.AtMS+roll.duration))
	})
}
