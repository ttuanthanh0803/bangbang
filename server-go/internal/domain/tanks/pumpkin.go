package tanks

import (
	"math"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var pumpkinSlots = map[int]int{0: 327100, 1: 327201, 2: 327301, 10: 327401}

type pumpkinReadyCast struct {
	skill int
	dest  geometry.Point
	power *apd.Decimal
	stats gamedata.Row
}

type pumpkinVolleyState struct {
	power      *apd.Decimal
	generation int
}

type pumpkinPushState struct {
	targetID  int
	targetGen int
	previous  arena.Deadline
	motion    *arena.MotionState
	wall      bool
}

// PumpkinBehavior ports server/domain/actions/pumpkin_actions.py (10000052).
type PumpkinBehavior struct {
	arena.BaseBehavior
	cat *gamedata.Catalog

	eCount      int
	eNextCharge arena.Deadline
	ready       *pumpkinReadyCast
	volley      *pumpkinVolleyState
}

func newPumpkinBehavior(cat *gamedata.Catalog) *PumpkinBehavior {
	return &PumpkinBehavior{
		cat:    cat,
		eCount: 2,
	}
}

func (p *PumpkinBehavior) HandlesSlot0Cast() bool {
	return true
}

func (p *PumpkinBehavior) IsReady() bool {
	return p.ready != nil
}

func (p *PumpkinBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sk, ok := pumpkinSlots[slot]
	if !ok {
		return nil
	}
	count := int8(-1)
	var nextCharge int64
	if slot == 1 {
		count = int8(p.eCount)
		if p.eNextCharge.Active {
			nextCharge = p.eNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), count, uint64(max64(0, self.CooldownEnd(slot))), uint64(max64(0, nextCharge)), uint32(self.ID))
	return &pkt
}

func (p *PumpkinBehavior) syncECharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, s := range [4]int{0, 1, 2, 10} {
		sk := pumpkinSlots[s]
		cs, ok := self.Cooldowns.Get(s)
		if !ok {
			cs = &arena.CooldownSlot{Slot: s, SkillID: sk}
			self.Cooldowns.Set(s, cs)
		} else if cs.SkillID == 0 {
			cs.SkillID = sk
		}
	}
	cs, ok := self.Cooldowns.Get(1)
	if !ok {
		return
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Available = p.eCount
	if p.eNextCharge.Active {
		cs.NextCharge.Set(p.eNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (p *PumpkinBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&p.eNextCharge)
	p.ready = nil
	p.volley = nil
	p.syncECharge(self)
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 327102, SourceID: self.ID}, nowMS)
}

func (p *PumpkinBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return p.ready != nil
}

func (p *PumpkinBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if p.ready != nil {
		return 0
	}
	return base
}

func (p *PumpkinBehavior) OnDeath(_ *arena.Arena, _ *arena.TankActor, _ *arena.TankActor, _ int64) {
	p.ready = nil
}

func (p *PumpkinBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if a.ActiveCaster == self && a.CurrentSlot == slot {
		return
	}
	count := int8(-1)
	var nextCharge int64
	if slot == 1 {
		count = int8(p.eCount)
		if p.eNextCharge.Active {
			nextCharge = p.eNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, pumpkinSlots[slot], slot, count, self.CooldownEnd(slot), nextCharge, false)
}

func (p *PumpkinBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if p.ready != nil {
		p.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 327301))
	}
	if !self.Alive && p.volley != nil {
		p.volley = nil
		self.SetCooldown(10, 327401, nowMS+self.SkillCooldown(a, 10000, 10))
		p.emitCD(a, self, 10)
	}
	self.SyncSpeed(a, nowMS)
}

func (p *PumpkinBehavior) OnControl(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if p.ready == nil || buff == nil {
		return
	}
	if buff.EffectType == 30 || buff.EffectType == 35 || buff.EffectType == 66 {
		p.Interrupt(a, self, "cc", nowMS)
	}
}

func (p *PumpkinBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for p.eNextCharge.Active && p.eNextCharge.AtMS <= nowMS {
		p.eCount = min(2, p.eCount+1)
		if p.eCount < 2 {
			p.eNextCharge.Set(p.eNextCharge.AtMS + self.SkillCooldown(a, 8000, -1))
		} else {
			p.eNextCharge.Clear()
		}
		p.syncECharge(self)
		p.emitCD(a, self, 1)
	}
}

