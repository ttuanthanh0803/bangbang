package tanks

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var zhugeSlots = [3]map[int]int{
	{0: 358100, 1: 358501, 2: 358601, 10: 358401},
	{0: 358100, 1: 358201, 2: 358301, 10: 358101},
	{0: 358100, 1: 358801, 2: 358901, 10: 358701},
}

type zhugeAssist struct {
	end        arena.Deadline
	generation int
}

// ZhugeBehavior ports server/domain/actions/zhuge_actions.py (10000084).
type ZhugeBehavior struct {
	arena.BaseBehavior
	cat              *gamedata.Catalog
	weather          int
	assists          map[arena.ActorGenKey]*zhugeAssist
	hitting          arena.ActorGenKey
	guardVersion     int
	blockedAttacks   []uint32
	landingDeadlines []*arena.Deadline
}

func newZhugeBehavior(cat *gamedata.Catalog) *ZhugeBehavior {
	return &ZhugeBehavior{
		cat:     cat,
		assists: make(map[arena.ActorGenKey]*zhugeAssist),
	}
}

func (z *ZhugeBehavior) HandlesSlot0Cast() bool { return true }

func (z *ZhugeBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	for _, as := range z.assists {
		as.end.Shift(deltaMS)
	}
	for _, dl := range z.landingDeadlines {
		dl.Shift(deltaMS)
	}
}

func (z *ZhugeBehavior) removeLandingDeadline(dl *arena.Deadline) {
	for i, cur := range z.landingDeadlines {
		if cur == dl {
			z.landingDeadlines = append(z.landingDeadlines[:i], z.landingDeadlines[i+1:]...)
			return
		}
	}
}

func (z *ZhugeBehavior) Update(_ *arena.Arena, _ *arena.TankActor, nowMS int64) {
	for k, as := range z.assists {
		if as.end.AtMS <= nowMS {
			delete(z.assists, k)
		}
	}
}

func (z *ZhugeBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	skill := zhugeSlots[z.weather][slot]
	emitCooldownSlot(a, self, skill, slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (z *ZhugeBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skill, ok := zhugeSlots[z.weather][slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
	return &pkt
}

func (z *ZhugeBehavior) addMP(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if self.InStasis(nowMS) {
		return
	}
	self.AddMP(a, delta, false)
}

func (z *ZhugeBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	z.weather = 0
	self.MaxMP = 100
	self.MP = 100
	z.assists = make(map[arena.ActorGenKey]*zhugeAssist)
	z.hitting = arena.ActorGenKey{}
	z.guardVersion = 0
	z.blockedAttacks = nil
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{
		Owner: uint32(self.ID),
		Value: int32(self.MP),
	})
	for _, sl := range []int{0, 1, 2, 10} {
		z.emitCD(a, self, sl, true)
	}
	applyBuffIDs(a, self, self, nowMS, 358911, 358912, 358931, 358932)
	z.queueEnergy(a, self.ID, self.Generation, nowMS+1000)
}

func (z *ZhugeBehavior) queueEnergy(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		z.queueEnergy(ar, ownerID, gen, dueMS+1000)
		z.addMP(ar, cur, 5, dueMS)
	})
}

func (z *ZhugeBehavior) deal(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, gen int, basic, periodic bool, nowMS int64) arena.HitOutcome {
	current := self.Alive && self.Generation == gen
	if current {
		z.hitting = arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	}
	out, _ := self.Damage(a, target, raw, arena.DamageOptions{
		School:   combatmath.SchoolEnergy,
		Basic:    basic,
		Periodic: periodic,
	}, nowMS)
	z.hitting = arena.ActorGenKey{}
	if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && current && target.Alive && !target.IsNPC && target.NPCTemplateID == 0 {
		as := &zhugeAssist{generation: gen}
		as.end.Set(nowMS + 5000)
		z.assists[arena.ActorGenKey{ID: target.ID, Generation: target.Generation}] = as
	}
	return out
}

