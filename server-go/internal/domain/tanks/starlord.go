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

var (
	starLordSlots      = map[int]int{0: 364100, 1: 364201, 2: 364301, 10: 364401}
	starLordBurns      = []int{364102, 364105, 364106, 364107}
	starLordSpaceBuffs = []int{364301, 364302, 364303, 364304, 364305}
)

type starLordMark struct {
	template    int
	stacks      int
	power       *apd.Decimal
	end         arena.Deadline
	nextStackAt arena.Deadline
	version     int
	srcGen      int
	targetGen   int
}

type starLordCast struct {
	dest            geometry.Point
	power           *apd.Decimal
	generation      int
	wasImmune       bool
	wasUntargetable bool
}

type starLordSweep struct {
	power      *apd.Decimal
	generation int
	end        arena.Deadline
}

// StarLordBehavior ports server/domain/actions/starlord_actions.py (10000089).
type StarLordBehavior struct {
	arena.BaseBehavior
	borrowed     bool
	marks        map[int]*starLordMark
	ready        *starLordCast
	jump         *starLordCast
	sweep        *starLordSweep
	untargetable bool
	damageImmune bool
}

func newStarLordBehavior(_ *gamedata.Catalog) *StarLordBehavior {
	return &StarLordBehavior{marks: make(map[int]*starLordMark)}
}

func (s *StarLordBehavior) HandlesSlot0Cast() bool { return true }

func (s *StarLordBehavior) IsReady() bool { return s.ready != nil }

// SetBorrowedMode isolates Kakashi's borrowed E from StarLord's passive _burn and donor CD overwrites.
func (s *StarLordBehavior) SetBorrowedMode(borrowed bool) {
	s.borrowed = borrowed
}

func (s *StarLordBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if s.borrowed {
		return nil
	}
	if sid, ok := starLordSlots[slot]; ok {
		pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
		return &pkt
	}
	return nil
}

func (s *StarLordBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if s.borrowed {
		return
	}
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 364101, SourceID: self.ID}, nowMS)
}

func (s *StarLordBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, action string, _ int64) bool {
	return s.ready != nil || s.jump != nil || (action == "attack" && s.sweep != nil)
}

func (s *StarLordBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if s.ready != nil || s.jump != nil {
		return 0
	}
	return base
}

func (s *StarLordBehavior) CCImmune(_ *arena.Arena, _ *arena.TankActor, _ bool, _ int64) bool {
	return s.jump != nil
}

func (s *StarLordBehavior) IsUntargetable(_ *arena.Arena, _ *arena.TankActor, _ int64) bool {
	return s.untargetable
}

func (s *StarLordBehavior) DamageImmune(_ *arena.Arena, _ *arena.TankActor, _ *arena.TankActor, _ arena.DamageOptions, _ int64) bool {
	return s.damageImmune
}

func (s *StarLordBehavior) OnTargetDeath(_ *arena.Arena, _ *arena.TankActor, victim *arena.TankActor, _ int64) {
	if victim != nil {
		delete(s.marks, victim.ID)
	}
}

func (s *StarLordBehavior) endJump(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	cast := s.jump
	s.jump = nil
	if cast == nil {
		return
	}
	s.untargetable = cast.wasUntargetable
	s.damageImmune = cast.wasImmune
	self.Position = intPoint(self.PositionAt(nowMS))
	self.Motion = nil
	self.ForcedUntil.Set(nowMS)
	self.RemoveBuffByTemplate(a, 364409, nowMS)
	self.SyncSpeed(a, nowMS)
}

func (s *StarLordBehavior) endSweep(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	s.sweep = nil
	removeBuffIDs(a, self, nowMS, starLordSpaceBuffs...)
}

func (s *StarLordBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if s.ready != nil {
		s.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 364401))
	}
	s.endJump(a, self, nowMS)
	if !self.Alive {
		s.endSweep(a, self, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (s *StarLordBehavior) dealDmg(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, gen int, basic, periodic bool, nowMS int64) arena.HitOutcome {
	wasAlive := target.Alive
	out, _ := self.Damage(a, target, raw, arena.DamageOptions{
		School:   combatmath.SchoolEnergy,
		Basic:    basic,
		Periodic: periodic,
	}, nowMS)
	if wasAlive && !target.Alive && self.Alive && gen == self.Generation && s.sweep != nil && nowMS <= s.sweep.end.AtMS {
		_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, "0.1"), self, nowMS)
		applyBuffIDs(a, self, self, nowMS, 364307)
	}
	return out
}