func (p *PumpkinBehavior) summonStats(a *arena.Arena, self *arena.TankActor, nowMS int64) gamedata.Row {
	stats := make(gamedata.Row, len(self.Stats)+4)
	for k, v := range self.Stats {
		stats[k] = v
	}
	for _, k := range []string{"iAttack", "iEgAtk", "iArmor", "iEgArmor", "iCentesis", "iEgCtsis"} {
		stats[k] = pycompat.FormatString(self.CombatStat(a, k, nowMS))
	}
	stats["iHp"] = pycompat.FormatString(decMulStr(a.DecCtx, self.MaxHP, "0.5"))
	stats["iSpeed"] = "150"
	stats["iFireInterv"] = "1500"
	stats["nFireRange"] = "96"
	return stats
}

func (p *PumpkinBehavior) OnTargetDeath(a *arena.Arena, self, victim *arena.TankActor, nowMS int64) {
	if self == nil || victim == nil || !self.Alive || victim.Camp == self.Camp ||
		victim.IsNPC || victim.IsSummon || victim.IsMapObject || victim.IsBase || victim.NPCTemplateID != 0 {
		return
	}
	minOwner := self.ID
	for _, cand := range a.ActorsInOrder() {
		if cand.Alive && cand.Camp == self.Camp && cand.TankID == 10000052 &&
			!cand.IsNPC && !cand.IsSummon && cand.NPCTemplateID == 0 && cand.ID < minOwner {
			minOwner = cand.ID
		}
	}
	if self.ID != minOwner {
		return
	}
	pos := victim.PositionAt(nowMS)
	stats := p.summonStats(a, self, nowMS)
	gen := self.Generation
	ownerID := self.ID
	a.Queue(nowMS, func(ar *arena.Arena, dueMS int64) {
		owner, ok := ar.Actor(ownerID)
		if !ok {
			return
		}
		p.spawnGhost(ar, owner, pos, stats, gen, dueMS)
	})
}

func (p *PumpkinBehavior) spawnGhost(a *arena.Arena, owner *arena.TankActor, pos geometry.Point, stats gamedata.Row, _ int, nowMS int64) {
	landed := owner.BlinkDestination(a, owner.PositionAt(nowMS), pos, nowMS)
	hpDec := decMulStr(a.DecCtx, owner.MaxHP, "0.5")
	if stats != nil {
		if v, ok := stats["iHp"]; ok && v != "" {
			if parsed, err := pycompat.ParseDecimal(v); err == nil {
				hpDec = parsed
			}
		}
	}
	ghostBeh := &PumpkinGhostBehavior{
		stats: stats,
		hpDec: hpDec,
	}
	_, _ = a.SpawnSummon(owner, arena.SummonConfig{
		TankID:   10000052,
		Level:    owner.TankLevel,
		Camp:     owner.Camp,
		Position: landed,
		IsNPC:    true,
		Behavior: ghostBeh,
		Name:     "Hồn Bí Ngô",
	}, nowMS)
}

