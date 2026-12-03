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

var simayiSlots = map[int]int{0: 373100, 1: 373201, 2: 373301, 10: 373401}

type simayiMark struct {
	count   int
	end     arena.Deadline
	version int
}

type simayiVolley struct {
	targetID   int
	targetGen  int
	power      *apd.Decimal
	generation int
	hits       map[arena.ActorGenKey]*simayiMark
}

// SimayiBehavior ports server/domain/actions/simayi_actions.py (10000098).
type SimayiBehavior struct {
	arena.BaseBehavior
	eCount      int
	eNextCharge arena.Deadline
	rCount      int
	rNextCharge arena.Deadline
	orbCount    int
}

func newSimayiBehavior(_ *gamedata.Catalog) *SimayiBehavior {
	return &SimayiBehavior{eCount: 3, rCount: 2}
}

func (s *SimayiBehavior) HandlesSlot0Cast() bool {
	return true
}

func (s *SimayiBehavior) syncCharges(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, sk := range simayiSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			cs = &arena.CooldownSlot{Slot: slot, SkillID: sk}
			self.Cooldowns.Set(slot, cs)
		} else if cs.SkillID == 0 {
			cs.SkillID = sk
		}
	}
	for _, spec := range []struct {
		slot  int
		max   int
		count int
		dl    arena.Deadline
	}{
		{1, 3, s.eCount, s.eNextCharge},
		{10, 2, s.rCount, s.rNextCharge},
	} {
		cs, ok := self.Cooldowns.Get(spec.slot)
		if !ok {
			continue
		}
		if cs.Charges == nil {
			cs.Charges = &combatmath.Charges{Maximum: spec.max}
		}
		cs.Charges.Available = spec.count
		if spec.dl.Active {
			cs.NextCharge.Set(spec.dl.AtMS)
		} else {
			cs.NextCharge.Clear()
		}
	}
}

