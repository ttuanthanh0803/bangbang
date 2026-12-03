package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	pantherSlots    = map[int]int{0: 375100, 1: 375201, 2: 375301, 10: 375401}
	pantherOwnBuffs = []int{375202, 375211, 375220, 375404, 375405, 375406, 375407, 375302, 375305, 375306, 375313, 375321, 375330}
)

type pantherHeldTarget struct {
	targetID   int
	generation int
	motion     *arena.MotionState
}

type pantherCast struct {
	kind            string // "e", "r", "space"
	phase           string
	generation      int
	start           geometry.Point
	aim             geometry.Point
	power           *apd.Decimal
	begin           arena.Deadline
	previous        arena.Deadline
	targetID        int
	targetGen       int
	hits            []arena.ActorGenKey
	held            []pantherHeldTarget
	wasImmune       bool
	wasUntargetable bool
	resolving       bool
	final           bool
}

// PantherBehavior ports server/domain/actions/panther_actions.py (10000100).
type PantherBehavior struct {
	arena.BaseBehavior
	combo *pantherCast
}

func newPantherBehavior(_ *gamedata.Catalog) *PantherBehavior {
	return &PantherBehavior{}
}

func (p *PantherBehavior) HandlesSlot0Cast() bool {
	return true
}

func (p *PantherBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sk, ok := pantherSlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (p *PantherBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	p.combo = nil
	if self.Cooldowns != nil {
		for _, s := range []int{0, 1, 2, 10} {
			sk := pantherSlots[s]
			cs, ok := self.Cooldowns.Get(s)
			if !ok {
				self.Cooldowns.Set(s, &arena.CooldownSlot{Slot: s, SkillID: sk})
			} else if cs.SkillID == 0 {
				cs.SkillID = sk
			}
		}
	}
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 375101, SourceID: self.ID}, nowMS)
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 375102, SourceID: self.ID}, nowMS)
}

func (p *PantherBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return p.combo != nil
}

func (p *PantherBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if p.combo != nil {
		return 0
	}
	return base
}

func (p *PantherBehavior) CCImmune(_ *arena.Arena, _ *arena.TankActor, _ bool, _ int64) bool {
	return p.combo != nil && p.combo.kind == "space"
}

func (p *PantherBehavior) valid(self *arena.TankActor, c *pantherCast) bool {
	return p.combo == c && self.Alive && self.Generation == c.generation
}

func (p *PantherBehavior) enemiesInRadius(a *arena.Arena, self *arena.TankActor, pos geometry.Point, radius float64, nowMS int64) []*arena.TankActor {
	var out []*arena.TankActor
	for _, cand := range a.ActorsInOrder() {
		if cand.Alive && cand.Camp != self.Camp && !isNonTankActor(cand) && !cand.IsUntargetable(a, nowMS) &&
			geometry.Dist(pos, cand.PositionAt(nowMS)) <= radius && a.TeamVisible(self, cand, nowMS) {
			out = append(out, cand)
		}
	}
	return out
}

func (p *PantherBehavior) spawnTempObj(a *arena.Arena, self *arena.TankActor, tmpl int, pos geometry.IntPoint, durMS int64, destroyed bool, nowMS int64) {
	ident := a.AddObject(tmpl, self.Camp, self.ID, pos)
	a.Queue(nowMS+durMS, func(ar *arena.Arena, _ int64) {
		ar.RemoveObject(ident, destroyed)
	})
}

func (p *PantherBehavior) finish(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	cast := p.combo
	p.combo = nil
	if cast == nil {
		return
	}
	pos := intPoint(self.PositionAt(nowMS))
	self.Position = pos
	self.Motion = nil
	self.ForcedUntil.Set(nowMS)
	if cast.kind == "space" {
		self.UntargetableFlag = cast.wasUntargetable
		self.DamageImmuneFlag = cast.wasImmune
	}
	su := a.QueueSceneUpdate()
	su.Moves = append(su.Moves, arena.MoveEvent{
		Owner: uint32(self.ID), X: int16(pos.X), Y: int16(pos.Y), Speed: 0, Direction: 8, Kind: 5,
	})
	finished := a.Finished()
	for _, h := range cast.held {
		tgt, ok := a.Actor(h.targetID)
		if !ok {
			continue
		}
		if tgt.Generation == h.generation && (tgt.Motion == h.motion || (finished && tgt.Motion == nil)) {
			tPos := intPoint(tgt.PositionAt(nowMS))
			tgt.Position = tPos
			tgt.Motion = nil
			tgt.ForcedUntil.Set(nowMS)
			su.Moves = append(su.Moves, arena.MoveEvent{
				Owner: uint32(tgt.ID), X: int16(tPos.X), Y: int16(tPos.Y), Speed: 0, Direction: 8, Kind: 5,
			})
		}
	}
	for _, tmpl := range pantherOwnBuffs {
		for _, b := range self.Buffs.ValuesView() {
			if b.TemplateID == tmpl {
				self.RemoveBuff(a, b.InstID, nowMS)
				break
			}
		}
	}
	if !finished {
		self.SyncSpeed(a, nowMS)
	}
}