func (p *PumpkinBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	switch proj.SkillTemplate {
	case 327100:
		return false
	case 327201:
		denom := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
		start := geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/denom)
		end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/denom))
		if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		if water := a.WaterWallRects(nowMS); len(water) > 0 {
			if _, okW := geometry.RectContact(start, end, water, 0); okW {
				a.UnregisterProjectile(proj.ID)
				a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
				return true
			}
		}
		if nowMS < proj.Finish.AtMS {
			proj.Previous.Set(nowMS)
			ownerID := self.ID
			a.Queue(min64(nowMS+20, proj.Finish.AtMS), func(ar *arena.Arena, dueMS int64) {
				if cur, ok := ar.Actor(ownerID); ok {
					cur.FlightStep(ar, proj, dueMS)
				}
			})
			return true
		}
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		endInt := intPoint(proj.End)
		objID := a.AddObject(327201, self.Camp, self.ID, endInt)
		var trapEnd arena.Deadline
		trapEnd.Set(nowMS + 45000)
		a.RegisterDeadline(&trapEnd)
		ownerID := self.ID
		var pollFn func(ar *arena.Arena, dueMS int64)
		pollFn = func(ar *arena.Arena, dueMS int64) {
			if dueMS >= trapEnd.AtMS {
				ar.RemoveObject(objID, false)
				return
			}
			var candidates []*arena.TankActor
			for _, cand := range ar.ActorsInOrder() {
				if cand.Alive && !cand.IsUntargetable(ar, dueMS) && geometry.Dist(proj.End, cand.PositionAt(dueMS)) <= 96.0 {
					candidates = append(candidates, cand)
				}
			}
			if len(candidates) == 0 {
				ar.Queue(min64(dueMS+50, trapEnd.AtMS), pollFn)
				return
			}
			best := candidates[0]
			bestDist := geometry.Dist(proj.End, best.PositionAt(dueMS))
			for _, c := range candidates[1:] {
				d := geometry.Dist(proj.End, c.PositionAt(dueMS))
				if d < bestDist || (d == bestDist && c.ID < best.ID) {
					best = c
					bestDist = d
				}
			}
			ar.RemoveObject(objID, true)
			owner, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			if best.Camp == owner.Camp {
				_, _ = best.RestoreHP(ar, decMulStr(ar.DecCtx, proj.Power, "1.27"), owner, dueMS)
				best.ApplyBuff(ar, arena.BuffSpec{TemplateID: 327222, SourceID: owner.ID}, dueMS)
				return
			}
			_, _ = owner.Damage(ar, best, decMulStr(ar.DecCtx, proj.Power, "2.15"), arena.DamageOptions{
				School:           combatmath.SchoolEnergy,
				SourceGeneration: proj.SourceGeneration,
				HasSourceGen:     true,
			}, dueMS)
			if ar.Finished() || !best.Alive || best.CCImmune(ar, false, dueMS) {
				return
			}
			tPos := best.PositionAt(dueMS)
			dir := tPos
			if tPos == proj.End {
				dir = geometry.Point{X: tPos.X + 1, Y: tPos.Y}
			}
			dest := aimedPoint(proj.End, dir, geometry.Dist(proj.End, tPos)+240.0, true)
			body := best.PrepareDisplacement(ar, dueMS, false, false)
			bodyPt := ptFromInt(body)
			clipped := best.MoveDestination(ar, bodyPt, dest, dueMS)
			clippedPt := ptFromInt(clipped)
			if wallFrac, hit := ar.Map.WallContact(bodyPt, clippedPt, geometry.TankMoveHalf, nil, false); hit {
				clippedPt = roundPoint(geometry.PointAt(bodyPt, clippedPt, math.Max(0, wallFrac-0.001)))
			}
			dur := best.SetMotion(ar, bodyPt, clippedPt, 480, 8, 1, dueMS)
			best.ForcedUntil.Set(dueMS + dur)
			best.ApplyBuff(ar, arena.BuffSpec{TemplateID: 327214, SourceID: owner.ID}, dueMS)
			ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner: uint32(best.ID), X: int16(best.Motion.Dest.X), Y: int16(best.Motion.Dest.Y), Speed: 480, Direction: 8, Kind: 1,
			})
			push := &pumpkinPushState{
				targetID:  best.ID,
				targetGen: best.Generation,
				motion:    best.Motion,
				wall:      geometry.Dist(bodyPt, best.Motion.Dest) < 239.5,
			}
			push.previous.Set(dueMS)
			ar.RegisterDeadline(&push.previous)
			ar.Queue(dueMS+20, func(ar2 *arena.Arena, stepMS int64) {
				p.pushStep(ar2, ownerID, push, stepMS)
			})
		}
		a.Queue(nowMS, pollFn)
		return true

	case 327411:
		target, ok := a.Actor(proj.TargetID)
		if !ok || !target.Alive || target.Generation != proj.TargetGeneration {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		start := proj.Pos
		dest := target.PositionAt(nowMS)
		dist := geometry.Dist(start, dest)
		frac := math.Min(1.0, proj.Speed*float64(nowMS-proj.Previous.AtMS)/1000.0/math.Max(1.0, dist))
		end := geometry.PointAt(start, dest, frac)
		if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		stepMS := nowMS
		waterBlocked := false
		if water := a.WaterWallRects(nowMS); len(water) > 0 {
			if wh, okW := geometry.RectContact(start, end, water, 0); okW {
				waterBlocked = true
				stepMS = max64(proj.Previous.AtMS, min64(proj.Finish.AtMS-1, proj.Previous.AtMS+int64(math.Floor(float64(nowMS-proj.Previous.AtMS)*wh))))
				dest = target.PositionAt(stepMS)
				dist = geometry.Dist(start, dest)
				frac = math.Min(1.0, proj.Speed*float64(stepMS-proj.Previous.AtMS)/1000.0/math.Max(1.0, dist))
				end = geometry.PointAt(start, dest, frac)
			}
		}
		if dest != proj.End {
			sR := roundPoint(start)
			dR := roundPoint(dest)
			a.EmitPacket(arena.EncodeRetarget(proj.ID, int16(sR.X), int16(sR.Y), int16(dR.X), int16(dR.Y)))
			proj.End = dest
		}
		if _, hit := geometry.CircleContact(start, end, target.PositionAt(proj.Previous.AtMS), dest, geometry.TankContactRadius); hit {
			a.UnregisterProjectile(proj.ID)
			if self.ProjectileBlockedInArena(a, target, false, stepMS) {
				a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
				return true
			}
			_, _ = self.Damage(a, target, proj.Raw, arena.DamageOptions{
				School:           combatmath.SchoolEnergy,
				SourceGeneration: proj.SourceGeneration,
				HasSourceGen:     true,
			}, stepMS)
			if self.Alive && self.Generation == proj.SourceGeneration {
				missing := decSub(a.DecCtx, self.MaxHP, self.HP)
				_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, missing, "0.05"), self, stepMS)
			}
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			return true
		}
		if waterBlocked || stepMS >= proj.Finish.AtMS {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		proj.Pos = end
		proj.Previous.Set(stepMS)
		ownerID := self.ID
		a.Queue(min64(stepMS+20, proj.Finish.AtMS), func(ar *arena.Arena, dueMS int64) {
			if cur, ok2 := ar.Actor(ownerID); ok2 {
				cur.FlightStep(ar, proj, dueMS)
			}
		})
		return true

	default:
		// 327301 portal orb
		denom := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
		start := geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/denom)
		end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/denom))
		if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		stepMS := nowMS
		hasWater := false
		if water := a.WaterWallRects(nowMS); len(water) > 0 {
			if wf, ok := geometry.RectContact(start, end, water, 0); ok {
				hasWater = true
				stepMS = max64(proj.Previous.AtMS, min64(proj.Finish.AtMS-1, proj.Previous.AtMS+int64(math.Floor(float64(nowMS-proj.Previous.AtMS)*wf))))
				end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(stepMS-proj.Begin.AtMS)/denom))
			}
		}
		var best *arena.TankActor
		bestFrac := 2.0
		for _, cand := range a.ActorsInOrder() {
			if !cand.Alive || cand.Camp == self.Camp || cand.IsUntargetable(a, stepMS) {
				continue
			}
			if h, ok := arena.ActorContact(start, end, cand, proj.Previous.AtMS, stepMS, geometry.TankContactRadius); ok {
				if best == nil || h < bestFrac || (h == bestFrac && cand.ID < best.ID) {
					best = cand
					bestFrac = h
				}
			}
		}
		if best == nil && hasWater {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		if best != nil && self.ProjectileBlockedInArena(a, best, false, stepMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		if best != nil || stepMS >= proj.Finish.AtMS {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			frac := 1.0
			if best != nil {
				frac = bestFrac
			}
			hitPos := roundPoint(geometry.PointAt(start, end, frac))
			p.portalExplosion(a, self, proj, hitPos, stepMS)
			return true
		}
		proj.Previous.Set(stepMS)
		ownerID := self.ID
		a.Queue(min64(stepMS+20, proj.Finish.AtMS), func(ar *arena.Arena, dueMS int64) {
			if cur, ok2 := ar.Actor(ownerID); ok2 {
				cur.FlightStep(ar, proj, dueMS)
			}
		})
		return true
	}
}