func (s *SimayiBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	if a.ActiveCaster == self && a.DamageContextID != 0 && !changed && slot == a.CurrentSlot {
		return
	}
	skill := simayiSlots[slot]
	if slot == 2 && s.orbCount > 0 {
		skill = 373310 + s.orbCount*10
	}
	cnt := int8(-1)
	var nextCharge int64
	switch slot {
	case 1:
		cnt = int8(s.eCount)
		if s.eNextCharge.Active {
			nextCharge = s.eNextCharge.AtMS
		}
	case 10:
		cnt = int8(s.rCount)
		if s.rNextCharge.Active {
			nextCharge = s.rNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, skill, slot, cnt, self.CooldownEnd(slot), nextCharge, changed)
}

func (s *SimayiBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skill, ok := simayiSlots[slot]
	if !ok {
		return nil
	}
	if slot == 2 && s.orbCount > 0 {
		skill = 373310 + s.orbCount*10
	}
	cnt := int8(-1)
	var nextCharge int64
	switch slot {
	case 1:
		cnt = int8(s.eCount)
		if s.eNextCharge.Active {
			nextCharge = s.eNextCharge.AtMS
		}
	case 10:
		cnt = int8(s.rCount)
		if s.rNextCharge.Active {
			nextCharge = s.rNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

func (s *SimayiBehavior) setOrbs(a *arena.Arena, self *arena.TankActor, count int, nowMS int64) {
	s.orbCount = min(3, count)
	removeBuffIDs(a, self, nowMS, 373102, 373103, 373104)
	if s.orbCount > 0 {
		applyBuffIDs(a, self, self, nowMS, 373101+s.orbCount)
	}
	s.emitCD(a, self, 2, true)
}

func (s *SimayiBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&s.eNextCharge, &s.rNextCharge)
	s.orbCount = 0
	s.syncCharges(self)
	applyBuffIDs(a, self, self, nowMS, 373101, 373111)
	s.emitCD(a, self, 2, true)
	s.queuePassive(a, self.ID, self.Generation, nowMS+5000)
}

func (s *SimayiBehavior) queuePassive(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		s.queuePassive(ar, ownerID, gen, dueMS+5000)
		if s.orbCount < 3 {
			s.setOrbs(ar, cur, s.orbCount+1, dueMS)
		}
	})
}

func (s *SimayiBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for _, pair := range []struct {
		slot   int
		max    int
		period int64
		count  *int
		charge *arena.Deadline
	}{
		{1, 3, 6000, &s.eCount, &s.eNextCharge},
		{10, 2, 8000, &s.rCount, &s.rNextCharge},
	} {
		for pair.charge.Active && pair.charge.AtMS <= nowMS {
			*pair.count = min(pair.max, *pair.count+1)
			if *pair.count < pair.max {
				pair.charge.Set(pair.charge.AtMS + self.SkillCooldown(a, pair.period, -1))
			} else {
				pair.charge.Clear()
			}
			s.syncCharges(self)
			s.emitCD(a, self, pair.slot, false)
		}
	}
}

func (s *SimayiBehavior) hit(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, gen int, basic bool, nowMS int64) {
	wasAlive := target.Alive
	_, _ = self.Damage(a, target, raw, arena.DamageOptions{
		School: combatmath.SchoolEnergy,
		Basic:  basic,
	}, nowMS)
	isNonTank := target.IsNPC || target.IsMapObject || target.IsBase || target.IsSummon || target.NPCTemplateID != 0
	if wasAlive && !target.Alive && !isNonTank && self.Alive && self.Generation == gen {
		s.setOrbs(a, self, 3, nowMS)
		self.SetCooldown(2, 373301, nowMS)
		s.emitCD(a, self, 2, false)
	}
}

func (s *SimayiBehavior) newOrb(a *arena.Arena, self *arena.TankActor, pos geometry.Point, power *apd.Decimal, gen int, nowMS int64) {
	free, ok := a.FreePosition(pos, nowMS, nil)
	if !ok {
		return
	}
	orbBeh := &simaOrbBehavior{
		owner:   s,
		ownerID: self.ID,
		srcGen:  gen,
		power:   power,
	}
	orb, err := a.SpawnSummon(self, arena.SummonConfig{
		TankID:   self.TankID,
		Level:    self.TankLevel,
		Camp:     self.Camp,
		Name:     "Orb",
		Position: free,
		IsNPC:    true,
		Behavior: orbBeh,
	}, nowMS)
	if err != nil || orb == nil {
		return
	}
	orbBeh.end.Set(nowMS + 8000)
	for _, tmpl := range []int{373202, 373203, 373204, 373440} {
		applyBuffDur(a, orb, orb, tmpl, 8000, nowMS)
	}
	a.Queue(nowMS+8000, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(orb.ID)
		if !ok || !cur.Alive {
			return
		}
		p := cur.PositionAt(dueMS)
		emitSkillScene(ar, cur, 373430, p, p, 0)
		if owner, ok2 := ar.Actor(self.ID); ok2 {
			for _, tgt := range areaEnemyTargets(ar, owner, p, 96, dueMS) {
				s.hit(ar, owner, tgt, decMulStr(ar.DecCtx, power, "1.83"), gen, false, dueMS)
			}
		}
		orbBeh.despawn(ar, cur, dueMS)
	})
}

func roundNineTenths(rem int64) int64 {
	if rem <= 0 {
		return 0
	}
	n := rem * 9
	q, r := n/10, n%10
	if r > 5 || (r == 5 && q%2 == 1) {
		q++
	}
	return q
}

func (s *SimayiBehavior) reduce(a *arena.Arena, self *arena.TankActor, gen int, nowMS int64) {
	if !self.Alive || self.Generation != gen {
		return
	}
	for _, ch := range []*arena.Deadline{&s.eNextCharge, &s.rNextCharge} {
		if ch.Active && ch.AtMS > nowMS {
			ch.Set(nowMS + roundNineTenths(ch.AtMS-nowMS))
		}
	}
	rem := max64(0, self.CooldownEnd(2)-nowMS)
	self.SetCooldown(2, 373301, nowMS+roundNineTenths(rem))
	s.syncCharges(self)
	for _, sl := range []int{1, 2, 10} {
		s.emitCD(a, self, sl, false)
	}
}