func (z *ZhugeBehavior) OnTargetDeath(a *arena.Arena, self *arena.TankActor, victim *arena.TankActor, nowMS int64) {
	key := arena.ActorGenKey{ID: victim.ID, Generation: victim.Generation}
	mark, ok := z.assists[key]
	delete(z.assists, key)
	if self.Alive && victim.Camp != self.Camp && !victim.IsNPC && victim.NPCTemplateID == 0 {
		if z.hitting == key || (ok && mark.end.AtMS >= nowMS && mark.generation == self.Generation) {
			z.addMP(a, self, 30, nowMS)
		}
	}
}

func (z *ZhugeBehavior) isBlockedKey(key uint32) bool {
	if key == 0 {
		return false
	}
	for _, k := range z.blockedAttacks {
		if k == key {
			return true
		}
	}
	return false
}

func (z *ZhugeBehavior) recordBlockedKey(key uint32) {
	if key == 0 {
		return
	}
	z.blockedAttacks = append(z.blockedAttacks, key)
	if len(z.blockedAttacks) > 128 {
		z.blockedAttacks = z.blockedAttacks[len(z.blockedAttacks)-128:]
	}
}

func zhugeGuardKey(a *arena.Arena) uint32 {
	if a.DamageContextID != 0 {
		return a.DamageContextID
	}
	if a.CurrentFlight != nil {
		return a.CurrentFlight.ID
	}
	return 0
}

func zhugeIsBasic(a *arena.Arena) bool {
	if a.CurrentFlight != nil {
		return a.CurrentFlight.Basic
	}
	return a.ActiveCaster != nil && a.CurrentSlot == 0
}

func targetEffectBlocked(a *arena.Arena, tgt *arena.TankActor, nowMS int64) bool {
	if tgt == nil || tgt.InStasis(nowMS) {
		return true
	}
	if eb, ok := tgt.Behavior.(interface {
		EffectBlocked(*arena.Arena, *arena.TankActor, int64) bool
	}); ok {
		return eb.EffectBlocked(a, tgt, nowMS)
	}
	return false
}

func zhugeDefaultSkillCD(skill int) int64 {
	switch skill {
	case 358201:
		return 2000
	case 358301:
		return 4000
	case 358601:
		return 10000
	default:
		return 6000
	}
}

func (z *ZhugeBehavior) tryGuard(a *arena.Arena, self, src *arena.TankActor, basic, periodic bool, nowMS int64) bool {
	if periodic {
		return false
	}
	key := zhugeGuardKey(a)
	if z.isBlockedKey(key) {
		return true
	}
	if basic || src == nil || src.Camp == self.Camp || !self.HasBuff(358921, nowMS) {
		return false
	}
	if z.guardVersion != self.BuffVersion(358921) {
		return false
	}
	z.guardVersion = -1
	z.recordBlockedKey(key)
	ownerID := self.ID
	tgtID, tgtGen := src.ID, src.Generation
	srcGen := self.Generation
	power := self.CombatStat(a, "iEgAtk", nowMS)
	ver := self.BuffVersion(358921)
	a.Queue(nowMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != srcGen {
			return
		}
		if cur.BuffVersion(358921) == ver {
			cur.RemoveBuffByTemplate(ar, 358921, dueMS)
		}
		if tgt, ok2 := ar.Actor(tgtID); ok2 && tgt.Alive && tgt.Generation == tgtGen {
			emitSkillScene(ar, cur, 358921, cur.PositionAt(dueMS), tgt.PositionAt(dueMS), tgt.ID)
			for _, b := range tgt.Buffs.Values() {
				et := b.EffectType
				if et == 0 && ar.Catalog != nil {
					et = rowInt(buffRow(ar.Catalog, b.TemplateID), "nEffectType", 0)
				}
				if et == 54 {
					tgt.RemoveBuffByTemplate(ar, b.TemplateID, dueMS)
				}
			}
			z.deal(ar, cur, tgt, decMulStr(ar.DecCtx, power, "1.17"), srcGen, false, false, dueMS)
			if ar.Finished() {
				return
			}
			applyBuffIDs(ar, cur, tgt, dueMS, 358922)
			applyBuffDur(ar, cur, tgt, 358923, 1000, dueMS)
		}
		if !cur.Alive || cur.Generation != srcGen {
			return
		}
		prevVer := cur.BuffVersion(358925)
		cur.AddBuffShield(ar, 358924, decMulStr(ar.DecCtx, cur.MaxHP, "0.3"), cur, 0, false, dueMS)
		applyBuffIDs(ar, cur, cur, dueMS, 358925, 358926)
		z.addMP(ar, cur, 30, dueMS)
		curVer := cur.BuffVersion(358925)
		if curVer != prevVer && cur.HasBuff(358925, dueMS) && cur.BuffSource(358925) == cur.ID {
			z.queueRegen(ar, ownerID, srcGen, curVer, 1, dueMS+1000)
		}
	})
	return true
}