func (p *PumpkinBehavior) pushStep(a *arena.Arena, ownerID int, push *pumpkinPushState, nowMS int64) {
	owner, ok1 := a.Actor(ownerID)
	tgt, ok2 := a.Actor(push.targetID)
	if !ok1 || !ok2 || !tgt.Alive || tgt.Generation != push.targetGen {
		return
	}
	if tgt.Motion != push.motion {
		return
	}
	prevMS := push.previous.AtMS
	start, end := tgt.PositionAt(prevMS), tgt.PositionAt(nowMS)
	var hitOther *arena.TankActor
	bestH := 2.0
	for _, cand := range a.ActorsInOrder() {
		if cand.ID == tgt.ID || !cand.Alive || cand.IsUntargetable(a, nowMS) {
			continue
		}
		if h, ok := arena.ActorContact(start, end, cand, prevMS, nowMS, geometry.TankContactRadius); ok {
			if hitOther == nil || h < bestH || (h == bestH && cand.ID < hitOther.ID) {
				hitOther = cand
				bestH = h
			}
		}
	}
	if hitOther != nil {
		tgt.Position = tgt.MoveDestination(a, start, geometry.PointAt(start, end, bestH), nowMS)
		tgt.Motion = nil
		tgt.ForcedUntil.Set(nowMS)
		a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
			Owner: uint32(tgt.ID), X: int16(tgt.Position.X), Y: int16(tgt.Position.Y), Speed: 0, Direction: 8, Kind: 5,
		})
		tgt.ApplyBuff(a, arena.BuffSpec{TemplateID: 327231, SourceID: owner.ID}, nowMS)
		hitOther.ApplyBuff(a, arena.BuffSpec{TemplateID: 327232, SourceID: owner.ID}, nowMS)
		return
	}
	if tgt.Motion == nil || nowMS >= tgt.Motion.End.AtMS {
		if push.wall || (tgt.Motion != nil && tgt.Motion != push.motion) {
			tgt.ApplyBuff(a, arena.BuffSpec{TemplateID: 327231, SourceID: owner.ID}, nowMS)
		}
		return
	}
	push.previous.Set(nowMS)
	a.Queue(min64(nowMS+20, tgt.Motion.End.AtMS), func(ar *arena.Arena, dueMS int64) {
		p.pushStep(ar, ownerID, push, dueMS)
	})
}

