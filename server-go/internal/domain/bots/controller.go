package bots

import (
	"math"
	"strconv"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

// Policy identifies the frozen per-camp or per-match Bot AI controller variant.
type Policy = string

var localLegacyMapSet = map[int]bool{
	1: true, 4: true, 17: true, 18: true, 19: true, 20: true, 21: true, 34: true, 35: true, 36: true,
}

func localLegacyMap(mapID int) bool {
	return localLegacyMapSet[mapID]
}

// ContactSample stores a delayed enemy observation with velocity & elite metadata.
type ContactSample struct {
	ID                 int
	Generation         int
	Pos                geometry.Point
	VelX               float64
	VelY               float64
	HP                 float64
	ObservedAt         arena.Deadline
	Robo               bool
	Objective          bool
	Barrier            bool
	Structure          bool
	BombCart           bool
	TurretRect         geometry.Rect
	EliteGuarded       bool
	EliteShield        float64
	ControlRemainingMS int64 `arena:"non_deadline"`
	ProjectileGuardMS  int64 `arena:"non_deadline"`
	TrackStability     float64
}

// Brain holds per-actor delayed memory, pathing state, and PRO execution state.
type Brain struct {
	controller *Controller

	Generation   int
	NoticeAt     arena.Deadline
	RepathAt     arena.Deadline
	AvoidUntil   arena.Deadline
	RepairCheck  arena.Deadline
	EliteRetreatUntil arena.Deadline

	HasGoal bool
	Goal    geometry.Point

	HasRepairGoal bool
	RepairBoxID   int
	RepairGoal    geometry.Point

	HasTarget bool
	TargetID  int

	Path []geometry.IntPoint

	Observations []ContactSample
	Bullets      []BulletSample
	Hazards      []HazardSample

	LastPos   map[int]geometry.Point
	LastObsAt arena.Deadline

	RouteBlocker    *RouteBlocker
	FirePlan        FirePlan
	EliteNativeGoal bool
	IsolatedContact bool
	EliteTask       string
	HasHoldCenter   bool
	HoldCenter      geometry.Point
	HoldRadius      float64
	AdvanceIndex    int
}

// SetGoal updates Brain's current movement goal.
func (b *Brain) SetGoal(pt geometry.Point) {
	b.HasGoal = true
	b.Goal = pt
}

// Controller manages Bot AI decision ticks across all non-human actors in an Arena.
type Controller struct {
	arena        *arena.Arena
	nav          *Navigation
	teamwork     TeamDirector
	campPolicy   map[int]Policy
	defPolicy    Policy
	brains       map[int]*Brain
	shiftAnchor  arena.Deadline
	lastAnchorMS int64 `arena:"non_deadline"`
}

// NewController creates a deterministic Bot AI controller for Arena a.
func NewController(a *arena.Arena, defPolicy Policy, campPolicy map[int]Policy) *Controller {
	if defPolicy != PolicyElite {
		defPolicy = PolicyLegacy
	}
	cp := make(map[int]Policy, len(campPolicy))
	for k, v := range campPolicy {
		if v == PolicyElite {
			cp[k] = PolicyElite
		} else {
			cp[k] = PolicyLegacy
		}
	}
	var nav *Navigation
	if a != nil && a.Map != nil {
		nav = NewNavigation(a.Map)
	}
	c := &Controller{
		arena:      a,
		nav:        nav,
		campPolicy: cp,
		defPolicy:  defPolicy,
		brains:     make(map[int]*Brain, 10),
	}
	c.shiftAnchor.Set(0)
	c.lastAnchorMS = 0
	if a != nil {
		a.RegisterDeadline(
			&c.shiftAnchor,
			&c.teamwork.camps[1].PlanAt,
			&c.teamwork.camps[1].OrderUntil,
			&c.teamwork.camps[2].PlanAt,
			&c.teamwork.camps[2].OrderUntil,
		)
	}
	return c
}

// PolicyFor resolves the frozen AI policy for actor.
func (c *Controller) PolicyFor(actor *arena.TankActor) Policy {
	if actor == nil || actor.Human || actor.IsNPC || actor.IsSummon {
		return PolicyLegacy
	}
	if c.campPolicy != nil {
		if p, ok := c.campPolicy[actor.Camp]; ok {
			return p
		}
	}
	return c.defPolicy
}

// BrainOf returns the Brain associated with actorID if initialized.
func (c *Controller) BrainOf(actorID int) (*Brain, bool) {
	b, ok := c.brains[actorID]
	return b, ok
}

func (c *Controller) ensureBrain(a *arena.Arena, actor *arena.TankActor, nowMS int64) *Brain {
	b, ok := c.brains[actor.ID]
	if !ok {
		b = &Brain{
			controller: c,
			Generation: actor.Generation,
			LastPos:    make(map[int]geometry.Point, 8),
		}
		b.NoticeAt.Set(nowMS + int64(180+a.RNG.Intn(171)))
		a.RegisterDeadline(&b.NoticeAt, &b.RepathAt, &b.AvoidUntil, &b.RepairCheck, &b.EliteRetreatUntil, &b.LastObsAt, &b.FirePlan.ObservedAt, &b.FirePlan.Contact.ObservedAt)
		c.brains[actor.ID] = b
		return b
	}
	if b.Generation != actor.Generation {
		b.Generation = actor.Generation
		b.NoticeAt.Set(nowMS + 250)
		b.RepathAt.Set(0)
		b.AvoidUntil.Set(0)
		b.RepairCheck.Set(0)
		b.EliteRetreatUntil.Set(0)
		b.HasGoal = false
		b.HasRepairGoal = false
		b.HasTarget = false
		b.Path = nil
		b.Observations = nil
		b.Bullets = nil
		b.Hazards = nil
		b.RouteBlocker = nil
		b.FirePlan.Active = false
		b.EliteTask = ""
	}
	return b
}

func (c *Controller) syncDeadlineShift() {
	delta := c.shiftAnchor.AtMS - c.lastAnchorMS
	if delta == 0 {
		return
	}
	for _, b := range c.brains {
		for i := range b.Observations {
			b.Observations[i].ObservedAt.Shift(delta)
		}
		for i := range b.Bullets {
			b.Bullets[i].ObservedAt.Shift(delta)
		}
		for i := range b.Hazards {
			b.Hazards[i].ObservedAt.Shift(delta)
		}
		for i := range b.FirePlan.Contacts {
			b.FirePlan.Contacts[i].ObservedAt.Shift(delta)
		}
	}
	for camp := 1; camp <= 2; camp++ {
		pl := &c.teamwork.camps[camp]
		for i := range pl.Contacts {
			pl.Contacts[i].ObservedAt.Shift(delta)
		}
		for i := range pl.Orders {
			pl.Orders[i].FocusObservedAt.Shift(delta)
		}
	}
	c.lastAnchorMS = c.shiftAnchor.AtMS
}

// Tick executes one simulation-tick pass over all AI-controlled actors in Arena order.
func (c *Controller) Tick(a *arena.Arena, nowMS int64) {
	if a == nil || c.nav == nil {
		return
	}
	c.syncDeadlineShift()
	actors := a.ActorsInOrder()
	for _, actor := range actors {
		if !actor.InRoom || actor.Human || !actor.Alive || actor.IsSummon {
			continue
		}
		if actor.IsNPC {
			c.tickRobo(a, actor, nowMS)
			continue
		}
		brain := c.ensureBrain(a, actor, nowMS)
		policy := c.PolicyFor(actor)

		if nowMS >= brain.NoticeAt.AtMS {
			seen := brain.Observations
			if policy == PolicyElite {
				c.eliteDecide(a, actor, brain, seen, nowMS)
				PrepareHeldFire(a, actor, brain, seen, nowMS)
				c.eliteEvade(a, actor, brain, nowMS)
			} else {
				c.legacyDecide(a, actor, brain, seen, nowMS)
				c.legacyEvade(a, actor, brain, nowMS)
			}
			// Sample new observations strictly AFTER acting on old observations.
			if policy == PolicyElite {
				brain.Observations = c.ObserveElite(a, actor, brain, nowMS)
				brain.Hazards = ObserveHazards(a, actor, nowMS)
			} else {
				brain.Observations = c.Observe(a, actor, brain, nowMS)
			}
			brain.Bullets = c.ObserveBullets(a, actor, nowMS)
			maxDelay := 171 // 180..350 inclusive
			if policy == PolicyElite {
				maxDelay = 41 // 180..220 inclusive
			}
			brain.NoticeAt.Set(nowMS + int64(180+a.RNG.Intn(maxDelay)))
		}

		if policy == PolicyElite && brain.FirePlan.Active {
			TickHeldFire(a, actor, brain, nowMS, policy)
		}
		if brain.HasGoal {
			c.walk(a, actor, brain, brain.Goal, nowMS)
		}
	}
}

func (c *Controller) tickRobo(a *arena.Arena, actor *arena.TankActor, nowMS int64) {
	brain := c.ensureBrain(a, actor, nowMS)
	if nowMS >= brain.NoticeAt.AtMS {
		pos := actor.PositionAt(nowMS)
		var best *ContactSample
		bestDist := 601.0
		for i := range brain.Observations {
			s := &brain.Observations[i]
			if s.Barrier || s.Objective {
				continue
			}
			if d := geometry.Dist(pos, s.Pos); d <= 600 && d < bestDist {
				bestDist = d
				best = s
			}
		}
		if best != nil {
			reach := BasicRange(actor, nowMS)
			if bestDist > reach-60 {
				brain.SetGoal(best.Pos)
			} else {
				brain.SetGoal(pos)
			}
			if bestDist <= reach {
				aimPt := Aim(a, actor, *best, nowMS)
				Perform(a, actor, 0, aimPt, best.ID, nowMS)
			}
		}
		brain.Observations = c.Observe(a, actor, brain, nowMS)
		brain.NoticeAt.Set(nowMS + int64(180+a.RNG.Intn(171)))
	}
	if brain.HasGoal {
		c.walk(a, actor, brain, brain.Goal, nowMS)
	}
}

// MatureContacts filters samples to those within [180ms, 1000ms] observation age.
func MatureContacts(seen []ContactSample, nowMS int64) []ContactSample {
	var out []ContactSample
	for _, s := range seen {
		age := nowMS - s.ObservedAt.AtMS
		if age >= ReactionDelayMS && age <= TeamMemoryMS {
			out = append(out, s)
		}
	}
	return out
}

// Observe collects hostile actors visible to actor's camp within 960px.
func (c *Controller) Observe(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	nowMS int64,
) []ContactSample {
	pos := actor.PositionAt(nowMS)
	dtSec := float64(nowMS-brain.LastObsAt.AtMS) / 1000.0
	if dtSec < 0.05 {
		dtSec = 0.2
	}
	nextLast := make(map[int]geometry.Point, 8)
	var out []ContactSample
	for _, other := range a.ActorsInOrder() {
		if other.Camp == actor.Camp || !other.Alive || other.IsUntargetable(a, nowMS) {
			continue
		}
		tp := other.PositionAt(nowMS)
		if geometry.Dist(pos, tp) > 960 {
			continue
		}
		if !a.TeamVisible(actor, other, nowMS) {
			continue
		}
		vx, vy := 0.0, 0.0
		if prev, ok := brain.LastPos[other.ID]; ok {
			vx = (tp.X - prev.X) / dtSec
			vy = (tp.Y - prev.Y) / dtSec
			if sp := math.Hypot(vx, vy); sp > 400 {
				vx = vx * 400 / sp
				vy = vy * 400 / sp
			}
		}
		nextLast[other.ID] = tp
		var obs arena.Deadline
		obs.Set(nowMS)
		out = append(out, ContactSample{
			ID:         other.ID,
			Generation: other.Generation,
			Pos:        tp,
			VelX:       vx,
			VelY:       vy,
			HP:         ActorHPRatio(other),
			ObservedAt: obs,
			Robo:       other.IsNPC || other.IsSummon,
		})
	}
	brain.LastPos = nextLast
	brain.LastObsAt.Set(nowMS)
	return out
}

// ObserveElite enriches delayed observations with shield/guard/CC metadata.
func (c *Controller) ObserveElite(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	nowMS int64,
) []ContactSample {
	samples := c.Observe(a, actor, brain, nowMS)
	for i := range samples {
		s := &samples[i]
		target, ok := a.Actor(s.ID)
		if !ok {
			continue
		}
		if maxHP := decimalFloat(target.MaxHP); maxHP > 0 {
			s.EliteShield = float64(target.ActiveShieldCeil(nowMS)) / maxHP
		}
		s.EliteGuarded = target.DamageImmune(a, actor, arena.DamageOptions{}, nowMS)
		if target.Blocked(a, "attack", nowMS) && target.Blocked(a, "move", nowMS) {
			s.ControlRemainingMS = 250
		}
		s.TrackStability = 0.85
	}
	return samples
}

// ObserveBullets snapshots in-flight hostile projectiles approaching actor.
func (c *Controller) ObserveBullets(a *arena.Arena, actor *arena.TankActor, nowMS int64) []BulletSample {
	if a == nil || actor == nil {
		return nil
	}
	pos := actor.PositionAt(nowMS)
	projs := a.ActiveProjectiles()
	var out []BulletSample
	for _, p := range projs {
		if p == nil || p.OwnerID == actor.ID {
			continue
		}
		if owner, ok := a.Actor(p.OwnerID); ok && owner.Camp == actor.Camp {
			continue
		}
		if geometry.Dist(pos, p.Pos) > 720 {
			continue
		}
		dx, dy := p.End.X-p.Start.X, p.End.Y-p.Start.Y
		d := math.Max(1.0, math.Hypot(dx, dy))
		vx := dx / d * p.Speed
		vy := dy / d * p.Speed
		var obs arena.Deadline
		obs.Set(nowMS)
		out = append(out, BulletSample{
			ID:         p.ID,
			OwnerID:    p.OwnerID,
			Pos:        p.Pos,
			VelX:       vx,
			VelY:       vy,
			Radius:     14,
			ObservedAt: obs,
		})
	}
	return out
}

func (c *Controller) legacyDecide(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	seen []ContactSample,
	nowMS int64,
) {
	pos := actor.PositionAt(nowMS)
	var nearby []ContactSample
	var tanks []ContactSample
	for _, s := range seen {
		if geometry.Dist(pos, s.Pos) < 960 {
			nearby = append(nearby, s)
			if !s.Objective && !s.Robo && !s.Barrier {
				tanks = append(tanks, s)
			}
		}
	}
	allies := c.nearbyAllies(a, actor, 600, nowMS)
	ratio := ActorHPRatio(actor)
	commit := ratio < 0.4 && usefulLastStand(a, actor, allies, tanks, nowMS)
	canRecover := CanRecover(a, actor, nowMS)
	recovering := canRecover && ratio < 0.4 && !commit && brain.HasRepairGoal

	if !recovering {
		brain.HasRepairGoal = false
		brain.RepairBoxID = 0
	}

	if len(nearby) == 0 {
		brain.HasTarget = false
		if !recovering {
			brain.SetGoal(advanceGoal(a, actor, brain, nowMS))
		}
		for _, ch := range SupportChoices(a, actor, allies, seen, nowMS, brain, recovering) {
			if Perform(a, actor, ch.Slot, ch.Point, ch.TargetID, nowMS) {
				return
			}
		}
		return
	}

	cands := tanks
	if len(cands) == 0 {
		cands = nearby
	}
	target := pickLegacyTarget(pos, cands, c, actor.ID, actor.Camp)
	brain.HasTarget = true
	brain.TargetID = target.ID

	dest := Aim(a, actor, target, nowMS)
	var exclude []geometry.Rect
	if target.TurretRect != (geometry.Rect{}) {
		exclude = []geometry.Rect{target.TurretRect}
	}
	_, blocked := a.Map.WallContact(pos, target.Pos, 0, exclude, false)

	outnumbered := len(tanks) > len(allies)+1
	retreat := recovering || (!commit && (ratio < 0.28 || (outnumbered && ratio < 0.55)))

	desired := DesiredRange(a, actor, nowMS)
	if !recovering {
		if retreat {
			brain.SetGoal(RetreatGoal(a, actor, pos, seen, nowMS))
		} else {
			brain.SetGoal(engagementGoal(a, pos, target.Pos, desired, blocked))
		}
	}

	c.executeNativeCombat(a, actor, brain, allies, target, nearby, dest, retreat, blocked, recovering, nowMS)
}

func (c *Controller) eliteDecide(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	seen []ContactSample,
	nowMS int64,
) {
	pos := actor.PositionAt(nowMS)
	mature := MatureContacts(seen, nowMS)
	var nearby []ContactSample
	var tanks []ContactSample
	for _, s := range mature {
		if geometry.Dist(pos, s.Pos) < 960 {
			nearby = append(nearby, s)
			if !s.Objective && !s.Robo && !s.Barrier {
				tanks = append(tanks, s)
			}
		}
	}

	orders := c.teamwork.Orders(a, c, actor.Camp, nowMS)
	order := orders[actor.ID]
	if order != nil {
		brain.EliteTask = order.Task
		brain.HasHoldCenter = order.HasObjCenter
		brain.HoldCenter = order.ObjCenter
		brain.HoldRadius = order.HoldRadius
	}

	allies := c.nearbyAllies(a, actor, 600, nowMS)
	ratio := ActorHPRatio(actor)
	commit := ratio < 0.4 && usefulLastStand(a, actor, allies, tanks, nowMS)
	canRecover := CanRecover(a, actor, nowMS)
	recovering := canRecover && ratio < 0.4 && !commit && brain.HasRepairGoal

	if len(nearby) == 0 {
		brain.HasTarget = false
		if !recovering {
			if order != nil {
				brain.SetGoal(order.Goal)
			} else {
				brain.SetGoal(advanceGoal(a, actor, brain, nowMS))
			}
		}
		for _, ch := range SupportChoices(a, actor, allies, mature, nowMS, brain, recovering) {
			if Perform(a, actor, ch.Slot, ch.Point, ch.TargetID, nowMS) {
				return
			}
		}
		return
	}

	cands := tanks
	if len(cands) == 0 {
		cands = nearby
	}
	target := pickEliteTarget(pos, cands, order, nowMS)
	brain.HasTarget = true
	brain.TargetID = target.ID

	dest := BasicAim(a, actor, target, nowMS)
	var exclude []geometry.Rect
	if target.TurretRect != (geometry.Rect{}) {
		exclude = []geometry.Rect{target.TurretRect}
	}
	_, blocked := a.Map.WallContact(pos, target.Pos, 0, exclude, false)

	outnumbered := len(tanks) > len(allies)+1
	retreat := recovering || (!commit && (ratio < 0.28 || (outnumbered && ratio < 0.55)))
	retreat = PrepareEngagement(a, actor, brain, mature, &target, retreat, recovering, nowMS, PolicyElite)

	desired := DesiredRange(a, actor, nowMS)
	desired = SpacingRange(a, actor, target, order, desired, nowMS, PolicyElite)
	if !recovering && !brain.IsolatedContact {
		if retreat {
			brain.SetGoal(RetreatGoal(a, actor, pos, seen, nowMS))
		} else if order != nil && order.Task == "regroup" {
			brain.SetGoal(order.Goal)
		} else {
			brain.SetGoal(engagementGoal(a, pos, target.Pos, desired, blocked))
		}
	}

	beforeGoal := brain.Goal
	c.executeNativeCombat(a, actor, brain, allies, target, nearby, dest, retreat, blocked, recovering, nowMS)
	brain.EliteNativeGoal = brain.Goal != beforeGoal
}

func (c *Controller) executeNativeCombat(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	allies []*arena.TankActor,
	target ContactSample,
	nearby []ContactSample,
	dest geometry.Point,
	retreat bool,
	blocked bool,
	recovering bool,
	nowMS int64,
) {
	pos := actor.PositionAt(nowMS)
	for _, ch := range SupportChoices(a, actor, allies, nearby, nowMS, brain, recovering) {
		if Perform(a, actor, ch.Slot, ch.Point, ch.TargetID, nowMS) {
			return
		}
	}
	if target.Barrier || target.Structure {
		if geometry.Dist(pos, target.Pos) <= BasicRange(actor, nowMS) {
			for _, ch := range StructureChoices(actor, target, dest) {
				if Perform(a, actor, ch.Slot, ch.Point, ch.TargetID, nowMS) {
					return
				}
			}
			Perform(a, actor, 0, dest, target.ID, nowMS)
		}
		return
	}
	for _, ch := range CombatChoices(a, actor, brain, allies, target, nearby, dest, retreat, blocked, nowMS) {
		if Perform(a, actor, ch.Slot, ch.Point, ch.TargetID, nowMS) {
			return
		}
	}
	var exclude []geometry.Rect
	if target.TurretRect != (geometry.Rect{}) {
		exclude = []geometry.Rect{target.TurretRect}
	}
	if geometry.Dist(pos, target.Pos) <= BasicRange(actor, nowMS) {
		if _, wallHit := a.Map.WallContact(pos, dest, 0, exclude, false); !wallHit {
			Perform(a, actor, 0, dest, target.ID, nowMS)
		}
	}
}

func (c *Controller) legacyEvade(a *arena.Arena, actor *arena.TankActor, brain *Brain, nowMS int64) {
	if len(brain.Bullets) == 0 || actor.Blocked(a, "move", nowMS) {
		return
	}
	pos := actor.PositionAt(nowMS)
	water := a.WaterWallRects(nowMS)
	speed := actor.Speed(a, nowMS)
	if speed <= 0 {
		return
	}
	curRisk := ProjectileRisk(pos, pos, brain.Bullets, nowMS, speed)
	if curRisk < 18 {
		return
	}
	goal := pos
	if brain.HasGoal {
		goal = brain.Goal
	}
	var bestPt geometry.Point
	bestScore := math.Inf(1)
	found := false
	for _, d := range dirs8 {
		norm := math.Max(1.0, math.Hypot(float64(d.X), float64(d.Y)))
		pt := geometry.IntPoint{
			X: int(pycompat.Round(pos.X + float64(d.X)*96/norm)),
			Y: int(pycompat.Round(pos.Y + float64(d.Y)*96/norm)),
		}
		if a.Map.WalkEnd(pos, ptF(pt), water) != pt {
			continue
		}
		risk := ProjectileRisk(pos, ptF(pt), brain.Bullets, nowMS, speed)
		if risk >= curRisk-12 {
			continue
		}
		sc := risk + geometry.Dist(ptF(pt), goal)*0.025
		if !found || sc < bestScore {
			found = true
			bestScore = sc
			bestPt = ptF(pt)
		}
	}
	if found {
		brain.SetGoal(bestPt)
		brain.RepathAt.Set(0)
	}
}

func (c *Controller) eliteEvade(a *arena.Arena, actor *arena.TankActor, brain *Brain, nowMS int64) {
	if actor.Blocked(a, "move", nowMS) || brain.EliteNativeGoal {
		return
	}
	friends := c.livingAllyPositions(a, actor, nowMS)
	goal := actor.PositionAt(nowMS)
	if brain.HasGoal {
		goal = brain.Goal
	}
	if hz := MatureHazards(brain.Hazards, nowMS); len(hz) > 0 {
		if step, ok := EvadeHazards(a, actor, goal, hz, friends, nowMS); ok {
			brain.SetGoal(ptF(step))
			brain.RepathAt.Set(0)
			return
		}
	}
	c.legacyEvade(a, actor, brain, nowMS)
}

func (c *Controller) walk(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	goal geometry.Point,
	nowMS int64,
) {
	if actor.Blocked(a, "move", nowMS) || actor.InStasis(nowMS) || nowMS < actor.ForcedUntil.AtMS {
		return
	}
	if actor.Motion != nil && actor.Motion.Kind != 0 && actor.Motion.End.AtMS > nowMS {
		return
	}
	pos := actor.PositionAt(nowMS)
	if geometry.Dist(pos, goal) <= 18 {
		brain.Path = nil
		if actor.Motion != nil {
			actor.StopPosition(a, nowMS, true)
		}
		return
	}
	friends := c.livingAllyPositions(a, actor, nowMS)
	if nowMS >= brain.RepathAt.AtMS || len(brain.Path) == 0 {
		var danger []geometry.Point
		for _, s := range brain.Observations {
			if !s.Objective && !s.Barrier {
				danger = append(danger, s.Pos)
			}
		}
		var avoid []geometry.Point
		if nowMS < brain.AvoidUntil.AtMS {
			avoid = friends
		}
		brain.Path = ProPath(a, actor, c.nav, goal, danger, avoid, nowMS)
		brain.RepathAt.Set(nowMS + 420)
	}
	if len(brain.Path) == 0 {
		return
	}
	for len(brain.Path) > 0 && geometry.Dist(pos, ptF(brain.Path[0])) <= 16 {
		brain.Path = brain.Path[1:]
	}
	if len(brain.Path) == 0 {
		return
	}
	nextPt := ptF(brain.Path[0])
	water := a.WaterWallRects(nowMS)
	if !WalkStep(a.Map, pos, nextPt, water) {
		NoteBlockage(a, actor, brain, nextPt, goal, nowMS)
		if esc, ok := NativeEscape(a, actor, goal, friends, water, nowMS); ok {
			nextPt = ptF(esc)
		} else {
			brain.RepathAt.Set(0)
			return
		}
	}
	if AllyBlocked(nextPt, friends) {
		brain.AvoidUntil.Set(nowMS + 600)
		brain.RepathAt.Set(0)
	}
	if actor.Motion != nil && geometry.Dist(actor.Motion.Dest, nextPt) <= 8 && actor.Motion.End.AtMS > nowMS {
		return
	}
	speed := actor.Speed(a, nowMS)
	if speed <= 0 {
		return
	}
	dx, dy := nextPt.X-pos.X, nextPt.Y-pos.Y
	dir := uint8(0)
	if dx > 0 {
		dir = 2
	} else if dx < 0 {
		dir = 6
	} else if dy > 0 {
		dir = 4
	}
	actor.SetMotion(a, pos, nextPt, speed, dir, 0, nowMS)
}

func (c *Controller) nearbyAllies(a *arena.Arena, actor *arena.TankActor, radius float64, nowMS int64) []*arena.TankActor {
	pos := actor.PositionAt(nowMS)
	var out []*arena.TankActor
	for _, other := range a.ActorsInOrder() {
		if other.Alive && other.Camp == actor.Camp && !other.IsNPC && !other.IsSummon {
			if geometry.Dist(pos, other.PositionAt(nowMS)) < radius {
				out = append(out, other)
			}
		}
	}
	return out
}

func (c *Controller) livingAllyPositions(a *arena.Arena, actor *arena.TankActor, nowMS int64) []geometry.Point {
	var out []geometry.Point
	for _, other := range a.ActorsInOrder() {
		if other.ID != actor.ID && other.Alive && other.Camp == actor.Camp && !other.IsNPC && !other.IsSummon {
			out = append(out, other.PositionAt(nowMS))
		}
	}
	return out
}

// Perform dispatches a legal basic attack or skill cast through TankActor.HandleInput.
func Perform(
	a *arena.Arena,
	actor *arena.TankActor,
	slot int,
	dest geometry.Point,
	targetID int,
	nowMS int64,
) bool {
	if a == nil || actor == nil || !actor.Alive || actor.InStasis(nowMS) {
		return false
	}
	if slot == 0 {
		if actor.Blocked(a, "attack", nowMS) || actor.SkillSealed(a, 0, nowMS) || actor.CooldownEnd(0) > nowMS {
			return false
		}
		pos := actor.PositionAt(nowMS)
		payload := arena.EncodeAttackInput(arena.AttackInput{
			SceneID: a.SceneID,
			SX:      int16(pycompat.Round(pos.X)),
			SY:      int16(pycompat.Round(pos.Y)),
			DX:      int16(pycompat.Round(dest.X)),
			DY:      int16(pycompat.Round(dest.Y)),
		})
		actor.HandleInput(a, protocol.MsgCBattleAttack, payload, nowMS)
		return true
	}
	recast := IsRecastSlot(a, actor, slot, nowMS)
	if !recast && (actor.SkillSealed(a, slot, nowMS) || actor.CooldownEnd(slot) > nowMS) {
		return false
	}
	payload := arena.EncodeSkillInput(arena.SkillInput{
		SceneID:  a.SceneID,
		TargetID: uint32(targetID),
		Slot:     uint8(slot),
		DX:       int16(pycompat.Round(dest.X)),
		DY:       int16(pycompat.Round(dest.Y)),
	})
	actor.HandleInput(a, protocol.MsgCBattleSkill, payload, nowMS)
	return true
}

// Aim projects delayed sample position with velocity lead and jitter.
func Aim(a *arena.Arena, actor *arena.TankActor, sample ContactSample, nowMS int64) geometry.Point {
	pos := actor.PositionAt(nowMS)
	ageSec := math.Max(0, math.Min(0.8, float64(nowMS-sample.ObservedAt.AtMS)/1000.0))
	lead := ageSec + 0.25
	pt := geometry.Point{
		X: sample.Pos.X + sample.VelX*lead,
		Y: sample.Pos.Y + sample.VelY*lead,
	}
	if a != nil && a.RNG != nil {
		dist := geometry.Dist(pos, sample.Pos)
		angle := math.Atan2(pt.Y-pos.Y, pt.X-pos.X)
		jitter := (a.RNG.Float64() - 0.5) * (8.0 + dist*0.015)
		pt.X -= math.Sin(angle) * jitter
		pt.Y += math.Cos(angle) * jitter
	}
	if a != nil && a.Map != nil {
		return ptF(a.Map.ClampTankPosition(pt))
	}
	return pt
}

// BasicAim computes discounted intercept cursor for PRO V3 basic attacks (bot_elite.basic_aim).
func BasicAim(a *arena.Arena, actor *arena.TankActor, sample ContactSample, nowMS int64) geometry.Point {
	pos := actor.PositionAt(nowMS)
	ageSec := math.Max(0, math.Min(0.8, float64(nowMS-sample.ObservedAt.AtMS)/1000.0))
	stab := sample.TrackStability
	if stab < 0.65 || stab > 1.0 {
		stab = 0.85
	}
	vx, vy := sample.VelX*stab, sample.VelY*stab
	horizon := math.Min(1.0, ageSec+0.22)
	if ctrlSec := float64(sample.ControlRemainingMS) / 1000.0; ctrlSec > 0 {
		horizon = math.Max(0, horizon-ctrlSec) * 0.5
	}
	scale := 0.5
	if a != nil && a.RNG != nil {
		scale *= 0.92 + a.RNG.Float64()*0.10
	}
	horizon *= scale
	pt := geometry.Point{
		X: sample.Pos.X + vx*horizon,
		Y: sample.Pos.Y + vy*horizon,
	}
	if a != nil && a.RNG != nil {
		dist := geometry.Dist(pos, sample.Pos)
		errAmt := (a.RNG.Float64() - 0.5) * (6.0 + dist*0.012)
		angle := math.Atan2(pt.Y-pos.Y, pt.X-pos.X)
		pt.X -= math.Sin(angle) * errAmt
		pt.Y += math.Cos(angle) * errAmt
	}
	if a != nil && a.Map != nil {
		return ptF(a.Map.ClampTankPosition(pt))
	}
	return pt
}

// BasicTargetOpen checks if target sample is not visibly invulnerable/in-stasis.
func BasicTargetOpen(sample ContactSample, nowMS int64) bool {
	return !sample.EliteGuarded
}

// ActorHPRatio safely converts actor.HP / actor.MaxHP to [0, 1].
func ActorHPRatio(actor *arena.TankActor) float64 {
	if actor == nil {
		return 0
	}
	maxHP := decimalFloat(actor.MaxHP)
	if maxHP <= 0 {
		return 0
	}
	cur := decimalFloat(actor.HP)
	if cur < 0 {
		return 0
	}
	if cur > maxHP {
		return 1
	}
	return cur / maxHP
}

func decimalFloat(d interface{ String() string }) float64 {
	if d == nil {
		return 0
	}
	v, err := strconv.ParseFloat(d.String(), 64)
	if err != nil {
		return 0
	}
	return v
}

func atoiSafe(s string) int {
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return v
}

func usefulLastStand(a *arena.Arena, actor *arena.TankActor, allies []*arena.TankActor, tanks []ContactSample, nowMS int64) bool {
	if len(tanks) == 0 || len(allies) < 2 {
		return false
	}
	for _, slot := range LastStandSlots(actor.TankID) {
		if actor.CooldownEnd(slot) <= nowMS && !actor.SkillSealed(a, slot, nowMS) {
			return true
		}
	}
	return false
}

func advanceGoal(a *arena.Arena, actor *arena.TankActor, brain *Brain, nowMS int64) geometry.Point {
	spawnEnemy := ptF(a.Map.Spawn(3-actor.Camp, 0, false))
	mid := geometry.Point{
		X: float64(a.Map.Width) / 2.0,
		Y: float64(a.Map.Height) / 2.0,
	}
	if geometry.Dist(actor.PositionAt(nowMS), mid) < 180 {
		return spawnEnemy
	}
	return mid
}

// RetreatGoal picks a fallback position away from hostile threats toward home spawn.
func RetreatGoal(a *arena.Arena, actor *arena.TankActor, pos geometry.Point, seen []ContactSample, nowMS int64) geometry.Point {
	home := ptF(a.Map.Spawn(actor.Camp, 0, false))
	if len(seen) == 0 {
		return home
	}
	var cx, cy float64
	count := 0.0
	for _, s := range seen {
		if !s.Objective && !s.Barrier {
			cx += s.Pos.X
			cy += s.Pos.Y
			count++
		}
	}
	if count == 0 {
		return home
	}
	cx /= count
	cy /= count
	fx, fy := unitVec(geometry.Point{X: cx, Y: cy}, pos)
	dest := geometry.Point{
		X: (pos.X+fx*280)*0.6 + home.X*0.4,
		Y: (pos.Y+fy*280)*0.6 + home.Y*0.4,
	}
	return ptF(a.Map.ClampTankPosition(dest))
}

func engagementGoal(a *arena.Arena, pos, target geometry.Point, desired float64, blocked bool) geometry.Point {
	if blocked {
		return target
	}
	dist := geometry.Dist(pos, target)
	if math.Abs(dist-desired) <= 45 {
		return pos
	}
	fx, fy := unitVec(target, pos)
	pt := geometry.Point{
		X: target.X + fx*desired,
		Y: target.Y + fy*desired,
	}
	return ptF(a.Map.ClampTankPosition(pt))
}

func pickLegacyTarget(pos geometry.Point, cands []ContactSample, c *Controller, selfID, camp int) ContactSample {
	focusCounts := make(map[int]int, len(cands))
	for _, actor := range c.arena.ActorsInOrder() {
		if actor.ID == selfID || actor.Camp != camp {
			continue
		}
		if ob, ok := c.brains[actor.ID]; ok && ob.HasTarget {
			focusCounts[ob.TargetID]++
		}
	}
	best := cands[0]
	bestScore := math.Inf(1)
	for _, s := range cands {
		sc := geometry.Dist(pos, s.Pos) + s.HP*180 - 40*float64(focusCounts[s.ID])
		if sc < bestScore || (sc == bestScore && s.ID < best.ID) {
			best = s
			bestScore = sc
		}
	}
	return best
}

func pickEliteTarget(pos geometry.Point, cands []ContactSample, order *TeamOrder, nowMS int64) ContactSample {
	best := cands[0]
	bestScore := math.Inf(1)
	for _, s := range cands {
		sc := geometry.Dist(pos, s.Pos)*0.72 + s.HP*240 + s.EliteShield*150
		if s.EliteGuarded {
			sc += 450
		}
		if order != nil && order.HasFocus && order.FocusID == s.ID && order.FocusGeneration == s.Generation {
			sc -= 140
		}
		if sc < bestScore || (sc == bestScore && s.ID < best.ID) {
			best = s
			bestScore = sc
		}
	}
	return best
}