func (p *PantherBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	p.finish(a, self, nowMS)
}

func (p *PantherBehavior) startDashMotion(a *arena.Arena, self *arena.TankActor, cast *pantherCast, start, dest geometry.Point, speed float64, kind uint8, nowMS int64) {
	dur := self.SetMotion(a, start, dest, speed, 8, kind, nowMS)
	self.ForcedUntil.Set(nowMS + dur)
	cast.previous.Set(nowMS)
	mDest := intPoint(self.Motion.Dest)
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner: uint32(self.ID), X: int16(mDest.X), Y: int16(mDest.Y), Speed: roundToInt16(speed), Direction: 8, Kind: kind,
	})
	actorID := self.ID
	a.Queue(min64(nowMS+20, self.Motion.End.AtMS), func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(actorID)
		if !ok {
			return
		}
		p.dashStep(ar, cur, cast, dueMS)
	})
}

func (p *PantherBehavior) dashStep(a *arena.Arena, self *arena.TankActor, cast *pantherCast, nowMS int64) {
	if !p.valid(self, cast) {
		return
	}
	if self.Motion == nil {
		p.finish(a, self, nowMS)
		return
	}
	prevMS := cast.previous.AtMS
	start := self.PositionAt(prevMS)
	end := self.PositionAt(nowMS)
	actorID := self.ID

	if cast.phase == "e_first" || cast.phase == "e_second" {
		type hitPair struct {
			frac float64
			id   int
		}
		var contacts []hitPair
		for _, tgt := range a.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == self.Camp || tgt.IsUntargetable(a, nowMS) || hasGenKey(cast.hits, tgt.ID, tgt.Generation) {
				continue
			}
			if frac, hit := arena.ActorContact(start, end, tgt, prevMS, nowMS, geometry.TankContactRadius); hit {
				contacts = append(contacts, hitPair{frac: frac, id: tgt.ID})
			}
		}
		for i := 0; i < len(contacts); i++ {
			for j := i + 1; j < len(contacts); j++ {
				if contacts[j].frac < contacts[i].frac || (contacts[j].frac == contacts[i].frac && contacts[j].id < contacts[i].id) {
					contacts[i], contacts[j] = contacts[j], contacts[i]
				}
			}
		}
		for _, c := range contacts {
			tgt, ok := a.Actor(c.id)
			if !ok {
				continue
			}
			cast.hits = append(cast.hits, arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation})
			if cast.phase == "e_first" {
				impact := roundPoint(geometry.PointAt(start, end, c.frac))
				clipped := self.StopPositionAt(a, nowMS, impact, false)
				self.ForcedUntil.Set(nowMS)
				cast.phase = "e_wait"
				cast.targetID = tgt.ID
				cast.targetGen = tgt.Generation
				self.RemoveBuffByTemplate(a, 375202, nowMS)
				a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(clipped.X), int16(clipped.Y)))
				tPos := tgt.PositionAt(nowMS)
				su := a.QueueSceneUpdate()
				su.Moves = append(su.Moves, arena.MoveEvent{
					Owner: uint32(self.ID), X: int16(clipped.X), Y: int16(clipped.Y), Speed: 0, Direction: 8, Kind: 5,
				})
				su.Skills = append(su.Skills, arena.SkillEvent{
					Owner: uint32(self.ID), Target: uint32(tgt.ID), SkillID: 375210,
					SX: int16(impact.X), SY: int16(impact.Y), DX: int16(tPos.X), DY: int16(tPos.Y),
				})
				_, _ = self.Damage(a, tgt, decMulStr(a.DecCtx, cast.power, "1.25"), arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
				if a.Finished() {
					p.finish(a, self, nowMS)
					return
				}
				if !p.valid(self, cast) {
					return
				}
				self.ApplyBuff(a, arena.BuffSpec{TemplateID: 375211, SourceID: self.ID}, nowMS)
				a.Queue(nowMS+200, func(ar *arena.Arena, dueMS int64) {
					cur, ok1 := ar.Actor(actorID)
					if ok1 {
						p.eSecond(ar, cur, cast, dueMS)
					}
				})
				return
			}
			if !tgt.CCImmune(a, false, nowMS) {
				tgt.Behavior.Interrupt(a, tgt, "carry", nowMS)
				tStart := tgt.PositionAt(nowMS)
				tgt.SetMotion(a, tStart, self.Motion.Dest, 792, 8, 1, nowMS)
				tgt.ForcedUntil.Set(tgt.Motion.End.AtMS)
				cast.held = append(cast.held, pantherHeldTarget{
					targetID:   tgt.ID,
					generation: tgt.Generation,
					motion:     tgt.Motion,
				})
				tDest := intPoint(tgt.Motion.Dest)
				a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
					Owner: uint32(tgt.ID), X: int16(tDest.X), Y: int16(tDest.Y), Speed: 792, Direction: 8, Kind: 1,
				})
			}
			_, _ = self.Damage(a, tgt, decMulStr(a.DecCtx, cast.power, "1.65"), arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
			if a.Finished() {
				p.finish(a, self, nowMS)
				return
			}
			if !p.valid(self, cast) {
				return
			}
		}
	}

	if nowMS >= self.Motion.End.AtMS {
		if cast.phase == "r_jump" {
			pos := intPoint(self.PositionAt(nowMS))
			self.Position = pos
			self.Motion = nil
			self.ForcedUntil.Set(nowMS)
			cast.phase = "r_wait_bombs"
			a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner: uint32(self.ID), X: int16(pos.X), Y: int16(pos.Y), Speed: 0, Direction: 8, Kind: 5,
			})
			return
		}
		p.finish(a, self, nowMS)
		return
	}
	cast.previous.Set(nowMS)
	a.Queue(min64(nowMS+20, self.Motion.End.AtMS), func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(actorID)
		if ok {
			p.dashStep(ar, cur, cast, dueMS)
		}
	})
}

