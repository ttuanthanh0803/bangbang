package bots

import (
	"math"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

// FirePlan holds an already-chosen cursor and mature contact for held-fire execution (bot_execution.py).
type FirePlan struct {
	Active     bool
	Generation int
	Contact    ContactSample
	Cursor     geometry.Point
	ObservedAt arena.Deadline
	Retreat    bool
	Contacts   []ContactSample
}

// HoldSuppressed checks stealth/channel/flight guards so held fire never breaks stealth or channels prematurely.
func HoldSuppressed(a *arena.Arena, actor *arena.TankActor, target ContactSample, retreat bool, nowMS int64) bool {
	return HoldSuppressedWithBrain(a, actor, nil, target, retreat, nowMS)
}

// HoldSuppressedWithBrain checks stealth/channel/flight guards plus bot_ai08.basic_allowed
// against brain's movement goal (bot_execution.py::_permitted).
func HoldSuppressedWithBrain(a *arena.Arena, actor *arena.TankActor, brain *Brain, target ContactSample, retreat bool, nowMS int64) bool {
	if actor == nil || !actor.Alive {
		return true
	}
	if actor.Blocked(a, "attack", nowMS) || actor.SkillSealed(a, 0, nowMS) || actor.IsUntargetable(a, nowMS) {
		return true
	}
	if actor.CooldownEnd(0) > nowMS || actor.InStasis(nowMS) || actor.DashID != 0 || actor.NoelBoxID != 0 ||
		actor.CaoCaoHostageOwnerID != 0 || actor.DraculaRitualActive || actor.DoraTravel != 0 ||
		actor.IsChannelingOrReady() || nowMS < actor.ForcedUntil.AtMS {
		return true
	}
	if actor.Motion != nil && actor.Motion.Kind != 0 && actor.Motion.End.AtMS > nowMS {
		return true
	}
	// Stealth / invisibility / fog / flight holds matching bot_execution._permitted.
	switch ProfileForTank(actor.TankID) {
	case ProfileAI08:
		if !botAI08BasicAllowed(a, actor, brain, target, nowMS) {
			return true
		}
	case ProfileAI09:
		if actor.HasBuff(322201, nowMS) || actor.HasBuff(305202, nowMS) || actor.HasBuff(451403, nowMS) || actor.HasBuff(390201, nowMS) || actor.HasBuff(390304, nowMS) {
			if retreat {
				return true
			}
			reach := DesiredRange(a, actor, nowMS) + 60
			if target.Structure || target.Barrier {
				reach = BasicRange(actor, nowMS)
			}
			return geometry.Dist(actor.PositionAt(nowMS), target.Pos) > reach
		}
	case ProfileAI12:
		if actor.TankID == 10000093 && retreat && actor.HasBuff(368403, nowMS) {
			return true
		}
	case ProfileAI16:
		if actor.TankID == 10000080 && actor.HasBuff(354121, nowMS) && retreat {
			return true
		}
	case ProfileAI18:
		if (retreat || ActorHPRatio(actor) < 0.4) && actor.HasBuff(358902, nowMS) {
			return true
		}
	case ProfileAI19:
		if (retreat || ActorHPRatio(actor) < 0.28) && (actor.HasBuff(330131, nowMS) || actor.HasBuff(322201, nowMS) || actor.HasBuff(305202, nowMS) || actor.HasBuff(390201, nowMS)) {
			return true
		}
	}
	return false
}

func mobilityGoalOK(brain *Brain, pos, endpoint geometry.Point) bool {
	if brain == nil {
		return true
	}
	switch brain.EliteTask {
	case "flag_hold", "bomb_escort", "bomb_intercept", "survive", "base_defend":
		goal := pos
		if brain.HasGoal {
			goal = brain.Goal
		}
		return geometry.Dist(endpoint, goal) <= math.Max(144, geometry.Dist(pos, goal))
	}
	return true
}

func botAI08BasicAllowed(a *arena.Arena, actor *arena.TankActor, brain *Brain, contact ContactSample, nowMS int64) bool {
	if actor == nil || actor.TankID != 10000008 || !actor.HasBuff(303113, nowMS) || contact.Structure || contact.Barrier {
		return true
	}
	pos := actor.PositionAt(nowMS)
	dist := geometry.Dist(pos, contact.Pos)
	t := math.Max(0, dist-72) / math.Max(1, 2*dist)
	step := geometry.Point{
		X: pos.X + (contact.Pos.X-pos.X)*t,
		Y: pos.Y + (contact.Pos.Y-pos.Y)*t,
	}
	if a != nil && a.Map != nil {
		step = ptF(a.Map.ClipTankMotion(pos, step))
	}
	return mobilityGoalOK(brain, pos, step)
}

func heldBasicAllowed(a *arena.Arena, actor *arena.TankActor, brain *Brain, contact ContactSample, cursor geometry.Point, retreat bool, nowMS int64) bool {
	if !botAI08BasicAllowed(a, actor, brain, contact, nowMS) {
		return false
	}
	pos := actor.PositionAt(nowMS)
	if actor.TankID == 10000055 {
		borrowed := false
		if host, ok := actor.Behavior.(arena.BorrowedKitHost); ok {
			_, borrowed = host.BorrowedKitTankID(nowMS)
		}
		if !borrowed && actor.HasBuff(330111, nowMS) {
			dx, dy := cursor.X-pos.X, cursor.Y-pos.Y
			dist := math.Hypot(dx, dy)
			step := cursor
			if dist > 300 && dist > 0 {
				step = geometry.Point{
					X: pos.X + dx*300/dist,
					Y: pos.Y + dy*300/dist,
				}
			}
			if a.Map != nil {
				step = ptF(a.Map.ClearTankLanding(pos, step, a.WaterWallRects(nowMS)))
			}
			if !mobilityGoalOK(brain, pos, step) || !safeEndpoint(a, actor, brain.FirePlan.Contacts, step, nowMS) {
				return false
			}
			if retreat && geometry.Dist(step, contact.Pos) < geometry.Dist(pos, contact.Pos) {
				return false
			}
		}
	}
	return true
}

// PrepareHeldFire latches an old mature target + aimed cursor once after a PRO reaction tick.
func PrepareHeldFire(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	seen []ContactSample,
	nowMS int64,
) {
	if brain == nil || actor == nil {
		return
	}
	brain.FirePlan.Active = false
	if !brain.HasTarget {
		return
	}
	contacts := MatureContacts(seen, nowMS)
	var target *ContactSample
	for i := range contacts {
		if contacts[i].ID == brain.TargetID {
			target = &contacts[i]
			break
		}
	}
	if target == nil {
		return
	}
	retreat := brain.HasRepairGoal || nowMS < brain.EliteRetreatUntil.AtMS
	cursor := BasicAim(a, actor, *target, nowMS)
	var obs arena.Deadline
	obs.Set(nowMS)
	brain.FirePlan = FirePlan{
		Active:     true,
		Generation: actor.Generation,
		Contact:    *target,
		Cursor:     cursor,
		ObservedAt: obs,
		Retreat:    retreat,
		Contacts:   contacts,
	}
}

// TickHeldFire issues only a legal held basic attack between reactions (20/60..350ms plan window).
func TickHeldFire(a *arena.Arena, actor *arena.TankActor, brain *Brain, nowMS int64, policy Policy) {
	if a == nil || a.Finished() || actor == nil || brain == nil || policy != PolicyElite {
		return
	}
	plan := &brain.FirePlan
	if !plan.Active {
		return
	}
	if plan.Generation != actor.Generation {
		plan.Active = false
		return
	}
	minimum := int64(60)
	if localLegacyMap(a.MapID) {
		minimum = 20
	}
	planAge := nowMS - plan.ObservedAt.AtMS
	if planAge < minimum || planAge > 350 {
		return
	}
	contactAge := nowMS - plan.Contact.ObservedAt.AtMS
	if contactAge < 180 || contactAge > 1000 {
		return
	}
	if !actor.Alive || HoldSuppressedWithBrain(a, actor, brain, plan.Contact, plan.Retreat, nowMS) {
		return
	}
	if !basicTargetOpenForActor(actor, plan.Contact, nowMS) {
		return
	}
	identActor, ok := a.Actor(plan.Contact.ID)
	if !ok || identActor.Generation != plan.Contact.Generation {
		return
	}
	pos := actor.PositionAt(nowMS)
	if geometry.Dist(pos, plan.Contact.Pos) > BasicRange(actor, nowMS) {
		return
	}
	var exclude []geometry.Rect
	if plan.Contact.TurretRect != (geometry.Rect{}) {
		exclude = []geometry.Rect{plan.Contact.TurretRect}
	}
	if _, hit := a.Map.WallContact(pos, plan.Cursor, 0, exclude, false); hit {
		return
	}
	if !heldBasicAllowed(a, actor, brain, plan.Contact, plan.Cursor, plan.Retreat, nowMS) {
		return
	}
	Perform(a, actor, 0, plan.Cursor, plan.Contact.ID, nowMS)
}
