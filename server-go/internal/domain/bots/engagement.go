package bots

import (
	"math"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

// SpacingRange returns PRO tactical spacing matching bot_engagement.spacing_range:
// re-engage within basic range when skills are on cooldown >350ms and no recast is active.
func SpacingRange(
	a *arena.Arena,
	actor *arena.TankActor,
	target ContactSample,
	order *TeamOrder,
	desired float64,
	nowMS int64,
	policy Policy,
) float64 {
	if a == nil || actor == nil || policy != PolicyElite || order == nil {
		return desired
	}
	if order.Task != "skirmish" && order.Task != "clear_path" && order.Task != "survive" {
		return desired
	}
	if target.Objective || target.Robo || actor.InStasis(nowMS) || nowMS < actor.ForcedUntil.AtMS {
		return desired
	}
	if actor.Motion != nil && actor.Motion.Kind != 0 && actor.Motion.End.AtMS > nowMS {
		return desired
	}
	for _, slot := range [3]int{1, 2, 10} {
		if actor.SkillSealed(a, slot, nowMS) {
			continue
		}
		if actor.CooldownEnd(slot) <= nowMS+350 {
			return desired
		}
		if IsRecastSlot(a, actor, slot, nowMS) {
			return desired
		}
	}
	reach := BasicRange(actor, nowMS)
	if reach < desired+120 {
		return desired
	}
	return math.Min(reach-45, desired+180)
}

// PrepareEngagement prevents isolated melee dives without allied backing on local PK maps.
func PrepareEngagement(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	seen []ContactSample,
	target *ContactSample,
	retreat bool,
	recovering bool,
	nowMS int64,
	policy Policy,
) bool {
	if a == nil || actor == nil || brain == nil || target == nil || policy != PolicyElite {
		return retreat
	}
	if !localLegacyMap(a.MapID) {
		return retreat
	}
	brain.IsolatedContact = false
	if retreat || recovering || !actor.Alive || actor.Blocked(a, "move", nowMS) || nowMS < actor.ForcedUntil.AtMS {
		return retreat
	}
	pos := actor.PositionAt(nowMS)
	if DesiredRange(a, actor, nowMS) > 260 {
		return retreat
	}
	// Count mature enemy tank sightings near target vs allied presence.
	hostiles := 0
	for _, s := range MatureContacts(seen, nowMS) {
		if s.Objective || s.Robo || s.Barrier {
			continue
		}
		if geometry.Dist(s.Pos, target.Pos) <= 420 {
			hostiles++
		}
	}
	allies := 0
	for _, other := range a.ActorsInOrder() {
		if other.ID == actor.ID || !other.Alive || other.Camp != actor.Camp || other.IsNPC || other.IsSummon {
			continue
		}
		if ob, ok := brainMapGet(brain.controller, other.ID); ok && ob.HasRepairGoal {
			continue
		}
		if geometry.Dist(other.PositionAt(nowMS), target.Pos) <= 520 {
			allies++
		}
	}
	if hostiles > allies+1 && geometry.Dist(pos, target.Pos) > 160 && ActorHPRatio(actor) < 0.72 {
		brain.IsolatedContact = true
		retreatPt := RetreatGoal(a, actor, pos, seen, nowMS)
		brain.SetGoal(retreatPt)
		brain.EliteRetreatUntil.Set(nowMS + 450)
		return true
	}
	return retreat
}

func brainMapGet(ctrl *Controller, actorID int) (*Brain, bool) {
	if ctrl == nil {
		return nil, false
	}
	b, ok := ctrl.brains[actorID]
	return b, ok
}
