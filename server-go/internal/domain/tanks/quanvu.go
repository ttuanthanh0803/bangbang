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

const quanVuRUseIntervalMS int64 = 1500

// QuanVuBehavior ports server/domain/actions/quanvu_actions.py (10000056).
type QuanVuBehavior struct {
	arena.BaseBehavior
	skills     map[int]gamedata.Row
	buffs      map[int]gamedata.Row
	effects    map[int]gamedata.Row
	dashEffect gamedata.Row

	eSecondUntil arena.Deadline
	rCount       int
	rMax         int
	rNextCharge  arena.Deadline
	dashID       uint32
}

func newQuanVuBehavior(cat *gamedata.Catalog) *QuanVuBehavior {
	skills := make(map[int]gamedata.Row, 5)
	for _, id := range []int{331100, 331201, 331211, 331221, 331301} {
		skills[id] = skillRow(cat, id)
	}
	buffs := make(map[int]gamedata.Row, 10)
	for _, id := range []int{331102, 331202, 331204, 331205, 331206, 331211, 331212, 331222, 331224, 331304} {
		buffs[id] = buffRow(cat, id)
	}
	effects := make(map[int]gamedata.Row, 5)
	for _, id := range []int{331203, 331221, 331301, 331302, 331303} {
		effects[id] = effectRow(cat, id)
	}
	rMax := rowInt(skills[331221], "iStackCount", 3)
	return &QuanVuBehavior{
		skills:     skills,
		buffs:      buffs,
		effects:    effects,
		dashEffect: effectRow(cat, 331201),
		rMax:       rMax,
		rCount:     rMax,
	}
}

func (q *QuanVuBehavior) HandlesSlot0Cast() bool {
	return true
}

func (q *QuanVuBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	slots := map[int]int{0: 331100, 1: 331201, 2: 331301, 10: 331221}
	skill, ok := slots[slot]
	if !ok {
		return nil
	}
	end := self.CooldownEnd(slot)
	if slot == 1 && q.eSecondUntil.Active && q.eSecondUntil.AtMS > nowMS {
		skill = 331211
		end = 0
	}
	count := int8(-1)
	var nextCharge int64
	if slot == 10 {
		count = int8(q.rCount)
		if q.rNextCharge.Active {
			nextCharge = q.rNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), count, uint64(max64(0, end)), uint64(max64(0, nextCharge)), uint32(self.ID))
	return &pkt
}

func (q *QuanVuBehavior) syncRCharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for s, sk := range map[int]int{0: 331100, 1: 331201, 2: 331301, 10: 331221} {
		cs, ok := self.Cooldowns.Get(s)
		if !ok {
			cs = &arena.CooldownSlot{Slot: s, SkillID: sk}
			self.Cooldowns.Set(s, cs)
		} else if cs.SkillID == 0 {
			cs.SkillID = sk
		}
	}
	cs, ok := self.Cooldowns.Get(10)
	if !ok {
		return
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: q.rMax}
	}
	cs.Charges.Available = q.rCount
	if q.rNextCharge.Active {
		cs.NextCharge.Set(q.rNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (q *QuanVuBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, _ int64) {
	a.RegisterDeadline(&q.eSecondUntil, &q.rNextCharge)
	q.syncRCharge(self)
}

func (q *QuanVuBehavior) DamageBonus(a *arena.Arena, _ *arena.TankActor, target *arena.TankActor, _ arena.DamageOptions, _ int64) *apd.Decimal {
	var doubled apd.Decimal
	_ = a.DecCtx.Mul(&doubled, target.HP, pycompat.DecimalFromInt(2))
	if doubled.Cmp(target.MaxHP) < 0 {
		bonus := rowDec(q.buffs[331102], "fEffectValA", "0.25")
		return decAdd(a.DecCtx, pycompat.DecimalFromInt(1), bonus)
	}
	return pycompat.DecimalFromInt(1)
}

func (q *QuanVuBehavior) OnDeath(_ *arena.Arena, self *arena.TankActor, _ *arena.TankActor, _ int64) {
	q.eSecondUntil.Clear()
	q.dashID++
	self.DashID = q.dashID
}

func (q *QuanVuBehavior) ProjectileTargetable(a *arena.Arena, proj *arena.FlightProjectile, target *arena.TankActor, nowMS int64) bool {
	if target.IsUntargetable(a, nowMS) {
		return false
	}
	if proj != nil && proj.Kind == "dash" {
		return isQuanVuTankTarget(target)
	}
	return true
}

func (q *QuanVuBehavior) OnDashHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	pos := self.StopPositionAtThroughObstacles(a, nowMS, roundPoint(proj.Pos), true)
	self.Position = pos
	self.Motion = nil
	self.ForcedUntil.Set(nowMS)
	tPos := intPoint(target.PositionAt(nowMS))
	a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
		Owner: uint32(self.ID), Target: uint32(target.ID), SkillID: 331203,
		SX: int16(pos.X), SY: int16(pos.Y), DX: int16(tPos.X), DY: int16(tPos.Y),
	})
	if target.Alive {
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: 331204, SourceID: self.ID}, nowMS)
	}
	if a.Finished() {
		return
	}
	aoeRange := float64(rowInt(q.effects[331203], "iRange1", 168))
	impact := ptFromInt(pos)
	for _, other := range a.ActorsInOrder() {
		if other.ID == target.ID || !other.Alive || other.Camp == self.Camp ||
			!other.IsAreaTargetable(a, nowMS) ||
			geometry.Dist(impact, roundPoint(other.PositionAt(nowMS))) > aoeRange {
			continue
		}
		_, _ = self.Damage(a, other, proj.Raw, arena.DamageOptions{
			School:           combatmath.SchoolPhysical,
			SourceGeneration: proj.SourceGeneration,
			HasSourceGen:     true,
		}, nowMS)
		if a.Finished() {
			return
		}
		if other.Alive {
			other.ApplyBuff(a, arena.BuffSpec{TemplateID: 331204, SourceID: self.ID}, nowMS)
		}
	}
}

