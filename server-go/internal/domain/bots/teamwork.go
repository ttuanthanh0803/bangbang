package bots

import (
	"fmt"
	"math"
	"sort"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

const (
	TeamworkVersion  = 4
	TeamPlanMS       = 600
	TeamOrderMS      = 1800
	ReactionDelayMS  = 180
	TeamMemoryMS     = 1000
)

var (
	pkMaps = map[int]bool{
		1: true, 4: true, 17: true, 18: true, 19: true, 20: true, 21: true, 34: true, 35: true, 36: true,
	}
	flagMaps = map[int]bool{
		7: true, 9: true, 10: true, 37: true, 170: true,
	}
	baseMaps = map[int]bool{
		12: true, 14: true, 50: true, 169: true,
	}
	deathMaps = map[int]bool{
		30: true, 40: true,
	}
)

// TeamRole classifies bots/allies into tactical roles matching bot_teamwork.py.
type TeamRole string

const (
	RoleSupport    TeamRole = "support"
	RoleFrontline  TeamRole = "frontline"
	RoleArtillery  TeamRole = "artillery"
	RoleSkirmisher TeamRole = "skirmisher"
	RoleFighter    TeamRole = "fighter"
)

var (
	supportRoles = map[int]bool{
		10000002: true, 10000029: true, 10000031: true, 10000037: true,
		10000054: true, 10000061: true, 10000065: true, 10000073: true,
		10000080: true, 10000085: true, 10000107: true, 10000113: true,
	}
	frontlineRoles = map[int]bool{
		10000003: true, 10000034: true, 10000036: true, 10000039: true,
		10000040: true, 10000043: true, 10000046: true, 10000051: true,
		10000056: true, 10000066: true, 10000067: true, 10000075: true,
		10000082: true, 10000094: true, 10000097: true, 10000103: true,
		10000109: true,
	}
	artilleryRoles = map[int]bool{
		10000001: true, 10000033: true, 10000041: true, 10000050: true,
		10000052: true, 10000058: true, 10000060: true, 10000063: true,
		10000069: true, 10000084: true, 10000088: true, 10000089: true,
		10000101: true, 10000106: true, 10000112: true,
	}
	skirmisherRoles = map[int]bool{
		10000008: true, 10000030: true, 10000035: true, 10000044: true,
		10000047: true, 10000048: true, 10000055: true, 10000070: true,
		10000076: true, 10000077: true, 10000078: true, 10000081: true,
		10000087: true, 10000093: true, 10000096: true, 10000099: true,
		10000100: true, 10000104: true, 10000108: true, 10000114: true,
		10000115: true,
	}
)

// RoleForTank maps tankID to TeamRole matching server/domain/bots/bot_teamwork.role_for.
func RoleForTank(tankID int) TeamRole {
	switch {
	case supportRoles[tankID]:
		return RoleSupport
	case frontlineRoles[tankID]:
		return RoleFrontline
	case artilleryRoles[tankID]:
		return RoleArtillery
	case skirmisherRoles[tankID]:
		return RoleSkirmisher
	default:
		return RoleFighter
	}
}

// TeamOrder gives an individual ELITE bot its squad intention, goal, role, and focus target.
type TeamOrder struct {
	ActorID           int
	Task              string
	Goal              geometry.Point
	Role              TeamRole
	Group             string
	Stance            string
	TargetRadius      float64
	HasFocus          bool
	FocusID           int
	FocusGeneration   int
	FocusObservedAt   arena.Deadline
	HasObjCenter      bool
	ObjCenter         geometry.Point
	HoldRadius        float64
	SiegeTarget       int
}

type teamMember struct {
	actor      *arena.TankActor
	id         int
	gen        int
	pos        geometry.Point
	hp         float64
	role       TeamRole
	eligible   bool
	recovering bool
	controlled bool
}

// TeamCampPlan holds the cached 600ms/1800ms tactical plan for camp 1 or 2.
type TeamCampPlan struct {
	Version    int
	Signature  string
	PlanAt     arena.Deadline
	OrderUntil arena.Deadline
	Advance    int
	Contacts   []ContactSample
	Orders     []TeamOrder // sorted by ActorID
}

// TeamDirector coordinates elite squad planning across camps without reading future enemy state.
type TeamDirector struct {
	camps [3]TeamCampPlan
}

// Orders returns or refreshes team orders for camp (1 or 2) at nowMS.
func (td *TeamDirector) Orders(
	a *arena.Arena,
	ctrl *Controller,
	camp int,
	nowMS int64,
) map[int]*TeamOrder {
	if a == nil || ctrl == nil || (camp != 1 && camp != 2) || !modeSupported(a.MapID) {
		return nil
	}
	members := td.gatherMembers(a, ctrl, camp, nowMS)
	var bots []teamMember
	for _, m := range members {
		if m.controlled {
			bots = append(bots, m)
		}
	}
	if len(bots) == 0 {
		return nil
	}

	prev := &td.camps[camp]
	sig := buildMemberSignature(a, members)
	if prev.Version == TeamworkVersion && prev.Signature == sig && nowMS < prev.PlanAt.AtMS {
		return indexFreshOrders(prev.Orders, nowMS)
	}

	reports := gatherMatureReports(ctrl, members, prev, nowMS)
	var orders []TeamOrder
	switch {
	case flagMaps[a.MapID]:
		orders = td.planPK(a, camp, bots, reports, prev) // flag/escort/base share core squad & objective spacing
	case baseMaps[a.MapID]:
		orders = td.planPK(a, camp, bots, reports, prev)
	case deathMaps[a.MapID]:
		orders = td.planSurvival(a, camp, bots, reports)
	default:
		orders = td.planPK(a, camp, bots, reports, prev)
	}

	assignGroupFocus(orders, reports, members, prev.Orders, nowMS, a)

	prev.Version = TeamworkVersion
	prev.Signature = sig
	prev.Contacts = reports
	prev.Orders = orders
	prev.PlanAt.Set(nowMS + TeamPlanMS)
	if nowMS >= prev.OrderUntil.AtMS {
		prev.OrderUntil.Set(nowMS + TeamOrderMS)
	}
	return indexFreshOrders(prev.Orders, nowMS)
}

func modeSupported(mapID int) bool {
	return pkMaps[mapID] || flagMaps[mapID] || baseMaps[mapID] || deathMaps[mapID] || mapID == 70
}

func (td *TeamDirector) gatherMembers(
	a *arena.Arena,
	ctrl *Controller,
	camp int,
	nowMS int64,
) []teamMember {
	var out []teamMember
	for _, actor := range a.ActorsInOrder() {
		if actor.Camp != camp || !actor.Alive || actor.IsNPC || actor.IsSummon {
			continue
		}
		_, buff26 := actor.BuffTypes(a, nowMS)[26]
		eligible := actor.Alive && !actor.IsUntargetable(a, nowMS) && !actor.InStasis(nowMS) && !buff26
		recovering := false
		if br, ok := ctrl.brains[actor.ID]; ok && br.HasRepairGoal {
			recovering = true
		}
		out = append(out, teamMember{
			actor:      actor,
			id:         actor.ID,
			gen:        actor.Generation,
			pos:        actor.PositionAt(nowMS),
			hp:         ActorHPRatio(actor),
			role:       RoleForTank(actor.TankID),
			eligible:   eligible,
			recovering: recovering,
			controlled: !actor.Human && ctrl.PolicyFor(actor) == PolicyElite,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

func buildMemberSignature(a *arena.Arena, members []teamMember) string {
	b := fmt.Sprintf("%d:", a.MapID)
	for _, m := range members {
		b += fmt.Sprintf("%d/%d,", m.id, m.gen)
	}
	return b
}

func gatherMatureReports(
	ctrl *Controller,
	members []teamMember,
	prev *TeamCampPlan,
	nowMS int64,
) []ContactSample {
	byID := make(map[int]ContactSample, 16)
	consume := func(list []ContactSample) {
		for _, s := range list {
			age := nowMS - s.ObservedAt.AtMS
			if age < ReactionDelayMS || age > TeamMemoryMS {
				continue
			}
			if old, ok := byID[s.ID]; !ok || s.ObservedAt.AtMS > old.ObservedAt.AtMS {
				byID[s.ID] = s
			}
		}
	}
	consume(prev.Contacts)
	for _, m := range members {
		if br, ok := ctrl.brains[m.id]; ok {
			consume(br.Observations)
		}
	}
	keys := make([]int, 0, len(byID))
	for k := range byID {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	out := make([]ContactSample, 0, len(keys))
	for _, k := range keys {
		out = append(out, byID[k])
	}
	return out
}

func unitVec(start, end geometry.Point) (float64, float64) {
	dx, dy := end.X-start.X, end.Y-start.Y
	l := math.Max(1.0, math.Hypot(dx, dy))
	return dx / l, dy / l
}

func offsetPoint(center geometry.Point, fx, fy, forward, lateral float64) geometry.Point {
	return geometry.Point{
		X: center.X + fx*forward - fy*lateral,
		Y: center.Y + fy*forward + fx*lateral,
	}
}

func centroidMembers(ms []teamMember) geometry.Point {
	if len(ms) == 0 {
		return geometry.Point{}
	}
	var sx, sy float64
	for _, m := range ms {
		sx += m.pos.X
		sy += m.pos.Y
	}
	n := float64(len(ms))
	return geometry.Point{X: sx / n, Y: sy / n}
}

func formationCore(members []teamMember) []teamMember {
	var ready []teamMember
	for _, m := range members {
		if !m.recovering {
			ready = append(ready, m)
		}
	}
	if len(ready) == 0 {
		ready = members
	}
	if len(ready) == 0 {
		return nil
	}
	anchor := ready[0]
	bestScore := math.Inf(1)
	for _, m := range ready {
		wSum := 0.0
		for _, n := range ready {
			if geometry.Dist(m.pos, n.pos) <= 480 {
				wSum += 0.4 + 0.6*n.hp
			}
		}
		score := -wSum
		if m.role != RoleFrontline {
			score += 0.001
		}
		if score < bestScore || (score == bestScore && (-m.hp < -anchor.hp || (m.hp == anchor.hp && m.id < anchor.id))) {
			bestScore = score
			anchor = m
		}
	}
	var core []teamMember
	for _, m := range ready {
		if geometry.Dist(m.pos, anchor.pos) <= 480 {
			core = append(core, m)
		}
	}
	return core
}

func clampGoalForOrder(a *arena.Arena, member teamMember, wanted geometry.Point) geometry.Point {
	if a == nil || a.Map == nil {
		return wanted
	}
	clamped := ptF(a.Map.ClampTankPosition(wanted))
	if a.Map.CanWalkTo(clamped) {
		return clamped
	}
	nav := NewNavigation(a.Map)
	if pt, ok := nav.Nearest(clamped); ok {
		return ptF(pt)
	}
	return clamped
}

func forwardForRole(r TeamRole) float64 {
	switch r {
	case RoleFrontline:
		return 100
	case RoleFighter:
		return 20
	case RoleSkirmisher:
		return 55
	case RoleSupport:
		return -100
	case RoleArtillery:
		return -120
	default:
		return 20
	}
}

func (td *TeamDirector) planPK(
	a *arena.Arena,
	camp int,
	bots []teamMember,
	reports []ContactSample,
	prev *TeamCampPlan,
) []TeamOrder {
	core := formationCore(bots)
	teamCenter := centroidMembers(core)
	var enemies []ContactSample
	for _, s := range reports {
		if !s.Objective && !s.Robo && !s.Barrier {
			enemies = append(enemies, s)
		}
	}
	var near []ContactSample
	for _, e := range enemies {
		if geometry.Dist(e.Pos, teamCenter) < 1100 {
			near = append(near, e)
		}
	}

	var center geometry.Point
	var fx, fy float64
	if len(near) > 0 {
		best := near[0]
		bestScore := geometry.Dist(best.Pos, teamCenter) + best.HP*300
		for _, e := range near[1:] {
			sc := geometry.Dist(e.Pos, teamCenter) + e.HP*300
			if sc < bestScore || (sc == bestScore && e.ID < best.ID) {
				best = e
				bestScore = sc
			}
		}
		fx, fy = unitVec(teamCenter, best.Pos)
		center = offsetPoint(best.Pos, fx, fy, -280, 0)
	} else {
		start := ptF(a.Map.Spawn(camp, 0, false))
		end := ptF(a.Map.Spawn(3-camp, 0, false))
		fractions := [3]float64{0.50, 0.70, 0.86}
		stage := prev.Advance
		if stage > 2 {
			stage = 2
		} else if stage < 0 {
			stage = 0
		}
		frac := fractions[stage]
		center = geometry.Point{
			X: start.X + (end.X-start.X)*frac,
			Y: start.Y + (end.Y-start.Y)*frac,
		}
		if geometry.Dist(teamCenter, center) < 180 && stage < 2 {
			prev.Advance = stage + 1
		}
		fx, fy = unitVec(start, end)
	}

	maxSpread := 0.0
	for _, m := range bots {
		if d := geometry.Dist(m.pos, teamCenter); d > maxSpread {
			maxSpread = d
		}
	}
	lowNear := false
	for _, e := range near {
		if e.HP < 0.25 {
			lowNear = true
			break
		}
	}
	separated := len(bots) > 1 && maxSpread > 540 && !lowNear

	ordered := append([]teamMember(nil), bots...)
	sort.Slice(ordered, func(i, j int) bool {
		fi := ordered[i].role != RoleFrontline
		fj := ordered[j].role != RoleFrontline
		if fi != fj {
			return !fi
		}
		si := ordered[i].role == RoleSupport
		sj := ordered[j].role == RoleSupport
		if si != sj {
			return !si
		}
		return ordered[i].id < ordered[j].id
	})

	orders := make([]TeamOrder, 0, len(ordered))
	for i, m := range ordered {
		lateral := (float64(i) - float64(len(ordered)-1)/2.0) * 90.0
		pt := offsetPoint(center, fx, fy, forwardForRole(m.role), lateral)
		regroup := separated && geometry.Dist(m.pos, teamCenter) > 420
		if regroup {
			for _, e := range near {
				if geometry.Dist(m.pos, e.Pos) < 360 {
					regroup = false
					break
				}
			}
		}
		task := "skirmish"
		stance := "rotate"
		if regroup {
			task = "regroup"
			stance = "regroup"
		} else if len(near) > 0 {
			stance = "engage"
		} else if a.MapID == 34 || a.MapID == 35 {
			task = "clear_path"
		}
		orders = append(orders, TeamOrder{
			ActorID:      m.id,
			Task:         task,
			Goal:         clampGoalForOrder(a, m, pt),
			Role:         m.role,
			Group:        "pk:team",
			Stance:       stance,
			TargetRadius: 720,
		})
	}
	sort.Slice(orders, func(i, j int) bool { return orders[i].ActorID < orders[j].ActorID })
	return orders
}

func (td *TeamDirector) planSurvival(
	a *arena.Arena,
	camp int,
	bots []teamMember,
	reports []ContactSample,
) []TeamOrder {
	center := geometry.Point{X: float64(a.Map.Width) / 2.0, Y: float64(a.Map.Height) / 2.0}
	orders := make([]TeamOrder, 0, len(bots))
	for i, m := range bots {
		angle := float64(i) * (2.0 * math.Pi / math.Max(1.0, float64(len(bots))))
		pt := geometry.Point{
			X: center.X + math.Cos(angle)*140,
			Y: center.Y + math.Sin(angle)*140,
		}
		orders = append(orders, TeamOrder{
			ActorID:      m.id,
			Task:         "survive",
			Goal:         clampGoalForOrder(a, m, pt),
			Role:         m.role,
			Group:        "survive:team",
			Stance:       "engage",
			TargetRadius: 720,
		})
	}
	sort.Slice(orders, func(i, j int) bool { return orders[i].ActorID < orders[j].ActorID })
	return orders
}

func assignGroupFocus(
	orders []TeamOrder,
	reports []ContactSample,
	members []teamMember,
	oldOrders []TeamOrder,
	nowMS int64,
	a *arena.Arena,
) {
	if len(orders) == 0 || len(reports) == 0 {
		return
	}
	var tankReports []ContactSample
	for _, r := range reports {
		if !r.Objective && !r.Robo && !r.Barrier {
			tankReports = append(tankReports, r)
		}
	}
	if len(tankReports) == 0 {
		return
	}
	var ready []teamMember
	for _, m := range members {
		if !m.recovering {
			ready = append(ready, m)
		}
	}
	if len(ready) == 0 {
		ready = members
	}
	center := centroidMembers(ready)

	oldFocusByActor := make(map[int]TeamOrder, len(oldOrders))
	for _, oo := range oldOrders {
		oldFocusByActor[oo.ActorID] = oo
	}

	var best *ContactSample
	bestScore := math.Inf(1)
	for i := range tankReports {
		c := &tankReports[i]
		inRadius := false
		for _, o := range orders {
			if geometry.Dist(c.Pos, o.Goal) <= o.TargetRadius {
				inRadius = true
				break
			}
		}
		if !inRadius {
			continue
		}
		sup := 0
		for _, m := range ready {
			if geometry.Dist(m.pos, c.Pos) <= 650 {
				sup++
			}
		}
		opp := 0
		for _, s := range tankReports {
			if geometry.Dist(s.Pos, c.Pos) <= 350 {
				opp++
			}
		}
		peel := false
		for _, m := range members {
			if m.hp < 0.5 && geometry.Dist(m.pos, c.Pos) < 260 {
				peel = true
				break
			}
		}
		sticking := 0
		for _, o := range orders {
			if oo, ok := oldFocusByActor[o.ActorID]; ok && oo.HasFocus && oo.FocusID == c.ID && oo.FocusGeneration == c.Generation {
				sticking++
			}
		}
		controlled := c.ControlRemainingMS > nowMS-c.ObservedAt.AtMS+180
		oppExcess := opp - sup
		if oppExcess < 0 {
			oppExcess = 0
		}
		sc := geometry.Dist(center, c.Pos) + c.HP*270 + c.EliteShield*220
		if c.EliteGuarded {
			sc += 650
		}
		if controlled {
			sc -= 100
		}
		sc += float64(oppExcess) * 130
		sc -= float64(sup) * 40
		if peel {
			sc -= 180
		}
		stickBonus := sticking * 25
		if stickBonus > 100 {
			stickBonus = 100
		}
		sc -= float64(stickBonus)
		if best == nil || sc < bestScore || (sc == bestScore && c.ID < best.ID) {
			best = c
			bestScore = sc
		}
	}
	if best == nil {
		return
	}
	for i := range orders {
		if geometry.Dist(best.Pos, orders[i].Goal) > orders[i].TargetRadius {
			continue
		}
		orders[i].HasFocus = true
		orders[i].FocusID = best.ID
		orders[i].FocusGeneration = best.Generation
		orders[i].FocusObservedAt = best.ObservedAt
	}
}

func indexFreshOrders(orders []TeamOrder, nowMS int64) map[int]*TeamOrder {
	out := make(map[int]*TeamOrder, len(orders))
	for i := range orders {
		o := orders[i]
		if o.HasFocus && nowMS-o.FocusObservedAt.AtMS > TeamMemoryMS {
			o.HasFocus = false
		}
		out[o.ActorID] = &o
	}
	return out
}