func (s *StarLordBehavior) validMark(target *arena.TankActor, mark *starLordMark, nowMS int64) bool {
	return target.Alive &&
		target.Generation == mark.targetGen &&
		s.marks[target.ID] == mark &&
		nowMS < mark.end.AtMS &&
		target.HasBuff(mark.template, nowMS) &&
		target.BuffVersion(mark.template) == mark.version
}

func (s *StarLordBehavior) applyBurn(a *arena.Arena, self, target *arena.TankActor, power *apd.Decimal, gen int, nowMS int64) {
	if s.borrowed || !target.Alive || (target.Behavior != nil && target.Behavior.RejectBuff(a, target, arena.BuffSpec{EffectType: 201}, nowMS)) {
		return
	}
	old := s.marks[target.ID]
	valid := old != nil && old.srcGen == gen && s.validMark(target, old, nowMS)
	stacks := 0
	var nextStack int64
	if valid {
		stacks = old.stacks
		nextStack = old.nextStackAt.AtMS
	}
	if !valid || nowMS >= nextStack {
		stacks = min(4, stacks+1)
		nextStack = nowMS + 500
	}
	for _, tmpl := range starLordBurns {
		if target.HasBuff(tmpl, nowMS) && target.BuffSource(tmpl) == self.ID {
			target.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	tmpl := starLordBurns[stacks-1]
	applyBuffIDs(a, self, target, nowMS, tmpl)
	target.ApplyBuff(a, arena.BuffSpec{TemplateID: 364103, SourceID: self.ID, Stacks: stacks, HasStacks: true}, nowMS)
	mark := &starLordMark{
		template:  tmpl,
		stacks:    stacks,
		power:     power,
		version:   target.BuffVersion(tmpl),
		srcGen:    gen,
		targetGen: target.Generation,
	}
	mark.end.Set(nowMS + 2000)
	mark.nextStackAt.Set(nextStack)
	a.RegisterDeadline(&mark.end, &mark.nextStackAt)
	s.marks[target.ID] = mark

	tickRaw := decMulStr(a.DecCtx, decMul(a.DecCtx, power, pycompat.DecimalFromInt(int64(stacks))), "0.1")
	s.dealDmg(a, self, target, tickRaw, gen, false, true, nowMS)
	if target.Alive {
		ownerID, tgtID := self.ID, target.ID
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
			tgt, ok := ar.Actor(tgtID)
			if !ok {
				if s.marks[tgtID] == mark {
					delete(s.marks, tgtID)
				}
				return
			}
			if s.validMark(tgt, mark, dueMS) {
				if owner, ok2 := ar.Actor(ownerID); ok2 {
					raw := decMulStr(ar.DecCtx, decMul(ar.DecCtx, mark.power, pycompat.DecimalFromInt(int64(mark.stacks))), "0.1")
					s.dealDmg(ar, owner, tgt, raw, mark.srcGen, false, true, dueMS)
				}
			} else if s.marks[tgtID] == mark {
				delete(s.marks, tgtID)
			}
		})
		a.Queue(nowMS+2000, func(ar *arena.Arena, _ int64) {
			if s.marks[tgtID] == mark {
				delete(s.marks, tgtID)
			}
		})
	}
}

func (s *StarLordBehavior) hit(a *arena.Arena, self, target *arena.TankActor, raw, power *apd.Decimal, gen int, basic bool, nowMS int64) {
	out := s.dealDmg(a, self, target, raw, gen, basic, false, nowMS)
	if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
		s.applyBurn(a, self, target, power, gen, nowMS)
	}
}

