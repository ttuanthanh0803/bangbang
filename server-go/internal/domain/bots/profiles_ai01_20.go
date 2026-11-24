package bots

import (
	"math"
	"sort"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

// ---------------------------------------------------------------------------
// Shared Geometric & State Helpers (bot_ai01..20)
// ---------------------------------------------------------------------------

func aiPointAt(a, b geometry.Point, t float64) geometry.Point {
	return geometry.Point{
		X: a.X + (b.X-a.X)*t,
		Y: a.Y + (b.Y-a.Y)*t,
	}
}

func aiRoundPoint(p geometry.Point) geometry.Point {
	return geometry.Point{
		X: float64(pycompat.Round(p.X)),
		Y: float64(pycompat.Round(p.Y)),
	}
}

func aiAimInRange(actor *arena.TankActor, dest geometry.Point, radius float64, nowMS int64) geometry.Point {
	pos := actor.PositionAt(nowMS)
	dist := geometry.Dist(pos, dest)
	t := math.Min(1, (radius-8)/math.Max(1, dist))
	return aiRoundPoint(aiPointAt(pos, dest, t))
}

func aiAimed(start, dest geometry.Point, length float64, fixed bool) geometry.Point {
	dist := geometry.Dist(start, dest)
	if dist < 1e-6 {
		return start
	}
	if !fixed && dist <= length {
		return dest
	}
	return aiPointAt(start, dest, length/dist)
}

func aiInCone(target, origin, dest geometry.Point, radius, halfDeg float64) bool {
	dist := geometry.Dist(origin, target)
	if dist > radius {
		return false
	}
	if dist < 1e-6 {
		return true
	}
	aimDx, aimDy := dest.X-origin.X, dest.Y-origin.Y
	aimLen := math.Hypot(aimDx, aimDy)
	if aimLen < 1e-6 {
		return false
	}
	tDx, tDy := (target.X-origin.X)/dist, (target.Y-origin.Y)/dist
	dot := (tDx*aimDx + tDy*aimDy) / aimLen
	return dot >= math.Cos(halfDeg*math.Pi/180.0)-1e-9
}

func aiInStrip(target, origin, dest geometry.Point, length, halfWidth float64) bool {
	aimDx, aimDy := dest.X-origin.X, dest.Y-origin.Y
	aimLen := math.Hypot(aimDx, aimDy)
	if aimLen < 1e-6 {
		return geometry.Dist(origin, target) <= halfWidth
	}
	ux, uy := aimDx/aimLen, aimDy/aimLen
	rx, ry := target.X-origin.X, target.Y-origin.Y
	along := rx*ux + ry*uy
	perp := math.Abs(rx*(-uy) + ry*ux)
	return along >= -halfWidth && along <= length && perp <= halfWidth
}

func aiDashPoint(a *arena.Arena, actor *arena.TankActor, direction geometry.Point, length float64, nowMS int64) (geometry.Point, bool) {
	pos := actor.PositionAt(nowMS)
	dist := geometry.Dist(pos, direction)
	if dist < 1 {
		return geometry.Point{}, false
	}
	endInt := actor.MoveDestination(a, pos, aiPointAt(pos, direction, length/dist), nowMS)
	end := ptF(endInt)
	if geometry.Dist(pos, end) >= 96 {
		return end, true
	}
	return geometry.Point{}, false
}

func aiFriends(a *arena.Arena, actor *arena.TankActor, nowMS int64, radius float64) []*arena.TankActor {
	if a == nil || actor == nil {
		return nil
	}
	pos := actor.PositionAt(nowMS)
	var out []*arena.TankActor
	for _, cand := range a.ActorsInOrder() {
		if !cand.Alive || cand.Camp != actor.Camp || cand.NPCTemplateID != 0 || cand.IsUntargetable(a, nowMS) {
			continue
		}
		if geometry.Dist(pos, cand.PositionAt(nowMS)) <= radius {
			out = append(out, cand)
		}
	}
	return out
}

func aiThreats(pos geometry.Point, seen []ContactSample, radius float64) int {
	count := 0
	for _, s := range seen {
		if !s.Barrier && geometry.Dist(pos, s.Pos) <= radius {
			count++
		}
	}
	return count
}

func aiNear(pos geometry.Point, seen []ContactSample, radius float64) int {
	return aiThreats(pos, seen, radius)
}

func aiControlled(a *arena.Arena, actor *arena.TankActor, nowMS int64) bool {
	if actor == nil {
		return false
	}
	types := actor.BuffTypes(a, nowMS)
	for _, bt := range []int{30, 35, 36, 62, 66} {
		if _, ok := types[bt]; ok {
			return true
		}
	}
	return false
}

func hasBuffType(types map[int]struct{}, bts ...int) bool {
	for _, bt := range bts {
		if _, ok := types[bt]; ok {
			return true
		}
	}
	return false
}

func aiIncoming(actor *arena.TankActor, brain *Brain, nowMS int64) bool {
	if actor == nil || brain == nil {
		return false
	}
	pos := actor.PositionAt(nowMS)
	for _, shot := range brain.Bullets {
		speed2 := shot.VelX*shot.VelX + shot.VelY*shot.VelY
		if speed2 <= 0 {
			continue
		}
		obsAt := nowMS
		if shot.ObservedAt.Active {
			obsAt = shot.ObservedAt.AtMS
		}
		age := math.Max(0, float64(nowMS-obsAt)/1000.0)
		bx, by := shot.Pos.X+shot.VelX*age, shot.Pos.Y+shot.VelY*age
		eta := ((pos.X-bx)*shot.VelX + (pos.Y-by)*shot.VelY) / speed2
		if eta >= 0 && eta <= 0.8 {
			px, py := bx+shot.VelX*eta, by+shot.VelY*eta
			if geometry.Dist(pos, geometry.Point{X: px, Y: py}) < 90 {
				return true
			}
		}
	}
	return false
}

func aiInside(a *arena.Arena, pt geometry.Point) bool {
	if a == nil || a.Map == nil {
		return true
	}
	clamped := a.Map.ClampTankPosition(pt)
	return float64(clamped.X) == pt.X && float64(clamped.Y) == pt.Y
}

func aiMobility(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	target ContactSample,
	seen []ContactSample,
	dest geometry.Point,
	retreat bool,
	nowMS int64,
	length float64,
	fixed bool,
	blink bool,
) (geometry.Point, bool) {
	pos := actor.PositionAt(nowMS)
	dist := geometry.Dist(pos, target.Pos)
	dir := dest
	if retreat {
		dir = aiPointAt(pos, target.Pos, -1)
	}
	if a.Map != nil {
		dir = ptF(a.Map.ClampTankPosition(dir))
	}
	if geometry.Dist(pos, dir) < 1 {
		return geometry.Point{}, false
	}
	requested := aiAimed(pos, dir, length, fixed)
	var endInt geometry.IntPoint
	if blink {
		endInt = actor.BlinkDestination(a, pos, requested, nowMS)
	} else {
		endInt = actor.MoveDestination(a, pos, requested, nowMS)
	}
	endpoint := ptF(endInt)
	if geometry.Dist(pos, endpoint) < 72 || !mobilityGoalOK(brain, pos, endpoint) {
		return geometry.Point{}, false
	}
	after := geometry.Dist(endpoint, target.Pos)
	if retreat {
		if after < dist+72 {
			return geometry.Point{}, false
		}
	} else {
		if after > 200 || after > dist-60 {
			return geometry.Point{}, false
		}
		friends := 0
		for _, cand := range a.ActorsInOrder() {
			if cand.Alive && cand.Camp == actor.Camp && cand.NPCTemplateID == 0 && geometry.Dist(endpoint, cand.PositionAt(nowMS)) <= 480 {
				friends++
			}
		}
		if ActorHPRatio(actor) < 0.45 || aiNear(endpoint, seen, 360) > friends+1 {
			return geometry.Point{}, false
		}
	}
	if fixed {
		return dir, true
	}
	return aiRoundPoint(requested), true
}

func aiSafeEndpoint(a *arena.Arena, actor *arena.TankActor, brain *Brain, seen []ContactSample, end geometry.Point, nowMS int64, retreat bool) bool {
	pos := actor.PositionAt(nowMS)
	if !mobilityGoalOK(brain, pos, end) {
		return false
	}
	if retreat {
		return aiNear(end, seen, 300) <= aiNear(pos, seen, 300)
	}
	friends := 0
	for _, cand := range a.ActorsInOrder() {
		if cand.Alive && cand.Camp == actor.Camp && cand.NPCTemplateID == 0 && geometry.Dist(end, cand.PositionAt(nowMS)) <= 480 {
			friends++
		}
	}
	return ActorHPRatio(actor) >= 0.45 && aiNear(end, seen, 360) <= friends+1
}

func aiMustTravel(actor *arena.TankActor, brain *Brain, nowMS int64, threshold float64) bool {
	if brain == nil {
		return false
	}
	switch brain.EliteTask {
	case "flag_hold", "survive", "base_defend", "bomb_escort", "bomb_intercept":
		pos := actor.PositionAt(nowMS)
		goal := pos
		if brain.HasGoal {
			goal = brain.Goal
		}
		return geometry.Dist(pos, goal) > threshold
	}
	return false
}

func aiActorBusy(actor *arena.TankActor, nowMS int64) bool {
	if actor == nil {
		return false
	}
	if actor.ForcedUntil.Active && nowMS < actor.ForcedUntil.AtMS {
		return true
	}
	if actor.DashID != 0 || actor.DraculaRitualActive || actor.CaoCaoHostageOwnerID != 0 || actor.NoelBoxID != 0 || actor.DoraTravel != 0 {
		return true
	}
	if chk, ok := actor.Behavior.(guildBusyChecker); ok && chk.IsGuildBusy() {
		return true
	}
	if chk, ok := actor.Behavior.(channelChecker); ok && chk.IsChanneling() {
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Per-Contact Delayed Observation Enrichment (bot_ai03..20.observation)
// ---------------------------------------------------------------------------

// AIObserveContact populates tank-specific delayed observation fields on sample.
func AIObserveContact(a *arena.Arena, actor, target *arena.TankActor, sample *ContactSample, nowMS int64) {
	if a == nil || actor == nil || target == nil || sample == nil {
		return
	}
	types := target.BuffTypes(a, nowMS)
	sample.Controlled = hasBuffType(types, 30, 35, 36, 62)
	sample.CCImmune = target.CCImmune(a, false, nowMS)
	sample.NPCTarget = target.NPCTemplateID != 0
	if target.HP != nil {
		sample.HPRaw = decimalFloat(target.HP)
	}
	if target.NPCTemplateID == 0 {
		sample.CopyTankID = target.TankID
	}

	switch actor.TankID {
	case 10000039: // AI03
		if target.HasBuff(313132, nowMS) {
			sample.Marks = 2
		} else if target.HasBuff(313131, nowMS) {
			sample.Marks = 1
		}
	case 10000047: // AI03 Pikachu
		for i, b := range []int{321121, 321122, 321123, 321124} {
			if target.HasBuff(b, nowMS) {
				sample.Marks = i + 1
			}
		}
	case 10000067: // AI05
		sample.MarkMatch = target.HasBuff(342208, nowMS) && target.BuffSources[342208] == actor.ID
	case 10000077: // AI05 Zoro
		sample.MarkMatch = target.HasBuff(351112, nowMS) && target.BuffSources[351112] == actor.ID
	case 10000081: // AI05 Sword God
		sample.MarkMatch = target.HasBuff(355202, nowMS) && target.BuffSources[355202] == actor.ID
	case 10000099: // AI05 Mulan
		sample.MarkMatch = target.HasBuff(374405, nowMS) && target.BuffSources[374405] == actor.ID
	case 10000045, 10000074, 10000107, 10000086, 10000106, 10000079: // AI06
		sample.Frozen = target.HasBuff(353401, nowMS)
	case 10000048: // AI09 Assassin
		sample.MarkMatch = target.HasBuff(322404, nowMS)
	case 10000070: // AI10 Deadpool
		sample.MarkMatch = target.HasBuff(344211, nowMS)
	case 10000064: // AI11 Ichigo
		sample.MarkMatch = target.HasBuff(339210, nowMS) && target.BuffSources[339210] == actor.ID
		sample.Airborne = hasBuffType(types, 66) || target.HasBuff(339211, nowMS)
	case 10000092: // AI12 Hades
		for _, b := range []int{367203, 367204, 367205, 367206} {
			if target.HasBuff(b, nowMS) && target.BuffSources[b] == actor.ID {
				sample.MarkMatch = true
				break
			}
		}
	case 10000093: // AI12 Sasuke
		sample.MarkMatch = target.HasBuff(368405, nowMS) && target.BuffSources[368405] == actor.ID
	case 10000049: // AI13 Transformer
		sample.TransformerE = target.HasBuff(324203, nowMS) && target.BuffSources[324203] == actor.ID
		sample.TransformerR = target.HasBuff(324402, nowMS) && target.BuffSources[324402] == actor.ID
		sample.TransformerCombo = target.HasBuff(324413, nowMS) && target.BuffSources[324413] == actor.ID
	case 10000104: // AI13 Falcon
		sample.MarkMatch = target.HasBuff(379302, nowMS) && target.BuffSources[379302] == actor.ID
	case 10000087: // AI15 Erlang
		sample.MarkMatch = target.HasBuff(361403, nowMS) && target.BuffSources[361403] == actor.ID
	case 10000083: // AI16 Strange
		sample.MarkMatch = target.HasBuff(357404, nowMS) && target.BuffSources[357404] == actor.ID
	case 10000080: // AI16 Dora
		sample.DoraE = target.HasBuff(354208, nowMS) && target.BuffSources[354208] == actor.ID
		sample.DoraSpace = target.HasBuff(354303, nowMS) && target.BuffSources[354303] == actor.ID
	case 10000054: // AI17 Noel
		sample.MarkMatch = target.HasBuff(329302, nowMS)
	case 10000091: // AI17 CaoCao
		sample.CaoHeld = target.CaoCaoHostageOwnerID != 0 || target.HasBuff(366806, nowMS)
	case 10000115: // AI17 Daredevil
		sample.MarkMatch = target.HasBuff(391413, nowMS) && target.BuffSources[391413] == actor.ID
	case 10000084: // AI18 Zhuge
		sample.ZhugeLift = target.HasBuff(358501, nowMS)
		sample.ZhugeWind = target.HasBuff(358604, nowMS)
	case 10000094, 10000097, 10000113: // AI20
		sample.TimeSleep = target.HasBuff(389202, nowMS)
		sample.MagnetoLift = target.HasBuff(372202, nowMS)
	}
}

// ---------------------------------------------------------------------------
// CanRecover & AdjustGoal & StructureChoices
// ---------------------------------------------------------------------------

// AICanRecover implements per-tank recovery eligibility across bot_ai10/11/16/17/19.
func AICanRecover(a *arena.Arena, actor *arena.TankActor, nowMS int64) bool {
	if actor == nil || !actor.Alive || actor.InStasis(nowMS) {
		return false
	}
	switch actor.TankID {
	case 10000038: // Ghost Rider soul
		return !actor.HasBuff(312101, nowMS)
	case 10000059: // Phoenix egg
		return !actor.HasBuff(334301, nowMS)
	case 10000070: // Deadpool rebirth
		return !actor.HasBuff(344401, nowMS)
	case 10000109: // Stone God burrow/attach
		return !actor.HasBuff(384201, nowMS) && !actor.HasBuff(384301, nowMS)
	case 10000080: // Dora flight
		return !actor.HasBuff(354121, nowMS)
	case 10000054, 10000057, 10000091, 10000115: // AI17
		return !aiActorBusy(actor, nowMS)
	case 10000055: // Kakashi
		return !aiActorBusy(actor, nowMS) && !actor.HasBuff(330301, nowMS)
	}
	return true
}

// AIAdjustGoal implements bot_ai02, bot_ai06, and bot_ai14 goal adjustments.
func AIAdjustGoal(a *arena.Arena, actor *arena.TankActor, brain *Brain, seen []ContactSample, nowMS int64, recovering bool) {
	if a == nil || actor == nil || brain == nil {
		return
	}
	prof := ProfileForTank(actor.TankID)
	pos := actor.PositionAt(nowMS)
	held := brain.EliteTask == "flag_hold" || brain.EliteTask == "survive" ||
		brain.EliteTask == "base_defend" || brain.EliteTask == "bomb_escort" || brain.EliteTask == "bomb_intercept"

	switch prof {
	case ProfileAI02, ProfileAI06:
		if recovering || held || len(seen) > 0 {
			return
		}
		allies := aiFriends(a, actor, nowMS, 600)
		var best *arena.TankActor
		bestRatio := 0.6
		for _, ally := range allies {
			if ally.ID == actor.ID {
				continue
			}
			r := ActorHPRatio(ally)
			if r < bestRatio || (best != nil && r == bestRatio && ally.ID < best.ID) {
				best = ally
				bestRatio = r
			}
		}
		if best != nil {
			pt := best.PositionAt(nowMS)
			thresh := 300.0
			step := 240.0
			if prof == ProfileAI06 && actor.TankID == 10000107 {
				thresh = 350.0
				step = 300.0
			} else if prof == ProfileAI06 {
				return
			}
			if d := geometry.Dist(pos, pt); d > thresh {
				brain.SetGoal(aiPointAt(pt, pos, step/d))
			}
		}
	case ProfileAI14:
		switch actor.TankID {
		case 10000033: // Pea Shooter
			if len(seen) == 0 && ActorHPRatio(actor) < 0.85 && !aiMustTravel(actor, brain, nowMS, 36) {
				brain.SetGoal(pos)
			}
		case 10000101: // Sniper
			if !recovering && ActorHPRatio(actor) >= 0.4 && !aiMustTravel(actor, brain, nowMS, 36) && len(seen) > 0 {
				allFar := true
				var tgt *ContactSample
				for i := range seen {
					if geometry.Dist(pos, seen[i].Pos) < 300 {
						allFar = false
						break
					}
					if brain.HasTarget && seen[i].ID == brain.TargetID {
						tgt = &seen[i]
					}
				}
				if allFar && tgt != nil && geometry.Dist(pos, tgt.Pos) <= 960 {
					var exclude []geometry.Rect
					if tgt.TurretRect != (geometry.Rect{}) {
						exclude = []geometry.Rect{tgt.TurretRect}
					}
					if a.Map == nil {
						brain.SetGoal(pos)
					} else if _, hit := a.Map.WallContact(pos, tgt.Pos, 0, exclude, false); !hit {
						brain.SetGoal(pos)
					}
				}
			}
		}
	}
}

// AIStructureChoices implements bot_ai03, 11, 12, 13, 14, 15 structure_choices.
func AIStructureChoices(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	target ContactSample,
	seen []ContactSample,
	dest geometry.Point,
	nowMS int64,
) []SkillChoice {
	if a == nil || actor == nil {
		return nil
	}
	pos := actor.PositionAt(nowMS)
	dist := geometry.Dist(pos, target.Pos)
	switch actor.TankID {
	case 10000043: // AI03
		if !actor.HasBuff(317402, nowMS) {
			return []SkillChoice{{Slot: 10, Point: dest, TargetID: 0}}
		}
	case 10000069: // AI03
		if !actor.HasBuff(343201, nowMS) {
			return []SkillChoice{{Slot: 1, Point: pos, TargetID: actor.ID}}
		}
	case 10000051: // AI11
		return []SkillChoice{{Slot: 1, Point: dest, TargetID: target.ID}}
	case 10000042: // AI11
		if !actor.HasBuff(316301, nowMS) {
			return []SkillChoice{{Slot: 2, Point: pos, TargetID: actor.ID}}
		}
	case 10000062: // AI11
		if actor.MP >= 100 && dist <= 216 {
			return []SkillChoice{{Slot: 2, Point: pos, TargetID: actor.ID}}
		}
	case 10000044: // AI12
		if actor.MP >= 25 {
			return []SkillChoice{{Slot: 1, Point: dest, TargetID: target.ID}}
		}
	case 10000104: // AI13 Falcon
		if pt, ok := aiFalconReloadDash(a, actor, brain, seen, dest, nowMS); ok {
			return []SkillChoice{{Slot: 1, Point: pt, TargetID: target.ID}}
		}
	case 10000033: // AI14 Pea Shooter
		if !actor.HasBuff(307301, nowMS) && actor.MP >= 60 && ActorHPRatio(actor) >= 0.4 && !aiMustTravel(actor, brain, nowMS, 36) {
			return []SkillChoice{{Slot: 2, Point: pos, TargetID: actor.ID}}
		}
	case 10000060: // AI14 Minion
		if actor.MP >= 30 && dist <= 600 {
			if pt, ok := aiPlacement(a, actor, dest, 480, seen, nowMS); ok {
				return []SkillChoice{{Slot: 1, Point: pt, TargetID: target.ID}}
			}
		}
	case 10000095: // AI14 Kurumi
		var out []SkillChoice
		if pt, ok := aiFalconReloadDash(a, actor, brain, seen, dest, nowMS); ok {
			out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: target.ID})
		}
		if dist <= 700 {
			if pt, ok := aiPlacement(a, actor, dest, 336, seen, nowMS); ok {
				out = append(out, SkillChoice{Slot: 10, Point: pt, TargetID: target.ID})
			}
		}
		return out
	case 10000072: // AI15 Apoc
		var out []SkillChoice
		if actor.HasBuff(346131, nowMS) || actor.HasBuff(346121, nowMS) {
			return []SkillChoice{{Slot: 0, Point: dest, TargetID: target.ID}}
		}
		if dist <= 600 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: target.ID})
		}
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: target.ID})
		}
		return out
	}
	return nil
}