func (p *PantherBehavior) eSecond(a *arena.Arena, self *arena.TankActor, cast *pantherCast, nowMS int64) {
	if !p.valid(self, cast) {
		return
	}
	start := self.PositionAt(nowMS)
	tgt, ok := a.Actor(cast.targetID)
	if !ok || !tgt.Alive || tgt.Generation != cast.targetGen || tgt.IsUntargetable(a, nowMS) {
		cands := p.enemiesInRadius(a, self, start, 336.0, nowMS)
		if len(cands) == 0 {
			p.finish(a, self, nowMS)
			return
		}
		tgt = cands[0]
		bestD := geometry.Dist(start, tgt.PositionAt(nowMS))
		for _, cand := range cands[1:] {
			d := geometry.Dist(start, cand.PositionAt(nowMS))
			if d < bestD || (d == bestD && cand.ID < tgt.ID) {
				tgt = cand
				bestD = d
			}
		}
	}
	dirPt := tgt.PositionAt(nowMS)
	if dirPt == start {
		dirPt = cast.aim
	}
	dest := geometry.PointAt(start, dirPt, 240.0/math.Max(1.0, geometry.Dist(start, dirPt)))
	cast.phase = "e_second"
	cast.hits = nil
	cast.held = nil
	self.RemoveBuffByTemplate(a, 375211, nowMS)
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 375220, SourceID: self.ID}, nowMS)
	p.startDashMotion(a, self, cast, start, dest, 792, 3, nowMS)
}