func (s *StarLordBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 364100 && proj.SkillTemplate != 364201 {
		return false
	}
	prevMS := proj.Previous.AtMS
	beginMS := proj.Begin.AtMS
	finishMS := proj.Finish.AtMS
	denom := float64(max64(1, finishMS-beginMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(prevMS-beginMS)/denom)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-beginMS)/denom))
	proj.Pos = end
	if a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	basic := proj.SkillTemplate == 364100
	radius := 66.0
	if basic {
		radius = 36.0
	}
	var bestTgt *arena.TankActor
	bestFrac := math.Inf(1)
	for _, tgt := range a.ActorsInOrder() {
		if tgt.Alive && tgt.Camp != self.Camp && !tgt.IsUntargetable(a, nowMS) {
			if f, ok := arena.ActorContact(start, end, tgt, prevMS, nowMS, radius); ok {
				if bestTgt == nil || f < bestFrac || (f == bestFrac && tgt.ID < bestTgt.ID) {
					bestFrac = f
					bestTgt = tgt
				}
			}
		}
	}
	wallFrac, hasWall := a.Map.WallContact(start, end, 0, nil, true)
	if bestTgt != nil && (!hasWall || bestFrac < wallFrac) {
		if self.ProjectileBlockedInArena(a, bestTgt, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		proj.Pos = geometry.PointAt(start, end, bestFrac)
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		if basic {
			s.hit(a, self, bestTgt, proj.Raw, proj.Power, proj.SourceGeneration, true, nowMS)
			if self.Alive && self.Generation == proj.SourceGeneration {
				applyBuffIDs(a, self, self, nowMS, 364109)
			}
		} else {
			center := roundPoint(geometry.PointAt(start, end, bestFrac))
			targets := areaEnemyTargets(a, self, center, 144, nowMS)
			for _, v := range targets {
				s.hit(a, self, v, proj.Raw, proj.Power, proj.SourceGeneration, false, nowMS)
			}
			if self.Alive && self.Generation == proj.SourceGeneration {
				for _, sl := range []int{1, 2, 10} {
					if s.borrowed && sl == 1 {
						continue
					}
					skID := starLordSlots[sl]
					if s.borrowed {
						cs, ok := self.Cooldowns.Get(sl)
						if !ok || cs.SkillID == 0 {
							continue
						}
						skID = cs.SkillID
					}
					nextEnd := max64(nowMS, self.CooldownEnd(sl)-int64(1000*len(targets)))
					self.SetCooldown(sl, skID, nextEnd)
					emitCooldownSlot(a, self, skID, sl, -1, nextEnd, 0, false)
				}
			}
		}
		return true
	}
	if hasWall || nowMS >= finishMS {
		a.UnregisterProjectile(proj.ID)
		su := a.QueueSceneUpdate()
		if hasWall {
			su.BlownBullets = append(su.BlownBullets, proj.ID)
		} else {
			su.ExpiredBullets = append(su.ExpiredBullets, proj.ID)
		}
		return true
	}
	proj.Previous.Set(nowMS)
	ownerID := self.ID
	a.Queue(min64(nowMS+20, finishMS), func(ar *arena.Arena, dueMS int64) {
		if owner, ok := ar.Actor(ownerID); ok {
			owner.FlightStep(ar, proj, dueMS)
		} else {
			ar.UnregisterProjectile(proj.ID)
		}
	})
	return true
}

func (s *StarLordBehavior) pushTarget(a *arena.Arena, target *arena.TankActor, center geometry.Point, nowMS int64) {
	cur := target.PositionAt(nowMS)
	dist := geometry.Dist(cur, center)
	if dist == 0 || target.CCImmune(a, false, nowMS) {
		return
	}
	start := ptFromInt(target.PeekStopPosition(a, nowMS))
	safeDist := geometry.Dist(start, center)
	var dest geometry.Point
	if safeDist > 0 {
		dest = geometry.PointAt(center, start, 1.0+144.0/safeDist)
	} else {
		dest = geometry.PointAt(center, cur, 144.0/dist)
	}
	if wf, hit := a.Map.WallContact(start, dest, 36, nil, false); hit {
		dest = geometry.PointAt(start, dest, math.Max(0, wf-0.001))
	}
	if start != cur {
		target.Position = intPoint(start)
		target.Motion = nil
	}
	if target.Behavior != nil {
		target.Behavior.Interrupt(a, target, "push", nowMS)
	}
	if start != cur {
		sp := intPoint(start)
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(target.ID), int16(sp.X), int16(sp.Y)))
	}
	dur := target.SetMotion(a, start, dest, 720, 8, 1, nowMS)
	target.ForcedUntil.Set(nowMS + dur)
	finalDest := intPoint(dest)
	if target.Motion != nil {
		finalDest = intPoint(target.Motion.Dest)
	}
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(target.ID),
		X:         int16(finalDest.X),
		Y:         int16(finalDest.Y),
		Speed:     720,
		Direction: 8,
		Kind:      1,
	})
}