// ---------------------------------------------------------------------------
// Geometric Helpers for AI02/03/06/08/09/11/13/14/16/17/18/19
// ---------------------------------------------------------------------------

func aiFieldPoint(a *arena.Arena, actor *arena.TankActor, allies []*arena.TankActor, seen []ContactSample, nowMS int64, reach float64) (geometry.Point, bool) {
	pos := actor.PositionAt(nowMS)
	points := []geometry.Point{pos}
	for _, ally := range allies {
		points = append(points, aiAimInRange(actor, ally.PositionAt(nowMS), reach, nowMS))
	}
	bestScore := -1e18
	bestDist := 1e18
	var bestPt geometry.Point
	found := false
	for _, pt := range points {
		if !aiInside(a, pt) {
			continue
		}
		var covered []*arena.TankActor
		woundedCount := 0
		urgent := false
		for _, ally := range allies {
			if geometry.Dist(pt, ally.PositionAt(nowMS)) <= 240 {
				covered = append(covered, ally)
				r := ActorHPRatio(ally)
				if r < 0.8 {
					woundedCount++
				}
				if r < 0.55 {
					urgent = true
				}
			}
		}
		pressure := aiThreats(pt, seen, 264)
		if !(woundedCount >= 2 || urgent || (pressure >= 2 && len(covered) >= 2)) {
			continue
		}
		score := float64(pressure) * 0.35
		for _, ally := range covered {
			score += (1.0 - ActorHPRatio(ally)) * 4.0
			if aiControlled(a, ally, nowMS) {
				score += 1.0
			}
		}
		d := geometry.Dist(pos, pt)
		if !found || score > bestScore || (score == bestScore && d < bestDist) {
			bestScore = score
			bestDist = d
			bestPt = pt
			found = true
		}
	}
	return bestPt, found
}

func aiTurretPoint(a *arena.Arena, actor *arena.TankActor, target ContactSample, nowMS int64) (geometry.Point, bool) {
	pos := actor.PositionAt(nowMS)
	dest := target.Pos
	dist := geometry.Dist(pos, dest)
	center := aiPointAt(pos, dest, math.Min(240, math.Max(0, dist-220))/math.Max(1, dist))
	var occupied []geometry.Point
	for _, ally := range aiFriends(a, actor, nowMS, 600) {
		occupied = append(occupied, ally.PositionAt(nowMS))
	}
	for _, cand := range a.ActorsInOrder() {
		if cand.Alive && cand.OwnerID == actor.ID && cand.NPCTemplateID == 20017 {
			occupied = append(occupied, cand.PositionAt(nowMS))
		}
	}
	offsets := [][2]float64{{0, 0}, {96, 0}, {-96, 0}, {0, 96}, {0, -96}, {72, 72}, {-72, 72}, {72, -72}, {-72, -72}}
	bestPrimary := 1e18
	bestSec := 1e18
	var bestPt geometry.Point
	found := false
	for _, off := range offsets {
		pt := aiRoundPoint(geometry.Point{X: center.X + off[0], Y: center.Y + off[1]})
		if geometry.Dist(pos, pt) > 336 || geometry.Dist(pt, dest) > 350 {
			continue
		}
		tooClose := false
		for _, p := range occupied {
			if geometry.Dist(pt, p) < 72 {
				tooClose = true
				break
			}
		}
		if tooClose || !aiInside(a, pt) {
			continue
		}
		if a.Map != nil {
			if _, hit := a.Map.WallContact(pt, pt, 36, nil, false); hit {
				continue
			}
			if _, hit := a.Map.WallContact(pt, dest, 0, nil, false); hit {
				continue
			}
		}
		pScore := math.Abs(geometry.Dist(pt, dest) - 220)
		sScore := geometry.Dist(pos, pt)
		if !found || pScore < bestPrimary || (pScore == bestPrimary && sScore < bestSec) {
			bestPrimary = pScore
			bestSec = sScore
			bestPt = pt
			found = true
		}
	}
	return bestPt, found
}

