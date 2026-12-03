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

var spongeSlots = map[int]int{0: 319100, 1: 319201, 2: 319301}

type spongeSoap struct {
	id       uint32
	pos      geometry.Point
	previous arena.Deadline
	end      arena.Deadline
}

// SpongeBehavior ports server/domain/actions/sponge_actions.py (10000045).
type SpongeBehavior struct {
	arena.BaseBehavior
	soaps map[uint32]*spongeSoap
}

func newSpongeBehavior(_ *gamedata.Catalog) *SpongeBehavior {
	return &SpongeBehavior{soaps: make(map[uint32]*spongeSoap)}
}

func (s *SpongeBehavior) HandlesSlot0Cast() bool { return true }

func (s *SpongeBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if sid, ok := spongeSlots[slot]; ok {
		pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
		return &pkt
	}
	return nil
}

func (s *SpongeBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	self.Cooldowns.Delete(10)
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 319101, SourceID: self.ID}, nowMS)
}

func (s *SpongeBehavior) lob(a *arena.Arena, self *arena.TankActor, tmpl int, start, dest geometry.Point, power *apd.Decimal, nowMS int64) {
	ident := a.NewObjectID(2)
	dest = roundPoint(dest)
	factor := 1.0
	if tmpl != 319102 && self.HasBuff(10400233, nowMS) {
		factor = 1.15
	}
	speed := math.Max(1, float64(pycompat.Round(geometry.Dist(start, dest)*factor)))
	proj := &arena.FlightProjectile{
		ID:               ident,
		Kind:             "bullet",
		OwnerID:          self.ID,
		SkillTemplate:    tmpl,
		School:           combatmath.SchoolEnergy,
		Start:            start,
		End:              dest,
		Pos:              start,
		Speed:            speed,
		Power:            power,
		SourceGeneration: self.Generation,
	}
	proj.Begin.Set(nowMS)
	proj.Previous.Set(nowMS)
	proj.Finish.Set(nowMS + pycompat.Round(1000.0/factor))
	a.RegisterProjectile(proj)
	ownerID := self.ID
	a.Queue(nowMS+20, func(ar *arena.Arena, dueMS int64) {
		if owner, ok := ar.Actor(ownerID); ok {
			owner.FlightStep(ar, proj, dueMS)
		} else {
			ar.UnregisterProjectile(proj.ID)
		}
	})
	emitFireScene(a, ident, self, start, dest, int16(speed), tmpl)
}

func (s *SpongeBehavior) passive(a *arena.Arena, self *arena.TankActor, gen int, nowMS int64) {
	if (self.TankID != 0 && self.TankID != 10000045) || !self.Alive || self.Generation != gen {
		return
	}
	start := self.PositionAt(nowMS)
	var candidates []geometry.Point
	for _, radius := range []float64{72, 120, 168} {
		for idx := 0; idx < 16; idx++ {
			ang := 2 * math.Pi * float64(idx) / 16.0
			pos := geometry.Point{
				X: float64(pycompat.Round(start.X + radius*math.Cos(ang))),
				Y: float64(pycompat.Round(start.Y + radius*math.Sin(ang))),
			}
			clamped := a.Map.ClampTankPosition(pos)
			if clamped == intPoint(pos) {
				if _, hit := a.Map.WallContact(pos, pos, 0, nil, false); !hit {
					candidates = append(candidates, pos)
				}
			}
		}
	}
	if len(candidates) == 0 {
		return
	}
	_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, "0.1"), self, nowMS)
	choice := candidates[a.RNG.Intn(len(candidates))]
	s.lob(a, self, 319102, start, choice, pycompat.MustDecimal("0"), nowMS)
}

func (s *SpongeBehavior) area(a *arena.Arena, self *arena.TankActor, center geometry.Point, radius float64, raw *apd.Decimal, buff, gen int, nowMS int64) {
	lost := false
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || geometry.Dist(center, tgt.PositionAt(nowMS)) > radius {
			continue
		}
		out := dealSchoolDamage(a, self, tgt, raw, combatmath.SchoolEnergy, 0, nowMS)
		applyBuffIDs(a, self, tgt, nowMS, buff)
		if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
			lost = true
		}
	}
	if lost {
		s.passive(a, self, gen, nowMS)
	}
}