func (q *QuanVuBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	if a.ActiveCaster == self && !changed && slot == a.CurrentSlot {
		return
	}
	skill := map[int]int{0: 331100, 1: 331201, 2: 331301, 10: 331221}[slot]
	end := self.CooldownEnd(slot)
	if slot == 1 && q.eSecondUntil.Active {
		skill = 331211
		end = 0
	}
	count := int8(-1)
	var nextCharge int64
	if slot == 10 {
		count = int8(q.rCount)
		if q.rNextCharge.Active {
			nextCharge = q.rNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, skill, slot, count, end, nextCharge, changed)
}

func (q *QuanVuBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if q.eSecondUntil.Active && nowMS >= q.eSecondUntil.AtMS {
		q.eSecondUntil.Clear()
		q.emitCD(a, self, 1, true)
		q.emitCD(a, self, 1, false)
	}
	if q.rNextCharge.Active && nowMS >= q.rNextCharge.AtMS {
		recharge := rowInt64(q.skills[331221], "iCoolTime", 6000)
		cd := self.SkillCooldown(a, recharge, -1)
		for q.rCount < q.rMax && nowMS >= q.rNextCharge.AtMS {
			q.rCount++
			q.rNextCharge.Set(q.rNextCharge.AtMS + cd)
		}
		if q.rCount >= q.rMax {
			q.rNextCharge.Clear()
		}
		q.syncRCharge(self)
		q.emitCD(a, self, 10, false)
	}
}

func isQuanVuTankTarget(v *arena.TankActor) bool {
	return (!v.IsNPC || v.IsRobo) && v.NPCTemplateID == 0 && !v.IsMapObject && !v.IsSummon
}

func (q *QuanVuBehavior) knockbackSpaceTarget(a *arena.Arena, target *arena.TankActor, pushOrigin, fallbackOrigin geometry.Point, nowMS int64) {
	if !target.Alive || target.CCImmune(a, false, nowMS) {
		return
	}
	cur := roundPoint(target.PositionAt(nowMS))
	origin := ptFromInt(target.PeekStopPosition(a, nowMS))
	distance := geometry.Dist(pushOrigin, origin)
	if distance == 0 && pushOrigin != fallbackOrigin {
		pushOrigin = fallbackOrigin
		distance = geometry.Dist(pushOrigin, origin)
	}
	if distance == 0 {
		return
	}
	if origin != cur {
		target.Position = intPoint(origin)
		target.Motion = nil
	}
	target.Behavior.Interrupt(a, target, "knockback", nowMS)
	if origin != cur {
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(target.ID), int16(origin.X), int16(origin.Y)))
	}
	eff := q.effects[331303]
	kbDist := float64(rowInt(eff, "nEffectValB", 72))
	dest := geometry.PointAt(pushOrigin, origin, 1.0+kbDist/distance)
	if wallFrac, hit := a.Map.WallContact(origin, dest, geometry.TankContactRadius, nil, false); hit {
		dest = geometry.PointAt(origin, dest, math.Max(0, wallFrac-0.001))
	}
	dest = roundPoint(dest)
	speed := float64(rowInt(eff, "fEffectVal", 480))
	dur := target.SetMotion(a, origin, dest, speed, 8, 3, nowMS)
	endPt := intPoint(target.Motion.Dest)
	target.ForcedUntil.Set(nowMS + dur)
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner: uint32(target.ID), X: int16(endPt.X), Y: int16(endPt.Y),
		Speed: int16(pycompat.Round(speed)), Direction: 8, Kind: 3,
	})
}