func (s *SimayiBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 373100 {
		piercingStep(a, self, proj, nowMS, false, 36.0, func(target *arena.TankActor) {
			s.hit(a, self, target, proj.Raw, proj.SourceGeneration, true, nowMS)
		})
		return true
	}
	if proj.SkillTemplate < 373301 || proj.SkillTemplate > 373340 {
		return false
	}
	tgt, ok := a.Actor(proj.TargetID)
	if !ok || !tgt.Alive || tgt.Generation != proj.TargetGeneration {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	start := proj.Pos
	dest := tgt.PositionAt(nowMS)
	dist := math.Max(1, geometry.Dist(start, dest))
	frac := math.Min(1.0, proj.Speed*float64(nowMS-proj.Previous.AtMS)/1000.0/dist)
	end := geometry.PointAt(start, dest, frac)
	if dest != proj.End {
		sp, dp := intPoint(start), intPoint(dest)
		a.EmitPacket(arena.EncodeRetarget(proj.ID, int16(sp.X), int16(sp.Y), int16(dp.X), int16(dp.Y)))
	}
	proj.Pos = end
	proj.End = dest
	var bestTgt *arena.TankActor
	bestFrac := math.Inf(1)
	for _, ac := range a.ActorsInOrder() {
		if ac.Alive && ac.Camp != self.Camp && !ac.IsUntargetable(a, nowMS) {
			if f, ok := arena.ActorContact(start, end, ac, proj.Previous.AtMS, nowMS, 36.0); ok {
				if bestTgt == nil || f < bestFrac || (f == bestFrac && ac.ID < bestTgt.ID) {
					bestFrac = f
					bestTgt = ac
				}
			}
		}
	}
	if bestTgt != nil {
		if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) || self.ProjectileBlockedInArena(a, bestTgt, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		a.UnregisterProjectile(proj.ID)
		if cast, ok := proj.Context.(*simayiVolley); ok {
			key := arena.ActorGenKey{ID: bestTgt.ID, Generation: bestTgt.Generation}
			mk := cast.hits[key]
			cnt := 0
			if mk != nil && mk.end.AtMS > nowMS && bestTgt.BuffVersion(373311) == mk.version {
				cnt = mk.count
			}
			mult := decAdd(a.DecCtx, pycompat.DecimalFromInt(1), decMul(a.DecCtx, pycompat.MustDecimal("0.5"), pycompat.DecimalFromInt(int64(cnt))))
			raw := decMul(a.DecCtx, cast.power, mult)
			s.hit(a, self, bestTgt, raw, cast.generation, false, nowMS)
			newCnt := min(10, cnt+1)
			for tmpl := 373311; tmpl <= 373314; tmpl++ {
				bestTgt.ApplyBuff(a, arena.BuffSpec{TemplateID: tmpl, SourceID: self.ID, Stacks: newCnt, HasStacks: true}, nowMS)
			}
			if bestTgt.HasBuff(373311, nowMS) {
				nmk := &simayiMark{count: newCnt, version: bestTgt.BuffVersion(373311)}
				nmk.end.Set(nowMS + 1000)
				a.RegisterDeadline(&nmk.end)
				cast.hits[key] = nmk
			}
			if self.Alive && self.Generation == cast.generation {
				_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, cast.power, "0.5"), self, nowMS)
			}
		}
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		return true
	}
	if nowMS >= proj.Finish.AtMS {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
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

func (s *SimayiBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := simayiSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if ((slot == 0 || slot == 10) && start == dest) || (slot == 1 && s.eCount == 0) || (slot == 10 && s.rCount == 0) {
		return false
	}
	var target *arena.TankActor
	if slot == 2 {
		target = findTargetActor(a, self, req.TargetID, 720, nowMS)
		if target == nil || !a.TeamVisible(self, target, nowMS) {
			return false
		}
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 2000, 2: 20000, 10: 2000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	ownerID, gen := self.ID, self.Generation
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 373100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
	case 1:
		s.eCount--
		if !s.eNextCharge.Active {
			s.eNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
		s.syncCharges(self)
		pos := aimedPoint(start, dest, 600, false)
		id1 := a.AddObject(373201, self.Camp, self.ID, intPoint(pos))
		a.Queue(nowMS+950, func(ar *arena.Arena, _ int64) { ar.RemoveObject(id1, false) })
		id2 := a.AddObject(373202, self.Camp, self.ID, intPoint(pos))
		a.Queue(nowMS+300, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(id2, false)
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			for _, tgt := range areaEnemyTargets(ar, cur, pos, 108, dueMS) {
				s.hit(ar, cur, tgt, decMulStr(ar.DecCtx, power, "1.83"), gen, false, dueMS)
			}
			s.newOrb(ar, cur, pos, power, gen, dueMS)
		})
	case 10:
		s.rCount--
		if !s.rNextCharge.Active {
			s.rNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
		}
		s.syncCharges(self)
		emitSkillScene(a, self, 373401, start, dest, 0)
		var orbs []*arena.TankActor
		for _, ac := range a.ActorsInOrder() {
			if ob, ok := ac.Behavior.(*simaOrbBehavior); ok && ac.Alive && ob.ownerID == self.ID {
				if inCone(ac.PositionAt(nowMS), start, dest, 384, 45) {
					orbs = append(orbs, ac)
				}
			}
		}
		for _, tgt := range coneEnemyTargets(a, self, start, dest, 384, 45, nowMS) {
			s.hit(a, self, tgt, decMulStr(a.DecCtx, power, "1.83"), gen, false, nowMS)
			if a.Finished() {
				s.emitCD(a, self, 10, false)
				return true
			}
			if tgt.Alive && !tgt.CCImmune(a, false, nowMS) {
				pos := ptFromInt(tgt.PrepareDisplacement(a, nowMS, false, false))
				pdest := aimedPoint(start, pos, geometry.Dist(start, pos)+168, true)
				tgt.SetMotion(a, pos, pdest, 504, 8, 1, nowMS)
				if tgt.Motion != nil {
					tgt.ForcedUntil.Set(tgt.Motion.End.AtMS)
					emitMoveScene(a, tgt, intPoint(tgt.Motion.Dest), 504, 1)
				}
			}
			applyBuffIDs(a, self, tgt, nowMS, 373404)
		}
		for _, orb := range orbs {
			ob := orb.Behavior.(*simaOrbBehavior)
			pos := orb.PositionAt(nowMS)
			endpoint := aimedPoint(start, pos, geometry.Dist(start, pos)+480, true)
			dur := orb.SetMotion(a, pos, endpoint, 960, 8, 1, nowMS)
			ob.pushing = true
			ob.pushToken++
			token := ob.pushToken
			ob.pushPrev.Set(nowMS)
			ob.pushFinish.Set(nowMS + dur)
			ob.pushPower = power
			ob.pushGen = gen
			ob.pushHits = nil
			applyBuffIDs(a, orb, orb, nowMS, 373403)
			if orb.Motion != nil {
				emitMoveScene(a, orb, intPoint(orb.Motion.Dest), 960, 1)
			}
			s.queueOrbPush(a, orb.ID, token, nowMS+min64(20, dur))
		}
	case 2:
		var orbs []*arena.TankActor
		for _, ac := range a.ActorsInOrder() {
			if ob, ok := ac.Behavior.(*simaOrbBehavior); ok && ac.Alive && ob.ownerID == self.ID {
				orbs = append(orbs, ac)
			}
		}
		cnt := s.orbCount
		tmpl := 373301
		if cnt > 0 {
			tmpl = 373310 + cnt*10
		}
		cast := &simayiVolley{
			targetID:   target.ID,
			targetGen:  target.Generation,
			power:      power,
			generation: gen,
			hits:       make(map[arena.ActorGenKey]*simayiMark),
		}
		emitSkillScene(a, self, tmpl, start, target.PositionAt(nowMS), target.ID)
		applyBuffIDs(a, self, target, nowMS, 373301, 373350)
		applyBuffIDs(a, self, self, nowMS, 373330)
		for idx := 0; idx < cnt; idx++ {
			a.Queue(nowMS+int64(idx*500), func(ar *arena.Arena, dueMS int64) {
				s.fireVolley(ar, ownerID, cast, nil, tmpl, dueMS)
			})
		}
		if cnt >= 2 {
			b := 373106
			if cnt == 3 {
				b = 373105
			}
			applyBuffIDs(a, self, self, nowMS, b)
		}
		if cnt == 3 {
			a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
				if cur, ok := ar.Actor(ownerID); ok && cur.Alive && cur.Generation == gen {
					applyBuffIDs(ar, cur, cur, dueMS, 373106)
				}
			})
		}
		s.setOrbs(a, self, 0, nowMS)
		for _, orb := range orbs {
			p := orb.PositionAt(nowMS)
			a.Queue(nowMS, func(ar *arena.Arena, dueMS int64) {
				s.fireVolley(ar, ownerID, cast, &p, 373310, dueMS)
			})
			orb.Behavior.(*simaOrbBehavior).despawn(a, orb, nowMS)
		}
	}
	s.emitCD(a, self, slot, false)
	return true
}

