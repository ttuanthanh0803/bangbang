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

var foxSlots = map[int]int{0: 360100, 1: 360401, 2: 360701, 10: 360201}

type foxFireState struct {
	left       int
	counts     map[arena.ActorGenKey]int
	end        arena.Deadline
	generation int
}

type foxReady struct {
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

// FoxBehavior ports server/domain/actions/fox_actions.py (10000086).
type FoxBehavior struct {
	arena.BaseBehavior
	eCount          int
	spaceCount      int
	eNextCharge     arena.Deadline
	spaceNextCharge arena.Deadline
	ready           *foxReady
	foxfire         *foxFireState
	fireCount       int
}

func newFoxBehavior(_ *gamedata.Catalog) *FoxBehavior {
	return &FoxBehavior{eCount: 3, spaceCount: 3}
}

func (f *FoxBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	cnt := int8(-1)
	var nextCharge int64
	switch slot {
	case 1:
		cnt = int8(f.eCount)
		if f.eNextCharge.Active {
			nextCharge = f.eNextCharge.AtMS
		}
	case 2:
		cnt = int8(f.spaceCount)
		if f.spaceNextCharge.Active {
			nextCharge = f.spaceNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, foxSlots[slot], slot, cnt, self.CooldownEnd(slot), nextCharge, false)
}

func (f *FoxBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sid, ok := foxSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var nextCharge int64
	switch slot {
	case 1:
		cnt = int8(f.eCount)
		if f.eNextCharge.Active {
			nextCharge = f.eNextCharge.AtMS
		}
	case 2:
		cnt = int8(f.spaceCount)
		if f.spaceNextCharge.Active {
			nextCharge = f.spaceNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

func (f *FoxBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&f.eNextCharge, &f.spaceNextCharge)
	f.foxfire = nil
	f.fireCount = 0
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 360101, SourceID: self.ID}, nowMS)
}

func (f *FoxBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if f.ready != nil {
		return 0
	}
	return base
}

func (f *FoxBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return f.ready != nil
}

func (f *FoxBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if f.ready != nil {
		f.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 360701))
	}
	if !self.Alive {
		f.foxfire = nil
		f.fireCount = 0
	}
	self.SyncSpeed(a, nowMS)
}

func (f *FoxBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if f.ready != nil && self.SkillSealed(a, 2, nowMS) {
		f.Interrupt(a, self, "sealed", nowMS)
	}
	for _, pair := range []struct {
		slot   int
		count  *int
		charge *arena.Deadline
	}{{1, &f.eCount, &f.eNextCharge}, {2, &f.spaceCount, &f.spaceNextCharge}} {
		for pair.charge.Active && pair.charge.AtMS <= nowMS {
			*pair.count = min(3, *pair.count+1)
			if *pair.count < 3 {
				pair.charge.Set(pair.charge.AtMS + skillCooldown(a, 6000))
			} else {
				pair.charge.Clear()
			}
			f.emitCD(a, self, pair.slot)
		}
	}
}

func (f *FoxBehavior) fireVisual(a *arena.Arena, self *arena.TankActor, tmpl int, nowMS int64) {
	for t := 360102; t <= 360112; t++ {
		self.RemoveBuffByTemplate(a, t, nowMS)
	}
	if tmpl != 0 {
		applyBuffIDs(a, self, self, nowMS, tmpl)
	}
}

func (f *FoxBehavior) stackFire(a *arena.Arena, self *arena.TankActor, gen int, nowMS int64) {
	if !self.Alive || gen != self.Generation || f.foxfire != nil {
		return
	}
	if f.fireCount > 0 && !self.HasBuff(360101+f.fireCount, nowMS) {
		f.fireCount = 0
	}
	f.fireCount++
	f.fireVisual(a, self, 360101+f.fireCount, nowMS)
	if f.fireCount == 5 {
		ff := &foxFireState{left: 5, counts: make(map[arena.ActorGenKey]int), generation: self.Generation}
		ff.end.Set(nowMS + 10000)
		a.RegisterDeadline(&ff.end)
		f.foxfire = ff
		f.fireCount = 0
		f.queueFoxFire(a, self.ID, ff, nowMS+400)
	}
}