func aiJumpPoint(a *arena.Arena, actor *arena.TankActor, dest geometry.Point, target ContactSample, seen []ContactSample, retreat bool, nowMS int64) (geometry.Point, bool) {
	pos := actor.PositionAt(nowMS)
	dist := geometry.Dist(pos, target.Pos)
	pika := actor.TankID == 10000047
	dir := dest
	if retreat {
		dir = aiPointAt(pos, target.Pos, -1)
	}
	if a.Map != nil {
		dir = ptF(a.Map.ClampTankPosition(dir))
	}
	dirDist := geometry.Dist(pos, dir)
	if dirDist < 1 {
		return geometry.Point{}, false
	}
	length := math.Min(408, dirDist)
	if pika {
		length = 360
	}
	end := ptF(actor.MoveDestination(a, pos, aiPointAt(pos, dir, length/dirDist), nowMS))
	if geometry.Dist(pos, end) < 96 || !aiInside(a, end) {
		return geometry.Point{}, false
	}
	after := geometry.Dist(end, target.Pos)
	pt := end
	if pika {
		pt = dir
	}
	if retreat {
		if after > dist+72 {
			return pt, true
		}
		return geometry.Point{}, false
	}
	if after >= dist-72 || after > 220 {
		return geometry.Point{}, false
	}
	friends := 0
	for _, cand := range a.ActorsInOrder() {
		if cand.Alive && cand.Camp == actor.Camp && cand.NPCTemplateID == 0 && geometry.Dist(end, cand.PositionAt(nowMS)) < 480 {
			friends++
		}
	}
	threats := 0
	for _, s := range seen {
		if !s.Barrier && geometry.Dist(end, s.Pos) < 360 {
			threats++
		}
	}
	if ActorHPRatio(actor) > 0.55 && threats <= friends+1 {
		return pt, true
	}
	return geometry.Point{}, false
}

func aiWallRects(a *arena.Arena, actor *arena.TankActor, center geometry.Point, nowMS int64) []geometry.Rect {
	pos := actor.PositionAt(nowMS)
	dist := geometry.Dist(pos, center)
	if dist < 1 {
		return nil
	}
	ax, ay := -(center.Y-pos.Y)/dist, (center.X-pos.X)/dist
	var rects []geometry.Rect
	for i := -4; i <= 4; i++ {
		p := aiRoundPoint(geometry.Point{
			X: center.X + ax*float64(i)*72,
			Y: center.Y + ay*float64(i)*72,
		})
		if aiInside(a, p) {
			rects = append(rects, geometry.Rect{
				Left:   p.X - 36,
				Top:    p.Y - 36,
				Right:  p.X + 36,
				Bottom: p.Y + 36,
			})
		}
	}
	return rects
}

func aiBlocksFriends(a *arena.Arena, actor *arena.TankActor, rects []geometry.Rect, brain *Brain, nowMS int64, ctrl *Controller) bool {
	for _, ally := range aiFriends(a, actor, nowMS, 1000) {
		pos := ally.PositionAt(nowMS)
		if _, hit := geometry.RectContact(pos, pos, rects, 36); hit {
			return true
		}
		var dests []geometry.Point
		other := brain
		if ally.ID != actor.ID && ctrl != nil {
			other, _ = ctrl.BrainOf(ally.ID)
		}
		if other != nil {
			if other.HasRepairGoal {
				dests = append(dests, other.RepairGoal)
			}
			if other.HasGoal {
				dests = append(dests, other.Goal)
			}
		}
		if ally.Motion != nil && ally.Motion.End.Active && ally.Motion.End.AtMS > nowMS {
			dests = append(dests, ally.Motion.Dest)
		}
		for _, d := range dests {
			if _, hit := geometry.RectContact(pos, d, rects, 36); hit {
				return true
			}
		}
	}
	return false
}

func aiWallPoint(a *arena.Arena, actor *arena.TankActor, brain *Brain, seen []ContactSample, dest geometry.Point, retreat bool, nowMS int64) (geometry.Point, bool) {
	pos := actor.PositionAt(nowMS)
	dist := geometry.Dist(pos, dest)
	offsets := []float64{0, 108}
	if retreat {
		offsets = []float64{-108, 0}
	}
	var ctrl *Controller
	if brain != nil {
		ctrl = brain.controller
	}
	for _, off := range offsets {
		center := aiAimInRange(actor, aiPointAt(pos, dest, (dist+off)/math.Max(1, dist)), 600, nowMS)
		if geometry.Dist(pos, center) < 144 || aiNear(center, seen, 216) == 0 {
			continue
		}
		rects := aiWallRects(a, actor, center, nowMS)
		if len(rects) > 0 && !aiBlocksFriends(a, actor, rects, brain, nowMS, ctrl) {
			return center, true
		}
	}
	return geometry.Point{}, false
}

func aiSafeChuE(a *arena.Arena, actor *arena.TankActor, brain *Brain, seen []ContactSample, pt geometry.Point, nowMS int64) bool {
	pos := actor.PositionAt(nowMS)
	dist := geometry.Dist(pos, pt)
	if dist <= 0 || dist > 168 || actor.CCImmune(a, false, nowMS) {
		return true
	}
	end := ptF(actor.MoveDestination(a, pos, aiPointAt(pt, pos, 1+240/dist), nowMS))
	return mobilityGoalOK(brain, pos, end) && aiNear(end, seen, 216) <= aiNear(pos, seen, 216)
}

func aiHookAim(a *arena.Arena, actor *arena.TankActor, brain *Brain, target ContactSample, seen []ContactSample, nowMS int64, retreat bool) (geometry.Point, bool) {
	pos := actor.PositionAt(nowMS)
	goal := target.Pos
	if retreat {
		goal = pos
		if brain != nil && brain.HasGoal {
			goal = brain.Goal
		}
	}
	angle := math.Atan2(goal.Y-pos.Y, goal.X-pos.X)
	water := a.WaterWallRects(nowMS)
	bestScore := 1e18
	var bestRay geometry.Point
	found := false
	for _, deg := range []float64{0, -25, 25, -50, 50, -80, 80} {
		rad := angle + deg*math.Pi/180.0
		ray := aiRoundPoint(geometry.Point{
			X: pos.X + 720*math.Cos(rad),
			Y: pos.Y + 720*math.Sin(rad),
		})
		minHit := 1e18
		hasHit := false
		if a.Map != nil {
			if h, ok := a.Map.WallContact(pos, ray, 0, nil, false); ok {
				minHit = h
				hasHit = true
			}
		}
		if h, ok := geometry.RectContact(pos, ray, water, 0); ok && (!hasHit || h < minHit) {
			minHit = h
			hasHit = true
		}
		if !hasHit {
			continue
		}
		latch := aiPointAt(pos, ray, minHit)
		req := latch
		if a.Map != nil {
			if h, ok := a.Map.WallContact(pos, latch, 36, nil, false); ok {
				req = aiPointAt(pos, latch, math.Max(0, h-0.0001))
			}
		}
		end := ptF(actor.MoveDestination(a, pos, req, nowMS))
		if geometry.Dist(pos, end) < 72 || !aiSafeEndpoint(a, actor, brain, seen, end, nowMS, retreat) {
			continue
		}
		if retreat {
			if geometry.Dist(end, goal) > geometry.Dist(pos, goal)-60 {
				continue
			}
		} else {
			if geometry.Dist(end, target.Pos) > 180 || geometry.Dist(end, target.Pos) > geometry.Dist(pos, target.Pos)-60 {
				continue
			}
		}
		d := geometry.Dist(end, goal)
		if !found || d < bestScore {
			bestScore = d
			bestRay = ray
			found = true
		}
	}
	return bestRay, found
}

func aiFalconReloadDash(a *arena.Arena, actor *arena.TankActor, brain *Brain, seen []ContactSample, dest geometry.Point, nowMS int64) (geometry.Point, bool) {
	pos := actor.PositionAt(nowMS)
	dx, dy := dest.X-pos.X, dest.Y-pos.Y
	length := math.Max(1, math.Hypot(dx, dy))
	side := -1.0
	if actor.ID%2 != 0 {
		side = 1.0
	}
	for _, sign := range []float64{side, -side} {
		pt := geometry.Point{X: pos.X - sign*dy/length*96, Y: pos.Y + sign*dx/length*96}
		if a.Map != nil {
			pt = ptF(a.Map.ClampTankPosition(pt))
		}
		end := ptF(actor.MoveDestination(a, pos, pt, nowMS))
		if geometry.Dist(pos, end) >= 72 && aiSafeEndpoint(a, actor, brain, seen, end, nowMS, false) {
			return pt, true
		}
	}
	return geometry.Point{}, false
}

func aiPlacement(a *arena.Arena, actor *arena.TankActor, dest geometry.Point, reach float64, seen []ContactSample, nowMS int64) (geometry.Point, bool) {
	pos := actor.PositionAt(nowMS)
	center := aiAimInRange(actor, dest, math.Min(reach, 180), nowMS)
	var allies []geometry.Point
	for _, cand := range a.ActorsInOrder() {
		if cand.Alive && cand.Camp == actor.Camp {
			allies = append(allies, cand.PositionAt(nowMS))
		}
	}
	water := a.WaterWallRects(nowMS)
	for _, off := range [][2]float64{{0, 96}, {0, -96}, {96, 0}, {-96, 0}, {96, 96}, {-96, -96}} {
		p := aiRoundPoint(geometry.Point{X: center.X + off[0], Y: center.Y + off[1]})
		if geometry.Dist(pos, p) > reach || !aiInside(a, p) {
			continue
		}
		nearAlly := false
		for _, q := range allies {
			if geometry.Dist(p, q) < 72 {
				nearAlly = true
				break
			}
		}
		if nearAlly || aiNear(p, seen, 96) > 0 {
			continue
		}
		if a.Map != nil {
			if _, hit := a.Map.WallContact(p, p, 36, nil, false); hit {
				continue
			}
		}
		if _, hit := geometry.RectContact(p, p, water, 36); !hit {
			return p, true
		}
	}
	return geometry.Point{}, false
}

func aiHookPoint(a *arena.Arena, actor *arena.TankActor, brain *Brain, seen []ContactSample, target ContactSample, dest geometry.Point, nowMS int64) (geometry.Point, bool) {
	pos := actor.PositionAt(nowMS)
	end := aiAimed(pos, dest, 480, true)
	bestHit := 1e18
	bestID := 0
	var bestPos geometry.Point
	found := false
	for _, s := range seen {
		if h, ok := geometry.CircleContact(pos, end, s.Pos, s.Pos, 48); ok {
			if !found || h < bestHit || (h == bestHit && s.ID < bestID) {
				bestHit = h
				bestID = s.ID
				bestPos = s.Pos
				found = true
			}
		}
	}
	if !found || bestID != target.ID {
		return geometry.Point{}, false
	}
	landing := ptF(actor.MoveDestination(a, pos, bestPos, nowMS))
	if geometry.Dist(pos, landing) < 72 || !aiSafeEndpoint(a, actor, brain, seen, landing, nowMS, false) {
		return geometry.Point{}, false
	}
	return dest, true
}

func aiAttachDirection(a *arena.Arena, actor *arena.TankActor, brain *Brain, allies []*arena.TankActor, seen []ContactSample, point geometry.Point, ident int, nowMS int64) (geometry.Point, bool) {
	pos := actor.PositionAt(nowMS)
	end := ptF(actor.MoveDestination(a, pos, aiAimed(pos, point, 480, true), nowMS))
	type cand struct {
		id  int
		pos geometry.Point
	}
	var cands []cand
	for _, ally := range allies {
		if ally.ID != actor.ID && ally.Alive && !ally.IsUntargetable(a, nowMS) && !ally.HasBuff(384301, nowMS) {
			cands = append(cands, cand{id: ally.ID, pos: ally.PositionAt(nowMS)})
		}
	}
	for _, s := range seen {
		if !s.Objective && !s.Robo && !s.Structure && !s.Barrier {
			cands = append(cands, cand{id: s.ID, pos: s.Pos})
		}
	}
	bestT := 1e18
	firstID := 0
	var hostPos geometry.Point
	found := false
	for _, c := range cands {
		if t, ok := geometry.CircleContact(pos, end, c.pos, c.pos, 36); ok {
			if !found || t < bestT || (t == bestT && c.id < firstID) {
				bestT = t
				firstID = c.id
				hostPos = c.pos
				found = true
			}
		}
	}
	if !found || firstID != ident || !mobilityGoalOK(brain, pos, hostPos) || !aiSafeEndpoint(a, actor, brain, seen, hostPos, nowMS, false) {
		return geometry.Point{}, false
	}
	return point, true
}

func aiRescuePortal(a *arena.Arena, actor *arena.TankActor, allies []*arena.TankActor, seen []ContactSample, brain *Brain, nowMS int64) (SkillChoice, bool) {
	pos := actor.PositionAt(nowMS)
	var threats []ContactSample
	for _, s := range seen {
		if !s.Objective && !s.Robo {
			threats = append(threats, s)
		}
	}
	if len(threats) == 0 || aiNear(pos, threats, 300) > 0 {
		return SkillChoice{}, false
	}
	minSelfThreat := 1e18
	for _, s := range threats {
		if d := geometry.Dist(pos, s.Pos); d < minSelfThreat {
			minSelfThreat = d
		}
	}
	type candidate struct {
		ratio float64
		id    int
		pt    geometry.Point
	}
	var cands []candidate
	for _, ally := range allies {
		if ally.ID == actor.ID || !ally.Alive || ally.IsUntargetable(a, nowMS) || ActorHPRatio(ally) >= 0.4 {
			continue
		}
		p := ally.PositionAt(nowMS)
		d := geometry.Dist(pos, p)
		if d < 144 || d > 600 || aiNear(p, threats, 300) == 0 {
			continue
		}
		minAllyThreat := 1e18
		for _, s := range threats {
			if dt := geometry.Dist(p, s.Pos); dt < minAllyThreat {
				minAllyThreat = dt
			}
		}
		if minSelfThreat < minAllyThreat+144 {
			continue
		}
		if brain != nil && brain.controller != nil {
			if ab, ok := brain.controller.BrainOf(ally.ID); ok && !mobilityGoalOK(ab, p, pos) {
				continue
			}
		}
		if aiMustTravel(actor, brain, nowMS, 0) {
			goal := pos
			if brain != nil && brain.HasGoal {
				goal = brain.Goal
			}
			if geometry.Dist(p, goal) <= 144 && geometry.Dist(pos, goal) > 144 {
				continue
			}
		}
		freeInt, ok := a.FreePosition(p, nowMS, nil)
		free := ptF(freeInt)
		if !ok || geometry.Dist(free, p) > 60 {
			continue
		}
		cands = append(cands, candidate{ratio: ActorHPRatio(ally), id: ally.ID, pt: free})
	}
	if len(cands) == 0 {
		return SkillChoice{}, false
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].ratio != cands[j].ratio {
			return cands[i].ratio < cands[j].ratio
		}
		return cands[i].id < cands[j].id
	})
	return SkillChoice{Slot: 10, Point: cands[0].pt, TargetID: cands[0].id}, true
}

