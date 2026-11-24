package bots

import (
	"math"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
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
	if target.Objective || target.Robo || actor.InStasis(nowMS) || actor.DashID != 0 || actor.NoelBoxID != 0 ||
		actor.UntargetableFlag || actor.CaoCaoHostageOwnerID != 0 || actor.DraculaRitualActive || actor.DoraTravel != 0 ||
		actor.Blocked(a, "attack", nowMS) || nowMS < actor.ForcedUntil.AtMS {
		return desired
	}
	if actor.Motion != nil && actor.Motion.Kind != 0 && actor.Motion.End.AtMS > nowMS {
		return desired
	}
	for _, slot := range [3]int{1, 2, 10} {
		if actor.SkillSealed(a, slot, nowMS) {
			continue
		}
		endMS := nowMS + 1000
		if cs, ok := actor.Cooldowns.Get(slot); ok {
			if cs.End.Active {
				endMS = cs.End.AtMS
			} else {
				endMS = 0
			}
		}
		if endMS <= nowMS+350 {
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
	if retreat || recovering || !actor.Alive || actor.Blocked(a, "move", nowMS) ||
		actor.InStasis(nowMS) || actor.DashID != 0 || actor.NoelBoxID != 0 ||
		actor.UntargetableFlag || actor.CaoCaoHostageOwnerID != 0 || actor.DraculaRitualActive || actor.DoraTravel != 0 ||
		nowMS < actor.ForcedUntil.AtMS ||
		(actor.Motion != nil && actor.Motion.Kind != 0 && actor.Motion.End.AtMS > nowMS) {
		return retreat
	}
	if botAI10Soul(actor, nowMS) {
		return retreat
	}
	pos := actor.PositionAt(nowMS)
	var contacts []ContactSample
	threats := 0
	for _, s := range MatureContacts(seen, nowMS) {
		if s.Objective || s.Robo || s.Barrier {
			continue
		}
		contacts = append(contacts, s)
		if geometry.Dist(pos, s.Pos) <= 600 {
			threats++
		}
	}
	if threats < 2 {
		return retreat
	}
	var allies []*arena.TankActor
	for _, other := range a.ActorsInOrder() {
		if other.ID == actor.ID || !other.Alive || other.Camp != actor.Camp || other.IsNPC || other.IsSummon {
			continue
		}
		allies = append(allies, other)
	}
	if ActorHPRatio(actor) < 0.4 {
		withSelf := make([]*arena.TankActor, 0, len(allies)+1)
		withSelf = append(withSelf, actor)
		withSelf = append(withSelf, allies...)
		if usefulLastStand(a, actor, withSelf, contacts, nowMS) {
			return retreat
		}
	}
	readyAllies := make([]*arena.TankActor, 0, len(allies))
	for _, friend := range allies {
		if ActorHPRatio(friend) < 0.35 || friend.Blocked(a, "attack", nowMS) {
			continue
		}
		if ob, ok := brainMapGet(brain.controller, friend.ID); ok && ob.HasRepairGoal {
			continue
		}
		readyAllies = append(readyAllies, friend)
		fpos := friend.PositionAt(nowMS)
		if geometry.Dist(pos, fpos) <= 420 || geometry.Dist(target.Pos, fpos) <= 480 {
			return retreat
		}
	}
	if target.HP <= 0.18 && geometry.Dist(pos, target.Pos) <= 220 {
		return retreat
	}
	fallbackGoal := pos
	if brain.HasGoal {
		fallbackGoal = brain.Goal
	}
	retreatPt := eliteRetreatGoal(a, actor, readyAllies, contacts, &TeamOrder{Task: "regroup", Goal: fallbackGoal}, nowMS)
	rounded := geometry.Point{
		X: float64(pycompat.Round(retreatPt.X)),
		Y: float64(pycompat.Round(retreatPt.Y)),
	}
	if !brain.HasGoal || geometry.Dist(brain.Goal, rounded) > 96 {
		brain.RepathAt.Set(0)
	}
	brain.SetGoal(rounded)
	brain.IsolatedContact = true
	return true
}

func botAI10Soul(actor *arena.TankActor, nowMS int64) bool {
	if actor == nil || actor.TankID != 10000038 {
		return false
	}
	return actor.HasBuff(312161, nowMS) || actor.HasBuff(312112, nowMS)
}

func brainMapGet(ctrl *Controller, actorID int) (*Brain, bool) {
	if ctrl == nil {
		return nil, false
	}
	b, ok := ctrl.brains[actorID]
	return b, ok
}