func (p *PumpkinBehavior) portalExplosion(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, pos geometry.Point, nowMS int64) {
	distance := math.Min(960.0, geometry.Dist(proj.Start, pos))
	distDec := pycompat.MustDecimal(strconv.FormatFloat(distance, 'f', -1, 64))
	scaled := pycompat.DecimalFromInt(0)
	_ = a.DecCtx.Mul(scaled, pycompat.MustDecimal("6.66"), distDec)
	_ = a.DecCtx.Quo(scaled, scaled, pycompat.DecimalFromInt(960))
	mult := decAdd(a.DecCtx, pycompat.MustDecimal("1.11"), scaled)
	raw := decMul(a.DecCtx, proj.Power, mult)
	for _, target := range a.ActorsInOrder() {
		if target.Alive && target.Camp != self.Camp && target.IsAreaTargetable(a, nowMS) &&
			geometry.Dist(pos, target.PositionAt(nowMS)) <= 192.0 {
			_, _ = self.Damage(a, target, raw, arena.DamageOptions{
				School:           combatmath.SchoolEnergy,
				SourceGeneration: proj.SourceGeneration,
				HasSourceGen:     true,
			}, nowMS)
			target.ApplyBuff(a, arena.BuffSpec{TemplateID: 327302, SourceID: self.ID}, nowMS)
		}
	}
	stats, _ := proj.Context.(gamedata.Row)
	posInt := intPoint(pos)
	portalObj := a.AddObject(327303, self.Camp, self.ID, posInt)
	ownerID := self.ID
	var stepPortal func(index int) func(*arena.Arena, int64)
	stepPortal = func(index int) func(*arena.Arena, int64) {
		return func(ar *arena.Arena, dueMS int64) {
			if owner, ok := ar.Actor(ownerID); ok {
				p.spawnGhost(ar, owner, pos, stats, proj.SourceGeneration, dueMS)
			}
			if index < 6 {
				ar.Queue(dueMS+1000, stepPortal(index+1))
			} else {
				ar.RemoveObject(portalObj, false)
			}
		}
	}
	a.Queue(nowMS+1000, stepPortal(1))
}