func aiAllyEscape(a *arena.Arena, actor *arena.TankActor, allies []*arena.TankActor, seen []ContactSample, brain *Brain, nowMS int64) (SkillChoice, bool) {
	pos := actor.PositionAt(nowMS)
	goal := pos
	if brain != nil && brain.HasGoal {
		goal = brain.Goal
	}
	minPosSeen := 1e18
	for _, s := range seen {
		if d := geometry.Dist(pos, s.Pos); d < minPosSeen {
			minPosSeen = d
		}
	}
	type cand struct {
		distGoal float64
		id       int
		pt       geometry.Point
	}
	var cands []cand
	for _, ally := range allies {
		pt := ally.PositionAt(nowMS)
		if ally.ID == actor.ID || !ally.Alive || ally.IsUntargetable(a, nowMS) || geometry.Dist(pos, pt) > 432 {
			continue
		}
		end := ptF(actor.BlinkDestination(a, pos, pt, nowMS))
		if geometry.Dist(end, goal) > geometry.Dist(pos, goal)-72 {
			continue
		}
		if len(seen) > 0 {
			minEndSeen := 1e18
			for _, s := range seen {
				if d := geometry.Dist(end, s.Pos); d < minEndSeen {
					minEndSeen = d
				}
			}
			if minEndSeen < minPosSeen+72 {
				continue
			}
		}
		if aiSafeEndpoint(a, actor, brain, seen, end, nowMS, false) {
			cands = append(cands, cand{distGoal: geometry.Dist(end, goal), id: ally.ID, pt: pt})
		}
	}
	if len(cands) == 0 {
		return SkillChoice{}, false
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].distGoal != cands[j].distGoal {
			return cands[i].distGoal < cands[j].distGoal
		}
		return cands[i].id < cands[j].id
	})
	return SkillChoice{Slot: 1, Point: cands[0].pt, TargetID: cands[0].id}, true
}

func aiCopyChoice(a *arena.Arena, actor *arena.TankActor, allies []*arena.TankActor, seen []ContactSample, nowMS int64) (SkillChoice, bool) {
	if actor.CooldownEnd(1) > nowMS || actor.MP < 10 {
		return SkillChoice{}, false
	}
	if host, ok := actor.Behavior.(arena.BorrowedKitHost); ok {
		if _, borrowed := host.BorrowedKitTankID(nowMS); borrowed {
			return SkillChoice{}, false
		}
	}
	pos := actor.PositionAt(nowMS)
	type cand struct {
		id     int
		tankID int
		pt     geometry.Point
	}
	var cands []cand
	for _, ally := range allies {
		if ally.ID != actor.ID && ally.Alive && !ally.IsUntargetable(a, nowMS) {
			cands = append(cands, cand{id: ally.ID, tankID: ally.TankID, pt: ally.PositionAt(nowMS)})
		}
	}
	for _, s := range seen {
		if s.CopyTankID != 0 {
			cands = append(cands, cand{id: s.ID, tankID: s.CopyTankID, pt: s.Pos})
		}
	}
	wounded := false
	for _, ally := range allies {
		if ActorHPRatio(ally) < 0.65 {
			wounded = true
			break
		}
	}
	isHealer := func(id int) bool {
		switch id {
		case 10000029, 10000032, 10000037, 10000085, 10000052, 10000054, 10000061:
			return true
		}
		return false
	}
	bestScore := -1e18
	bestID := 0
	var bestPt geometry.Point
	found := false
	for _, c := range cands {
		if c.tankID == 10000055 || c.tankID == 0 || ProfileForTank(c.tankID) == ProfileCore && c.tankID != 10000001 && c.tankID != 10000019 && c.tankID != 10000031 && c.tankID != 10000056 && c.tankID != 10000065 {
			continue
		}
		if geometry.Dist(pos, c.pt) > 960 {
			continue
		}
		score := -geometry.Dist(pos, c.pt) / 960.0
		if isHealer(c.tankID) && wounded {
			score += 4.0
		}
		if !isHealer(c.tankID) && len(seen) > 0 {
			score += 2.0
		}
		if !found || score > bestScore || (score == bestScore && c.id < bestID) {
			bestScore = score
			bestID = c.id
			bestPt = c.pt
			found = true
		}
	}
	if !found {
		return SkillChoice{}, false
	}
	return SkillChoice{Slot: 1, Point: bestPt, TargetID: bestID}, true
}

// ---------------------------------------------------------------------------
// SupportChoices Dispatch (bot_ai01..20)
// ---------------------------------------------------------------------------