func (p *PantherBehavior) rHit(a *arena.Arena, self, target *arena.TankActor, cast *pantherCast, nowMS int64) {
	if !p.valid(self, cast) {
		return
	}
	start := self.PositionAt(nowMS)
	pos := self.MoveDestination(a, start, target.PositionAt(nowMS), nowMS)
	self.Position = pos
	self.Motion = nil
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner: uint32(self.ID), X: int16(pos.X), Y: int16(pos.Y), Speed: 0, Direction: 8, Kind: 5,
	})
	_, _ = self.Damage(a, target, decMulStr(a.DecCtx, cast.power, "1.45"), arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
	if a.Finished() {
		p.finish(a, self, nowMS)
		return
	}
	if !p.valid(self, cast) {
		return
	}
	target.ApplyBuff(a, arena.BuffSpec{TemplateID: 375430, SourceID: self.ID}, nowMS)
	for _, tmpl := range []int{375404, 375405, 375407} {
		spec := arena.BuffSpec{TemplateID: tmpl, SourceID: self.ID}
		if tmpl == 375407 {
			spec.HasDuration = true
			spec.DurationMS = -1
		}
		self.ApplyBuff(a, spec, nowMS)
	}
	cast.phase = "r_jump"
	posPt := ptFromInt(self.Position)
	dx, dy := cast.start.X-posPt.X, cast.start.Y-posPt.Y
	dist := math.Max(1.0, math.Hypot(dx, dy))
	jumpTarget := geometry.Point{X: posPt.X + 336.0*dx/dist, Y: posPt.Y + 336.0*dy/dist}
	destInt := self.MoveDestination(a, posPt, jumpTarget, nowMS)
	destPt := ptFromInt(destInt)
	speed := float64(max64(1, pycompat.Round(geometry.Dist(posPt, destPt)*1000.0/700.0)))
	p.startDashMotion(a, self, cast, posPt, destPt, speed, 4, nowMS)
	actorID := self.ID
	a.Queue(nowMS+300, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(actorID)
		if ok && p.valid(cur, cast) {
			cur.ApplyBuff(ar, arena.BuffSpec{TemplateID: 375406, SourceID: cur.ID}, dueMS)
		}
	})
	a.Queue(nowMS+800, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(actorID)
		if ok && p.valid(cur, cast) {
			p.fireBombs(ar, cur, cast, dueMS)
		}
	})
}

func (p *PantherBehavior) fireBombs(a *arena.Arena, self *arena.TankActor, cast *pantherCast, nowMS int64) {
	if !p.valid(self, cast) {
		return
	}
	start := self.PositionAt(nowMS)
	dest := cast.aim
	if start == dest {
		dest = geometry.Point{X: start.X + 1, Y: start.Y}
	}
	angle := math.Atan2(dest.Y-start.Y, dest.X-start.X)
	dmg := decMulStr(a.DecCtx, cast.power, "1.94")
	for _, off := range []float64{-45, -22.5, 0, 22.5, 45} {
		rad := angle + off*math.Pi/180.0
		aim := roundPoint(geometry.Point{
			X: start.X + 336.0*math.Cos(rad),
			Y: start.Y + 336.0*math.Sin(rad),
		})
		self.Shoot(a, aim, arena.ShootOptions{
			SkillTemplate: 375420,
			School:        combatmath.SchoolPhysical,
			Start:         &start,
			Raw:           dmg,
			Power:         cast.power,
		}, nowMS)
	}
	p.finish(a, self, nowMS)
}

func (p *PantherBehavior) spaceFinal(a *arena.Arena, self *arena.TankActor, cast *pantherCast, nowMS int64) {
	if !p.valid(self, cast) || cast.final {
		return
	}
	cast.final = true
	center := self.PositionAt(nowMS)
	p.finish(a, self, nowMS)
	centerInt := intPoint(center)
	p.spawnTempObj(a, self, 375323, centerInt, 300, false, nowMS)
	p.spawnTempObj(a, self, 375326, centerInt, 100, true, nowMS)

	base := decMulStr(a.DecCtx, cast.power, "3.5")
	for _, target := range a.ActorsInOrder() {
		if !target.Alive || target.Camp == self.Camp || geometry.Dist(center, target.PositionAt(nowMS)) > 144.0 {
			continue
		}
		missing := decSub(a.DecCtx, target.MaxHP, target.HP)
		raw := decAdd(a.DecCtx, base, decMulStr(a.DecCtx, missing, "0.15"))
		_, _ = self.Damage(a, target, raw, arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
		if a.Finished() {
			return
		}
		if target.Alive && !target.CCImmune(a, false, nowMS) {
			target.Behavior.Interrupt(a, target, "knockback", nowMS)
			tPos := target.PositionAt(nowMS)
			aim := tPos
			if aim == center {
				aim = cast.aim
			}
			if aim == center {
				aim = geometry.Point{X: center.X + 1, Y: center.Y}
			}
			dx, dy := aim.X-center.X, aim.Y-center.Y
			length := math.Hypot(dx, dy)
			kbDest := geometry.Point{X: tPos.X + 144.0*dx/length, Y: tPos.Y + 144.0*dy/length}
			dur := target.SetMotion(a, tPos, kbDest, 720, 8, 1, nowMS)
			target.ForcedUntil.Set(nowMS + dur)
			mDest := intPoint(target.Motion.Dest)
			a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner: uint32(target.ID), X: int16(mDest.X), Y: int16(mDest.Y), Speed: 720, Direction: 8, Kind: 1,
			})
		}
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: 375309, SourceID: self.ID}, nowMS)
	}
}