func (p *PumpkinBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	skillID, ok := pumpkinSlots[req.Slot]
	if !ok {
		return false
	}
	if !self.Alive || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, req.Slot, nowMS) || self.CooldownEnd(req.Slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if ((req.Slot == 0 || req.Slot == 2) && start == dest) ||
		(req.Slot == 1 && (p.eCount == 0 || geometry.Dist(start, dest) > 480.0)) ||
		(req.Slot == 10 && p.volley != nil) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	var cdMS int64
	switch req.Slot {
	case 0:
		cdMS = self.FireIntervalMS(a, nowMS)
	case 1:
		cdMS = 4000
	case 2:
		cdMS = self.SkillCooldown(a, 30000, 2)
	case 10:
		cdMS = 5000 + self.SkillCooldown(a, 10000, 10)
	}
	self.SetCooldown(req.Slot, skillID, nowMS+cdMS)

	switch req.Slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 327100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Start:         &start,
			Raw:           power,
		}, nowMS)
		p.emitCD(a, self, 0)
	case 1:
		p.eCount--
		if !p.eNextCharge.Active {
			p.eNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
		}
		p.syncECharge(self)
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 327201,
			School:        combatmath.SchoolEnergy,
			Start:         &start,
			Raw:           pycompat.DecimalFromInt(0),
			Power:         power,
			ThroughWalls:  true,
			FixedDest:     true,
		}, nowMS)
		p.emitCD(a, self, 1)
	case 2:
		cast := &pumpkinReadyCast{
			skill: 327301,
			dest:  dest,
			power: power,
			stats: p.summonStats(a, self, nowMS),
		}
		p.ready = cast
		self.PrepareDisplacement(a, nowMS, false, false)
		curPos := self.PositionAt(nowMS)
		self.Position = intPoint(curPos)
		self.Motion = nil
		ownerID := self.ID
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			cur, ok2 := ar.Actor(ownerID)
			if !ok2 || !cur.Alive || p.ready != cast {
				return
			}
			p.ready = nil
			curStart := cur.PositionAt(dueMS)
			cur.Shoot(ar, cast.dest, arena.ShootOptions{
				SkillTemplate: 327301,
				School:        combatmath.SchoolEnergy,
				Start:         &curStart,
				Raw:           pycompat.DecimalFromInt(0),
				Power:         cast.power,
				ThroughWalls:  true,
				Context:       cast.stats,
			}, dueMS)
			cur.SyncSpeed(ar, dueMS)
		})
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), SkillID: 327301,
			SX: int16(start.X), SY: int16(start.Y), DX: int16(dest.X), DY: int16(dest.Y), Ready: 1,
		})
		p.emitCD(a, self, 2)
		self.SyncSpeed(a, nowMS)
	case 10:
		volley := &pumpkinVolleyState{power: power, generation: self.Generation}
		p.volley = volley
		ownerID := self.ID
		var stepVolley func(index int) func(*arena.Arena, int64)
		stepVolley = func(index int) func(*arena.Arena, int64) {
			return func(ar *arena.Arena, dueMS int64) {
				cur, ok2 := ar.Actor(ownerID)
				if !ok2 || p.volley != volley || !cur.Alive {
					return
				}
				cPos := cur.PositionAt(dueMS)
				var best *arena.TankActor
				bestDist := math.Inf(1)
				for _, cand := range ar.ActorsInOrder() {
					if !cand.Alive || cand.Camp == cur.Camp || isNonTankActor(cand) || cand.IsUntargetable(ar, dueMS) {
						continue
					}
					d := geometry.Dist(cPos, cand.PositionAt(dueMS))
					if d <= 600.0 && ar.TeamVisible(cur, cand, dueMS) {
						if best == nil || d < bestDist || (d == bestDist && cand.ID < best.ID) {
							best = cand
							bestDist = d
						}
					}
				}
				if best != nil {
					cur.Shoot(ar, best.PositionAt(dueMS), arena.ShootOptions{
						SkillTemplate: 327411,
						School:        combatmath.SchoolEnergy,
						Start:         &cPos,
						Raw:           decMulStr(ar.DecCtx, volley.power, "0.65"),
						Target:        best,
						ThroughWalls:  true,
					}, dueMS)
				}
				if index < 10 {
					ar.Queue(dueMS+500, stepVolley(index+1))
				} else {
					p.volley = nil
					cur.SetCooldown(10, 327401, dueMS+cur.SkillCooldown(ar, 10000, 10))
					cur.RemoveBuffByTemplate(ar, 327401, dueMS)
					cur.RemoveBuffByTemplate(ar, 327402, dueMS)
					p.emitCD(ar, cur, 10)
				}
			}
		}
		a.Queue(nowMS+500, stepVolley(1))
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 327401, SourceID: self.ID}, nowMS)
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 327402, SourceID: self.ID}, nowMS)
		p.emitCD(a, self, 10)
	}
	return true
}

// PumpkinGhostBehavior implements NPC 20001 summoned by Pumpkin passive & portal.
type PumpkinGhostBehavior struct {
	arena.BaseBehavior
	selfID         int
	stats          gamedata.Row
	hpDec          *apd.Decimal
	passiveReadyAt arena.Deadline
}

// TauntMobile marks PumpkinGhost as pullable by Wolf's Space taunt (taunt_mobile = True).
func (g *PumpkinGhostBehavior) TauntMobile() bool {
	return true
}