func (s *SimayiBehavior) fireVolley(a *arena.Arena, ownerID int, cast *simayiVolley, origin *geometry.Point, tmpl int, nowMS int64) {
	cur, ok1 := a.Actor(ownerID)
	tgt, ok2 := a.Actor(cast.targetID)
	if !ok1 || !cur.Alive || cur.Generation != cast.generation || !ok2 || !tgt.Alive || tgt.Generation != cast.targetGen {
		return
	}
	pos := cur.PositionAt(nowMS)
	if origin != nil {
		pos = *origin
	}
	cur.Shoot(a, tgt.PositionAt(nowMS), arena.ShootOptions{
		SkillTemplate: tmpl,
		School:        combatmath.SchoolEnergy,
		Raw:           pycompat.DecimalFromInt(0),
		Start:         &pos,
		Target:        tgt,
		ThroughWalls:  true,
		Context:       cast,
	}, nowMS)
}

func (s *SimayiBehavior) queueOrbPush(a *arena.Arena, orbID int, token uint64, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		orb, ok := ar.Actor(orbID)
		if !ok || !orb.Alive {
			return
		}
		ob, ok := orb.Behavior.(*simaOrbBehavior)
		if !ok || !ob.pushing || ob.pushToken != token {
			return
		}
		owner, ok2 := ar.Actor(ob.ownerID)
		if !ok2 {
			return
		}
		start := orb.PositionAt(ob.pushPrev.AtMS)
		end := orb.PositionAt(dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == owner.Camp || tgt.IsUntargetable(ar, dueMS) || hasGenKey(ob.pushHits, tgt.ID, tgt.Generation) {
				continue
			}
			if _, hit := arena.ActorContact(start, end, tgt, ob.pushPrev.AtMS, dueMS, 36.0); !hit {
				continue
			}
			ob.pushHits = append(ob.pushHits, arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation})
			pos := tgt.PositionAt(dueMS)
			s.hit(ar, owner, tgt, decMulStr(ar.DecCtx, ob.pushPower, "2.04"), ob.pushGen, false, dueMS)
			s.reduce(ar, owner, ob.pushGen, dueMS)
			applyBuffIDs(ar, owner, tgt, dueMS, 373421)
			s.newOrb(ar, owner, pos, ob.pushPower, ob.pushGen, dueMS)
		}
		if orb.Motion == nil || dueMS >= orb.Motion.End.AtMS || dueMS >= ob.pushFinish.AtMS {
			orb.Position = intPoint(end)
			orb.Motion = nil
			ob.pushing = false
			orb.RemoveBuffByTemplate(ar, 373403, dueMS)
			return
		}
		ob.pushPrev.Set(dueMS)
		s.queueOrbPush(ar, orbID, token, min64(dueMS+20, min64(orb.Motion.End.AtMS, ob.pushFinish.AtMS)))
	})
}