func (s *StarLordBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := starLordSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot != 2 && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 30000, 10: 8000}[slot]
	cdSkillID := skillID
	if s.borrowed {
		if cs, ok := self.Cooldowns.Get(slot); ok && cs.SkillID != 0 {
			cdSkillID = cs.SkillID
		}
	}
	self.SetCooldown(slot, cdSkillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if !s.borrowed && a.ActiveCaster != self {
		emitCooldownSlot(a, self, skillID, slot, -1, self.CooldownEnd(slot), 0, false)
	}
	switch slot {
	case 0, 1:
		mult := "1.5"
		spdMult := 1.5
		if slot == 1 {
			mult = "1.93"
			spdMult = 1.0
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate:   skillID,
			School:          combatmath.SchoolEnergy,
			Basic:           slot == 0,
			Raw:             decMulStr(a.DecCtx, power, mult),
			Start:           &start,
			Power:           power,
			SpeedMultiplier: spdMult,
		}, nowMS)
	case 2:
		sw := &starLordSweep{power: power, generation: self.Generation}
		sw.end.Set(nowMS + 3000)
		a.RegisterDeadline(&sw.end)
		s.sweep = sw
		applyBuffIDs(a, self, self, nowMS, append(append([]int(nil), starLordSpaceBuffs...), 364308)...)
		s.queueSweep(a, self, sw, 1, nowMS+250)
	case 10:
		if geometry.Dist(start, dest) > 408 {
			dest = clampDistDest(start, dest, 408)
		}
		cast := &starLordCast{
			dest:            roundPoint(dest),
			power:           power,
			generation:      self.Generation,
			wasImmune:       s.damageImmune,
			wasUntargetable: s.untargetable,
		}
		s.ready = cast
		self.Position = intPoint(start)
		self.Motion = nil
		ownerID := self.ID
		a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || s.ready != cast || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			s.ready = nil
			s.jump = cast
			s.untargetable = true
			s.damageImmune = true
			curStart := cur.PositionAt(dueMS)
			mvDest := ptFromInt(cur.MoveDestination(ar, curStart, cast.dest, dueMS))
			spd := math.Max(1, geometry.Dist(curStart, mvDest)*2)
			dur := cur.SetMotion(ar, curStart, mvDest, spd, 8, 4, dueMS)
			cur.ForcedUntil.Set(dueMS + dur)
			applyBuffDur(ar, cur, cur, 364409, dur, dueMS)
			id1 := ar.AddObject(364404, cur.Camp, cur.ID, intPoint(curStart))
			id2 := ar.AddObject(364402, cur.Camp, cur.ID, intPoint(mvDest))
			ar.Queue(dueMS+100, func(ar2 *arena.Arena, _ int64) { ar2.RemoveObject(id1, true) })
			ar.Queue(dueMS+400, func(ar2 *arena.Arena, _ int64) { ar2.RemoveObject(id2, true) })
			jumpDest := intPoint(mvDest)
			if cur.Motion != nil {
				jumpDest = intPoint(cur.Motion.Dest)
			}
			ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner:     uint32(cur.ID),
				X:         int16(jumpDest.X),
				Y:         int16(jumpDest.Y),
				Speed:     int16(pycompat.Round(spd)),
				Direction: 8,
				Kind:      4,
			})
			for _, tgt := range areaEnemyTargets(ar, cur, curStart, 144, dueMS) {
				s.hit(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "1.39"), cast.power, cast.generation, false, dueMS)
				if ar.Finished() {
					break
				}
				if tgt.Alive {
					s.pushTarget(ar, tgt, curStart, dueMS)
				}
			}
			ar.Queue(dueMS+dur, func(ar2 *arena.Arena, landMS int64) {
				cur2, ok := ar2.Actor(ownerID)
				if !ok || s.jump != cast || !cur2.Alive || cur2.Generation != cast.generation {
					return
				}
				center := cur2.PositionAt(landMS)
				s.endJump(ar2, cur2, landMS)
				id3 := ar2.AddObject(364408, cur2.Camp, cur2.ID, intPoint(center))
				ar2.Queue(landMS+500, func(ar3 *arena.Arena, _ int64) { ar3.RemoveObject(id3, false) })
				for _, tgt := range areaEnemyTargets(ar2, cur2, center, 144, landMS) {
					s.hit(ar2, cur2, tgt, decMulStr(ar2.DecCtx, cast.power, "1.68"), cast.power, cast.generation, false, landMS)
				}
			})
		})
		applyBuffIDs(a, self, self, nowMS, 364403)
		emitSkillReadyScene(a, self, 364401, start, dest, 0)
		self.SyncSpeed(a, nowMS)
	}
	return true
}

func (s *StarLordBehavior) queueSweep(a *arena.Arena, self *arena.TankActor, sw *starLordSweep, idx int, atMS int64) {
	ownerID := self.ID
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || s.sweep != sw || !cur.Alive || cur.Generation != sw.generation {
			return
		}
		center := cur.PositionAt(dueMS)
		emitSkillScene(ar, cur, 364501, center, center, cur.ID)
		for _, tgt := range areaEnemyTargets(ar, cur, center, 288, dueMS) {
			s.hit(ar, cur, tgt, sw.power, sw.power, sw.generation, false, dueMS)
		}
		if idx == 12 {
			s.endSweep(ar, cur, dueMS)
			return
		}
		s.queueSweep(ar, cur, sw, idx+1, dueMS+250)
	})
}