func (f *FoxBehavior) queueFoxFire(a *arena.Arena, ownerID int, ff *foxFireState, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || f.foxfire != ff || !cur.Alive || ff.generation != cur.Generation {
			return
		}
		if dueMS >= ff.end.AtMS {
			f.foxfire = nil
			f.fireVisual(ar, cur, 0, dueMS)
			return
		}
		start := cur.PositionAt(dueMS)
		var best *arena.TankActor
		bestD := math.Inf(1)
		for _, ac := range ar.ActorsInOrder() {
			if !ac.Alive || ac.Camp == cur.Camp || ac.IsUntargetable(ar, dueMS) || ac.IsNPC {
				continue
			}
			d := geometry.Dist(start, ac.PositionAt(dueMS))
			if d <= 480 && ar.TeamVisible(cur, ac, dueMS) {
				if d < bestD || (d == bestD && (best == nil || ac.ID < best.ID)) {
					bestD = d
					best = ac
				}
			}
		}
		if best != nil {
			power := cur.CombatStat(ar, "iEgAtk", dueMS)
			cur.Shoot(ar, best.PositionAt(dueMS), arena.ShootOptions{
				SkillTemplate: 360601,
				School:        combatmath.SchoolEnergy,
				Raw:           pycompat.DecimalFromInt(0),
				Start:         &start,
				Target:        best,
				Proc:          true,
				ThroughWalls:  true,
				Power:         power,
				Context:       ff,
			}, dueMS)
			ff.left--
			vis := 0
			if ff.left > 0 {
				vis = 360113 - ff.left
			}
			f.fireVisual(ar, cur, vis, dueMS)
		}
		if ff.left > 0 {
			f.queueFoxFire(ar, ownerID, ff, min64(dueMS+400, ff.end.AtMS))
		} else {
			f.foxfire = nil
		}
	})
}

func (f *FoxBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	switch proj.SkillTemplate {
	case 360201:
		applyBuffIDs(a, self, target, nowMS, 360202, 360203)
		f.stackFire(a, self, proj.SourceGeneration, nowMS)
	case 360601:
		ff, ok := proj.Context.(*foxFireState)
		if !ok {
			return
		}
		key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
		cnt := ff.counts[key]
		ff.counts[key] = cnt + 1
		raw := proj.Power
		for i := 0; i < cnt; i++ {
			raw = decMulStr(a.DecCtx, raw, "0.8")
		}
		dealSchoolDamage(a, self, target, raw, combatmath.SchoolEnergy, 360601, nowMS)
		if self.Alive && proj.SourceGeneration == self.Generation && !target.IsNPC {
			_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, proj.Power, "0.5"), self, nowMS)
		}
	}
}

func (f *FoxBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 360401 {
		return false
	}
	piercingStep(a, self, proj, nowMS, true, 84.0, func(target *arena.TankActor) {
		counts, _ := proj.Context.(map[arena.ActorGenKey]int)
		key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
		cnt := counts[key]
		exp := len(proj.HitsGen) - 1 + cnt
		raw := proj.Raw
		for i := 0; i < exp; i++ {
			raw = decMulStr(a.DecCtx, raw, "0.75")
		}
		counts[key] = cnt + 1
		dealSchoolDamage(a, self, target, raw, combatmath.SchoolEnergy, 360401, nowMS)
		if self.Alive && proj.SourceGeneration == self.Generation {
			if f.eNextCharge.Active {
				f.eNextCharge.Set(max64(nowMS, f.eNextCharge.AtMS-300))
				f.emitCD(a, self, 1)
			}
			f.stackFire(a, self, proj.SourceGeneration, nowMS)
		}
	})
	return true
}