func pumpkinGhostObservable(ar *arena.Arena, observer, cand *arena.TankActor, nowMS int64) bool {
	if cand == nil || !cand.Alive || cand.Camp == observer.Camp || cand.IsUntargetable(ar, nowMS) {
		return false
	}
	if cand.IsMapObject && !cand.IsMapTurret && !cand.IsBase {
		return false
	}
	types := cand.BuffTypes(ar, nowMS)
	if _, inv := types[26]; inv {
		if _, rev := types[32]; !rev {
			return false
		}
	}
	pos := observer.PositionAt(nowMS)
	cPos := cand.PositionAt(nowMS)
	maxR := 960.0
	if ar.MapID == 40 {
		maxR = 600.0
	}
	if geometry.Dist(pos, cPos) > maxR {
		return false
	}
	if (ar.MapID == 1 || ar.MapID == 40) && !arena.VisibleFrom(ar, observer, cand, nowMS) {
		return false
	}
	var exclude []geometry.Rect
	if cand.IsMapObject {
		if mr, ok := cand.Behavior.(arena.MapActorRect); ok {
			if rect, hasRect := mr.CollisionRect(); hasRect {
				exclude = []geometry.Rect{rect}
			}
		}
	}
	_, blocked := ar.Map.WallContact(pos, cPos, 0, exclude, false)
	return !blocked
}

// TauntAttack fires a homing melee attack (327112) at target within 96px (used by ghost AI and Wolf taunt).
func (g *PumpkinGhostBehavior) TauntAttack(a *arena.Arena, target *arena.TankActor, nowMS int64) {
	self, ok := a.Actor(g.selfID)
	if !ok || target == nil || !self.Alive || !target.Alive || target.IsUntargetable(a, nowMS) ||
		self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, 0, nowMS) ||
		(g.passiveReadyAt.Active && nowMS < g.passiveReadyAt.AtMS) {
		return
	}
	pos := self.PositionAt(nowMS)
	dest := target.PositionAt(nowMS)
	if geometry.Dist(pos, dest) > 96.0 {
		return
	}
	g.passiveReadyAt.Set(nowMS + self.FireIntervalMS(a, nowMS))
	self.Shoot(a, dest, arena.ShootOptions{
		SkillTemplate: 327112,
		School:        combatmath.SchoolEnergy,
		Start:         &pos,
		Raw:           decMulStr(a.DecCtx, self.CombatStat(a, "iEgAtk", nowMS), "0.5"),
		Target:        target,
		ThroughWalls:  true,
	}, nowMS)
}

func (g *PumpkinGhostBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	g.selfID = self.ID
	a.RegisterDeadline(&g.passiveReadyAt)
	if g.stats != nil {
		self.Stats = g.stats
		self.MaxHP = cloneDec(g.hpDec)
		self.HP = cloneDec(g.hpDec)
		self.LastSpeed = 150
		self.LastInterval = 1500
	}
	spawnPos := intPoint(self.PositionAt(nowMS))
	hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
	maxHPCeil, _ := a.DecCtx.CeilInt64(self.MaxHP)
	a.EmitPacket(arena.EncodeSpawnObject(
		a.SceneID,
		uint32(self.ID),
		20001,
		int16(spawnPos.X),
		int16(spawnPos.Y),
		int32(hpCeil),
		uint8(self.Camp),
		int32(maxHPCeil),
		uint32(self.OwnerID),
	))
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 327122, SourceID: self.ID}, nowMS)
	id := self.ID
	var decayFn func(idx int) func(*arena.Arena, int64)
	decayFn = func(idx int) func(*arena.Arena, int64) {
		return func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(id)
			if !ok || !cur.Alive {
				return
			}
			nextHP := pycompat.DecimalFromInt(0)
			if idx < 120 {
				step := decMulStr(ar.DecCtx, cur.MaxHP, "0.125")
				rem := decSub(ar.DecCtx, cur.HP, step)
				if rem.Sign() > 0 {
					nextHP = rem
				}
			}
			cur.CommitHP(ar, nextHP, cur, false, dueMS)
			if cur.Alive {
				ar.Queue(dueMS+1000, decayFn(idx+1))
			}
		}
	}
	a.Queue(nowMS+1000, decayFn(1))
	var aiFn func(*arena.Arena, int64)
	aiFn = func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(id)
		if !ok || !cur.Alive {
			return
		}
		ar.Queue(dueMS+100, aiFn)
		if cur.Blocked(ar, "attack", dueMS) {
			return
		}
		pos := cur.PositionAt(dueMS)
		var best *arena.TankActor
		bestDist := math.Inf(1)
		for _, cand := range ar.ActorsInOrder() {
			if !cand.Alive || cand.Camp == cur.Camp || cand.IsUntargetable(ar, dueMS) {
				continue
			}
			if !pumpkinGhostObservable(ar, cur, cand, dueMS) && !ar.TeamVisible(cur, cand, dueMS) {
				continue
			}
			d := geometry.Dist(pos, cand.PositionAt(dueMS))
			if best == nil || d < bestDist || (d == bestDist && cand.ID < best.ID) {
				best = cand
				bestDist = d
			}
		}
		if best == nil {
			return
		}
		dest := best.PositionAt(dueMS)
		spd := cur.Speed(ar, dueMS)
		if bestDist > 96.0 {
			if !cur.Blocked(ar, "move", dueMS) && spd > 0 {
				cur.SetMotion(ar, pos, aimedPoint(pos, dest, math.Max(0, bestDist-90.0), false), spd, 8, 3, dueMS)
				ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
					Owner:     uint32(cur.ID),
					X:         int16(cur.Motion.Dest.X),
					Y:         int16(cur.Motion.Dest.Y),
					Speed:     int16(pycompat.Round(spd)),
					Direction: 8,
					Kind:      3,
				})
			}
		} else {
			if cur.Motion != nil && (!cur.ForcedUntil.Active || dueMS >= cur.ForcedUntil.AtMS) {
				cur.Position = intPoint(pos)
				cur.Motion = nil
				ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
					Owner: uint32(cur.ID), X: int16(cur.Position.X), Y: int16(cur.Position.Y), Speed: 0, Direction: 8, Kind: 5,
				})
			}
			g.TauntAttack(ar, best, dueMS)
		}
	}
	a.Queue(nowMS+100, aiFn)
}