func (p *PantherBehavior) spaceHit(a *arena.Arena, self *arena.TankActor, cast *pantherCast, index int, nowMS int64) {
	if !p.valid(self, cast) {
		return
	}
	center := self.PositionAt(nowMS)
	tgt, ok := a.Actor(cast.targetID)
	if index > 0 || !ok || !tgt.Alive || tgt.Generation != cast.targetGen {
		cands := p.enemiesInRadius(a, self, center, 408.0, nowMS)
		if len(cands) == 0 {
			p.spaceFinal(a, self, cast, nowMS)
			return
		}
		tgt = cands[a.RNG.Intn(len(cands))]
	}
	if tgt.IsUntargetable(a, nowMS) {
		p.spaceFinal(a, self, cast, nowMS)
		return
	}
	pos := tgt.PositionAt(nowMS)
	landed := self.BlinkDestination(a, center, pos, nowMS)
	self.Position = landed
	self.Motion = nil
	cast.targetID = tgt.ID
	cast.targetGen = tgt.Generation
	cast.resolving = true
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner: uint32(self.ID), X: int16(landed.X), Y: int16(landed.Y), Speed: 0, Direction: 8, Kind: 5,
	})
	if index == 0 {
		self.RemoveBuffByTemplate(a, 375302, nowMS)
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 375305, SourceID: self.ID}, nowMS)
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 375306, SourceID: self.ID, HasDuration: true, DurationMS: 3800}, nowMS)
	} else {
		self.Shoot(a, pos, arena.ShootOptions{
			SkillTemplate: 375310,
			School:        combatmath.SchoolPhysical,
			Start:         &center,
			Target:        tgt,
			Raw:           pycompat.DecimalFromInt(0),
		}, nowMS)
	}
	markID := 375312
	if index == 0 {
		markID = 375304
	}
	tgt.ApplyBuff(a, arena.BuffSpec{TemplateID: markID, SourceID: self.ID}, nowMS)
	dmg := decMulStr(a.DecCtx, cast.power, "2.22")
	for _, victim := range a.ActorsInOrder() {
		if victim.Alive && victim.Camp != self.Camp && geometry.Dist(pos, victim.PositionAt(nowMS)) <= 72.0 {
			_, _ = self.Damage(a, victim, dmg, arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
			victim.ApplyBuff(a, arena.BuffSpec{TemplateID: 375309, SourceID: self.ID}, nowMS)
		}
	}
	cast.resolving = false
	if p.valid(self, cast) && len(p.enemiesInRadius(a, self, pos, 408.0, nowMS)) == 0 {
		p.spaceFinal(a, self, cast, nowMS)
	}
}

func (p *PantherBehavior) OnTargetDeath(a *arena.Arena, self, victim *arena.TankActor, nowMS int64) {
	if p.combo != nil && p.combo.kind == "space" && !p.combo.resolving &&
		victim.ID == p.combo.targetID && len(p.enemiesInRadius(a, self, self.PositionAt(nowMS), 408.0, nowMS)) == 0 {
		p.spaceFinal(a, self, p.combo, nowMS)
	}
}

