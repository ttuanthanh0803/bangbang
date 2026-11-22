package bots

import (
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
	if actor == nil {
		return true
	}
	if actor.Blocked(a, "attack", nowMS) || actor.SkillSealed(a, 0, nowMS) || actor.IsUntargetable(a, nowMS) {
		return true
	}
	if actor.CooldownEnd(0) > nowMS || actor.InStasis(nowMS) || nowMS < actor.ForcedUntil.AtMS {
		return true
	}
	if actor.Motion != nil && actor.Motion.Kind != 0 && actor.Motion.End.AtMS > nowMS {
		return true
	}
	// Stealth / invisibility hold (Assassin ai09, Kakashi ai19, etc.)
	switch ProfileForTank(actor.TankID) {
	case ProfileAI09:
		if actor.HasBuff(322201, nowMS) || actor.HasBuff(305202, nowMS) || actor.HasBuff(451403, nowMS) || actor.HasBuff(390201, nowMS) {
			if retreat {
				return true
			}
			reach := DesiredRange(a, actor, nowMS) + 60
			if target.Structure || target.Barrier {
				reach = BasicRange(actor, nowMS)
			}
			return geometry.Dist(actor.PositionAt(nowMS), target.Pos) > reach
		}
	case ProfileAI19:
		if actor.HasBuff(322201, nowMS) || actor.HasBuff(358902, nowMS) {
			if retreat {
				return true
			}
		}
	}
	return false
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
	if a == nil || actor == nil || brain == nil || policy != PolicyElite {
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
	if !actor.Alive || HoldSuppressed(a, actor, plan.Contact, plan.Retreat, nowMS) {
		return
	}
	if !BasicTargetOpen(plan.Contact, nowMS) {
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
	Perform(a, actor, 0, plan.Cursor, plan.Contact.ID, nowMS)
}