func (z *ZhugeBehavior) EffectBlocked(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	if self.InStasis(nowMS) {
		return true
	}
	key := zhugeGuardKey(a)
	if z.isBlockedKey(key) {
		return true
	}
	if key == 0 {
		return false
	}
	var src *arena.TankActor
	if a.ActiveCaster != nil {
		src = a.ActiveCaster
	} else if a.CurrentFlight != nil {
		src, _ = a.Actor(a.CurrentFlight.OwnerID)
	}
	return z.tryGuard(a, self, src, zhugeIsBasic(a), false, nowMS)
}

func (z *ZhugeBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	src, hasSrc := a.Actor(spec.SourceID)
	if hasSrc && src.Camp == self.Camp {
		return false
	}
	key := zhugeGuardKey(a)
	if z.isBlockedKey(key) {
		return true
	}
	if spec.TemplateID != 0 && self.HasBuff(spec.TemplateID, nowMS) {
		return false
	}
	if key == 0 {
		return false
	}
	return z.tryGuard(a, self, src, zhugeIsBasic(a), false, nowMS)
}

func (z *ZhugeBehavior) queueRegen(a *arena.Arena, ownerID, gen, ver, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen || cur.BuffVersion(358925) != ver {
			return
		}
		if idx < 2 {
			z.queueRegen(ar, ownerID, gen, ver, idx+1, dueMS+1000)
		}
		_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, cur.MaxHP, "0.05"), cur, dueMS)
		z.addMP(ar, cur, 5, dueMS)
	})
}

func (z *ZhugeBehavior) BlockHit(a *arena.Arena, self, src *arena.TankActor, _ *apd.Decimal, opts arena.DamageOptions, nowMS int64) bool {
	return z.tryGuard(a, self, src, opts.Basic, opts.Periodic, nowMS)
}

func (z *ZhugeBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 358100 && proj.SkillTemplate != 358501 {
		return false
	}
	piercingStep(a, self, proj, nowMS, proj.SkillTemplate == 358501, 36.0, func(target *arena.TankActor) {
		if proj.SkillTemplate == 358100 {
			z.deal(a, self, target, proj.Raw, proj.SourceGeneration, true, false, nowMS)
			return
		}
		applyBuffIDs(a, self, target, nowMS, 358501)
		if targetEffectBlocked(a, target, nowMS) {
			return
		}
		lifted := target.HasBuff(358501, nowMS)
		endDL := &arena.Deadline{}
		endDL.Set(nowMS + 1000)
		z.landingDeadlines = append(z.landingDeadlines, endDL)
		tgtID, tgtGen := target.ID, target.Generation
		z.queueLanding(a, self.ID, tgtID, tgtGen, proj.Power, proj.SourceGeneration, endDL, lifted, nowMS+20)
	})
	return true
}

func (z *ZhugeBehavior) queueLanding(a *arena.Arena, ownerID, tgtID, tgtGen int, power *apd.Decimal, gen int, endDL *arena.Deadline, lifted bool, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		tgt, ok := ar.Actor(tgtID)
		if !ok || !tgt.Alive || tgt.Generation != tgtGen {
			z.removeLandingDeadline(endDL)
			return
		}
		if tgt.HasBuff(358501, dueMS) || (!lifted && dueMS < endDL.AtMS) {
			z.queueLanding(ar, ownerID, tgtID, tgtGen, power, gen, endDL, lifted, dueMS+20)
			return
		}
		z.removeLandingDeadline(endDL)
		cur, ok2 := ar.Actor(ownerID)
		if !ok2 {
			return
		}
		applyBuffIDs(ar, cur, tgt, dueMS, 358503)
		z.deal(ar, cur, tgt, decMulStr(ar.DecCtx, power, "1.73"), gen, false, false, dueMS)
		applyBuffIDs(ar, cur, tgt, dueMS, 358505)
	})
}