func (g *PumpkinGhostBehavior) CommitHP(a *arena.Arena, self *arena.TankActor, beforeHP, nextHP *apd.Decimal, _ *arena.TankActor, nowMS int64) {
	if beforeHP.Sign() > 0 && nextHP.IsZero() {
		pos := self.PositionAt(nowMS)
		power := self.CombatStat(a, "iEgAtk", nowMS)
		a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
		a.Queue(nowMS, func(ar *arena.Arena, dueMS int64) {
			if ar.Finished() {
				return
			}
			posInt := intPoint(pos)
			ar.QueueSceneUpdate().Skills = append(ar.QueueSceneUpdate().Skills, arena.SkillEvent{
				Owner: uint32(self.ID), SkillID: 327121,
				SX: int16(posInt.X), SY: int16(posInt.Y), DX: int16(posInt.X), DY: int16(posInt.Y),
			})
			raw := decMulStr(ar.DecCtx, power, "1.5")
			for _, tgt := range ar.ActorsInOrder() {
				if tgt.Alive && tgt.Camp != self.Camp && tgt.IsAreaTargetable(ar, dueMS) && geometry.Dist(pos, tgt.PositionAt(dueMS)) <= 168.0 {
					_, _ = self.Damage(ar, tgt, raw, arena.DamageOptions{School: combatmath.SchoolEnergy}, dueMS)
				}
			}
		})
	}
}

func (g *PumpkinGhostBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 327112 {
		return false
	}
	target, ok := a.Actor(proj.TargetID)
	if ok && target.Alive && target.Generation == proj.TargetGeneration {
		start := proj.Pos
		dest := target.PositionAt(nowMS)
		dist := geometry.Dist(start, dest)
		frac := math.Min(1.0, proj.Speed*float64(nowMS-proj.Previous.AtMS)/1000.0/math.Max(1.0, dist))
		end := geometry.PointAt(start, dest, frac)
		if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		if water := a.WaterWallRects(nowMS); len(water) > 0 {
			if _, okW := geometry.RectContact(start, end, water, 0); okW {
				a.UnregisterProjectile(proj.ID)
				a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
				return true
			}
		}
	}
	if nowMS < proj.Finish.AtMS {
		proj.Previous.Set(nowMS)
		ownerID := self.ID
		a.Queue(proj.Finish.AtMS, func(ar *arena.Arena, dueMS int64) {
			if cur, ok := ar.Actor(ownerID); ok {
				cur.FlightStep(ar, proj, dueMS)
			}
		})
		return true
	}
	a.UnregisterProjectile(proj.ID)
	a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
	if ok && target.Alive && target.Generation == proj.TargetGeneration && !self.ProjectileBlockedInArena(a, target, false, nowMS) {
		_, _ = self.Damage(a, target, proj.Raw, arena.DamageOptions{School: combatmath.SchoolEnergy}, nowMS)
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: 327113, SourceID: self.ID}, nowMS)
	}
	return true
}

func cloneDec(d *apd.Decimal) *apd.Decimal {
	if d == nil {
		return pycompat.DecimalFromInt(0)
	}
	var out apd.Decimal
	out.Set(d)
	return &out
}