func (q *QuanVuBehavior) spaceHit(a *arena.Arena, self, victim *arena.TankActor, start geometry.Point, nowMS int64) {
	victimPos := roundPoint(victim.PositionAt(nowMS))
	threshold := rowDec(q.effects[331301], "fEffectVal", "0.3")
	threshHP := decMul(a.DecCtx, victim.MaxHP, threshold)
	canExecute := victim.HP.Cmp(threshHP) <= 0 &&
		isQuanVuTankTarget(victim) &&
		!victim.ExecuteImmune &&
		victim.DeathFloor <= 0 &&
		!victim.HasBuff(359301, nowMS)
	executeRescued := false
	if canExecute {
		victim.CommitHP(a, pycompat.DecimalFromInt(0), self, false, nowMS)
		if victim.Alive {
			executeRescued = true
		} else {
			a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
				Owner: uint32(self.ID), Target: uint32(self.ID), SkillID: 331101,
				SX: int16(start.X), SY: int16(start.Y), DX: int16(start.X), DY: int16(start.Y),
			})
			missing := decSub(a.DecCtx, self.MaxHP, self.HP)
			_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, missing, "0.25"), self, nowMS)
			q.eSecondUntil.Clear()
			self.SetCooldown(1, 331201, 0)
			q.rCount = q.rMax
			q.rNextCharge.Clear()
			q.syncRCharge(self)
			self.SetCooldown(10, 331221, 0)
			self.SetCooldown(2, 331301, nowMS+self.SkillCooldown(a, 1500, 2))
			q.emitCD(a, self, 1, true)
			q.emitCD(a, self, 1, false)
			q.emitCD(a, self, 10, false)
			q.emitCD(a, self, 2, false)
		}
	} else {
		raw := decMul(a.DecCtx, self.CombatStat(a, "iAttack", nowMS), rowDec(q.effects[331302], "fAddVal", "3.6"))
		_, _ = self.Damage(a, victim, raw, arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
	}
	if a.Finished() {
		return
	}
	if victim.Alive && !executeRescued {
		q.knockbackSpaceTarget(a, victim, start, start, nowMS)
	}
	aoeRange := float64(rowInt(q.effects[331302], "iRange1", 168))
	aoeRaw := decMul(a.DecCtx, self.CombatStat(a, "iAttack", nowMS), rowDec(q.effects[331302], "fAddVal", "3.6"))
	for _, other := range a.ActorsInOrder() {
		if other.ID == victim.ID || !other.Alive || other.Camp == self.Camp ||
			!other.IsAreaTargetable(a, nowMS) ||
			geometry.Dist(victimPos, roundPoint(other.PositionAt(nowMS))) > aoeRange {
			continue
		}
		_, _ = self.Damage(a, other, aoeRaw, arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
		if a.Finished() {
			return
		}
		if other.Alive {
			q.knockbackSpaceTarget(a, other, victimPos, start, nowMS)
		}
	}
}

func (q *QuanVuBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	if _, known := map[int]struct{}{0: {}, 1: {}, 2: {}, 10: {}}[req.Slot]; !known {
		return false
	}
	secondE := req.Slot == 1 && q.eSecondUntil.Active && q.eSecondUntil.AtMS > nowMS
	if self.Blocked(a, "attack", nowMS) || (!secondE && self.CooldownEnd(req.Slot) > nowMS) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)

	var victim *arena.TankActor
	if secondE || req.Slot == 2 {
		v, ok := a.Actor(req.TargetID)
		if !ok || v.Camp == self.Camp || !v.Alive || v.IsUntargetable(a, nowMS) {
			return false
		}
		tmpl := 331301
		defRange := 288
		if secondE {
			tmpl = 331211
			defRange = 216
		}
		dest = roundPoint(v.PositionAt(nowMS))
		if geometry.Dist(start, dest) > float64(rowInt(q.skills[tmpl], "iRange", defRange)) {
			return false
		}
		victim = v
	} else if (req.Slot == 0 || req.Slot == 1) && (!a.Map.Inside(dest) || dest == start) {
		return false
	}

	switch {
	case req.Slot == 0:
		self.SetCooldown(0, 331100, nowMS+self.FireIntervalMS(a, nowMS))
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 331100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Start:         &start,
			Raw:           self.CombatStat(a, "iAttack", nowMS),
		}, nowMS)
		q.emitCD(a, self, 0, false)

	case secondE:
		landed := self.BlinkDestination(a, start, dest, nowMS)
		q.dashID++
		self.DashID = q.dashID
		q.eSecondUntil.Clear()
		self.SetCooldown(1, 331201, nowMS+self.SkillCooldown(a, rowInt64(q.skills[331211], "iCoolTime", 8000), 1))
		self.Position = landed
		self.Motion = nil
		self.ForcedUntil.Clear()
		su := a.QueueSceneUpdate()
		su.Moves = append(su.Moves, arena.MoveEvent{
			Owner: uint32(self.ID), X: int16(landed.X), Y: int16(landed.Y), Speed: 0, Direction: 8, Kind: 5,
		})
		su.Skills = append(su.Skills, arena.SkillEvent{
			Owner: uint32(self.ID), Target: uint32(victim.ID), SkillID: 331211,
			SX: int16(start.X), SY: int16(start.Y), DX: int16(landed.X), DY: int16(landed.Y),
		})
		q.emitCD(a, self, 1, true)
		q.emitCD(a, self, 1, false)
		victim.ApplyBuff(a, arena.BuffSpec{TemplateID: 331211, SourceID: self.ID}, nowMS)
		victim.ApplyBuff(a, arena.BuffSpec{TemplateID: 331212, SourceID: self.ID}, nowMS)
		dotRow := q.buffs[331212]
		raw := decMul(a.DecCtx, self.CombatStat(a, "iAttack", nowMS), rowDec(dotRow, "fFixParam", "0.5"))
		_, _ = self.Damage(a, victim, raw, arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
		if victim.HasBuff(331212, nowMS) {
			cool := rowInt64(dotRow, "iCoolTime", 300)
			persist := rowInt64(dotRow, "iPersistTime", 900)
			vID, vGen := victim.ID, victim.Generation
			bVer := victim.BuffVersion(331212)
			sID, sGen := self.ID, self.Generation
			for off := cool; off <= persist; off += cool {
				a.Queue(nowMS+off, func(ar *arena.Arena, dueMS int64) {
					attacker, ok1 := ar.Actor(sID)
					curVic, ok2 := ar.Actor(vID)
					if !ok1 || !ok2 || curVic.Generation != vGen || curVic.BuffVersion(331212) != bVer {
						return
					}
					_, _ = attacker.Damage(ar, curVic, raw, arena.DamageOptions{
						School:           combatmath.SchoolPhysical,
						Periodic:         true,
						SourceGeneration: sGen,
						HasSourceGen:     true,
					}, dueMS)
				})
			}
		}

	case req.Slot == 1:
		distance := geometry.Dist(start, dest)
		length := math.Min(distance, float64(rowInt(q.skills[331201], "iRange", 480)))
		clippedDest := roundPoint(geometry.PointAt(start, dest, length/distance))
		speed := float64(rowInt(q.dashEffect, "fEffectVal", 960))
		dur := self.SetDashMotionThroughObstacles(a, start, clippedDest, speed, 8, 3, nowMS)
		endPt := self.Motion.Dest
		self.ForcedUntil.Set(nowMS + dur)
		self.SetCooldown(1, 331201, nowMS+self.SkillCooldown(a, rowInt64(q.skills[331201], "iCoolTime", 8000), 1))
		q.eSecondUntil.Set(nowMS + rowInt64(q.buffs[331205], "iPersistTime", 3000))
		su := a.QueueSceneUpdate()
		su.Moves = append(su.Moves, arena.MoveEvent{
			Owner: uint32(self.ID), X: int16(endPt.X), Y: int16(endPt.Y),
			Speed: int16(pycompat.Round(speed)), Direction: 8, Kind: 3,
		})
		su.Skills = append(su.Skills, arena.SkillEvent{
			Owner: uint32(self.ID), SkillID: 331201,
			SX: int16(start.X), SY: int16(start.Y), DX: int16(endPt.X), DY: int16(endPt.Y),
		})
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 331202, SourceID: self.ID}, nowMS)
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 331206, SourceID: self.ID}, nowMS)
		q.emitCD(a, self, 1, true)
		q.dashID++
		self.DashID = q.dashID
		rawDash := decMul(a.DecCtx, self.CombatStat(a, "iAttack", nowMS), rowDec(q.effects[331203], "fAddVal", "2.0"))
		self.LaunchDash(a, q.dashID, start, endPt, dur, rawDash, nowMS)

	case req.Slot == 10:
		if q.rCount == 0 {
			return false
		}
		q.rCount--
		self.SetCooldown(10, 331221, nowMS+self.SkillCooldown(a, quanVuRUseIntervalMS, 10))
		if !q.rNextCharge.Active {
			q.rNextCharge.Set(nowMS + self.SkillCooldown(a, rowInt64(q.skills[331221], "iCoolTime", 6000), -1))
		}
		q.syncRCharge(self)
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), Target: uint32(self.ID), SkillID: 331221,
			SX: int16(start.X), SY: int16(start.Y), DX: int16(start.X), DY: int16(start.Y),
		})
		q.emitCD(a, self, 10, false)
		anyDamage := false
		tankHits := 0
		rRange := float64(rowInt(q.effects[331221], "iRange1", 240))
		rMult := rowDec(q.effects[331221], "fAddVal", "1.5")
		for _, v := range a.ActorsInOrder() {
			if !v.Alive || v.Camp == self.Camp || !v.IsAreaTargetable(a, nowMS) ||
				geometry.Dist(start, roundPoint(v.PositionAt(nowMS))) > rRange {
				continue
			}
			rawR := decMul(a.DecCtx, self.CombatStat(a, "iAttack", nowMS), rMult)
			out, _ := self.Damage(a, v, rawR, arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
			hitDealt := out.Applied && ((out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0) ||
				(out.Result.ShieldAbsorbed != nil && out.Result.ShieldAbsorbed.Sign() > 0))
			if hitDealt {
				anyDamage = true
				if isQuanVuTankTarget(v) {
					tankHits++
				}
			}
			if v.Alive {
				v.ApplyBuff(a, arena.BuffSpec{TemplateID: 331222, SourceID: self.ID}, nowMS)
			}
		}
		if tankHits > 0 {
			curEnd := self.CooldownEnd(1)
			if curEnd > nowMS {
				self.SetCooldown(1, 331201, max64(nowMS, curEnd-1000*int64(tankHits)))
			}
			q.emitCD(a, self, 1, false)
		}
		if anyDamage {
			self.ApplyBuff(a, arena.BuffSpec{TemplateID: 331224, SourceID: self.ID}, nowMS)
		}

	case req.Slot == 2:
		self.SetCooldown(2, 331301, nowMS+self.SkillCooldown(a, rowInt64(q.skills[331301], "iCoolTime", 25000), 2))
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), Target: uint32(victim.ID), SkillID: 331301,
			SX: int16(start.X), SY: int16(start.Y), DX: int16(dest.X), DY: int16(dest.Y),
		})
		q.emitCD(a, self, 2, false)
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 331304, SourceID: self.ID}, nowMS)
		q.spaceHit(a, self, victim, start, nowMS)
	}
	return true
}