func (s *SpongeBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 319100 {
		return false
	}
	prevMS := proj.Previous.AtMS
	beginMS := proj.Begin.AtMS
	finishMS := proj.Finish.AtMS
	denom := float64(max64(1, finishMS-beginMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(prevMS-beginMS)/denom)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-beginMS)/denom))
	if a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	stepMS := nowMS
	waterBlocked := false
	if water := a.WaterWallRects(nowMS); len(water) > 0 {
		if wf, ok := geometry.RectContact(start, end, water, 0); ok {
			waterBlocked = true
			stepMS = max64(prevMS, min64(finishMS-1, prevMS+int64(math.Floor(float64(nowMS-prevMS)*wf))))
			end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(stepMS-beginMS)/denom))
		}
	}
	proj.Pos = end
	if proj.SkillTemplate == 319201 {
		for _, target := range a.ActorsInOrder() {
			if target.Alive && target.Camp != self.Camp && self.ProjectileBlockedInArena(a, target, proj.Basic, stepMS) {
				if _, hit := arena.ActorContact(start, end, target, prevMS, stepMS, geometry.TankContactRadius); hit {
					a.UnregisterProjectile(proj.ID)
					a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
					return true
				}
			}
		}
	}
	if waterBlocked {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	if nowMS < finishMS {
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
	a.UnregisterProjectile(proj.ID)
	a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
	if proj.SkillTemplate == 319201 {
		s.area(a, self, proj.End, 96, decMulStr(a.DecCtx, proj.Power, "1.7"), 319211, proj.SourceGeneration, nowMS)
		return true
	}
	ident := a.AddObject(319102, self.Camp, self.ID, intPoint(proj.End))
	soap := &spongeSoap{id: ident, pos: proj.End}
	soap.previous.Set(nowMS)
	soap.end.Set(nowMS + 8000)
	a.RegisterDeadline(&soap.previous, &soap.end)
	s.soaps[ident] = soap
	ownerID := self.ID
	a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
		s.checkSoap(ar, ownerID, soap, dueMS)
	})
	return true
}

func (s *SpongeBehavior) checkSoap(a *arena.Arena, ownerID int, soap *spongeSoap, nowMS int64) {
	if s.soaps[soap.id] != soap {
		return
	}
	var bestTgt *arena.TankActor
	bestFrac := math.Inf(1)
	for _, ac := range a.ActorsInOrder() {
		if !ac.Alive || ac.IsUntargetable(a, nowMS) {
			continue
		}
		if f, ok := geometry.CircleContact(ac.PositionAt(soap.previous.AtMS), ac.PositionAt(nowMS), soap.pos, soap.pos, 36); ok {
			if bestTgt == nil || f < bestFrac || (f == bestFrac && ac.ID < bestTgt.ID) {
				bestFrac = f
				bestTgt = ac
			}
		}
	}
	if bestTgt != nil || soap.end.Due(nowMS) {
		delete(s.soaps, soap.id)
		a.RemoveObject(soap.id, bestTgt != nil)
		if bestTgt != nil {
			if owner, ok := a.Actor(ownerID); ok && owner != nil {
				if bestTgt.Camp == owner.Camp {
					_, _ = bestTgt.RestoreHP(a, decMulStr(a.DecCtx, bestTgt.MaxHP, "0.1"), owner, nowMS)
				} else {
					applyBuffIDs(a, owner, bestTgt, nowMS, 319104)
				}
			}
		}
		return
	}
	soap.previous.Set(nowMS)
	a.Queue(min64(nowMS+50, soap.end.AtMS), func(ar *arena.Arena, dueMS int64) {
		s.checkSoap(ar, ownerID, soap, dueMS)
	})
}

func (s *SpongeBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := spongeSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot != 2 && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	if slot == 1 && geometry.Dist(start, dest) > 360 {
		dest = clampDistDest(start, dest, 360)
	}
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 20000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	power := self.CombatStat(a, "iEgAtk", nowMS)
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 319100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
			Power:         power,
		}, nowMS)
	case 1:
		s.lob(a, self, 319201, start, dest, power, nowMS)
	case 2:
		emitSkillScene(a, self, 319301, start, start, self.ID)
		s.area(a, self, start, 288, decMulStr(a.DecCtx, power, "3.8"), 319311, self.Generation, nowMS)
	}
	return true
}