func (p *PantherBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 375100 {
		return false
	}
	if proj.SkillTemplate == 375310 {
		if nowMS >= proj.Finish.AtMS {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		actorID := self.ID
		a.Queue(proj.Finish.AtMS, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(actorID)
			if ok {
				cur.FlightStep(ar, proj, dueMS)
			}
		})
		return true
	}
	if proj.SkillTemplate == 375401 {
		cast, _ := proj.Context.(*pantherCast)
		tgt, ok := a.Actor(proj.TargetID)
		if cast == nil || !p.valid(self, cast) || !ok || !tgt.Alive || tgt.IsUntargetable(a, nowMS) || tgt.Generation != proj.TargetGeneration {
			if cast != nil && p.combo == cast {
				p.finish(a, self, nowMS)
			}
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		prevMS := proj.Previous.AtMS
		start := proj.Pos
		dest := tgt.PositionAt(nowMS)
		dist := geometry.Dist(start, dest)
		frac := math.Min(1.0, proj.Speed*float64(nowMS-prevMS)/1000.0/math.Max(1.0, dist))
		end := geometry.PointAt(start, dest, frac)
		if dest != proj.End {
			a.EmitPacket(arena.EncodeRetarget(proj.ID, roundToInt16(start.X), roundToInt16(start.Y), roundToInt16(dest.X), roundToInt16(dest.Y)))
			proj.End = dest
		}
		proj.Pos = end
		if _, hit := geometry.CircleContact(start, end, tgt.PositionAt(prevMS), dest, geometry.TankContactRadius); hit {
			if self.ProjectileBlockedInArena(a, tgt, proj.Basic, nowMS) {
				p.finish(a, self, nowMS)
			} else {
				p.rHit(a, self, tgt, cast, nowMS)
			}
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		if nowMS >= proj.Finish.AtMS {
			p.finish(a, self, nowMS)
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		proj.Previous.Set(nowMS)
		actorID := self.ID
		a.Queue(min64(nowMS+20, proj.Finish.AtMS), func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(actorID)
			if ok {
				cur.FlightStep(ar, proj, dueMS)
			}
		})
		return true
	}

	// Bomb flight (375420): explode on contact, wall, or max range in 96px AoE.
	prevMS := proj.Previous.AtMS
	beginMS := proj.Begin.AtMS
	finishMS := proj.Finish.AtMS
	denom := float64(max64(1, finishMS-beginMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(prevMS-beginMS)/denom)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-beginMS)/denom))

	var bestTgt *arena.TankActor
	bestHit := 2.0
	for _, cand := range a.ActorsInOrder() {
		if !cand.Alive || cand.Camp == self.Camp {
			continue
		}
		if frac, hit := arena.ActorContact(start, end, cand, prevMS, nowMS, geometry.TankContactRadius); hit {
			if bestTgt == nil || frac < bestHit || (frac == bestHit && cand.ID < bestTgt.ID) {
				bestTgt = cand
				bestHit = frac
			}
		}
	}
	wallFrac, hasWall := a.Map.WallContact(start, end, 0, nil, true)
	atTarget := bestTgt != nil && (!hasWall || bestHit < wallFrac)
	if atTarget && self.ProjectileBlockedInArena(a, bestTgt, proj.Basic, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	if atTarget || hasWall || nowMS >= finishMS {
		impactFrac := 1.0
		if atTarget {
			impactFrac = bestHit
		} else if hasWall {
			impactFrac = wallFrac
		}
		pos := roundPoint(geometry.PointAt(start, end, impactFrac))
		p.spawnTempObj(a, self, 375420, intPoint(pos), 100, false, nowMS)
		for _, victim := range a.ActorsInOrder() {
			if victim.Alive && victim.Camp != self.Camp && geometry.Dist(pos, victim.PositionAt(nowMS)) <= 96.0 {
				_, _ = self.Damage(a, victim, proj.Raw, arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
				victim.ApplyBuff(a, arena.BuffSpec{TemplateID: 375421, SourceID: self.ID}, nowMS)
			}
		}
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		return true
	}
	proj.Previous.Set(nowMS)
	actorID := self.ID
	a.Queue(min64(nowMS+20, finishMS), func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(actorID)
		if ok {
			cur.FlightStep(ar, proj, dueMS)
		}
	})
	return true
}

func (p *PantherBehavior) HandleInput(a *arena.Arena, self *arena.TankActor, msgID uint16, payload []byte, nowMS int64) bool {
	if msgID != protocol.MsgCBattleAim {
		return false
	}
	if len(payload) == 8 && p.combo != nil && p.combo.kind == "r" && self.Alive {
		in, err := arena.DecodeAimInput(payload)
		if err == nil && in.SceneID == a.SceneID {
			pt := geometry.Point{X: float64(in.X), Y: float64(in.Y)}
			if pt != self.PositionAt(nowMS) {
				p.combo.aim = pt
			}
		}
	}
	return true
}

func (p *PantherBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	skillID, ok := pantherSlots[req.Slot]
	if !ok {
		return false
	}
	if self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, req.Slot, nowMS) || self.CooldownEnd(req.Slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	var target *arena.TankActor
	if req.Slot == 2 || req.Slot == 10 {
		t, ok := a.Actor(req.TargetID)
		maxR := 408.0
		if req.Slot == 2 {
			maxR = 240.0
		}
		if !ok || !t.Alive || t.Camp == self.Camp || t.IsUntargetable(a, nowMS) ||
			geometry.Dist(start, t.PositionAt(nowMS)) > maxR || !a.TeamVisible(self, t, nowMS) {
			return false
		}
		target = t
	} else if !a.Map.Inside(dest) || start == dest {
		return false
	}

	power := self.CombatStat(a, "iAttack", nowMS)
	var cdBase int64
	switch req.Slot {
	case 0:
		cdBase = self.FireIntervalMS(a, nowMS)
	case 1:
		cdBase = 8000
	case 2:
		cdBase = 25000
	case 10:
		cdBase = 6000
	}
	self.SetCooldown(req.Slot, skillID, nowMS+self.SkillCooldown(a, cdBase, req.Slot))
	if a.ActiveCaster != self {
		emitCooldownSlot(a, self, skillID, req.Slot, -1, self.CooldownEnd(req.Slot), 0, false)
	}

	if req.Slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 375100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Start:         &start,
			Raw:           power,
			Power:         power,
		}, nowMS)
		return true
	}

	body := start
	if req.Slot == 1 {
		cur := intPoint(self.PositionAt(nowMS))
		if bodyInt := self.PrepareDisplacement(a, nowMS, false, false); bodyInt != cur {
			body = ptFromInt(bodyInt)
		}
	}
	kindName := map[int]string{1: "e", 2: "space", 10: "r"}[req.Slot]
	cast := &pantherCast{
		kind:       kindName,
		generation: self.Generation,
		start:      start,
		aim:        dest,
		power:      power,
	}
	cast.begin.Set(nowMS)
	a.RegisterDeadline(&cast.begin, &cast.previous)
	p.combo = cast
	self.Position = intPoint(body)
	self.Motion = nil

	switch req.Slot {
	case 1:
		cast.phase = "e_first"
		dashDest := geometry.PointAt(start, dest, 408.0/geometry.Dist(start, dest))
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 375202, SourceID: self.ID}, nowMS)
		p.startDashMotion(a, self, cast, body, dashDest, 840, 3, nowMS)
	case 10:
		cast.phase = "r_flight"
		tPos := target.PositionAt(nowMS)
		self.Shoot(a, tPos, arena.ShootOptions{
			SkillTemplate: 375401,
			School:        combatmath.SchoolPhysical,
			Start:         &start,
			Target:        target,
			Raw:           pycompat.DecimalFromInt(0),
			Power:         power,
			ThroughWalls:  true,
			Context:       cast,
		}, nowMS)
	case 2:
		cast.targetID = target.ID
		cast.targetGen = target.Generation
		cast.wasImmune = self.DamageImmuneFlag
		cast.wasUntargetable = self.UntargetableFlag
		self.DamageImmuneFlag = true
		self.UntargetableFlag = true
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 375302, SourceID: self.ID}, nowMS)
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: 375308, SourceID: self.ID}, nowMS)
		p.spawnTempObj(a, self, 375307, intPoint(start), 700, false, nowMS)
		actorID := self.ID
		for i := 0; i < 6; i++ {
			idx := i
			a.Queue(nowMS+600+int64(i)*500, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(actorID)
				if ok {
					p.spaceHit(ar, cur, cast, idx, dueMS)
				}
			})
		}
		a.Queue(nowMS+3800, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(actorID)
			if ok && p.valid(cur, cast) {
				cur.ApplyBuff(ar, arena.BuffSpec{TemplateID: 375313, SourceID: cur.ID}, dueMS)
			}
		})
		a.Queue(nowMS+4400, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(actorID)
			if ok {
				p.spaceFinal(ar, cur, cast, dueMS)
			}
		})
	}
	self.SyncSpeed(a, nowMS)
	return true
}

func hasGenKey(list []arena.ActorGenKey, id, gen int) bool {
	for _, item := range list {
		if item.ID == id && item.Generation == gen {
			return true
		}
	}
	return false
}

func roundToInt16(v float64) int16 {
	r := pycompat.Round(v)
	if r < math.MinInt16 {
		return math.MinInt16
	}
	if r > math.MaxInt16 {
		return math.MaxInt16
	}
	return int16(r)
}