func (z *ZhugeBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if _, ok := zhugeSlots[0][slot]; !ok || !self.Alive || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	skill := zhugeSlots[z.weather][slot]
	cost := 0
	switch slot {
	case 1:
		cost = 20
	case 2:
		cost = 50
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if self.MP < cost || (slot == 0 && start == dest) || (slot == 1 && z.weather == 0 && start == dest) {
		return false
	}
	if (slot == 1 || slot == 2) && z.weather != 2 {
		maxR := 600.0
		if skill == 358601 {
			maxR = 480.0
		}
		if geometry.Dist(start, dest) > maxR {
			return false
		}
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	var baseCD int64
	switch slot {
	case 0:
		baseCD = self.FireIntervalMS(a, nowMS)
	case 10:
		baseCD = 1000
	default:
		cat := z.cat
		if cat == nil {
			cat = a.Catalog
		}
		baseCD = rowInt64(skillRow(cat, skill), "iCoolTime", zhugeDefaultSkillCD(skill))
	}
	self.SetCooldown(slot, skill, nowMS+self.SkillCooldown(a, baseCD, slot))
	z.addMP(a, self, -cost, nowMS)
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 358100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		if a.ActiveCaster != self || a.CurrentSlot != slot || a.DamageContextID == 0 {
			z.emitCD(a, self, 0, false)
		}
		return true
	}
	if slot == 10 {
		removeBuffIDs(a, self, nowMS, 358911, 358912, 358913, 358915, 358102, 358103, 358104, 358402, 358403, 358404, 358702, 358703, 358704)
		z.weather = (z.weather + 1) % 3
		buffSets := [][]int{
			{358911, 358912, 358702, 358703, 358704},
			{358913, 358402, 358403, 358404},
			{358915, 358102, 358103, 358104},
		}
		applyBuffIDs(a, self, self, nowMS, skill)
		applyBuffIDs(a, self, self, nowMS, buffSets[z.weather]...)
		self.SetCooldown(1, zhugeSlots[z.weather][1], 0)
		self.SetCooldown(2, zhugeSlots[z.weather][2], 0)
		self.SetCooldown(10, zhugeSlots[z.weather][10], self.CooldownEnd(10))
		for _, sl := range []int{1, 2, 10} {
			z.emitCD(a, self, sl, true)
		}
		for _, sl := range []int{1, 2} {
			z.emitCD(a, self, sl, false)
		}
		if a.ActiveCaster != self || a.CurrentSlot != slot || a.DamageContextID == 0 {
			z.emitCD(a, self, 10, false)
		}
		return true
	}
	ownerID, gen := self.ID, self.Generation
	switch skill {
	case 358501:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: skill,
			School:        combatmath.SchoolEnergy,
			Raw:           pycompat.DecimalFromInt(0),
			Start:         &start,
			Power:         power,
			ThroughWalls:  true,
		}, nowMS)
	case 358801:
		prevVer := self.BuffVersion(358921)
		applyBuffIDs(a, self, self, nowMS, 358921)
		ver := self.BuffVersion(358921)
		if ver != prevVer && self.HasBuff(358921, nowMS) && self.BuffSource(358921) == self.ID {
			z.guardVersion = ver
		}
	case 358201:
		id := a.AddObject(skill, self.Camp, self.ID, intPoint(dest))
		a.Queue(nowMS+300, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(id, true)
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			for _, tgt := range areaEnemyTargets(ar, cur, dest, -1, dueMS) {
				if geometry.Dist(dest, tgt.PositionAt(dueMS)) > 120 {
					continue
				}
				out := z.deal(ar, cur, tgt, decMulStr(ar.DecCtx, power, "1.81"), gen, false, false, dueMS)
				if !tgt.HasBuff(358205, dueMS) {
					applyBuffIDs(ar, cur, tgt, dueMS, 358204, 358205)
				}
				if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && cur.Alive && cur.Generation == gen {
					applyBuffIDs(ar, cur, cur, dueMS, 358203)
				}
			}
		})
	case 358601:
		id := a.AddObject(skill, self.Camp, self.ID, intPoint(dest))
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(id, true)
			id2 := ar.AddObject(358602, self.Camp, ownerID, intPoint(dest))
			id3 := ar.AddObject(358603, self.Camp, ownerID, intPoint(dest))
			z.queueWind(ar, ownerID, gen, power, dest, []uint32{id2, id3}, 1, dueMS+1000)
		})
	case 358301:
		id := a.AddFriendlyObjectWithType(arena.ObjectTypeMapObject, skill, self.Camp, self.ID, intPoint(dest))
		warn := a.AddObject(358305, self.Camp, self.ID, intPoint(dest))
		a.Queue(nowMS+1250, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(id, true)
			ar.RemoveObject(warn, true)
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			for _, tgt := range areaEnemyTargets(ar, cur, dest, -1, dueMS) {
				if geometry.Dist(dest, tgt.PositionAt(dueMS)) <= 96 {
					z.deal(ar, cur, tgt, decMulStr(ar.DecCtx, power, "4.62"), gen, false, false, dueMS)
				}
			}
			id2 := ar.AddObject(358303, cur.Camp, cur.ID, intPoint(dest))
			z.queueThunder(ar, ownerID, gen, power, dest, id2, 1, dueMS+1000)
		})
	case 358901:
		id := a.AddObject(skill, self.Camp, self.ID, intPoint(start))
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(id, true)
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			for _, tgt := range ar.ActorsInOrder() {
				if tgt.Alive && tgt.Camp == cur.Camp && geometry.Dist(start, tgt.PositionAt(dueMS)) <= 300 {
					applyBuffIDs(ar, cur, tgt, dueMS, 358902, 358903)
				}
			}
		})
	}
	if a.ActiveCaster != self || a.CurrentSlot != slot || a.DamageContextID == 0 {
		z.emitCD(a, self, slot, false)
	}
	return true
}