func AISupportChoices(
	a *arena.Arena,
	actor *arena.TankActor,
	allies []*arena.TankActor,
	seen []ContactSample,
	nowMS int64,
	brain *Brain,
	recovering bool,
) ([]SkillChoice, bool) {
	if a == nil || actor == nil || !actor.Alive {
		return nil, false
	}
	prof := ProfileForTank(actor.TankID)
	if prof == ProfileCore {
		return nil, false
	}
	pos := actor.PositionAt(nowMS)
	hp := ActorHPRatio(actor)
	control := actor.Blocked(a, "move", nowMS) || actor.Blocked(a, "attack", nowMS)

	switch actor.TankID {
	// AI01
	case 10000003:
		if aiThreats(pos, seen, 192) > 0 && hp < 0.8 || control {
			return []SkillChoice{{Slot: 1, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true
	case 10000029:
		var inRange []*arena.TankActor
		var wounded []*arena.TankActor
		groupCount := 0
		urgent := false
		for _, ally := range allies {
			if !ally.IsUntargetable(a, nowMS) && geometry.Dist(pos, ally.PositionAt(nowMS)) <= 480 {
				inRange = append(inRange, ally)
				r := ActorHPRatio(ally)
				if r < 0.78 {
					wounded = append(wounded, ally)
					if geometry.Dist(pos, ally.PositionAt(nowMS)) <= 300 {
						groupCount++
						if r < 0.4 {
							urgent = true
						}
					}
				}
			}
		}
		var out []SkillChoice
		if groupCount >= 2 || urgent {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		if len(wounded) > 0 {
			sort.SliceStable(wounded, func(i, j int) bool {
				ri, rj := ActorHPRatio(wounded[i]), ActorHPRatio(wounded[j])
				if ri != rj {
					return ri < rj
				}
				return wounded[i].ID < wounded[j].ID
			})
			t := wounded[0]
			out = append(out, SkillChoice{Slot: 1, Point: t.PositionAt(nowMS), TargetID: t.ID})
		}
		return out, true
	case 10000032:
		var recips []*arena.TankActor
		for _, cand := range a.ActorsInOrder() {
			if cand.ID != actor.ID && cand.Camp == actor.Camp && cand.Alive && cand.NPCTemplateID == 0 {
				recips = append(recips, cand)
			}
		}
		sort.SliceStable(recips, func(i, j int) bool {
			di, dj := geometry.Dist(pos, recips[i].PositionAt(nowMS)), geometry.Dist(pos, recips[j].PositionAt(nowMS))
			if di != dj {
				return di < dj
			}
			return recips[i].ID < recips[j].ID
		})
		if len(recips) > 2 {
			recips = recips[:2]
		}
		need := control || hp <= 0.78
		if !need {
			for _, r := range recips {
				if ActorHPRatio(r) <= 0.78 {
					need = true
					break
				}
			}
		}
		if need {
			return []SkillChoice{{Slot: 1, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true
	case 10000063:
		if hp < 0.55 && !actor.HasBuff(338302, nowMS) {
			return []SkillChoice{{Slot: 2, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true

	// AI02
	case 10000002:
		if pt, ok := aiFieldPoint(a, actor, aiFriends(a, actor, nowMS, 600), seen, nowMS, 360); ok {
			return []SkillChoice{{Slot: 2, Point: pt, TargetID: 0}}, true
		}
		return nil, true
	case 10000037:
		friends := aiFriends(a, actor, nowMS, 600)
		var out []SkillChoice
		if pt, ok := aiFieldPoint(a, actor, friends, seen, nowMS, 480); ok {
			out = append(out, SkillChoice{Slot: 2, Point: pt, TargetID: 0})
		}
		var eligible []*arena.TankActor
		for _, ally := range friends {
			ap := ally.PositionAt(nowMS)
			if geometry.Dist(pos, ap) <= 480 && !ally.HasBuff(311201, nowMS) && (ActorHPRatio(ally) < 0.85 || aiThreats(ap, seen, 360) > 0) {
				eligible = append(eligible, ally)
			}
		}
		if len(eligible) > 0 {
			sort.SliceStable(eligible, func(i, j int) bool {
				si := ActorHPRatio(eligible[i]) - 0.12*float64(aiThreats(eligible[i].PositionAt(nowMS), seen, 240))
				sj := ActorHPRatio(eligible[j]) - 0.12*float64(aiThreats(eligible[j].PositionAt(nowMS), seen, 240))
				if si != sj {
					return si < sj
				}
				return eligible[i].ID < eligible[j].ID
			})
			t := eligible[0]
			out = append(out, SkillChoice{Slot: 1, Point: t.PositionAt(nowMS), TargetID: t.ID})
		}
		return out, true
	case 10000073:
		friends := aiFriends(a, actor, nowMS, 1200)
		var others []*arena.TankActor
		for _, ally := range friends {
			if ally.ID != actor.ID {
				others = append(others, ally)
			}
		}
		var rescue, escape []*arena.TankActor
		for _, ally := range others {
			ap := ally.PositionAt(nowMS)
			if aiThreats(ap, seen, 360) > 0 && ActorHPRatio(ally) < 0.65 && (hp >= 0.35 || aiThreats(ap, seen, 240) < aiThreats(pos, seen, 240)) {
				rescue = append(rescue, ally)
			}
			if hp < 0.4 && aiThreats(pos, seen, 300) > 0 && geometry.Dist(pos, ap) >= 180 && aiThreats(ap, seen, 420) == 0 {
				escape = append(escape, ally)
			}
		}
		var out []SkillChoice
		pool := rescue
		if len(pool) == 0 {
			pool = escape
		}
		if len(pool) > 0 {
			sort.SliceStable(pool, func(i, j int) bool {
				ri, rj := ActorHPRatio(pool[i]), ActorHPRatio(pool[j])
				if ri != rj {
					return ri < rj
				}
				di, dj := geometry.Dist(pos, pool[i].PositionAt(nowMS)), geometry.Dist(pos, pool[j].PositionAt(nowMS))
				if di != dj {
					return di < dj
				}
				return pool[i].ID < pool[j].ID
			})
			t := pool[0]
			out = append(out, SkillChoice{Slot: 2, Point: t.PositionAt(nowMS), TargetID: t.ID})
		}
		if actor.MP >= 30 {
			var linkable []*arena.TankActor
			for _, ally := range others {
				if geometry.Dist(pos, ally.PositionAt(nowMS)) <= 336 && (ActorHPRatio(ally) < 0.8 || hp < 0.8) {
					linkable = append(linkable, ally)
				}
			}
			if len(linkable) > 0 {
				sort.SliceStable(linkable, func(i, j int) bool {
					ri, rj := ActorHPRatio(linkable[i]), ActorHPRatio(linkable[j])
					if ri != rj {
						return ri < rj
					}
					return linkable[i].ID < linkable[j].ID
				})
				t := linkable[0]
				out = append(out, SkillChoice{Slot: 10, Point: t.PositionAt(nowMS), TargetID: t.ID})
			}
		}
		return out, true
	case 10000085:
		friends := aiFriends(a, actor, nowMS, 600)
		var eligible []*arena.TankActor
		for _, ally := range friends {
			if geometry.Dist(pos, ally.PositionAt(nowMS)) <= 480 {
				eligible = append(eligible, ally)
			}
		}
		var urgent, shield []*arena.TankActor
		for _, ally := range eligible {
			ap := ally.PositionAt(nowMS)
			if ActorHPRatio(ally) < 0.32 && !ally.HasBuff(359301, nowMS) && aiThreats(ap, seen, 480) > 0 {
				urgent = append(urgent, ally)
			}
			if !ally.HasBuff(359201, nowMS) && (aiControlled(a, ally, nowMS) || ActorHPRatio(ally) < 0.72 || (ActorHPRatio(ally) < 0.9 && aiThreats(ap, seen, 360) > 0)) {
				shield = append(shield, ally)
			}
		}
		var out []SkillChoice
		if len(urgent) > 0 {
			sort.SliceStable(urgent, func(i, j int) bool {
				ri, rj := ActorHPRatio(urgent[i]), ActorHPRatio(urgent[j])
				if ri != rj {
					return ri < rj
				}
				return urgent[i].ID < urgent[j].ID
			})
			t := urgent[0]
			out = append(out, SkillChoice{Slot: 2, Point: t.PositionAt(nowMS), TargetID: t.ID})
		}
		if len(shield) > 0 {
			sort.SliceStable(shield, func(i, j int) bool {
				ci, cj := 0.0, 0.0
				if aiControlled(a, shield[i], nowMS) {
					ci = 0.25
				}
				if aiControlled(a, shield[j], nowMS) {
					cj = 0.25
				}
				si, sj := ActorHPRatio(shield[i])-ci, ActorHPRatio(shield[j])-cj
				if si != sj {
					return si < sj
				}
				return shield[i].ID < shield[j].ID
			})
			t := shield[0]
			out = append(out, SkillChoice{Slot: 1, Point: t.PositionAt(nowMS), TargetID: t.ID})
		}
		return out, true

	// AI04
	case 10000034:
		if !actor.HasBuff(308601, nowMS) && (hp < 0.45 || (hp < 0.8 && aiNear(pos, seen, 300) > 0)) {
			return []SkillChoice{{Slot: 2, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true
	case 10000066:
		combat := 0
		combat140 := 0
		for _, s := range seen {
			if !s.Barrier && !s.Structure {
				if geometry.Dist(pos, s.Pos) <= 200 {
					combat++
				}
				if geometry.Dist(pos, s.Pos) <= 140 {
					combat140++
				}
			}
		}
		if actor.HasBuff(341201, nowMS) {
			if actor.MP < 20 || combat == 0 {
				return []SkillChoice{{Slot: 1, Point: pos, TargetID: actor.ID}}, true
			}
		} else if actor.MP >= 30 && combat140 > 0 {
			return []SkillChoice{{Slot: 1, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true

	// AI06
	case 10000107:
		covered := aiFriends(a, actor, nowMS, 432)
		wounded := 0
		trigger := false
		for _, ally := range covered {
			if aiControlled(a, ally, nowMS) || ActorHPRatio(ally) < 0.55 {
				trigger = true
				break
			}
			if ActorHPRatio(ally) < 0.8 {
				wounded++
			}
		}
		if trigger || wounded >= 2 {
			return []SkillChoice{{Slot: 2, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true

	// AI07
	case 10000088:
		if !actor.HasBuff(362401, nowMS) && ((aiNear(pos, seen, 650) > 0 && !recovering) || aiIncoming(actor, brain, nowMS)) {
			return []SkillChoice{{Slot: 10, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true
	case 10000105:
		if !actor.HasBuff(380401, nowMS) && aiIncoming(actor, brain, nowMS) {
			return []SkillChoice{{Slot: 10, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true

	// AI08
	case 10000078:
		if !aiActorBusy(actor, nowMS) && (actor.MP <= 50 || (hp < 0.5 && aiNear(pos, seen, 480) > 0) || actor.Blocked(a, "attack", nowMS)) {
			pt := pos
			if brain != nil && brain.HasGoal {
				pt = brain.Goal
			}
			if pt == pos {
				pt = geometry.Point{X: pos.X + 1, Y: pos.Y}
			}
			end := ptF(actor.MoveDestination(a, pos, aiAimed(pos, pt, 336, true), nowMS))
			if aiSafeEndpoint(a, actor, brain, seen, end, nowMS, true) {
				return []SkillChoice{{Slot: 10, Point: pt, TargetID: actor.ID}}, true
			}
		}
		return nil, true

	// AI09
	case 10000030, 10000114:
		if (actor.TankID == 10000030 && actor.HasBuff(305202, nowMS)) ||
			(actor.TankID == 10000114 && (actor.HasBuff(390201, nowMS) || actor.HasBuff(390304, nowMS))) {
			return nil, true
		}
		minD := 10000.0
		for _, s := range seen {
			if !s.NPCTarget {
				if d := geometry.Dist(pos, s.Pos); d < minD {
					minD = d
				}
			}
		}
		if minD < 600 && (recovering || aiIncoming(actor, brain, nowMS) || (minD > 300 && minD < 600)) {
			return []SkillChoice{{Slot: 1, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true

	// AI10
	case 10000059:
		if !actor.HasBuff(334301, nowMS) {
			closeCount := aiNear(pos, seen, 400)
			friends := 0
			for _, ally := range allies {
				if geometry.Dist(pos, ally.PositionAt(nowMS)) <= 400 {
					friends++
				}
			}
			if hp < 0.55 && (closeCount == 0 || closeCount <= friends || hp < 0.22) {
				return []SkillChoice{{Slot: 2, Point: pos, TargetID: actor.ID}}, true
			}
		}
		return nil, true
	case 10000070:
		if !actor.HasBuff(344401, nowMS) && !actor.HasBuff(344101, nowMS) && hp < 0.45 && (aiIncoming(actor, brain, nowMS) || aiNear(pos, seen, 400) > 0) {
			return []SkillChoice{{Slot: 10, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true
	case 10000076:
		if !actor.HasBuff(350301, nowMS) && (hp < 0.65 || (actor.Blocked(a, "attack", nowMS) && (aiNear(pos, seen, 400) > 0 || aiIncoming(actor, brain, nowMS)))) {
			return []SkillChoice{{Slot: 2, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true

	// AI11
	case 10000042:
		if (recovering || hp < 0.3) && aiNear(pos, seen, 600) > 0 {
			if ch, ok := aiAllyEscape(a, actor, allies, seen, brain, nowMS); ok {
				return []SkillChoice{ch}, true
			}
		}
		if !actor.HasBuff(316301, nowMS) {
			var close []ContactSample
			for _, s := range seen {
				if !s.NPCTarget && geometry.Dist(pos, s.Pos) <= 432 {
					close = append(close, s)
				}
			}
			if len(close) >= 2 || (len(close) > 0 && (hp < 0.55 || aiNear(pos, close, 170) > 0)) {
				return []SkillChoice{{Slot: 2, Point: pos, TargetID: actor.ID}}, true
			}
		}
		return nil, true

	// AI12
	case 10000061:
		var out []SkillChoice
		wounded := false
		allyHeal := false
		for _, ally := range allies {
			d := geometry.Dist(pos, ally.PositionAt(nowMS))
			r := ActorHPRatio(ally)
			if d <= 240 && r < 0.6 {
				wounded = true
			}
			if d <= 336 && r < 0.8 {
				allyHeal = true
			}
		}
		if (wounded && aiNear(pos, seen, 480) > 0) || (hp < 0.45 && aiNear(pos, seen, 360) > 0) {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		if hp < 0.85 || allyHeal {
			out = append(out, SkillChoice{Slot: 1, Point: pos, TargetID: actor.ID})
		}
		return out, true
	case 10000093:
		if !actor.HasBuff(368403, nowMS) && !IsRecastSlot(a, actor, 10, nowMS) && !actor.HasBuff(368401, nowMS) && aiNear(pos, seen, 480) > 0 && (hp < 0.75 || aiNear(pos, seen, 280) > 0) {
			return []SkillChoice{{Slot: 10, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true

	// AI13
	case 10000090, 10000053, 10000104, 10000102:
		if actor.TankID == 10000090 && hp < 0.5 {
			return []SkillChoice{{Slot: 2, Point: pos, TargetID: actor.ID}}, true
		}
		if recovering && len(seen) > 0 {
			best := seen[0]
			bestD := geometry.Dist(pos, best.Pos)
			for _, s := range seen[1:] {
				if d := geometry.Dist(pos, s.Pos); d < bestD {
					best = s
					bestD = d
				}
			}
			slot, length, fixed := 1, 480.0, false
			switch actor.TankID {
			case 10000090:
				slot, length, fixed = 10, 336, false
			case 10000104:
				slot, length, fixed = 1, 336, false
			case 10000102:
				slot, length, fixed = 1, 480, true
			}
			if pt, ok := aiMobility(a, actor, brain, best, seen, best.Pos, true, nowMS, length, fixed, false); ok {
				return []SkillChoice{{Slot: slot, Point: pt, TargetID: best.ID}}, true
			}
		}
		return nil, true

	// AI14
	case 10000033:
		if actor.HasBuff(307301, nowMS) {
			if recovering || hp < 0.3 || aiMustTravel(actor, brain, nowMS, 36) || aiNear(pos, seen, 720) == 0 || actor.MP < 10 {
				return []SkillChoice{{Slot: 2, Point: pos, TargetID: actor.ID}}, true
			}
			return nil, true
		}
		if len(seen) > 0 && aiNear(pos, seen, 480) == 0 {
			var best *arena.TankActor
			bestCount := 0
			for _, ally := range allies {
				if ally.Alive && geometry.Dist(pos, ally.PositionAt(nowMS)) <= 480 {
					c := aiNear(ally.PositionAt(nowMS), seen, 144)
					if c > bestCount {
						bestCount = c
						best = ally
					}
				}
			}
			if best != nil {
				return []SkillChoice{{Slot: 10, Point: best.PositionAt(nowMS), TargetID: best.ID}}, true
			}
		}
		return nil, true
	case 10000052:
		pool := append([]*arena.TankActor{actor}, allies...)
		var best *arena.TankActor
		bestRatio := 0.6
		for _, ally := range pool {
			if ally.Alive && geometry.Dist(pos, ally.PositionAt(nowMS)) <= 480 {
				if r := ActorHPRatio(ally); r < bestRatio {
					bestRatio = r
					best = ally
				}
			}
		}
		if best != nil {
			return []SkillChoice{{Slot: 1, Point: best.PositionAt(nowMS), TargetID: best.ID}}, true
		}
		return nil, true
	case 10000095:
		if recovering && len(seen) > 0 {
			best := seen[0]
			bestD := geometry.Dist(pos, best.Pos)
			for _, s := range seen[1:] {
				if d := geometry.Dist(pos, s.Pos); d < bestD {
					best = s
					bestD = d
				}
			}
			if pt, ok := aiMobility(a, actor, brain, best, seen, best.Pos, true, nowMS, 300, false, false); ok {
				return []SkillChoice{{Slot: 1, Point: pt, TargetID: best.ID}}, true
			}
		}
		return nil, true

	// AI15
	case 10000035:
		if (recovering || hp < 0.4) && (aiNear(pos, seen, 300) > 0 || aiIncoming(actor, brain, nowMS)) {
			return []SkillChoice{{Slot: 1, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true
	case 10000087:
		if recovering && len(seen) > 0 {
			goal := pos
			if brain != nil && brain.HasGoal {
				goal = brain.Goal
			}
			if geometry.Dist(pos, goal) >= 144 {
				return []SkillChoice{{Slot: 1, Point: goal, TargetID: actor.ID}}, true
			}
		}
		return nil, true

	// AI16
	case 10000050:
		if hp >= 0.55 && !aiMustTravel(actor, brain, nowMS, 144) && (aiNear(pos, seen, 264) > 0 || aiIncoming(actor, brain, nowMS)) {
			return []SkillChoice{{Slot: 1, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true
	case 10000109:
		if hp < 0.4 || (hp < 0.7 && len(seen) == 0 && !aiMustTravel(actor, brain, nowMS, 144)) {
			return []SkillChoice{{Slot: 1, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true
	case 10000080:
		if actor.HasBuff(354121, nowMS) {
			return nil, true
		}
		if ch, ok := aiRescuePortal(a, actor, allies, seen, brain, nowMS); ok {
			return []SkillChoice{ch}, true
		}
		pool := append([]*arena.TankActor{actor}, allies...)
		var best *arena.TankActor
		bestRatio := 0.65
		for _, ally := range pool {
			if ally.Alive && !ally.InStasis(nowMS) && !ally.IsUntargetable(a, nowMS) && !ally.HasBuff(354209, nowMS) && geometry.Dist(pos, ally.PositionAt(nowMS)) <= 480 {
				if r := ActorHPRatio(ally); r < bestRatio {
					bestRatio = r
					best = ally
				}
			}
		}
		if best != nil {
			return []SkillChoice{{Slot: 1, Point: best.PositionAt(nowMS), TargetID: best.ID}}, true
		}
		return nil, true

	// AI17
	case 10000057:
		if !actor.HasBuff(332221, nowMS) && (aiIncoming(actor, brain, nowMS) || (hp < 0.4 && aiNear(pos, seen, 360) > 0)) {
			return []SkillChoice{{Slot: 1, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true
	case 10000091:
		if recovering && aiNear(pos, seen, 240) > 0 {
			return []SkillChoice{{Slot: 10, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true

	// AI18
	case 10000084:
		if (recovering || hp < 0.4) && actor.HasBuff(358902, nowMS) {
			return nil, true
		}
		danger := aiIncoming(actor, brain, nowMS)
		threatCount := 0
		for _, s := range seen {
			if !s.NPCTarget && geometry.Dist(pos, s.Pos) <= 600 {
				threatCount++
			}
		}
		defensive := (recovering || hp < 0.45) && (threatCount > 0 || danger)
		if actor.MP >= 20 && actor.CooldownEnd(1) <= nowMS && !actor.SkillSealed(a, 1, nowMS) && (danger || aiNear(pos, seen, 480) > 0) && !actor.HasBuff(358921, nowMS) {
			return []SkillChoice{{Slot: 1, Point: pos, TargetID: actor.ID}}, true
		}
		if defensive && actor.MP >= 50 && actor.CooldownEnd(2) <= nowMS && !actor.SkillSealed(a, 2, nowMS) && !actor.HasBuff(358902, nowMS) {
			return []SkillChoice{{Slot: 2, Point: pos, TargetID: actor.ID}}, true
		}
		return nil, true

	// AI20
	case 10000113:
		var friends []*arena.TankActor
		for _, ally := range allies {
			if ally.Alive && !ally.InStasis(nowMS) && ally.NPCTemplateID == 0 && geometry.Dist(pos, ally.PositionAt(nowMS)) <= 480 {
				if a.Map == nil {
					friends = append(friends, ally)
				} else if _, hit := a.Map.WallContact(pos, ally.PositionAt(nowMS), 0, nil, false); !hit {
					friends = append(friends, ally)
				}
			}
		}
		var out []SkillChoice
		var threatened []*arena.TankActor
		for _, ally := range friends {
			if !ally.HasBuff(389301, nowMS) && (aiNear(ally.PositionAt(nowMS), seen, 480) > 0 || (ally.ID == actor.ID && aiIncoming(actor, brain, nowMS))) {
				threatened = append(threatened, ally)
			}
		}
		if len(threatened) > 0 {
			sort.SliceStable(threatened, func(i, j int) bool { return ActorHPRatio(threatened[i]) < ActorHPRatio(threatened[j]) })
			if recovering || ActorHPRatio(threatened[0]) < 0.65 || len(seen) >= 2 {
				out = append(out, SkillChoice{Slot: 2, Point: threatened[0].PositionAt(nowMS), TargetID: threatened[0].ID})
			}
		}
		var wounded []*arena.TankActor
		for _, ally := range friends {
			if ActorHPRatio(ally) < 0.8 {
				wounded = append(wounded, ally)
			}
		}
		if len(wounded) > 0 {
			sort.SliceStable(wounded, func(i, j int) bool { return ActorHPRatio(wounded[i]) < ActorHPRatio(wounded[j]) })
			t := wounded[0]
			out = append(out, SkillChoice{Slot: 10, Point: t.PositionAt(nowMS), TargetID: t.ID})
		}
		if actor.MP >= 20 {
			var healable []*arena.TankActor
			for _, ally := range allies {
				if ally.ID != actor.ID && ally.Alive && !ally.InStasis(nowMS) && ally.NPCTemplateID == 0 && ActorHPRatio(ally) < 0.8 {
					if d := geometry.Dist(pos, ally.PositionAt(nowMS)); d > 24 && d <= 720 {
						healable = append(healable, ally)
					}
				}
			}
			if len(healable) > 0 {
				sort.SliceStable(healable, func(i, j int) bool { return ActorHPRatio(healable[i]) < ActorHPRatio(healable[j]) })
				t := healable[0]
				out = append(out, SkillChoice{Slot: 0, Point: t.PositionAt(nowMS), TargetID: t.ID})
			}
		}
		return out, true
	}
	return nil, false
}

// ---------------------------------------------------------------------------
// CombatChoices Dispatch (bot_ai01..20)
// ---------------------------------------------------------------------------

func AICombatChoices(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	allies []*arena.TankActor,
	target ContactSample,
	seen []ContactSample,
	dest geometry.Point,
	retreat, blocked bool,
	nowMS int64,
) ([]SkillChoice, bool) {
	if a == nil || actor == nil {
		return nil, false
	}
	pos := actor.PositionAt(nowMS)
	dist := geometry.Dist(pos, target.Pos)
	hp := ActorHPRatio(actor)
	ident := target.ID
	cluster := aiNear(target.Pos, seen, 180)
	var out []SkillChoice

	switch actor.TankID {
	// AI01
	case 10000003:
		if dist <= 192 {
			out = append(out, SkillChoice{Slot: 1, Point: pos, TargetID: actor.ID})
		}
		if !retreat && !blocked && dist <= 336 {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		if retreat && dist < 300 {
			if end, ok := aiDashPoint(a, actor, aiPointAt(pos, target.Pos, -1), 336, nowMS); ok {
				out = append(out, SkillChoice{Slot: 10, Point: end, TargetID: ident})
			}
		} else if !retreat && dist > 210 && dist < 450 {
			if end, ok := aiDashPoint(a, actor, dest, 336, nowMS); ok {
				out = append(out, SkillChoice{Slot: 10, Point: end, TargetID: ident})
			}
		}
		return out, true
	case 10000029:
		if !blocked && dist <= 550 && (dist < 300 || retreat || cluster >= 2) {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000032:
		if dist <= 528 && (cluster >= 2 || target.HP < 0.65 || retreat || dist < 360) {
			out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 528, nowMS), TargetID: ident})
		}
		return out, true
	case 10000041:
		if dist <= 600 && (retreat || dist < 280 || cluster >= 2) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		if dist <= 600 && cluster >= 2 {
			out = append(out, SkillChoice{Slot: 10, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
		}
		if dist <= 600 && (target.HP < 0.4 || retreat) {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000063:
		if retreat || dist < 250 || actor.Blocked(a, "move", nowMS) {
			if end, ok := aiDashPoint(a, actor, aiPointAt(pos, target.Pos, -1), 264, nowMS); ok && geometry.Dist(end, target.Pos) > dist+48 {
				out = append(out, SkillChoice{Slot: 10, Point: end, TargetID: ident})
			}
		}
		if !blocked && dist <= statFireRange(actor) && !actor.HasBuff(338302, nowMS) && (!retreat || hp < 0.75) {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		if !blocked && dist <= 600 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		return out, true

	// AI02
	case 10000002:
		if dist <= 192 {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: actor.ID})
		}
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 1, Point: aiAimInRange(actor, dest, 480, nowMS), TargetID: ident})
		}
		if dist <= 550 && (target.HP < 0.55 || aiThreats(target.Pos, seen, 240) >= 2) {
			out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 360, nowMS), TargetID: 0})
		}
		return out, true
	case 10000037:
		if !blocked && !retreat && dist <= 650 {
			if pt, ok := aiTurretPoint(a, actor, target, nowMS); ok {
				out = append(out, SkillChoice{Slot: 10, Point: pt, TargetID: 0})
			}
		}
		return out, true
	case 10000073:
		if dist <= 600 {
			out = append(out, SkillChoice{Slot: 1, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
		}
		if !retreat && hp > 0.55 {
			var front []*arena.TankActor
			for _, ally := range aiFriends(a, actor, nowMS, 1200) {
				if ally.ID != actor.ID && geometry.Dist(ally.PositionAt(nowMS), target.Pos) <= 216 {
					front = append(front, ally)
				}
			}
			if len(front) > 0 {
				sort.SliceStable(front, func(i, j int) bool {
					di, dj := geometry.Dist(front[i].PositionAt(nowMS), target.Pos), geometry.Dist(front[j].PositionAt(nowMS), target.Pos)
					if di != dj {
						return di < dj
					}
					return front[i].ID < front[j].ID
				})
				out = append(out, SkillChoice{Slot: 2, Point: front[0].PositionAt(nowMS), TargetID: front[0].ID})
			}
		}
		return out, true
	case 10000085:
		if dist <= 600 && actor.MP >= 50 && (actor.MP >= 100 || target.HP < 0.65 || retreat) {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: ident})
		}
		return out, true

	// AI03
	case 10000039:
		if dist <= 600 && (target.Marks == 2 || retreat || cluster >= 2 || dist < 320) {
			out = append(out, SkillChoice{Slot: 10, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
		}
		if dist <= 700 && (cluster >= 2 || target.Controlled || target.HP < 0.55) {
			out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 720, nowMS), TargetID: ident})
		}
		if dist <= 600 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000047:
		if dist <= 230 {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		if (retreat && dist < 300) || (!retreat && dist > 270 && dist < 540) {
			if pt, ok := aiJumpPoint(a, actor, dest, target, seen, retreat, nowMS); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		if dist <= 600 && (target.Marks >= 3 || retreat || cluster >= 2) {
			out = append(out, SkillChoice{Slot: 10, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
		}
		return out, true
	case 10000043:
		if dist <= BasicRange(actor, nowMS) && !blocked && !actor.HasBuff(317402, nowMS) {
			out = append(out, SkillChoice{Slot: 10, Point: aiAimInRange(actor, dest, 552, nowMS), TargetID: ident})
		}
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 1, Point: aiAimInRange(actor, dest, 480, nowMS), TargetID: ident})
		}
		if dist <= 940 && !retreat && (target.HP < 0.55 || cluster >= 2 || target.Controlled) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000069:
		marked := 0
		for _, s := range seen {
			if s.Marks >= 4 && geometry.Dist(pos, s.Pos) <= 600 {
				marked++
			}
		}
		if dist <= 600 && (target.Marks >= 7 || marked >= 2 || (target.Marks >= 4 && target.HP < 0.55) || (dist < 360 && (retreat || hp < 0.55))) {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: ident})
		}
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 10, Point: aiAimInRange(actor, dest, 480, nowMS), TargetID: ident})
		}
		if dist <= BasicRange(actor, nowMS) && !actor.HasBuff(343201, nowMS) {
			out = append(out, SkillChoice{Slot: 1, Point: pos, TargetID: actor.ID})
		}
		return out, true
	case 10000089:
		if dist <= 270 && (!retreat || hp < 0.5) {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		if (retreat && dist < 300) || (!retreat && dist > 300 && dist < 600) {
			if pt, ok := aiJumpPoint(a, actor, dest, target, seen, retreat, nowMS); ok {
				out = append(out, SkillChoice{Slot: 10, Point: pt, TargetID: ident})
			}
		}
		if dist <= 600 && !blocked {
			out = append(out, SkillChoice{Slot: 1, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
		}
		return out, true

	// AI04
	case 10000034:
		if dist <= 190 {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: actor.ID})
		}
		if (retreat && dist < 320) || (!retreat && dist > 220 && dist < 550) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 408, false, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		return out, true
	case 10000036:
		if actor.HasBuff(310211, nowMS) && dist > 192 {
			return nil, true
		}
		if !retreat && !blocked && dist <= 185 && actor.HasBuff(310111, nowMS) {
			out = append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident})
		}
		if dist <= 210 {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: actor.ID})
		}
		if (retreat && dist < 320) || (!retreat && dist > 220 && dist < 560) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 384, true, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		if retreat && dist < 260 {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, true, nowMS, 264, false, true); ok {
				out = append(out, SkillChoice{Slot: 2, Point: pt, TargetID: ident})
			}
		} else if !retreat && dist <= 430 && (cluster >= 2 || target.HP < 0.55 || dist < 200) {
			pt := aiAimInRange(actor, dest, 264, nowMS)
			end := ptF(actor.BlinkDestination(a, pos, pt, nowMS))
			if geometry.Dist(end, target.Pos) <= 185 && mobilityGoalOK(brain, pos, end) {
				out = append(out, SkillChoice{Slot: 2, Point: pt, TargetID: ident})
			}
		}
		return out, true
	case 10000046:
		if dist <= 335 && (!retreat || actor.HasBuff(320101, nowMS)) {
			out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 360, nowMS), TargetID: ident})
		}
		if dist <= 350 {
			out = append(out, SkillChoice{Slot: 1, Point: aiAimInRange(actor, dest, 360, nowMS), TargetID: ident})
		}
		return out, true
	case 10000066:
		if actor.ForcedUntil.Active && nowMS < actor.ForcedUntil.AtMS {
			return nil, true
		}
		escape := retreat || (dist < 300 && (hp < 0.45 || actor.Blocked(a, "attack", nowMS)))
		if (escape && dist < 360) || (!escape && dist > 200 && dist < 520) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, escape, nowMS, 336, true, false); ok {
				out = append(out, SkillChoice{Slot: 10, Point: pt, TargetID: ident})
			}
		} else if dist < 240 && (hp < 0.65 || actor.MP < 40) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, true, nowMS, 336, true, false); ok {
				out = append(out, SkillChoice{Slot: 10, Point: pt, TargetID: ident})
			}
		}
		if dist <= 590 && (cluster >= 2 || target.HP < 0.65 || hp < 0.65 || actor.MP < 40) {
			out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
		}
		return out, true
	case 10000103:
		if dist <= 235 {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: actor.ID})
		}
		if (retreat && dist < 320) || (!retreat && dist > 210 && dist < 520) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 408, false, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		if dist <= 680 && (cluster >= 2 || target.HP < 0.6 || retreat || dist < 300) {
			out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 720, nowMS), TargetID: ident})
		}
		return out, true

	// AI05
	case 10000067:
		if dist <= 225 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if dist <= 470 && (cluster >= 2 || retreat || target.HP < 0.55) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		if (retreat && dist < 320) || (!retreat && dist > 240 && dist < 500) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 360, true, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		return out, true
	case 10000075:
		second := actor.HasBuff(349204, nowMS)
		if second && dist <= 160 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		if !blocked && dist <= BasicRange(actor, nowMS) && actor.HasBuff(349111, nowMS) {
			out = append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident})
		}
		if dist <= 160 && !retreat {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		if !second && ((retreat && dist < 320) || (!retreat && dist > 180 && dist < 390)) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 240, false, true); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		if dist <= 700 && (retreat || cluster >= 2 || target.HP < 0.55) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 720, false, true); ok {
				out = append(out, SkillChoice{Slot: 2, Point: pt, TargetID: ident})
			} else if !retreat && dist < 180 {
				pt := aiAimInRange(actor, dest, 120, nowMS)
				if mobilityGoalOK(brain, pos, ptF(actor.BlinkDestination(a, pos, pt, nowMS))) {
					out = append(out, SkillChoice{Slot: 2, Point: pt, TargetID: ident})
				}
			}
		}
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000077:
		if !actor.HasBuff(351401, nowMS) && aiIncoming(actor, brain, nowMS) {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if !blocked && dist <= 330 && target.MarkMatch {
			out = append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident})
		}
		if (retreat && dist < 360) || (!retreat && dist > 280 && dist < 600) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 456, true, true); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000081:
		if (retreat && dist < 450) || dist < 196 || (actor.MP < 25 && dist < 840) {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: actor.ID})
		}
		for _, s := range seen {
			if !s.Objective && geometry.Dist(pos, s.Pos) <= 1200 && (s.MarkMatch || s.HP < 0.5) {
				out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
				break
			}
		}
		if dist <= 820 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000096:
		if dist <= 210 && (!retreat || hp < 0.5) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		if !blocked && dist <= BasicRange(actor, nowMS) && actor.HasBuff(371121, nowMS) {
			out = append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident})
		}
		if (retreat && dist < 350) || (!retreat && dist > 230 && dist < 490) {
			dir := dest
			if retreat {
				dir = aiPointAt(pos, target.Pos, -1)
			}
			req := aiAimed(pos, dir, 336, true)
			wallOK := a.Map == nil
			if !wallOK {
				w, hit := a.Map.WallContact(pos, req, 36, nil, false)
				wallOK = !hit || w*336 >= math.Max(72, dist-50)
			}
			if wallOK {
				if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 336, true, false); ok {
					out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
				}
			}
		}
		if (retreat && dist < 350) || (!retreat && dist > 210 && dist < 450) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 360, false, true); ok {
				out = append(out, SkillChoice{Slot: 10, Point: pt, TargetID: ident})
			}
		}
		return out, true
	case 10000099:
		if dist <= 470 {
			out = append(out, SkillChoice{Slot: 10, Point: aiAimInRange(actor, dest, 480, nowMS), TargetID: ident})
		}
		if (retreat && dist < 320) || (!retreat && dist > 210 && dist < 500) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 360, true, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		if !retreat && dist < 430 && (cluster >= 2 || dist < 230) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		return out, true

	// AI06
	case 10000045:
		if dist <= 288 {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: ident})
		}
		if dist <= 420 {
			out = append(out, SkillChoice{Slot: 1, Point: aiAimInRange(actor, dest, 360, nowMS), TargetID: ident})
		}
		return out, true
	case 10000074:
		if (retreat && dist < 360) || (!retreat && dist > 240 && dist < 600) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 360, true, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident}, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000107:
		if dist <= 400 && (cluster >= 2 || target.HP < 0.5) {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: ident})
		}
		if dist <= 600 {
			out = append(out, SkillChoice{Slot: 10, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident}, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000086:
		if (retreat && dist < 360) || (!retreat && dist > 240 && dist < 550) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 336, false, true); ok {
				out = append(out, SkillChoice{Slot: 2, Point: pt, TargetID: ident})
			}
		}
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if dist <= 600 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000106:
		if actor.HasBuff(381303, nowMS) {
			return nil, true
		}
		if dist < 300 && (retreat || dist < 200) {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		if dist <= 600 {
			ring := aiPointAt(pos, dest, (geometry.Dist(pos, dest)+100)/math.Max(1, geometry.Dist(pos, dest)))
			out = append(out, SkillChoice{Slot: 10, Point: aiAimInRange(actor, ring, 600, nowMS), TargetID: ident})
		}
		if !retreat && dist <= 600 && (cluster >= 2 || target.Controlled) {
			out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
		}
		if dist <= 350 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		return out, true

	// AI07
	case 10000105:
		if dist <= BasicRange(actor, nowMS) && actor.HasBuff(380301, nowMS) {
			out = append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident})
		}
		if (retreat && dist < 360) || (!retreat && dist > 220 && dist < 600) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 480, false, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		if dist <= 250 && !actor.HasBuff(380401, nowMS) {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if dist <= 240 && (!retreat || dist < 160) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000112:
		if dist <= 600 {
			pt := aiAimInRange(actor, dest, 480, nowMS)
			if aiSafeChuE(a, actor, brain, seen, pt, nowMS) {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		if !actor.HasBuff(388401, nowMS) && !retreat && dist <= 450 && actor.MP >= 30 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000058:
		if dist <= 600 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		if dist <= 460 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if dist <= 570 && actor.MP >= 50 && (cluster >= 2 || dist <= 420) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000088:
		if dist <= 600 {
			out = append(out, SkillChoice{Slot: 1, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
		}
		if !retreat && dist <= 800 && (cluster >= 2 || dist <= 600) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000098:
		if dist <= 360 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if dist <= 720 {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		if dist <= 600 {
			out = append(out, SkillChoice{Slot: 1, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
		}
		return out, true

	// AI08
	case 10000008:
		if actor.DashID != 0 {
			return nil, true
		}
		if actor.HasBuff(303113, nowMS) && !blocked && dist <= statFireRange(actor) && heldBasicAllowed(a, actor, brain, target, dest, retreat, nowMS) {
			out = append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident})
		}
		if dist <= 270 && (!retreat || dist < 180) {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		if (retreat && dist < 300) || (!retreat && dist > 230 && dist < 520) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 360, true, false); ok {
				end := ptF(a.Map.ClipTankMotion(pos, aiAimed(pos, pt, 360, true)))
				if geometry.Dist(pos, end) >= 72 && (retreat || geometry.Dist(end, target.Pos) <= 180) {
					out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
				}
			}
		}
		if dist <= 600 && !actor.HasBuff(303113, nowMS) {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000078:
		if dist <= 144 {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		if actor.DashID == 0 && actor.MP >= 50 && actor.CooldownEnd(1) <= nowMS && (retreat || dist > 190) {
			if pt, ok := aiHookAim(a, actor, brain, target, seen, nowMS, retreat); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		return out, true
	case 10000111:
		if actor.DashID != 0 {
			return nil, true
		}
		if dist <= 570 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if dist <= 660 && (cluster >= 2 || target.HP < 0.6 || dist < 420) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		if (retreat && dist < 380) || (!retreat && dist > 280 && dist < 500 && aiIncoming(actor, brain, nowMS)) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 300, true, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		return out, true

	// AI09
	case 10000030:
		if dist <= 240 {
			end := ptF(actor.MoveDestination(a, pos, aiAimed(pos, aiPointAt(pos, dest, -1), 192, true), nowMS))
			if geometry.Dist(pos, end) >= 72 && mobilityGoalOK(brain, pos, end) && aiNear(end, seen, 300) <= aiNear(pos, seen, 300) {
				out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
			}
		}
		if dist <= 600 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000071:
		if (retreat && dist < 450) || (dist < 230 && (aiIncoming(actor, brain, nowMS) || hp < 0.65)) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, true, nowMS, 336, false, true); ok {
				out = append(out, SkillChoice{Slot: 10, Point: pt, TargetID: ident})
			}
		}
		if dist <= 600 {
			out = append(out, SkillChoice{Slot: 1, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
		}
		if dist <= 650 && (target.HP < 0.65 || aiNear(target.Pos, seen, 180) >= 2 || math.Hypot(target.VelX, target.VelY) > 50) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000114:
		if actor.HasBuff(390204, nowMS) && dist <= 280 && !blocked {
			out = append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident})
		}
		if dist <= 480 && (target.HP < 0.65 || hp < 0.65 || dist < 320) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		if dist <= 408 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if !actor.HasBuff(390201, nowMS) && !actor.HasBuff(390304, nowMS) && dist <= 280 {
			out = append(out, SkillChoice{Slot: 1, Point: pos, TargetID: actor.ID})
		}
		return out, true
	case 10000108:
		if actor.DashID != 0 {
			return nil, true
		}
		if actor.HasBuff(383203, nowMS) && dist <= statFireRange(actor) {
			out = append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident})
		}
		if dist <= 216 {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: actor.ID})
		}
		if (retreat && dist < 450) || (!retreat && dist > 260 && dist < 650) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 720, false, false); ok {
				out = append(out, SkillChoice{Slot: 2, Point: pt, TargetID: ident})
			}
		}
		if (retreat && dist < 400) || (!retreat && (dist > 240 || !actor.HasBuff(383203, nowMS))) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 240, false, true); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		return out, true

	// AI10
	case 10000038:
		if actor.HasBuff(312101, nowMS) {
			return nil, true
		}
		if dist <= 192 {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: actor.ID})
		}
		if !retreat && dist <= 264 {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		if dist > 192 && dist <= 600 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000059:
		if actor.HasBuff(334301, nowMS) || actor.DashID != 0 {
			return nil, true
		}
		if dist <= 192 {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: actor.ID})
		}
		if (retreat && dist < 500) || (!retreat && dist > 260 && dist < 600) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 432, true, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		return out, true
	case 10000070:
		if actor.HasBuff(344401, nowMS) {
			return nil, true
		}
		if !retreat && IsRecastSlot(a, actor, 1, nowMS) {
			for _, s := range seen {
				if s.MarkMatch && geometry.Dist(pos, s.Pos) <= 600 {
					end := ptF(actor.BlinkDestination(a, pos, s.Pos, nowMS))
					if aiSafeEndpoint(a, actor, brain, seen, end, nowMS, false) && (hp >= 0.35 || actor.HasBuff(344101, nowMS)) {
						out = append(out, SkillChoice{Slot: 1, Point: s.Pos, TargetID: s.ID})
						break
					}
				}
			}
		}
		if dist <= 168 {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		if !IsRecastSlot(a, actor, 1, nowMS) && dist <= 600 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000076:
		if hp < 0.2 && !actor.HasBuff(350301, nowMS) {
			return nil, true
		}
		if aiInCone(target.Pos, pos, dest, 408, 60) {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if dist > 0 && dist <= 480 && aiInCone(target.Pos, pos, dest, 480, 12) {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		return out, true

	// AI11
	case 10000051:
		if hp < 0.6 || aiNear(target.Pos, seen, 168) >= 2 || dist < 220 {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 480, false, true); ok {
				out = append(out, SkillChoice{Slot: 2, Point: pt, TargetID: ident})
			}
		}
		if dist <= BasicRange(actor, nowMS) && !blocked {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		if dist <= 540 {
			out = append(out, SkillChoice{Slot: 10, Point: aiAimInRange(actor, dest, 480, nowMS), TargetID: ident})
		}
		return out, true
	case 10000042:
		if !retreat && dist > 144 && dist <= 432 {
			end := ptF(actor.BlinkDestination(a, pos, target.Pos, nowMS))
			if aiSafeEndpoint(a, actor, brain, seen, end, nowMS, false) {
				out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
			}
		}
		if !actor.HasBuff(316301, nowMS) && dist <= 432 {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		return out, true
	case 10000064:
		if !retreat && IsRecastSlot(a, actor, 2, nowMS) {
			var air []ContactSample
			for _, s := range seen {
				if s.Airborne && geometry.Dist(pos, s.Pos) <= 600 {
					air = append(air, s)
				}
			}
			if len(air) > 0 {
				sort.SliceStable(air, func(i, j int) bool {
					di, dj := geometry.Dist(pos, air[i].Pos), geometry.Dist(pos, air[j].Pos)
					if di != dj {
						return di < dj
					}
					return air[i].ID < air[j].ID
				})
				end := ptF(actor.BlinkDestination(a, pos, air[0].Pos, nowMS))
				if aiSafeEndpoint(a, actor, brain, seen, end, nowMS, false) {
					out = append(out, SkillChoice{Slot: 2, Point: air[0].Pos, TargetID: air[0].ID})
				}
			}
		}
		if actor.HasBuff(339111, nowMS) && aiInStrip(target.Pos, pos, dest, 408, 72) {
			out = append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident})
		}
		if !retreat && dist > 180 && dist <= 432 && !target.MarkMatch {
			end := ptF(actor.BlinkDestination(a, pos, target.Pos, nowMS))
			if aiSafeEndpoint(a, actor, brain, seen, end, nowMS, false) {
				out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
			}
		}
		if dist <= 600 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if !actor.HasBuff(339308, nowMS) && dist <= 600 {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		return out, true
	case 10000062:
		if actor.DashID != 0 {
			return nil, true
		}
		if actor.MP >= 100 && dist <= 216 {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 10, Point: aiAimInRange(actor, dest, 480, nowMS), TargetID: ident})
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		if dist <= 540 {
			out = append(out, SkillChoice{Slot: 10, Point: aiAimInRange(actor, dest, 480, nowMS), TargetID: ident})
		}
		return out, true
	case 10000082:
		if hp < 0.65 || dist < 380 || aiNear(target.Pos, seen, 216) >= 2 {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 720, false, true); ok {
				out = append(out, SkillChoice{Slot: 2, Point: pt, TargetID: ident})
			}
		}
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident}, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		return out, true

	// AI12
	case 10000061:
		if actor.DashID != 0 {
			return nil, true
		}
		if dist <= 336 {
			out = append(out, SkillChoice{Slot: 1, Point: pos, TargetID: actor.ID})
		}
		if !retreat && hp > 0.65 && dist > 240 && dist < 550 {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, false, nowMS, 360, true, false); ok {
				out = append(out, SkillChoice{Slot: 10, Point: pt, TargetID: ident})
			}
		}
		return out, true
	case 10000092:
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		if !retreat && dist <= 180 && hp > 0.35 {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: actor.ID})
		}
		if !retreat && dist > 180 && dist <= 480 && (target.MarkMatch || aiNear(target.Pos, seen, 264) >= 2 || target.HP < 0.5) {
			end := ptF(actor.BlinkDestination(a, pos, target.Pos, nowMS))
			if aiSafeEndpoint(a, actor, brain, seen, end, nowMS, false) {
				out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
			}
		}
		return out, true
	case 10000044:
		if actor.HasBuff(318201, nowMS) && dist <= BasicRange(actor, nowMS) {
			out = append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident})
		}
		if dist <= BasicRange(actor, nowMS) {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		if dist <= 600 && (aiNear(target.Pos, seen, 144) >= 2 || target.HP < 0.65 || dist < 420) {
			out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
		}
		if retreat || (dist > 190 && dist <= 480) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 480, false, false); ok {
				length := math.Max(1, geometry.Dist(pos, pt))
				dx, dy := (pt.X-pos.X)/length, (pt.Y-pos.Y)/length
				back := ptF(actor.MoveDestination(a, target.Pos, geometry.Point{X: target.Pos.X - 240*dx, Y: target.Pos.Y - 240*dy}, nowMS))
				if retreat || mobilityGoalOK(brain, pos, back) {
					out = append(out, SkillChoice{Slot: 10, Point: pt, TargetID: ident})
				}
			}
		}
		return out, true
	case 10000093:
		if actor.HasBuff(368403, nowMS) && retreat {
			return nil, true
		}
		if IsRecastSlot(a, actor, 2, nowMS) && dist <= 600 {
			out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
		} else if !actor.HasBuff(368301, nowMS) && actor.MP >= 100 && (dist <= 192 || (aiNear(pos, seen, 360) >= 2 && hp < 0.6)) {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		if retreat || (dist > 200 && dist <= 560) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 432, true, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		return out, true

	// AI13
	case 10000049:
		if target.TransformerCombo && dist <= 960 {
			out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 960, nowMS), TargetID: ident})
		}
		if target.TransformerE && dist <= 720 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if target.TransformerR && dist <= 720 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		if dist <= 720 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident}, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if dist <= 960 && (aiNear(target.Pos, seen, 192) >= 2 || target.HP < 0.5) {
			out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 960, nowMS), TargetID: ident})
		}
		return out, true
	case 10000053:
		if dist <= 240 && len(seen) > 0 {
			closest := seen[0]
			bestD := geometry.Dist(pos, closest.Pos)
			for _, s := range seen[1:] {
				d := geometry.Dist(pos, s.Pos)
				if d < bestD || (d == bestD && s.ID < closest.ID) {
					closest = s
					bestD = d
				}
			}
			pt := pos
			if aiNear(closest.Pos, seen, 120) >= 2 {
				pt = closest.Pos
			}
			out = append(out, SkillChoice{Slot: 2, Point: pt, TargetID: closest.ID})
		}
		if retreat || (dist > 200 && dist <= 560) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 480, false, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		return out, true
	case 10000090:
		if dist <= 300 {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		reach := 480.0
		if actor.HasBuff(365405, nowMS) {
			reach = 528.0
		}
		if dist <= reach {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		if retreat || (dist > 170 && dist <= 480) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 336, false, false); ok {
				out = append(out, SkillChoice{Slot: 10, Point: pt, TargetID: ident})
			}
		}
		return out, true
	case 10000104:
		if retreat {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, true, nowMS, 336, false, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		if dist <= statFireRange(actor) {
			if actor.MP <= 30 || !retreat {
				if pt, ok := aiFalconReloadDash(a, actor, brain, seen, dest, nowMS); ok {
					out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
				}
			}
			if dist <= 600 {
				out = append(out, SkillChoice{Slot: 10, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
			}
			if !target.MarkMatch && actor.MP >= 30 {
				out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
			}
			if !blocked {
				out = append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident})
			}
		}
		return out, true
	case 10000102:
		if dist <= 360 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if !retreat && dist <= 540 && actor.MP >= 60 {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		if retreat || (dist > 280 && dist <= 540) {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 480, true, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		return out, true

	// AI14
	case 10000033:
		if actor.HasBuff(307301, nowMS) {
			if retreat {
				return []SkillChoice{{Slot: 2, Point: pos, TargetID: actor.ID}}, true
			}
			if dist <= 720 {
				out = append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident})
			}
		}
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if dist <= 420 {
			out = append(out, SkillChoice{Slot: 1, Point: aiAimInRange(actor, dest, 360, nowMS), TargetID: ident})
		}
		if !retreat && !blocked && dist <= 720 && hp >= 0.4 && actor.MP >= 60 && !actor.HasBuff(307301, nowMS) && !aiMustTravel(actor, brain, nowMS, 36) {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		return out, true
	case 10000101:
		if dist <= 720 && (retreat || dist < 360) {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		if !retreat && !blocked && dist <= 960 {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		if dist < 300 {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: ident})
		}
		return out, true
	case 10000060:
		if !retreat {
			out = append(out, AIStructureChoices(a, actor, brain, target, seen, dest, nowMS)...)
		}
		if dist <= 600 {
			if aiNear(target.Pos, seen, 240) >= 2 || retreat {
				out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
			}
			if !blocked {
				out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
			}
		}
		return out, true
	case 10000095:
		if retreat {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, true, nowMS, 300, false, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		} else {
			out = append(out, AIStructureChoices(a, actor, brain, target, seen, dest, nowMS)...)
		}
		if dist <= 600 && (aiNear(target.Pos, seen, 192) >= 2 || retreat || target.HP < 0.65) {
			out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
		}
		return out, true

	// AI15
	case 10000035:
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		if dist <= 600 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if dist <= 144 {
			out = append(out, SkillChoice{Slot: 1, Point: pos, TargetID: actor.ID})
		}
		return out, true
	case 10000040:
		if dist <= 192 {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		if dist <= 168 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if retreat || dist > 200 {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 360, true, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		return out, true
	case 10000072:
		if dist <= 168 && retreat {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if dist <= statFireRange(actor) && !blocked && (actor.HasBuff(346131, nowMS) || actor.HasBuff(346121, nowMS)) {
			return append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident}), true
		}
		if dist <= 840 && (dist >= 360 || aiNear(target.Pos, seen, 120) >= 2) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident})
		}
		if dist <= 600 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000087:
		if dist <= 192 && !target.MarkMatch {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if dist <= 192 {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: ident}, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		if dist <= 720 {
			pt := dest
			if retreat {
				pt = pos
				if brain != nil && brain.HasGoal {
					pt = brain.Goal
				}
			}
			if pt != pos {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		return out, true

	// AI16
	case 10000050:
		if dist <= 480 {
			pt := dest
			if retreat && brain != nil && brain.HasGoal {
				pt = brain.Goal
			}
			out = append(out, SkillChoice{Slot: 10, Point: aiAimInRange(actor, pt, 480, nowMS), TargetID: ident})
		}
		if dist <= 264 && !retreat && !aiMustTravel(actor, brain, nowMS, 144) {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		return out, true
	case 10000109:
		if actor.HasBuff(384201, nowMS) || actor.HasBuff(384301, nowMS) || actor.DashID != 0 {
			return nil, true
		}
		if dist <= 192 {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: actor.ID})
		}
		if !retreat && !target.Objective && !target.Robo {
			if pt, ok := aiAttachDirection(a, actor, brain, aiFriends(a, actor, nowMS, 1200), seen, dest, ident, nowMS); ok {
				out = append(out, SkillChoice{Slot: 2, Point: pt, TargetID: ident})
			}
		}
		return out, true
	case 10000083:
		if target.MarkMatch && actor.HasBuff(357406, nowMS) && dist <= 600 && !blocked {
			out = append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident})
		}
		if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 600, false, true); ok {
			out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
		}
		if dist <= 600 {
			if !retreat {
				out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
			}
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
		}
		return out, true
	case 10000080:
		if actor.HasBuff(354121, nowMS) && retreat {
			return nil, true
		}
		if dist <= 480 {
			if target.DoraE {
				out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 480, nowMS), TargetID: ident})
			}
			out = append(out,
				SkillChoice{Slot: 1, Point: aiAimInRange(actor, dest, 480, nowMS), TargetID: ident},
				SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 480, nowMS), TargetID: ident},
			)
		}
		return out, true

	// AI17
	case 10000057:
		if !actor.HasBuff(332221, nowMS) && dist <= 360 {
			out = append(out, SkillChoice{Slot: 1, Point: pos, TargetID: actor.ID})
		}
		if !target.NPCTarget && dist <= 360 && !retreat {
			out = append(out, SkillChoice{Slot: 10, Point: target.Pos, TargetID: ident})
		}
		return out, true
	case 10000091:
		landing := ptF(actor.MoveDestination(a, pos, target.Pos, nowMS))
		if !target.NPCTarget && !target.CaoHeld && dist <= 264 && !retreat && !aiMustTravel(actor, brain, nowMS, 144) &&
			geometry.Dist(landing, target.Pos) <= 72 && aiSafeEndpoint(a, actor, brain, seen, landing, nowMS, false) {
			out = append(out, SkillChoice{Slot: 2, Point: target.Pos, TargetID: ident})
		}
		if dist <= 240 {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: actor.ID})
		}
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 1, Point: aiAimInRange(actor, dest, 480, nowMS), TargetID: ident})
		}
		return out, true
	case 10000115:
		if actor.HasBuff(391111, nowMS) && dist <= 480 && !blocked {
			return []SkillChoice{{Slot: 0, Point: dest, TargetID: ident}}, true
		}
		if hp <= 0.18 {
			return nil, true
		}
		if dist <= 192 && !actor.HasBuff(391307, nowMS) {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		if dist <= 480 {
			if !target.MarkMatch || aiIncoming(actor, brain, nowMS) {
				out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: ident})
			}
			if !retreat && hp >= 0.45 && dist > 192 {
				if pt, ok := aiHookPoint(a, actor, brain, seen, target, dest, nowMS); ok {
					out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
				}
			}
		}
		return out, true

	// AI18
	case 10000084:
		if (retreat || hp < 0.4) && actor.HasBuff(358902, nowMS) {
			return nil, true
		}
		reqMP := 50
		if retreat {
			reqMP = 70
		}
		if dist <= 480 && actor.MP >= reqMP {
			slow := math.Hypot(target.VelX, target.VelY) < 90
			caught := target.ZhugeLift || target.ZhugeWind
			if cluster >= 2 || caught || (slow && (target.HP < 0.6 || target.Objective)) {
				out = append(out, SkillChoice{Slot: 2, Point: aiAimInRange(actor, dest, 480, nowMS), TargetID: ident})
			}
		}
		if dist <= 600 && actor.MP >= 20 && !target.ZhugeLift {
			out = append(out, SkillChoice{Slot: 1, Point: aiAimInRange(actor, dest, 600, nowMS), TargetID: ident})
		}
		return out, true

	// AI20
	case 10000094:
		if dist <= 480 && (!retreat || dist <= 240) {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		if dist <= 192 {
			out = append(out, SkillChoice{Slot: 10, Point: target.Pos, TargetID: ident})
		}
		if dist > 180 || retreat {
			if pt, ok := aiMobility(a, actor, brain, target, seen, dest, retreat, nowMS, 192, false, false); ok {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
		}
		return out, true
	case 10000097:
		tanks := 0
		for _, s := range seen {
			if !s.NPCTarget {
				tanks++
			}
		}
		if tanks > 0 && !actor.HasBuff(372301, nowMS) && (tanks >= 2 || target.HP < 0.5 || dist <= 360) {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
		if dist <= 600 {
			pt := aiAimInRange(actor, dest, 600, nowMS)
			if !target.MagnetoLift {
				out = append(out, SkillChoice{Slot: 1, Point: pt, TargetID: ident})
			}
			out = append(out, SkillChoice{Slot: 10, Point: pt, TargetID: ident})
		}
		return out, true
	case 10000113:
		if dist <= 720 && !target.TimeSleep {
			out = append(out, SkillChoice{Slot: 1, Point: aiAimInRange(actor, dest, 720, nowMS), TargetID: ident})
		}
		if blocked && dist <= 720 && actor.MP >= 20 {
			out = append(out, SkillChoice{Slot: 0, Point: dest, TargetID: ident})
		}
		return out, true
	}
	return nil, false
}