type simaOrbBehavior struct {
	arena.BaseBehavior
	owner      *SimayiBehavior
	ownerID    int
	srcGen     int
	power      *apd.Decimal
	end        arena.Deadline
	pushing    bool
	pushToken  uint64
	pushPrev   arena.Deadline
	pushFinish arena.Deadline
	pushPower  *apd.Decimal
	pushGen    int
	pushHits   []arena.ActorGenKey
}

func (o *simaOrbBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, _ int64) {
	self.NPCTemplateID = 373201
	a.RegisterDeadline(&o.end, &o.pushPrev, &o.pushFinish)
	for _, k := range self.Cooldowns.Keys() {
		self.Cooldowns.Delete(k)
	}
	hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
	maxHPCeil, _ := a.DecCtx.CeilInt64(self.MaxHP)
	a.EmitPacket(arena.EncodeSpawnObject(
		a.SceneID,
		uint32(self.ID),
		373201,
		int16(self.Position.X),
		int16(self.Position.Y),
		int32(hpCeil),
		uint8(self.Camp),
		int32(maxHPCeil),
		uint32(self.OwnerID),
	))
}

func (o *simaOrbBehavior) IsUntargetable(_ *arena.Arena, _ *arena.TankActor, _ int64) bool {
	return true
}

func (o *simaOrbBehavior) DamageImmune(_ *arena.Arena, _ *arena.TankActor, _ *arena.TankActor, _ arena.DamageOptions, _ int64) bool {
	return true
}

func (o *simaOrbBehavior) despawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if !self.Alive {
		return
	}
	self.Position = intPoint(self.PositionAt(nowMS))
	self.Motion = nil
	self.HP = pycompat.DecimalFromInt(0)
	self.Alive = false
	o.pushing = false
	for _, bk := range self.Buffs.Keys() {
		if b, ok := self.Buffs.Get(bk); ok {
			self.RemoveBuffByTemplate(a, b.TemplateID, nowMS)
		}
	}
	a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
}