func (f *FoxBehavior) blinkHit(a *arena.Arena, self *arena.TankActor, pos geometry.Point, power *apd.Decimal, gen int, nowMS int64) {
	for _, tgt := range areaEnemyTargets(a, self, pos, 168, nowMS) {
		repeat := tgt.HasBuff(360302, nowMS) && tgt.BuffSource(360302) == self.ID
		dealSchoolDamage(a, self, tgt, power, combatmath.SchoolEnergy, 360701, nowMS)
		applyBuffIDs(a, self, tgt, nowMS, 360302)
		if repeat {
			applyBuffIDs(a, self, tgt, nowMS, 360311)
		}
		f.stackFire(a, self, gen, nowMS)
	}
}

func (f *FoxBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := foxSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 1 || slot == 2) && (start == dest || !a.Map.Inside(dest)) {
		return false
	}
	if (slot == 1 && f.eCount == 0) || (slot == 2 && f.spaceCount == 0) {
		return false
	}
	var target *arena.TankActor
	if slot == 10 {
		target = findTargetActor(a, self, req.TargetID, 480, nowMS)
		if target == nil || !a.TeamVisible(self, target, nowMS) {
			return false
		}
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 1500, 2: 1500, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+skillCooldown(a, baseCD))
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 360100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
	case 10:
		self.Shoot(a, target.PositionAt(nowMS), arena.ShootOptions{
			SkillTemplate: 360201,
			School:        combatmath.SchoolEnergy,
			Raw:           decMulStr(a.DecCtx, power, "1.56"),
			Start:         &start,
			Target:        target,
			ThroughWalls:  true,
		}, nowMS)
	case 1:
		f.eCount--
		if !f.eNextCharge.Active {
			f.eNextCharge.Set(nowMS + skillCooldown(a, 6000))
		}
		counts := make(map[arena.ActorGenKey]int)
		theta := math.Atan2(dest.Y-start.Y, dest.X-start.X)
		for _, off := range []float64{-15, 0, 15} {
			rad := theta + off*(math.Pi/180.0)
			end := geometry.Point{
				X: start.X + float64(pycompat.Round(600*math.Cos(rad))),
				Y: start.Y + float64(pycompat.Round(600*math.Sin(rad))),
			}
			self.Shoot(a, end, arena.ShootOptions{
				SkillTemplate: 360401,
				School:        combatmath.SchoolEnergy,
				Raw:           decMulStr(a.DecCtx, power, "1.65"),
				Start:         &start,
				ThroughWalls:  true,
				Context:       counts,
			}, nowMS)
		}
	case 2:
		f.spaceCount--
		if !f.spaceNextCharge.Active {
			f.spaceNextCharge.Set(nowMS + skillCooldown(a, 6000))
		}
		blinkDest := clampDistDest(start, dest, 336)
		self.Position = intPoint(start)
		self.Motion = nil
		cast := &foxReady{dest: blinkDest, power: power, generation: self.Generation}
		f.ready = cast
		objID := a.AddObject(360303, self.Camp, self.ID, intPoint(start))
		a.Queue(nowMS+800, func(ar *arena.Arena, _ int64) { ar.RemoveObject(objID, false) })
		ownerID := self.ID
		a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || f.ready != cast || !cur.Alive {
				return
			}
			f.ready = nil
			curStart := cur.PositionAt(dueMS)
			finalDest := cur.BlinkDestination(ar, curStart, cast.dest, dueMS)
			cur.Position = finalDest
			cur.Motion = nil
			emitMoveScene(ar, cur, finalDest, 0, 5)
			emitSkillScene(ar, cur, 360701, curStart, ptFromInt(finalDest), 0)
			f.blinkHit(ar, cur, ptFromInt(finalDest), cast.power, cast.generation, dueMS)
			cur.SyncSpeed(ar, dueMS)
		})
		emitSkillReadyScene(a, self, 360701, start, blinkDest, 0)
		f.blinkHit(a, self, start, power, self.Generation, nowMS)
		self.SyncSpeed(a, nowMS)
	}
	f.emitCD(a, self, slot)
	return true
}