func (z *ZhugeBehavior) queueWind(a *arena.Arena, ownerID, gen int, power *apd.Decimal, pos geometry.Point, ids []uint32, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if ok {
			for _, tgt := range areaEnemyTargets(ar, cur, pos, -1, dueMS) {
				if geometry.Dist(pos, tgt.PositionAt(dueMS)) > 196 {
					continue
				}
				applyBuffIDs(ar, cur, tgt, dueMS, 358604, 358607)
				z.deal(ar, cur, tgt, decMulStr(ar.DecCtx, power, "2.5"), gen, false, true, dueMS)
				if ar.Finished() {
					return
				}
				if idx == 3 && tgt.Alive && !tgt.CCImmune(ar, false, dueMS) && !targetEffectBlocked(ar, tgt, dueMS) {
					orig := tgt.PrepareDisplacement(ar, dueMS, false, false)
					dest := tgt.MoveDestination(ar, ptFromInt(orig), pos, dueMS)
					tgt.Position = dest
					tgt.Motion = nil
					ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
						Owner:     uint32(tgt.ID),
						X:         int16(dest.X),
						Y:         int16(dest.Y),
						Speed:     0,
						Direction: 8,
						Kind:      5,
					})
				}
			}
		}
		if idx < 3 {
			z.queueWind(ar, ownerID, gen, power, pos, ids, idx+1, dueMS+1000)
		} else {
			for _, id := range ids {
				ar.RemoveObject(id, true)
			}
		}
	})
}

func (z *ZhugeBehavior) queueThunder(a *arena.Arena, ownerID, gen int, power *apd.Decimal, pos geometry.Point, id uint32, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		if cur, ok := ar.Actor(ownerID); ok {
			for _, tgt := range areaEnemyTargets(ar, cur, pos, -1, dueMS) {
				if geometry.Dist(pos, tgt.PositionAt(dueMS)) <= 96 {
					z.deal(ar, cur, tgt, decMulStr(ar.DecCtx, power, "0.9"), gen, false, true, dueMS)
				}
			}
		}
		if idx < 2 {
			z.queueThunder(ar, ownerID, gen, power, pos, id, idx+1, dueMS+1000)
		} else {
			ar.RemoveObject(id, true)
		}
	})
}
