package bots

import (
	"fmt"
	"math"
	"sort"
	"strconv"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/pycompat"
)

func isBaseActor(a *arena.TankActor) bool {
	if a == nil {
		return false
	}
	if a.Name == "base" || a.Stats["base"] == "1" {
		return true
	}
	if mb, ok := a.Behavior.(*arena.MapObjectBehavior); ok && mb.Base {
		return true
	}
	return false
}

func isMapTurretActor(a *arena.TankActor) bool {
	if a == nil {
		return false
	}
	if a.Name == "map_turret" || a.Stats["map_turret"] == "1" {
		return true
	}
	_, ok := a.Behavior.(*arena.TurretBehavior)
	return ok
}

func actorBaseStat(a *arena.TankActor, key string, def int) int {
	if a == nil || a.Stats == nil {
		return def
	}
	if v, err := strconv.Atoi(a.Stats[key]); err == nil {
		return v
	}
	return def
}

func actorMapRect(a *arena.TankActor) (geometry.Rect, bool) {
	if a == nil {
		return geometry.Rect{}, false
	}
	if mr, ok := a.Behavior.(arena.MapActorRect); ok {
		return mr.CollisionRect()
	}
	return geometry.Rect{}, false
}

const (
	TeamworkVersion = 4
	TeamPlanMS      = 600
	TeamOrderMS     = 1800
	ReactionDelayMS = 180
	TeamMemoryMS    = 1000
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
	ActorID          int
	Task             string
	Goal             geometry.Point
	Role             TeamRole
	Group            string
	Stance           string
	TargetRadius     float64
	HasFocus         bool
	FocusID          int
	FocusGeneration  int
	FocusObservedAt  arena.Deadline
	HasObjCenter     bool
	ObjCenter        geometry.Point
	HoldRadius       float64
	SiegeTarget      int
	HasFlagIndex     bool
	FlagIndex        int
	MemberGeneration int
	OrderUntil       arena.Deadline
	FlagBackcap      bool
	FlagFinishGuard  bool
	CartGeneration   int
	EscortEligible   bool
	EscortContinuity bool
	RouteIntercept   bool
	CartCenter       geometry.Point
	FinalPush        bool
	Rationale        string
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

type baseWatchState struct {
	Active     bool
	ID         int
	Generation int
	HP         float64
	OrderUntil arena.Deadline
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
	BaseWatch  baseWatchState
}

// TeamDirector coordinates elite squad planning across camps without reading future enemy state.
type TeamDirector struct {
	camps           [3]TeamCampPlan
	Occupy          *modes.OccupyState
	Base            *modes.BaseState
	Escort          *modes.EscortState
	Cow             *modes.CowState
	MayaQuest       *modes.MayaQuest
	PKScores        [3]int
	CollapseWarned  bool
	CollapseStarted bool
}

// SetMayaQuest sets the active MayaQuest instance for Map 1 objective planning.
func (td *TeamDirector) SetMayaQuest(mq *modes.MayaQuest) {
	if td != nil {
		td.MayaQuest = mq
	}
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
	sig := td.buildMemberSignature(a, members, nowMS)
	if prev.Version == TeamworkVersion && prev.Signature == sig && nowMS < prev.PlanAt.AtMS {
		return indexFreshOrders(prev.Orders, nowMS)
	}

	reports := gatherMatureReports(ctrl, members, prev, nowMS)
	var orders []TeamOrder
	switch {
	case flagMaps[a.MapID]:
		orders = td.planFlag(a, camp, members, bots, reports, prev, nowMS)
	case baseMaps[a.MapID]:
		orders = td.planBase(a, camp, bots, reports, prev, nowMS)
	case a.MapID == 70:
		orders = td.planEscort(a, camp, members, bots, reports, prev, nowMS)
	case a.MapID == 20 || a.MapID == 36:
		orders = td.planCow(a, camp, members, bots, reports, prev, nowMS)
	case deathMaps[a.MapID]:
		orders = td.planSurvival(a, camp, bots, reports)
	default:
		orders = td.planPK(a, camp, bots, reports, prev, nowMS)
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
	sort.SliceStable(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

func (td *TeamDirector) buildMemberSignature(a *arena.Arena, members []teamMember, nowMS int64) string {
	b := fmt.Sprintf("%d:", a.MapID)
	for _, m := range members {
		b += fmt.Sprintf("%d/%d/%t/%t/%t,", m.id, m.gen, m.controlled, m.eligible, m.recovering)
	}
	switch {
	case flagMaps[a.MapID]:
		camp := 0
		if len(members) > 0 {
			camp = members[0].actor.Camp
		}
		for _, f := range td.resolveFlags(a) {
			alert := f.Camp == camp && publishedFlagCapture(f, nowMS) == 3-camp
			b += fmt.Sprintf("f:%d/%d/%t/%t,", f.Index, f.Camp, f.Locked, alert)
		}
	case baseMaps[a.MapID]:
		for _, actor := range a.ActorsInOrder() {
			if isBaseActor(actor) || isMapTurretActor(actor) {
				b += fmt.Sprintf("b:%d/%t,", actor.ID, actor.Alive)
			}
		}
	case a.MapID == 70:
		for _, cart := range td.resolveCarts(a) {
			b += fmt.Sprintf("c:%d/%t,", cart.ID, cart.Alive)
		}
	case deathMaps[a.MapID]:
		b += fmt.Sprintf("d:%t/%t,", td.CollapseWarned, td.CollapseStarted)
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

func goalForOrder(
	a *arena.Arena,
	member teamMember,
	wanted geometry.Point,
	reserved []geometry.Point,
	center *geometry.Point,
	radius *float64,
	strictSpacing bool,
) (geometry.Point, bool) {
	if a == nil || a.Map == nil {
		return wanted, true
	}
	clamped := ptF(a.Map.ClampTankPosition(wanted))
	nav := NewNavigation(a.Map)
	var reachable map[geometry.IntPoint]bool
	if src, ok := nav.Nearest(member.pos); ok {
		reachable, _ = nav.reachable(src)
	}
	baseX := float64(pycompat.Round((clamped.X-12.0)/24.0)*24 + 12)
	baseY := float64(pycompat.Round((clamped.Y-12.0)/24.0)*24 + 12)
	steps := 3
	if center != nil && radius != nil {
		baseX = float64(pycompat.Round((center.X-12.0)/24.0)*24 + 12)
		baseY = float64(pycompat.Round((center.Y-12.0)/24.0)*24 + 12)
		steps = int(math.Ceil(*radius/24.0)) + 1
		if steps > 12 {
			steps = 12
		}
	}
	var cells []geometry.Point
	for dx := -steps; dx <= steps; dx++ {
		for dy := -steps; dy <= steps; dy++ {
			pt := geometry.Point{X: baseX + float64(dx*24), Y: baseY + float64(dy*24)}
			if center != nil && radius != nil && geometry.Dist(pt, *center) > *radius {
				continue
			}
			cells = append(cells, pt)
		}
	}

	choose := func(cands []geometry.Point) (geometry.Point, bool) {
		type scored struct {
			pt   geometry.Point
			cost float64
		}
		var list []scored
		for _, pt := range cands {
			if strictSpacing {
				tooClose := false
				for _, q := range reserved {
					if geometry.Dist(pt, q) < 64.0 {
						tooClose = true
						break
					}
				}
				if tooClose {
					continue
				}
			}
			if !nav.Clear(pt, pt) {
				continue
			}
			cost := geometry.Dist(pt, clamped)
			for _, q := range reserved {
				if d := geometry.Dist(pt, q); d < 64.0 {
					cost += (64.0 - d) * 8.0
				}
			}
			list = append(list, scored{pt: pt, cost: cost})
		}
		if len(list) == 0 {
			return geometry.Point{}, false
		}
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].cost != list[j].cost {
				return list[i].cost < list[j].cost
			}
			if list[i].pt.X != list[j].pt.X {
				return list[i].pt.X < list[j].pt.X
			}
			return list[i].pt.Y < list[j].pt.Y
		})
		for _, item := range list {
			ip := geometry.IntPoint{X: int(pycompat.Round(item.pt.X)), Y: int(pycompat.Round(item.pt.Y))}
			if reachable[ip] {
				return item.pt, true
			}
		}
		return list[0].pt, true
	}

	if pt, ok := choose(cells); ok {
		return pt, true
	}
	if strictSpacing {
		return geometry.Point{}, false
	}
	if center == nil || radius == nil {
		var wide []geometry.Point
		for dx := -12; dx <= 12; dx++ {
			for dy := -12; dy <= 12; dy++ {
				wide = append(wide, geometry.Point{X: baseX + float64(dx*24), Y: baseY + float64(dy*24)})
			}
		}
		if pt, ok := choose(wide); ok {
			return pt, true
		}
	}
	if len(reachable) > 0 {
		reachPts := make([]geometry.Point, 0, len(reachable))
		for ip := range reachable {
			reachPts = append(reachPts, ptF(ip))
		}
		if pt, ok := choose(reachPts); ok {
			return pt, true
		}
	}
	if nav.Clear(member.pos, member.pos) {
		return member.pos, true
	}
	return geometry.Point{}, false
}

func clampGoalForOrder(a *arena.Arena, member teamMember, wanted geometry.Point, reserved []geometry.Point) geometry.Point {
	if pt, ok := goalForOrder(a, member, wanted, reserved, nil, nil, false); ok {
		return pt
	}
	if a != nil && a.Map != nil {
		return ptF(a.Map.ClampTankPosition(wanted))
	}
	return wanted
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

func pickSquad(
	available *[]teamMember,
	count int,
	point geometry.Point,
	group string,
	prev *TeamCampPlan,
	nowMS int64,
	holders bool,
) []teamMember {
	if count <= 0 || len(*available) == 0 {
		return nil
	}
	oldByID := make(map[int]TeamOrder, len(prev.Orders))
	for _, o := range prev.Orders {
		oldByID[o.ActorID] = o
	}
	sticky := nowMS < prev.OrderUntil.AtMS

	rolePenalty := func(r TeamRole) float64 {
		if !holders {
			return 0
		}
		switch r {
		case RoleFrontline:
			return -100
		case RoleFighter:
			return 0
		case RoleSkirmisher:
			return 20
		case RoleSupport:
			return 110
		case RoleArtillery:
			return 140
		default:
			return 0
		}
	}

	costOf := func(m teamMember) float64 {
		c := geometry.Dist(m.pos, point) + rolePenalty(m.role) + math.Max(0, 0.6-m.hp)*550
		if holders && !m.eligible {
			c += 1800
		}
		if holders && m.recovering {
			c += 1800
		}
		if sticky && oldByID[m.id].Group == group {
			c -= 170
		}
		return c
	}

	ranked := append([]teamMember(nil), (*available)...)
	sort.SliceStable(ranked, func(i, j int) bool {
		ci, cj := costOf(ranked[i]), costOf(ranked[j])
		if ci != cj {
			return ci < cj
		}
		return ranked[i].id < ranked[j].id
	})
	if count > len(ranked) {
		count = len(ranked)
	}
	selected := ranked[:count]
	chosen := make(map[int]bool, len(selected))
	for _, m := range selected {
		chosen[m.id] = true
	}
	rest := (*available)[:0]
	for _, m := range *available {
		if !chosen[m.id] {
			rest = append(rest, m)
		}
	}
	*available = rest
	return selected
}

func uncontrolledOn(members []teamMember, point geometry.Point, radius float64) []teamMember {
	var out []teamMember
	for _, m := range members {
		if !m.controlled && m.eligible && geometry.Dist(m.pos, point) <= radius {
			out = append(out, m)
		}
	}
	return out
}

func captureBody(sample ContactSample) bool {
	return !sample.Objective && !sample.Robo && !sample.Barrier
}

func publishedFlagCapture(flag *modes.FlagState, nowMS int64) int {
	if flag == nil {
		return 0
	}
	w := modes.FlagWire(flag, nowMS)
	if int(w.Index) != flag.Index || int(w.Camp) != flag.Camp || w.Locked != 0 || w.Progress == 0 {
		return 0
	}
	if w.Progress < 0 {
		return 1
	}
	return 2
}

func (td *TeamDirector) resolveFlags(a *arena.Arena) []*modes.FlagState {
	if td.Occupy != nil && len(td.Occupy.Flags) > 0 {
		var flags []*modes.FlagState
		for _, f := range td.Occupy.Flags {
			if f != nil && !f.Locked {
				flags = append(flags, f)
			}
		}
		return flags
	}
	if a == nil || a.Map == nil || len(a.Map.Data.Flags) == 0 {
		return nil
	}
	flags := make([]*modes.FlagState, 0, len(a.Map.Data.Flags))
	for _, f := range a.Map.Data.Flags {
		if f.Locked {
			continue
		}
		capMS := f.CaptureMS
		if capMS <= 0 {
			capMS = 2000
		}
		score := f.Score
		if score <= 0 {
			score = 10
		}
		flags = append(flags, &modes.FlagState{
			Index:     f.Index,
			Position:  f.Position,
			Camp:      f.Camp,
			Locked:    f.Locked,
			CaptureMS: capMS,
			Score:     score,
		})
	}
	sort.SliceStable(flags, func(i, j int) bool { return flags[i].Index < flags[j].Index })
	return flags
}

func (td *TeamDirector) occupyScores() [3]int {
	if td.Occupy != nil {
		return td.Occupy.Scores
	}
	return td.PKScores
}

func flagFinishHolder(
	scores [3]int,
	camp int,
	bots []teamMember,
	flags []*modes.FlagState,
	oldOrders map[int]TeamOrder,
) (*modes.FlagState, *teamMember) {
	remaining := modes.OccupyWinScore - scores[camp]
	if remaining <= 0 {
		return nil, nil
	}
	enemyRate := 0
	opposingCount := 0
	for _, f := range flags {
		if f.Camp == 3-camp {
			opposingCount++
			sc := f.Score
			if sc <= 0 {
				sc = 10
			}
			enemyRate += sc
		}
	}
	if len(flags) == 3 && opposingCount == 3 {
		enemyRate *= 2
	}
	enemyTicks := math.Inf(1)
	if enemyRate > 0 {
		enemyTicks = math.Ceil(float64(modes.OccupyWinScore-scores[3-camp]) / float64(enemyRate))
	}

	type option struct {
		ticks     int
		outside   bool
		notReturn bool
		negHP     float64
		dist      float64
		flagIndex int
		memberID  int
		flag      *modes.FlagState
		member    teamMember
	}
	var opts []option
	for _, flag := range flags {
		sc := flag.Score
		if sc <= 0 {
			sc = 10
		}
		if flag.Camp != camp {
			continue
		}
		ticks := int(math.Ceil(float64(remaining) / float64(sc)))
		if ticks > 6 || float64(ticks) > enemyTicks {
			continue
		}
		fpos := ptF(flag.Position)
		for _, member := range bots {
			if !member.eligible || member.recovering || member.hp < 0.4 {
				continue
			}
			d := geometry.Dist(member.pos, fpos)
			old := oldOrders[member.id]
			returning := old.FlagFinishGuard && old.HasFlagIndex && old.FlagIndex == flag.Index &&
				old.MemberGeneration == member.gen && d <= 180
			if d > 60 && !returning {
				continue
			}
			opts = append(opts, option{
				ticks:     ticks,
				outside:   d > 60,
				notReturn: !returning,
				negHP:     -member.hp,
				dist:      d,
				flagIndex: flag.Index,
				memberID:  member.id,
				flag:      flag,
				member:    member,
			})
		}
	}
	if len(opts) == 0 {
		return nil, nil
	}
	sort.SliceStable(opts, func(i, j int) bool {
		a, b := opts[i], opts[j]
		if a.ticks != b.ticks {
			return a.ticks < b.ticks
		}
		if a.outside != b.outside {
			return !a.outside
		}
		if a.notReturn != b.notReturn {
			return !a.notReturn
		}
		if a.negHP != b.negHP {
			return a.negHP < b.negHP
		}
		if a.dist != b.dist {
			return a.dist < b.dist
		}
		if a.flagIndex != b.flagIndex {
			return a.flagIndex < b.flagIndex
		}
		return a.memberID < b.memberID
	})
	m := opts[0].member
	return opts[0].flag, &m
}

func (td *TeamDirector) planFlag(
	a *arena.Arena,
	camp int,
	members []teamMember,
	bots []teamMember,
	reports []ContactSample,
	prev *TeamCampPlan,
	nowMS int64,
) []TeamOrder {
	flags := td.resolveFlags(a)
	if len(flags) == 0 {
		return nil
	}
	var enemies []ContactSample
	for _, s := range reports {
		if !s.Objective && !s.Robo && !s.Barrier {
			enemies = append(enemies, s)
		}
	}
	oldOrders := make(map[int]TeamOrder, len(prev.Orders))
	for _, o := range prev.Orders {
		oldOrders[o.ActorID] = o
	}
	byIndex := make(map[int]*modes.FlagState, len(flags))
	alerts := make(map[int]bool)
	for _, f := range flags {
		byIndex[f.Index] = f
		if f.Camp == camp && publishedFlagCapture(f, nowMS) == 3-camp {
			alerts[f.Index] = true
		}
	}
	scores := td.occupyScores()
	available := append([]teamMember(nil), bots...)
	groups := make(map[int][]teamMember, len(flags))
	responding := make(map[int]bool)

	finishFlag, finishMember := flagFinishHolder(scores, camp, bots, flags, oldOrders)
	if finishFlag != nil && finishMember != nil {
		groups[finishFlag.Index] = append(groups[finishFlag.Index], *finishMember)
		rest := available[:0]
		for _, m := range available {
			if m.id != finishMember.id {
				rest = append(rest, m)
			}
		}
		available = rest
	}

	continuation := func(m teamMember) *modes.FlagState {
		old, hasOld := oldOrders[m.id]
		if !hasOld || !old.HasFlagIndex {
			return nil
		}
		flag := byIndex[old.FlagIndex]
		if flag == nil || old.MemberGeneration != m.gen || m.recovering || !m.eligible {
			return nil
		}
		fpos := ptF(flag.Position)
		closeCount := 0
		for _, s := range enemies {
			if geometry.Dist(s.Pos, fpos) <= 360 {
				closeCount++
			}
		}
		returning := old.FlagBackcap && nowMS < old.OrderUntil.AtMS && geometry.Dist(m.pos, fpos) > 60
		if flag.Camp == camp && closeCount == 0 && !alerts[flag.Index] && !returning {
			return nil
		}
		if len(flags) > 1 && closeCount >= len(bots) {
			for _, f := range flags {
				if f == flag || f.Camp == camp {
					continue
				}
				f2pos := ptF(f.Position)
				hasEnemy := false
				for _, s := range enemies {
					if geometry.Dist(s.Pos, f2pos) <= 360 {
						hasEnemy = true
						break
					}
				}
				if !hasEnemy {
					return nil
				}
			}
		}
		if nowMS < old.OrderUntil.AtMS {
			return flag
		}
		return nil
	}

	restAvail := available[:0]
	for _, m := range available {
		if flag := continuation(m); flag != nil {
			groups[flag.Index] = append(groups[flag.Index], m)
			if oldOrders[m.id].FlagBackcap {
				responding[m.id] = true
			}
		} else {
			restAvail = append(restAvail, m)
		}
	}
	available = restAvail

	type flagTask struct {
		priority float64
		index    int
		flag     *modes.FlagState
		size     int
	}
	var tasks []flagTask
	for _, flag := range flags {
		center := ptF(flag.Position)
		closeCount := 0
		onCount := 0
		for _, s := range enemies {
			if geometry.Dist(s.Pos, center) <= 300 {
				closeCount++
				if captureBody(s) && geometry.Dist(s.Pos, center) <= 60 {
					onCount++
				}
			}
		}
		actual := len(uncontrolledOn(members, center, 60))
		needed := 0
		if flag.Camp != camp || closeCount > 0 {
			needed = maxInt(0, onCount+1-actual)
		}
		if needed == 0 && closeCount == 0 && flag.Camp == camp {
			continue
		}
		size := maxInt(needed, minInt(3, closeCount+1))
		nearest := 0.0
		if len(available) > 0 {
			nearest = math.Inf(1)
			for _, m := range available {
				if d := geometry.Dist(m.pos, center); d < nearest {
					nearest = d
				}
			}
		}
		sc := flag.Score
		if sc <= 0 {
			sc = 10
		}
		priority := float64(sc)*16 - nearest*0.35
		if flag.Camp == camp && closeCount > 0 {
			priority += 180
		} else if flag.Camp != 0 && flag.Camp != camp {
			priority += 120
		}
		if closeCount >= len(bots) && len(flags) > 1 {
			priority -= 650
		}
		if flag.Camp != 0 && flag.Camp != camp && scores[3-camp] >= 900 {
			priority += 450
		}
		tasks = append(tasks, flagTask{priority: priority, index: flag.Index, flag: flag, size: size})
	}
	sort.SliceStable(tasks, func(i, j int) bool {
		if tasks[i].priority != tasks[j].priority {
			return tasks[i].priority > tasks[j].priority
		}
		return tasks[i].index < tasks[j].index
	})
	for _, t := range tasks {
		if len(available) == 0 {
			break
		}
		center := ptF(t.flag.Position)
		hostile := 0
		for _, s := range enemies {
			if geometry.Dist(s.Pos, center) <= 300 {
				hostile++
			}
		}
		otherOpen := false
		for _, f := range flags {
			if f.Index == t.index || f.Camp == camp {
				continue
			}
			fpos := ptF(f.Position)
			hasEnemy := false
			for _, s := range enemies {
				if geometry.Dist(s.Pos, fpos) <= 300 {
					hasEnemy = true
					break
				}
			}
			if !hasEnemy {
				otherOpen = true
				break
			}
		}
		if len(available) <= hostile && otherOpen {
			continue
		}
		group := fmt.Sprintf("flag:%d", t.index)
		count := maxInt(0, minInt(t.size-len(groups[t.index]), len(available)))
		groups[t.index] = append(groups[t.index], pickSquad(&available, count, center, group, prev, nowMS, true)...)
	}

	for _, m := range available {
		bestFlag := flags[0]
		bestCost := math.Inf(1)
		for _, f := range flags {
			fpos := ptF(f.Position)
			cost := geometry.Dist(m.pos, fpos) + float64(len(groups[f.Index]))*230
			if f.Camp == camp {
				hasEnemy := false
				for _, s := range enemies {
					if geometry.Dist(s.Pos, fpos) <= 360 {
						hasEnemy = true
						break
					}
				}
				if !hasEnemy {
					cost += 300
				}
			}
			sc := f.Score
			if sc <= 0 {
				sc = 10
			}
			cost -= float64(sc) * 9
			if cost < bestCost || (cost == bestCost && f.Index < bestFlag.Index) {
				bestCost = cost
				bestFlag = f
			}
		}
		groups[bestFlag.Index] = append(groups[bestFlag.Index], m)
	}

	captureNeed := func(flag *modes.FlagState) int {
		center := ptF(flag.Position)
		closeCount := 0
		onCount := 0
		for _, s := range enemies {
			if geometry.Dist(s.Pos, center) <= 480 {
				closeCount++
				if captureBody(s) && geometry.Dist(s.Pos, center) <= 60 {
					onCount++
				}
			}
		}
		if flag.Camp == camp && closeCount == 0 && !alerts[flag.Index] {
			if finishFlag != nil && flag.Index == finishFlag.Index {
				return maxInt(0, 1-len(uncontrolledOn(members, center, 60)))
			}
			for _, m := range groups[flag.Index] {
				if responding[m.id] {
					return 1
				}
			}
			return 0
		}
		return maxInt(0, minInt(4, onCount+1)-len(uncontrolledOn(members, center, 60)))
	}

	holderLess := func(a, b teamMember, flag *modes.FlagState) bool {
		fpos := ptF(flag.Position)
		guardA := finishFlag != nil && flag.Index == finishFlag.Index && a.id == finishMember.id
		guardB := finishFlag != nil && flag.Index == finishFlag.Index && b.id == finishMember.id
		if guardA != guardB {
			return guardA
		}
		outA := geometry.Dist(a.pos, fpos) > 60
		outB := geometry.Dist(b.pos, fpos) > 60
		if outA != outB {
			return !outA
		}
		respA, respB := responding[a.id], responding[b.id]
		if respA != respB {
			return respA
		}
		lowA, lowB := a.hp < 0.4, b.hp < 0.4
		if lowA != lowB {
			return !lowA
		}
		nonCoreA := a.role != RoleFrontline && a.role != RoleFighter
		nonCoreB := b.role != RoleFrontline && b.role != RoleFighter
		if nonCoreA != nonCoreB {
			return !nonCoreA
		}
		da, db := geometry.Dist(a.pos, fpos), geometry.Dist(b.pos, fpos)
		if da != db {
			return da < db
		}
		return a.id < b.id
	}

	removeMemberFromGroup := func(idx, memberID int) {
		sq := groups[idx]
		for k := range sq {
			if sq[k].id == memberID {
				groups[idx] = append(sq[:k], sq[k+1:]...)
				return
			}
		}
	}

	for _, flag := range flags {
		squad := groups[flag.Index]
		if len(squad) == 0 {
			continue
		}
		hasRecovering := false
		readyCount := 0
		for _, m := range squad {
			if m.recovering {
				hasRecovering = true
			} else if m.eligible {
				readyCount++
			}
		}
		if !hasRecovering {
			continue
		}
		deficit := captureNeed(flag) - readyCount
		for deficit > 0 {
			type spare struct {
				m          teamMember
				donorIndex int
			}
			var spares []spare
			for _, donor := range flags {
				if donor.Index == flag.Index {
					continue
				}
				var donorReady []teamMember
				for _, m := range groups[donor.Index] {
					if m.eligible && !m.recovering {
						donorReady = append(donorReady, m)
					}
				}
				sort.SliceStable(donorReady, func(i, j int) bool {
					return holderLess(donorReady[i], donorReady[j], donor)
				})
				needDonor := captureNeed(donor)
				if needDonor < len(donorReady) {
					for _, m := range donorReady[needDonor:] {
						spares = append(spares, spare{m: m, donorIndex: donor.Index})
					}
				}
			}
			if len(spares) == 0 {
				break
			}
			fpos := ptF(flag.Position)
			sort.SliceStable(spares, func(i, j int) bool {
				di := geometry.Dist(spares[i].m.pos, fpos)
				dj := geometry.Dist(spares[j].m.pos, fpos)
				if di != dj {
					return di < dj
				}
				if spares[i].m.hp != spares[j].m.hp {
					return spares[i].m.hp > spares[j].m.hp
				}
				return spares[i].m.id < spares[j].m.id
			})
			chosen := spares[0]
			removeMemberFromGroup(chosen.donorIndex, chosen.m.id)
			groups[flag.Index] = append(groups[flag.Index], chosen.m)
			deficit--
		}
	}

	alertIndices := make([]int, 0, len(alerts))
	for idx := range alerts {
		alertIndices = append(alertIndices, idx)
	}
	sort.Ints(alertIndices)
	for _, idx := range alertIndices {
		flag := byIndex[idx]
		squad := groups[idx]
		already := false
		for _, m := range squad {
			if responding[m.id] {
				already = true
				break
			}
		}
		if already {
			continue
		}
		type opt struct {
			m          teamMember
			donorIndex int
		}
		var opts []opt
		for _, m := range squad {
			if m.eligible && !m.recovering && m.hp >= 0.4 {
				opts = append(opts, opt{m: m, donorIndex: idx})
			}
		}
		for _, donor := range flags {
			if donor.Index == idx || alerts[donor.Index] || (donor.Camp != camp && scores[3-camp] >= 900) {
				continue
			}
			var ready []teamMember
			for _, m := range groups[donor.Index] {
				if m.eligible && !m.recovering {
					ready = append(ready, m)
				}
			}
			sort.SliceStable(ready, func(i, j int) bool {
				return holderLess(ready[i], ready[j], donor)
			})
			dpos := ptF(donor.Position)
			closeCount := 0
			for _, s := range enemies {
				if geometry.Dist(s.Pos, dpos) <= 480 {
					closeCount++
				}
			}
			preserve := captureNeed(donor)
			if closeCount > 0 {
				preserve = maxInt(preserve, minInt(3, closeCount+1))
			}
			if preserve < len(ready) {
				for _, m := range ready[preserve:] {
					if m.hp >= 0.4 && !responding[m.id] {
						opts = append(opts, opt{m: m, donorIndex: donor.Index})
					}
				}
			}
		}
		if len(opts) == 0 {
			continue
		}
		fpos := ptF(flag.Position)
		sort.SliceStable(opts, func(i, j int) bool {
			di := geometry.Dist(opts[i].m.pos, fpos)
			dj := geometry.Dist(opts[j].m.pos, fpos)
			if di != dj {
				return di < dj
			}
			if opts[i].m.hp != opts[j].m.hp {
				return opts[i].m.hp > opts[j].m.hp
			}
			return opts[i].m.id < opts[j].m.id
		})
		chosen := opts[0]
		if chosen.donorIndex != idx {
			removeMemberFromGroup(chosen.donorIndex, chosen.m.id)
			groups[idx] = append(groups[idx], chosen.m)
		}
		responding[chosen.m.id] = true
	}

	resultByID := make(map[int]TeamOrder, len(bots))
	for _, flag := range flags {
		squad := groups[flag.Index]
		if len(squad) == 0 {
			continue
		}
		center := ptF(flag.Position)
		group := fmt.Sprintf("flag:%d", flag.Index)
		var closeEnemies []ContactSample
		for _, s := range enemies {
			if geometry.Dist(s.Pos, center) <= 480 {
				closeEnemies = append(closeEnemies, s)
			}
		}
		actual := uncontrolledOn(members, center, 60)
		avoid := make([]geometry.Point, 0, len(actual))
		for _, aMember := range actual {
			avoid = append(avoid, aMember.pos)
		}
		need := captureNeed(flag)
		var cands []teamMember
		for _, m := range squad {
			if m.eligible && !m.recovering {
				cands = append(cands, m)
			}
		}
		sort.SliceStable(cands, func(i, j int) bool {
			return holderLess(cands[i], cands[j], flag)
		})
		if need < len(cands) {
			cands = cands[:need]
		}
		slots := []geometry.Point{{X: 0, Y: 0}}
		if need+len(actual) > 1 {
			slots = []geometry.Point{{X: -48, Y: 0}, {X: 48, Y: 0}, {X: 0, Y: -48}, {X: 0, Y: 48}}
		}
		holderIDs := make(map[int]bool, len(cands))
		groupReserved := append([]geometry.Point(nil), avoid...)
		holdRad := 52.0
		for _, m := range cands {
			if len(slots) == 0 {
				break
			}
			bestSlotIdx := 0
			bestPenalty := math.Inf(1)
			bestDist := math.Inf(1)
			for si, d := range slots {
				pt := geometry.Point{X: center.X + d.X, Y: center.Y + d.Y}
				pen := 0.0
				for _, ap := range avoid {
					if dist := geometry.Dist(pt, ap); dist < 64 {
						pen += 64 - dist
					}
				}
				dist := geometry.Dist(m.pos, pt)
				if pen < bestPenalty || (pen == bestPenalty && dist < bestDist) {
					bestPenalty = pen
					bestDist = dist
					bestSlotIdx = si
				}
			}
			offset := slots[bestSlotIdx]
			slots = append(slots[:bestSlotIdx], slots[bestSlotIdx+1:]...)
			wanted := geometry.Point{X: center.X + offset.X, Y: center.Y + offset.Y}
			if goal, ok := goalForOrder(a, m, wanted, groupReserved, &center, &holdRad, true); ok {
				groupReserved = append(groupReserved, goal)
				holderIDs[m.id] = true
				resultByID[m.id] = TeamOrder{
					ActorID:      m.id,
					Task:         "flag_hold",
					Goal:         goal,
					Role:         m.role,
					Group:        group,
					Stance:       "hold",
					TargetRadius: 300,
					HasObjCenter: true,
					ObjCenter:    center,
					HoldRadius:   60,
					Rationale:    "Maintain capture majority; human contribution counts only on point.",
				}
			}
		}

		var cover []teamMember
		for _, m := range squad {
			if !holderIDs[m.id] {
				cover = append(cover, m)
			}
		}
		sort.SliceStable(cover, func(i, j int) bool { return cover[i].id < cover[j].id })
		approach := ptF(a.Map.Spawn(3-camp, 0, false))
		if len(closeEnemies) > 0 {
			bestE := closeEnemies[0]
			bestD := geometry.Dist(bestE.Pos, center)
			for _, s := range closeEnemies[1:] {
				d := geometry.Dist(s.Pos, center)
				if d < bestD || (d == bestD && s.ID < bestE.ID) {
					bestD = d
					bestE = s
				}
			}
			approach = bestE.Pos
		}
		fx, fy := unitVec(center, approach)
		coverStance := "engage"
		if flag.Camp == camp {
			coverStance = "defend"
		}
		for i, m := range cover {
			fwd := 75.0
			switch m.role {
			case RoleFrontline:
				fwd = 150
			case RoleSkirmisher:
				fwd = 100
			case RoleSupport:
				fwd = -100
			case RoleArtillery:
				fwd = -150
			}
			wanted := offsetPoint(center, fx, fy, fwd, (float64(i)-float64(len(cover)-1)/2.0)*96.0)
			if goal, ok := goalForOrder(a, m, wanted, groupReserved, nil, nil, false); ok {
				groupReserved = append(groupReserved, goal)
				resultByID[m.id] = TeamOrder{
					ActorID:      m.id,
					Task:         "flag_cover",
					Goal:         goal,
					Role:         m.role,
					Group:        group,
					Stance:       coverStance,
					TargetRadius: 480,
					HasObjCenter: true,
					ObjCenter:    center,
					Rationale:    "Screen the holder, focus nearby threats, rotate between flags.",
				}
			}
		}

		for _, m := range squad {
			ord, exists := resultByID[m.id]
			if !exists {
				continue
			}
			old, hasOld := oldOrders[m.id]
			same := hasOld && old.HasFlagIndex && old.FlagIndex == flag.Index && old.MemberGeneration == m.gen
			var deadlineMS int64
			if same {
				deadlineMS = old.OrderUntil.AtMS
			}
			if deadlineMS <= nowMS {
				speed := 140.0
				if m.actor != nil {
					if sp := float64(actorBaseStat(m.actor, "iSpeed", 140)); sp > speed {
						speed = sp
					}
					if sp := m.actor.Speed(a, nowMS); sp > 90 {
						speed = sp
					}
				}
				travel := geometry.Dist(m.pos, center) / speed * 1000.0
				capMS := float64(flag.CaptureMS)
				if capMS <= 0 {
					capMS = 2000
				}
				dur := math.Min(15000, math.Max(4500, travel+capMS+1800))
				deadlineMS = nowMS + int64(pycompat.Round(dur))
			}
			ord.HasFlagIndex = true
			ord.FlagIndex = flag.Index
			ord.MemberGeneration = m.gen
			ord.OrderUntil.Set(deadlineMS)
			ord.FlagBackcap = responding[m.id]
			ord.FlagFinishGuard = finishFlag != nil && finishMember != nil &&
				m.id == finishMember.id && flag.Index == finishFlag.Index
			resultByID[m.id] = ord
		}
	}

	orders := make([]TeamOrder, 0, len(resultByID))
	for _, ord := range resultByID {
		orders = append(orders, ord)
	}
	sort.SliceStable(orders, func(i, j int) bool { return orders[i].ActorID < orders[j].ActorID })
	return orders
}

func baseDamageAlarm(
	home, enemyHome *arena.TankActor,
	prev *TeamCampPlan,
	nowMS int64,
	uncovered bool,
) bool {
	old := prev.BaseWatch
	same := old.Active && old.ID == home.ID && old.Generation == home.Generation
	hp := 0.0
	if home.HP != nil {
		hp, _ = home.HP.Float64()
	}
	var deadlineMS int64
	if same {
		deadlineMS = old.OrderUntil.AtMS
	}
	emergency := uncovered && ActorHPRatio(home) < ActorHPRatio(enemyHome)
	if !emergency {
		deadlineMS = 0
	} else if same && hp < old.HP-1 {
		deadlineMS = nowMS + 8000
	}
	prev.BaseWatch = baseWatchState{
		Active:     true,
		ID:         home.ID,
		Generation: home.Generation,
		HP:         hp,
		OrderUntil: arena.Deadline{AtMS: deadlineMS, Active: deadlineMS > 0},
	}
	return home.Alive && nowMS < deadlineMS
}

// FiringPosition computes a reachable firing cell for actor against a base/turret structure
// matching server/domain/modes/base_mode.py::firing_position.
func FiringPosition(
	a *arena.Arena,
	actor *arena.TankActor,
	target *arena.TankActor,
	nowMS int64,
	reachOverride int,
) (geometry.Point, bool) {
	if a == nil || a.Map == nil || actor == nil || target == nil {
		return geometry.Point{}, false
	}
	nav := NewNavigation(a.Map)
	pos := actor.PositionAt(nowMS)
	src, ok := nav.Nearest(pos)
	if !ok {
		return geometry.Point{}, false
	}
	reach := float64(reachOverride)
	if reach <= 0 {
		reach = float64(actorBaseStat(actor, "nFireRange", 420))
	}
	tpos := ptF(target.Position)
	var exclude []geometry.Rect
	if rect, ok := actorMapRect(target); ok {
		exclude = []geometry.Rect{rect}
	}

	cellSet := make(map[geometry.Point]struct{})
	rings := [2]float64{math.Max(72, reach-36), math.Max(72, reach*0.65)}
	for _, radius := range rings {
		for step := 0; step < 32; step++ {
			angle := float64(step) * (2 * math.Pi) / 32.0
			px := float64(pycompat.Round((tpos.X+math.Cos(angle)*radius-12)/24)*24 + 12)
			py := float64(pycompat.Round((tpos.Y+math.Sin(angle)*radius-12)/24)*24 + 12)
			p := geometry.Point{X: px, Y: py}
			if nav.Clear(p, p) && geometry.Dist(p, tpos) <= reach-12 {
				if _, hit := a.Map.WallContact(p, tpos, 12, exclude, true); !hit {
					cellSet[p] = struct{}{}
				}
			}
		}
	}
	reachable, _ := nav.reachable(src)
	var cells []geometry.Point
	for p := range cellSet {
		ip := geometry.IntPoint{X: int(pycompat.Round(p.X)), Y: int(pycompat.Round(p.Y))}
		if reachable[ip] {
			cells = append(cells, p)
		}
	}
	if len(cells) == 0 {
		cx := float64(pycompat.Round((tpos.X-12)/24)*24 + 12)
		cy := float64(pycompat.Round((tpos.Y-12)/24)*24 + 12)
		steps := int(math.Ceil(reach / 24.0))
		for dx := -steps; dx <= steps; dx++ {
			for dy := -steps; dy <= steps; dy++ {
				p := geometry.Point{X: cx + float64(dx*24), Y: cy + float64(dy*24)}
				if geometry.Dist(p, tpos) <= reach-12 && nav.Clear(p, p) {
					ip := geometry.IntPoint{X: int(pycompat.Round(p.X)), Y: int(pycompat.Round(p.Y))}
					if reachable[ip] {
						if _, hit := a.Map.WallContact(p, tpos, 12, exclude, true); !hit {
							cells = append(cells, p)
						}
					}
				}
			}
		}
	}
	if len(cells) == 0 {
		return geometry.Point{}, false
	}

	var friends []geometry.Point
	for _, other := range a.ActorsInOrder() {
		if other.ID != actor.ID && other.Alive && other.Camp == actor.Camp && !other.IsMapObject {
			friends = append(friends, other.PositionAt(nowMS))
		}
	}
	if geometry.Dist(pos, tpos) <= reach-12 {
		if _, hit := a.Map.WallContact(pos, tpos, 12, exclude, true); !hit {
			clearFriends := true
			for _, fp := range friends {
				if geometry.Dist(pos, fp) < 64 {
					clearFriends = false
					break
				}
			}
			if clearFriends {
				return pos, true
			}
		}
	}

	sort.SliceStable(cells, func(i, j int) bool {
		ci := geometry.Dist(pos, cells[i])
		cj := geometry.Dist(pos, cells[j])
		for _, q := range friends {
			if d := geometry.Dist(cells[i], q); d < 96 {
				ci += (96 - d) * 4
			}
			if d := geometry.Dist(cells[j], q); d < 96 {
				cj += (96 - d) * 4
			}
		}
		if ci != cj {
			return ci < cj
		}
		if cells[i].X != cells[j].X {
			return cells[i].X < cells[j].X
		}
		return cells[i].Y < cells[j].Y
	})
	return cells[0], true
}

func (td *TeamDirector) isStructureLocked(ar *arena.Arena, act *arena.TankActor) bool {
	if act == nil {
		return false
	}
	if td.Base != nil && td.Base.IsTurretLocked(act.ID) {
		return true
	}
	if tb, ok := act.Behavior.(*arena.TurretBehavior); ok {
		return tb.IsLocked(ar)
	}
	if mb, ok := act.Behavior.(*arena.MapObjectBehavior); ok {
		return mb.IsLocked(ar)
	}
	return false
}

func (td *TeamDirector) isUnlockPrereq(enemyHome *arena.TankActor, turretID int) bool {
	if td.Base != nil && enemyHome != nil {
		if bt, ok := td.Base.Turrets[enemyHome.ID]; ok {
			for _, id := range bt.UnlockedBy {
				if id == turretID {
					return true
				}
			}
		}
	}
	return false
}

func (td *TeamDirector) planBase(
	a *arena.Arena,
	camp int,
	bots []teamMember,
	reports []ContactSample,
	prev *TeamCampPlan,
	nowMS int64,
) []TeamOrder {
	homes := make(map[int]*arena.TankActor, 2)
	for _, actor := range a.ActorsInOrder() {
		if isBaseActor(actor) {
			homes[actor.Camp] = actor
		}
	}
	home := homes[camp]
	enemyHome := homes[3-camp]
	if home == nil || enemyHome == nil {
		return nil
	}
	homePos := ptF(home.Position)
	enemyHomePos := ptF(enemyHome.Position)

	var threats []ContactSample
	for _, s := range reports {
		if !s.Structure && !s.Barrier && geometry.Dist(s.Pos, homePos) < 660 {
			threats = append(threats, s)
		}
	}
	available := append([]teamMember(nil), bots...)
	var orders []TeamOrder
	var defendReserved []geometry.Point

	damaged := baseDamageAlarm(home, enemyHome, prev, nowMS, len(threats) == 0)
	if len(threats) > 0 || damaged {
		critical := ActorHPRatio(home) < 0.4
		if !critical {
			for _, s := range threats {
				if geometry.Dist(s.Pos, homePos) < 360 {
					critical = true
					break
				}
			}
		}
		count := minInt(3, len(threats)+1)
		if critical {
			count = len(threats) + 1
		}
		if damaged {
			minDef := 2
			if critical {
				minDef = 3
			}
			count = maxInt(count, minDef)
		}
		count = minInt(len(available), count)
		defenders := pickSquad(&available, count, homePos, "base:defend", prev, nowMS, true)
		approach := enemyHomePos
		if len(threats) > 0 {
			best := threats[0]
			bestD := geometry.Dist(best.Pos, homePos)
			for _, s := range threats[1:] {
				d := geometry.Dist(s.Pos, homePos)
				if d < bestD || (d == bestD && (s.HP < best.HP || (s.HP == best.HP && s.ID < best.ID))) {
					bestD = d
					best = s
				}
			}
			approach = best.Pos
		}
		facingX, facingY := unitVec(homePos, approach)
		for i, m := range defenders {
			fwd := 150.0
			if m.role == RoleFrontline {
				fwd = 250
			}
			wanted := offsetPoint(homePos, facingX, facingY, fwd, (float64(i)-float64(len(defenders)-1)/2.0)*96.0)
			goal := clampGoalForOrder(a, m, wanted, defendReserved)
			defendReserved = append(defendReserved, goal)
			orders = append(orders, TeamOrder{
				ActorID:      m.id,
				Task:         "base_defend",
				Goal:         goal,
				Role:         m.role,
				Group:        "base:defend",
				Stance:       "defend",
				TargetRadius: 720,
				HasObjCenter: true,
				ObjCenter:    homePos,
				Rationale:    "Respond to observed home threats or public home damage; acquire targets through normal sightings.",
			})
		}
	}

	var structures []*arena.TankActor
	for _, actor := range a.ActorsInOrder() {
		if actor.Camp == 3-camp && actor.Alive && (isBaseActor(actor) || isMapTurretActor(actor)) && !td.isStructureLocked(a, actor) {
			structures = append(structures, actor)
		}
	}
	centerRef := centroidMembers(bots)
	if len(available) > 0 {
		centerRef = centroidMembers(available)
	}
	sort.SliceStable(structures, func(i, j int) bool {
		si, sj := structures[i], structures[j]
		ri := 2
		if isBaseActor(si) {
			ri = 0
		} else if td.isUnlockPrereq(enemyHome, si.ID) {
			ri = 1
		}
		rj := 2
		if isBaseActor(sj) {
			rj = 0
		} else if td.isUnlockPrereq(enemyHome, sj.ID) {
			rj = 1
		}
		if ri != rj {
			return ri < rj
		}
		di := geometry.Dist(centerRef, ptF(si.Position))
		dj := geometry.Dist(centerRef, ptF(sj.Position))
		if di != dj {
			return di < dj
		}
		return si.ID < sj.ID
	})
	if len(structures) == 0 {
		structures = []*arena.TankActor{enemyHome}
	}
	target := structures[0]
	if len(available) > 0 {
		leader := available[0]
		for _, m := range available[1:] {
			lf := m.role == RoleFrontline
			af := leader.role == RoleFrontline
			if lf != af {
				if lf {
					leader = m
				}
				continue
			}
			if m.hp > leader.hp || (m.hp == leader.hp && m.id < leader.id) {
				leader = m
			}
		}
		for _, st := range structures {
			if _, ok := FiringPosition(a, leader.actor, st, nowMS, 0); ok {
				target = st
				break
			}
		}
	}

	var pushReserved []geometry.Point
	tpos := ptF(target.Position)
	for _, m := range available {
		pt, ok := FiringPosition(a, m.actor, target, nowMS, 0)
		task := "clear_path"
		wanted := tpos
		if ok {
			task = "base_push"
			wanted = pt
		}
		goal := clampGoalForOrder(a, m, wanted, pushReserved)
		pushReserved = append(pushReserved, goal)
		orders = append(orders, TeamOrder{
			ActorID:      m.id,
			Task:         task,
			Goal:         goal,
			Role:         m.role,
			Group:        "base:push",
			Stance:       "engage",
			TargetRadius: 600,
			HasObjCenter: true,
			ObjCenter:    tpos,
			SiegeTarget:  target.ID,
			Rationale:    "Push exposed home, then unlocking tower; preserve native siege/firing rules.",
		})
	}
	sort.SliceStable(orders, func(i, j int) bool { return orders[i].ActorID < orders[j].ActorID })
	return orders
}

// ResolveOrder resolves a base-mode TeamOrder against actor-local native FiringPosition
// (bot_teamwork.py::resolve_order).
func (td *TeamDirector) ResolveOrder(
	a *arena.Arena,
	actor *arena.TankActor,
	order TeamOrder,
	nowMS int64,
) TeamOrder {
	if a == nil || actor == nil || !baseMaps[a.MapID] || actor.Human || actor.IsNPC || actor.IsSummon {
		return order
	}
	if order.Task == "base_defend" {
		order.SiegeTarget = 0
		order.HoldRadius = 0
		return order
	}
	if order.Task != "base_push" && order.Task != "clear_path" {
		return order
	}
	pos := actor.PositionAt(nowMS)
	var structures []*arena.TankActor
	var home *arena.TankActor
	for _, other := range a.ActorsInOrder() {
		if other.Camp != 3-actor.Camp {
			continue
		}
		if isBaseActor(other) {
			home = other
		}
		if (isBaseActor(other) || isMapTurretActor(other)) && other.Alive && !td.isStructureLocked(a, other) {
			structures = append(structures, other)
		}
	}
	chosen := order.SiegeTarget
	sort.SliceStable(structures, func(i, j int) bool {
		si, sj := structures[i], structures[j]
		if (si.ID != chosen) != (sj.ID != chosen) {
			return si.ID == chosen
		}
		ri := 2
		if isBaseActor(si) {
			ri = 0
		} else if td.isUnlockPrereq(home, si.ID) {
			ri = 1
		}
		rj := 2
		if isBaseActor(sj) {
			rj = 0
		} else if td.isUnlockPrereq(home, sj.ID) {
			rj = 1
		}
		if ri != rj {
			return ri < rj
		}
		di := geometry.Dist(pos, ptF(si.Position))
		dj := geometry.Dist(pos, ptF(sj.Position))
		if di != dj {
			return di < dj
		}
		return si.ID < sj.ID
	})
	order.HoldRadius = 0
	order.SiegeTarget = 0
	for _, st := range structures {
		if pt, ok := FiringPosition(a, actor, st, nowMS, 0); ok {
			order.Task = "base_push"
			order.Goal = pt
			order.Stance = "engage"
			order.SiegeTarget = st.ID
			order.HasObjCenter = true
			order.ObjCenter = ptF(st.Position)
			return order
		}
	}
	target := home
	if len(structures) > 0 {
		target = structures[0]
	}
	if target != nil {
		order.Task = "clear_path"
		order.Goal = ptF(target.Position)
		order.Stance = "engage"
		order.HasObjCenter = true
		order.ObjCenter = ptF(target.Position)
	}
	return order
}

func (td *TeamDirector) resolveCarts(a *arena.Arena) map[int]*modes.BombCartState {
	out := make(map[int]*modes.BombCartState, 2)
	if td.Escort != nil && len(td.Escort.Carts) > 0 {
		for _, c := range td.Escort.Carts {
			if c != nil {
				out[c.Camp] = c
			}
		}
		return out
	}
	if a != nil && a.Map != nil {
		for _, bc := range a.Map.Data.BombCarts {
			out[bc.Camp] = modes.NewBombCart(bc.Camp, bc.Camp, bc.Position, bc.Route)
		}
	}
	return out
}

func cartInterceptCenter(
	a *arena.Arena,
	cart *modes.BombCartState,
	member teamMember,
	nowMS int64,
) (geometry.Point, *geometry.Point) {
	center := ptF(cart.PositionAt(nowMS))
	speed := float64(cart.CartSpeed)
	if !cart.Alive || speed <= 0 || member.recovering || geometry.Dist(member.pos, center) <= 400 {
		return center, nil
	}
	ownSpeed := 140.0
	if member.actor != nil {
		if sp := member.actor.Speed(a, nowMS); sp > 1 {
			ownSpeed = sp
		} else if sp := float64(actorBaseStat(member.actor, "iSpeed", 140)); sp > 1 {
			ownSpeed = sp
		}
	}
	future := func(seconds float64) (geometry.Point, geometry.Point) {
		remaining := speed * seconds
		pt := center
		idx := cart.RouteIndex
		if idx < 0 {
			idx = 0
		}
		for i := idx; i < len(cart.Route); i++ {
			ep := ptF(cart.Route[i])
			length := geometry.Dist(pt, ep)
			if length >= remaining && length > 0 {
				ratio := remaining / length
				return geometry.Point{
					X: pt.X + (ep.X-pt.X)*ratio,
					Y: pt.Y + (ep.Y-pt.Y)*ratio,
				}, ep
			}
			remaining -= length
			pt = ep
		}
		return pt, pt
	}
	seconds := math.Min(10.0, geometry.Dist(member.pos, center)/ownSpeed)
	for i := 0; i < 3; i++ {
		pt, _ := future(seconds)
		seconds = math.Min(10.0, geometry.Dist(member.pos, pt)/ownSpeed)
	}
	pt, ep := future(seconds)
	return pt, &ep
}

func routeOrder(
	a *arena.Arena,
	cart *modes.BombCartState,
	member teamMember,
	slot, count int,
	pushing bool,
	isBombCart bool,
	group, task string,
	reserved *[]geometry.Point,
	nowMS int64,
) TeamOrder {
	center := ptF(cart.Spawn)
	if cart.Alive {
		center = ptF(cart.PositionAt(nowMS))
	}
	end := center
	if len(cart.Route) > 0 {
		idx := cart.RouteIndex
		if idx >= len(cart.Route) {
			idx = len(cart.Route) - 1
		}
		if idx < 0 {
			idx = 0
		}
		end = ptF(cart.Route[idx])
	}
	cartCenter := center
	if !pushing && isBombCart && cart.Alive {
		ic, nextPt := cartInterceptCenter(a, cart, member, nowMS)
		center = ic
		if nextPt != nil {
			end = *nextPt
		}
	}
	fx, fy := unitVec(center, end)
	side := (float64(slot) - float64(count-1)/2.0) * 72.0
	fwd := 96.0
	if pushing {
		fwd = 48.0
	}
	wanted := offsetPoint(center, fx, fy, fwd, side)
	holdRad := 240.0
	targetRad := 400.0
	if isBombCart {
		holdRad = 200.0
		targetRad = 360.0
	}
	stance := "defend"
	if pushing {
		stance = "hold"
	}
	goal := clampGoalForOrder(a, member, wanted, *reserved)
	*reserved = append(*reserved, goal)
	return TeamOrder{
		ActorID:        member.id,
		Task:           task,
		Goal:           goal,
		Role:           member.role,
		Group:          group,
		Stance:         stance,
		TargetRadius:   targetRad,
		HasObjCenter:   true,
		ObjCenter:      center,
		HoldRadius:     holdRad,
		RouteIntercept: center != cartCenter,
		CartCenter:     cartCenter,
		Rationale:      "Keep contributing bodies in the native circle; fight escorts before chasing.",
	}
}

func escortContinuity(
	cart *modes.BombCartState,
	bots []teamMember,
	oldOrders map[int]TeamOrder,
	nowMS int64,
	urgent bool,
) map[int]int64 {
	held := make(map[int]int64)
	if !cart.Alive || urgent {
		return held
	}
	center := ptF(cart.PositionAt(nowMS))
	for _, m := range bots {
		old, hasOld := oldOrders[m.id]
		if !hasOld || m.eligible || m.hp < 0.6 || m.recovering || geometry.Dist(m.pos, center) > 200 ||
			old.Group != "bomb:escort" || old.CartGeneration != 1 || old.MemberGeneration != m.gen {
			continue
		}
		var deadlineMS int64
		if old.EscortContinuity {
			if nowMS >= old.OrderUntil.AtMS {
				continue
			}
			deadlineMS = old.OrderUntil.AtMS
		} else if old.EscortEligible {
			deadlineMS = nowMS + 6000
		} else {
			continue
		}
		held[m.id] = deadlineMS
	}
	return held
}

func (td *TeamDirector) planEscort(
	a *arena.Arena,
	camp int,
	members []teamMember,
	bots []teamMember,
	reports []ContactSample,
	prev *TeamCampPlan,
	nowMS int64,
) []TeamOrder {
	carts := td.resolveCarts(a)
	own := carts[camp]
	enemy := carts[3-camp]
	if own == nil || enemy == nil {
		return nil
	}
	ownPos := ptF(own.Spawn)
	if own.Alive {
		ownPos = ptF(own.PositionAt(nowMS))
	}
	enemyPos := ptF(enemy.Spawn)
	if enemy.Alive {
		enemyPos = ptF(enemy.PositionAt(nowMS))
	}
	var enemies []ContactSample
	for _, s := range reports {
		if !s.Objective && !s.Robo && !s.Barrier {
			enemies = append(enemies, s)
		}
	}
	pressure := 0
	guards := 0
	for _, s := range enemies {
		if captureBody(s) && geometry.Dist(s.Pos, ownPos) <= 300 {
			pressure++
		}
		if captureBody(s) && geometry.Dist(s.Pos, enemyPos) <= 280 {
			guards++
		}
	}
	ownProgress := own.Progress(nowMS)
	enemyProgress := enemy.Progress(nowMS)
	actual := len(uncontrolledOn(members, ownPos, 200))
	count := maxInt(1, maxInt(3-actual, pressure+1-actual))
	urgent := enemyProgress > ownProgress+0.15 || enemyProgress > 0.8
	if urgent {
		count = maxInt(1, minInt(count, len(bots)-maxInt(2, guards)))
	}
	if ownProgress > 0.87 {
		count = maxInt(count, len(bots)-1)
	}
	majority := count
	if pressure >= 3 {
		majority = maxInt(count, minInt(len(bots), pressure+1-actual))
		count = len(bots)
	}
	if !enemy.Alive {
		count = len(bots)
	}
	if !own.Alive {
		count = 0
	}

	oldOrders := make(map[int]TeamOrder, len(prev.Orders))
	for _, o := range prev.Orders {
		oldOrders[o.ActorID] = o
	}
	continuity := escortContinuity(own, bots, oldOrders, nowMS, urgent)
	var retained, available []teamMember
	for _, m := range bots {
		if _, ok := continuity[m.id]; ok {
			retained = append(retained, m)
		} else {
			available = append(available, m)
		}
	}
	var interceptor *teamMember
	if pressure >= 3 && own.Alive && enemy.Alive {
		var local []teamMember
		eligibleAvail := 0
		for _, m := range available {
			if m.eligible && !m.recovering {
				eligibleAvail++
				if geometry.Dist(m.pos, enemyPos) <= 200 && oldOrders[m.id].Group == "bomb:intercept" {
					local = append(local, m)
				}
			}
		}
		if len(local) > 0 && eligibleAvail > majority {
			sort.SliceStable(local, func(i, j int) bool {
				di := geometry.Dist(local[i].pos, enemyPos)
				dj := geometry.Dist(local[j].pos, enemyPos)
				if di != dj {
					return di < dj
				}
				return local[i].id < local[j].id
			})
			chosen := local[0]
			interceptor = &chosen
			rest := available[:0]
			for _, m := range available {
				if m.id != chosen.id {
					rest = append(rest, m)
				}
			}
			available = rest
			count = majority
		}
	}

	escorts := append(retained, pickSquad(&available, minInt(len(available), count), ownPos, "bomb:escort", prev, nowMS, true)...)
	if interceptor != nil {
		available = append(available, *interceptor)
	}
	sort.SliceStable(escorts, func(i, j int) bool { return escorts[i].id < escorts[j].id })
	sort.SliceStable(available, func(i, j int) bool { return available[i].id < available[j].id })

	orders := make([]TeamOrder, 0, len(bots))
	var escortReserved []geometry.Point
	escortIdxByID := make(map[int]int, len(escorts))
	for i, m := range escorts {
		ord := routeOrder(a, own, m, i, len(escorts), true, true, "bomb:escort", "bomb_escort", &escortReserved, nowMS)
		ord.CartGeneration = 1
		ord.MemberGeneration = m.gen
		ord.EscortEligible = m.eligible
		if dl, ok := continuity[m.id]; ok {
			ord.EscortContinuity = true
			ord.OrderUntil.Set(dl)
		}
		escortIdxByID[m.id] = len(orders)
		orders = append(orders, ord)
	}
	var interceptReserved []geometry.Point
	for i, m := range available {
		ord := routeOrder(a, enemy, m, i, len(available), false, true, "bomb:intercept", "bomb_intercept", &interceptReserved, nowMS)
		orders = append(orders, ord)
	}
	if own.Alive && ownProgress > 0.87 {
		onCount := 0
		for _, s := range enemies {
			if captureBody(s) && geometry.Dist(s.Pos, ownPos) <= 200 {
				onCount++
			}
		}
		need := maxInt(0, onCount+1-actual)
		herderSet := make(map[int]bool, len(own.Herders))
		for _, hid := range own.Herders {
			herderSet[hid] = true
		}
		var contributors []teamMember
		for _, m := range escorts {
			if m.eligible && m.hp >= 0.40 && !m.recovering && geometry.Dist(m.pos, ownPos) <= 200 {
				contributors = append(contributors, m)
			}
		}
		sort.SliceStable(contributors, func(i, j int) bool {
			hi, hj := herderSet[contributors[i].id], herderSet[contributors[j].id]
			if hi != hj {
				return hi
			}
			di, dj := geometry.Dist(contributors[i].pos, ownPos), geometry.Dist(contributors[j].pos, ownPos)
			if di != dj {
				return di < dj
			}
			if contributors[i].hp != contributors[j].hp {
				return contributors[i].hp > contributors[j].hp
			}
			return contributors[i].id < contributors[j].id
		})
		if need > len(contributors) {
			need = len(contributors)
		}
		for _, m := range contributors[:need] {
			if idx, ok := escortIdxByID[m.id]; ok {
				orders[idx].FinalPush = true
			}
		}
	}
	sort.SliceStable(orders, func(i, j int) bool { return orders[i].ActorID < orders[j].ActorID })
	return orders
}

func (td *TeamDirector) planCow(
	a *arena.Arena,
	camp int,
	members []teamMember,
	bots []teamMember,
	reports []ContactSample,
	prev *TeamCampPlan,
	nowMS int64,
) []TeamOrder {
	if td.Cow == nil {
		return td.planPK(a, camp, bots, reports, prev, nowMS)
	}
	cows := make(map[int]*modes.CowObjective, 2)
	for _, c := range td.Cow.Cows {
		if c != nil && len(c.Route) > 0 {
			cows[c.Camp] = c
		}
	}
	own := cows[camp]
	enemy := cows[3-camp]
	if own == nil || enemy == nil {
		return nil
	}
	offense := ptF(enemy.Spawn)
	if enemy.Alive {
		offense = ptF(enemy.Position)
	}
	defense := ptF(own.Spawn)
	if own.Alive {
		defense = ptF(own.Position)
	}
	threats := 0
	for _, s := range reports {
		if !s.Objective && !s.Robo && !s.Barrier && geometry.Dist(s.Pos, defense) <= 400 {
			threats++
		}
	}
	stealing := own.Alive && (own.Moving || threats > 0)
	available := append([]teamMember(nil), bots...)
	actual := len(uncontrolledOn(members, offense, 240))
	count := maxInt(1, 2-actual)
	if !stealing {
		count = maxInt(count, len(bots)-1)
	}
	if !enemy.Alive {
		count = 0
	}
	escorts := pickSquad(&available, minInt(len(bots), count), offense, "cow:escort", prev, nowMS, true)

	toCart := func(c *modes.CowObjective) *modes.BombCartState {
		return &modes.BombCartState{
			ID:         c.ID,
			Camp:       c.Camp,
			Position:   c.Position,
			Spawn:      c.Spawn,
			Alive:      c.Alive,
			Route:      c.Route,
			RouteIndex: c.RouteIndex,
		}
	}
	ownCart := toCart(own)
	enemyCart := toCart(enemy)

	orders := make([]TeamOrder, 0, len(bots))
	var escortReserved []geometry.Point
	for i, m := range escorts {
		orders = append(orders, routeOrder(a, enemyCart, m, i, len(escorts), true, false, "cow:escort", "escort", &escortReserved, nowMS))
	}
	if stealing || !enemy.Alive {
		var defReserved []geometry.Point
		for i, m := range available {
			orders = append(orders, routeOrder(a, ownCart, m, i, len(available), false, false, "cow:defend", "defend", &defReserved, nowMS))
		}
	} else if len(available) > 0 {
		for i, m := range available {
			orders = append(orders, routeOrder(a, enemyCart, m, len(escorts)+i, len(bots), true, false, "cow:escort", "escort", &escortReserved, nowMS))
		}
	}
	sort.SliceStable(orders, func(i, j int) bool { return orders[i].ActorID < orders[j].ActorID })
	return orders
}

func (td *TeamDirector) planPK(
	a *arena.Arena,
	camp int,
	bots []teamMember,
	reports []ContactSample,
	prev *TeamCampPlan,
	nowMS int64,
) []TeamOrder {
	var orders []TeamOrder
	available := append([]teamMember(nil), bots...)
	var enemies []ContactSample
	for _, s := range reports {
		if !s.Objective && !s.Robo && !s.Barrier {
			enemies = append(enemies, s)
		}
	}
	core := formationCore(bots)
	teamCenter := centroidMembers(core)

	// Feed a small objective squad only when no nearby tank fight needs it.
	nearbyFight := false
	for _, e := range enemies {
		if geometry.Dist(e.Pos, teamCenter) < 700 {
			nearbyFight = true
			break
		}
	}

	if !nearbyFight && (a.MapID == 1 || a.MapID == 18 || a.MapID == 21) {
		var objTask string
		var objPoint geometry.Point
		var hasObj bool

		switch a.MapID {
		case 18:
			for _, actor := range a.ActorsInOrder() {
				if actor.Stats != nil && actor.Stats["totem"] == "1" && actor.Camp == 3-camp && actor.Alive {
					objTask = "totem"
					objPoint = ptF(actor.Spawn)
					hasObj = true
					break
				}
			}
		case 21:
			var ownET, enemyET *arena.TankActor
			for _, actor := range a.ActorsInOrder() {
				if actor.Stats != nil && actor.Stats["energy_tower"] == "1" {
					if actor.Camp == camp {
						ownET = actor
					} else {
						enemyET = actor
					}
				}
			}
			if ownET != nil && ownET.Alive && len(bots) > 0 && !bots[0].actor.HasBuff(10001321, nowMS) {
				ready := true
				if beh, ok := ownET.Behavior.(*modes.EnergyTowerBehavior); ok && beh.State != nil {
					if nowMS < beh.State.EnergyReadyAt.AtMS {
						ready = false
					}
				}
				if ready {
					objTask = "totem"
					objPoint = ptF(ownET.Spawn)
					hasObj = true
				}
			}
			if !hasObj && enemyET != nil && enemyET.Alive {
				objTask = "totem"
				objPoint = ptF(enemyET.Spawn)
				hasObj = true
			}
		case 1:
			if td.MayaQuest != nil && td.MayaQuest.Announced && !td.MayaQuest.Finished {
				hunting := td.MayaQuest.HunterCamp == camp
				targetCamp := camp
				if hunting {
					targetCamp = 3 - camp
				}
				var chief *arena.TankActor
				for _, actor := range a.ActorsInOrder() {
					if actor.Stats != nil && actor.Stats["chieftain"] == "1" && actor.Camp == targetCamp {
						chief = actor
						break
					}
				}
				if chief != nil {
					var seenChief *ContactSample
					for i := range reports {
						if reports[i].ID == chief.ID {
							seenChief = &reports[i]
							break
						}
					}
					var pt geometry.Point
					if hunting {
						if seenChief != nil {
							pt = seenChief.Pos
						} else {
							pt = ptF(chief.Spawn)
						}
					} else {
						pt = chief.PositionAt(nowMS)
					}
					objTask = "maya_quest"
					objPoint = pt
					hasObj = true
				}
			}
		}

		if hasObj && len(available) > 0 {
			count := 1
			if len(bots) >= 4 {
				count = 2
			}
			squad := pickSquad(&available, count, objPoint, "pk:objective", prev, nowMS, false)
			facingX, facingY := unitVec(objPoint, ptF(a.Map.Spawn(3-camp, 0, false)))
			for i, m := range squad {
				point := offsetPoint(objPoint, facingX, facingY, -120, (float64(i)-float64(len(squad)-1)/2.0)*96)
				orders = append(orders, TeamOrder{
					ActorID:      m.id,
					Task:         objTask,
					Goal:         point,
					Role:         m.role,
					Group:        "pk:objective",
					TargetRadius: 600,
					HasObjCenter: true,
					ObjCenter:    objPoint,
					Rationale:    "Secure a public scoring/buff objective with a small squad.",
				})
			}
		}
	}

	if len(available) == 0 {
		sort.SliceStable(orders, func(i, j int) bool { return orders[i].ActorID < orders[j].ActorID })
		return orders
	}

	core = formationCore(available)
	teamCenter = centroidMembers(core)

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
	for _, m := range available {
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
	separated := len(available) > 1 && maxSpread > 540 && !lowNear
	if separated && len(near) == 0 {
		anchor := available[0]
		bestDistSum := math.Inf(1)
		for _, m := range available {
			sum := 0.0
			for _, n := range available {
				sum += geometry.Dist(m.pos, n.pos)
			}
			better := sum < bestDistSum
			if sum == bestDistSum {
				if (m.role == RoleFrontline) != (anchor.role == RoleFrontline) {
					better = m.role == RoleFrontline
				} else {
					better = m.id < anchor.id
				}
			}
			if better {
				bestDistSum = sum
				anchor = m
			}
		}
		center = offsetPoint(anchor.pos, fx, fy, 72, 0)
	}

	ordered := append([]teamMember(nil), available...)
	sort.SliceStable(ordered, func(i, j int) bool {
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

	reserved := make([]geometry.Point, 0, len(ordered))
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
		goal := clampGoalForOrder(a, m, pt, reserved)
		reserved = append(reserved, goal)
		orders = append(orders, TeamOrder{
			ActorID:      m.id,
			Task:         task,
			Goal:         goal,
			Role:         m.role,
			Group:        "pk:team",
			Stance:       stance,
			TargetRadius: 720,
			Rationale:    "Fight as a squad, reserve room for frontline/support, rejoin rather than feed alone.",
		})
	}
	sort.SliceStable(orders, func(i, j int) bool { return orders[i].ActorID < orders[j].ActorID })
	return orders
}

func survivalForwardForRole(r TeamRole) float64 {
	switch r {
	case RoleFrontline:
		return 105
	case RoleFighter:
		return 35
	case RoleSkirmisher:
		return 60
	case RoleSupport:
		return -100
	case RoleArtillery:
		return -120
	default:
		return 35
	}
}

func (td *TeamDirector) planSurvival(
	a *arena.Arena,
	camp int,
	bots []teamMember,
	reports []ContactSample,
) []TeamOrder {
	center := geometry.Point{X: 1092, Y: 852}
	if a.MapID == 40 {
		center = geometry.Point{X: 1092, Y: 840}
	}
	towards := ptF(a.Map.Spawn(3-camp, 0, false))
	bestDist := math.Inf(1)
	bestID := 0
	foundEnemy := false
	for _, s := range reports {
		if s.Objective || s.Robo || s.Barrier {
			continue
		}
		d := geometry.Dist(s.Pos, center)
		if !foundEnemy || d < bestDist || (d == bestDist && s.ID < bestID) {
			foundEnemy = true
			bestDist = d
			bestID = s.ID
			towards = s.Pos
		}
	}
	fx, fy := unitVec(center, towards)
	var alive [3]int
	for _, actor := range a.ActorsInOrder() {
		if actor.Alive && !actor.IsNPC && !actor.IsSummon && (actor.Camp == 1 || actor.Camp == 2) {
			alive[actor.Camp]++
		}
	}
	conservative := alive[camp] < alive[3-camp]
	warned := td.CollapseWarned || td.CollapseStarted
	stance := "hold"
	if conservative {
		stance = "regroup"
	}
	task := "skirmish"
	radius := 720.0
	holdRadius := 310.0
	if warned {
		task = "survive"
		radius = 450.0
		holdRadius = 250.0
	}

	ordered := append([]teamMember(nil), bots...)
	sort.SliceStable(ordered, func(i, j int) bool {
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
	reserved := make([]geometry.Point, 0, len(ordered))
	for i, m := range ordered {
		fwd := survivalForwardForRole(m.role)
		if conservative {
			fwd -= 45
		}
		lateral := (float64(i) - float64(len(ordered)-1)/2.0) * 70.0
		pt := offsetPoint(center, fx, fy, fwd, lateral)
		goal := clampGoalForOrder(a, m, pt, reserved)
		reserved = append(reserved, goal)
		orders = append(orders, TeamOrder{
			ActorID:      m.id,
			Task:         task,
			Goal:         goal,
			Role:         m.role,
			Group:        "survive:team",
			Stance:       stance,
			TargetRadius: radius,
			HasObjCenter: true,
			ObjCenter:    center,
			HoldRadius:   holdRadius,
		})
	}
	sort.SliceStable(orders, func(i, j int) bool { return orders[i].ActorID < orders[j].ActorID })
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
	friends := make(map[int]teamMember, len(members))
	for _, m := range members {
		friends[m.id] = m
	}
	oldFocusByActor := make(map[int]TeamOrder, len(oldOrders))
	for _, oo := range oldOrders {
		oldFocusByActor[oo.ActorID] = oo
	}

	groupOrderIndices := make(map[string][]int)
	var groupNames []string
	for i, o := range orders {
		if _, seen := groupOrderIndices[o.Group]; !seen {
			groupNames = append(groupNames, o.Group)
		}
		groupOrderIndices[o.Group] = append(groupOrderIndices[o.Group], i)
	}
	sort.Strings(groupNames)

	for _, group := range groupNames {
		idxs := groupOrderIndices[group]
		var squad []teamMember
		var ready []teamMember
		siegeIDs := make(map[int]bool)
		for _, idx := range idxs {
			o := orders[idx]
			if o.SiegeTarget != 0 {
				siegeIDs[o.SiegeTarget] = true
			}
			if f, ok := friends[o.ActorID]; ok {
				squad = append(squad, f)
				if !f.recovering {
					ready = append(ready, f)
				}
			}
		}
		if len(ready) == 0 {
			ready = squad
		}
		center := centroidMembers(ready)

		var candidates []*ContactSample
		for i := range tankReports {
			c := &tankReports[i]
			for _, idx := range idxs {
				if geometry.Dist(c.Pos, orders[idx].Goal) <= orders[idx].TargetRadius {
					candidates = append(candidates, c)
					break
				}
			}
		}
		if len(candidates) == 0 {
			for i := range reports {
				r := &reports[i]
				if siegeIDs[r.ID] || (r.BombCart && group == "bomb:intercept") || (r.Robo && geometry.Dist(r.Pos, center) < 500) {
					candidates = append(candidates, r)
				}
			}
		}
		if len(candidates) == 0 {
			continue
		}

		var best *ContactSample
		bestScore := math.Inf(1)
		for _, c := range candidates {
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
			for _, idx := range idxs {
				o := orders[idx]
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
			continue
		}
		for _, idx := range idxs {
			if geometry.Dist(best.Pos, orders[idx].Goal) > orders[idx].TargetRadius {
				continue
			}
			orders[idx].HasFocus = true
			orders[idx].FocusID = best.ID
			orders[idx].FocusGeneration = best.Generation
			orders[idx].FocusObservedAt = best.ObservedAt
		}
	}
	_ = a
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

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
