package bots

import (
	"container/heap"
	"math"
	"sort"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var dirs8 = [8]geometry.IntPoint{
	{X: -1, Y: -1},
	{X: 0, Y: -1},
	{X: 1, Y: -1},
	{X: 1, Y: 0},
	{X: 1, Y: 1},
	{X: 0, Y: 1},
	{X: -1, Y: 1},
	{X: -1, Y: 0},
}

// AllyBlocked reports whether step lies closer than AllyClearRadius to a living ally.
func AllyBlocked(step geometry.Point, allies []geometry.Point) bool {
	for _, ap := range allies {
		if geometry.Dist(step, ap) < AllyClearRadius {
			return true
		}
	}
	return false
}

// AllyBlockedEdge matches bot_pro_navigation._ally_blocked: blocks steps that move closer to an already-close ally.
func AllyBlockedEdge(start, point geometry.Point, blockers []geometry.Point) bool {
	for _, b := range blockers {
		d := geometry.Dist(point, b)
		if d < AllyClearRadius && d < geometry.Dist(start, b)-1 {
			return true
		}
	}
	return false
}

// WalkStep checks if one step from pos to step is unobstructed by terrain and water walls.
func WalkStep(bm *geometry.BattleMap, pos, step geometry.Point, water []geometry.Rect) bool {
	if bm == nil {
		return false
	}
	return bm.CanWalkStep(pos, step, water)
}

func walkEndMatches(bm *geometry.BattleMap, start, dest geometry.Point, water []geometry.Rect) bool {
	if bm == nil {
		return false
	}
	end := bm.WalkEnd(start, dest, water)
	return float64(end.X) == dest.X && float64(end.Y) == dest.Y
}

// NativeEscape finds an immediate walkable escape position when pinned by terrain, water, or allies.
func NativeEscape(
	a *arena.Arena,
	actor *arena.TankActor,
	goal geometry.Point,
	friends []geometry.Point,
	water []geometry.Rect,
	nowMS int64,
) (geometry.IntPoint, bool) {
	if a == nil || a.Map == nil || actor == nil {
		return geometry.IntPoint{}, false
	}
	pos := actor.PositionAt(nowMS)
	if pt, ok := a.Map.RecoverWalkPosition(pos, water, friends); ok {
		return pt, true
	}
	type cand struct {
		goalDist float64
		idx      int
		pt       geometry.IntPoint
	}
	var cands []cand
	radii := [3]float64{24, 48, 72}
	for rIdx, radius := range radii {
		for dIdx, d := range dirs8 {
			norm := math.Max(1.0, math.Hypot(float64(d.X), float64(d.Y)))
			dest := geometry.IntPoint{
				X: int(pycompat.Round(pos.X + float64(d.X)*radius/norm)),
				Y: int(pycompat.Round(pos.Y + float64(d.Y)*radius/norm)),
			}
			end := a.Map.WalkEnd(pos, ptF(dest), water)
			if end != dest {
				continue
			}
			if AllyBlocked(ptF(end), friends) {
				continue
			}
			cands = append(cands, cand{
				goalDist: geometry.Dist(ptF(end), goal),
				idx:      rIdx*8 + dIdx,
				pt:       end,
			})
		}
	}
	if len(cands) == 0 {
		return geometry.IntPoint{}, false
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].goalDist != cands[j].goalDist {
			return cands[i].goalDist < cands[j].goalDist
		}
		return cands[i].idx < cands[j].idx
	})
	return cands[0].pt, true
}

func proNativeEscape(nav *Navigation, start, goal geometry.Point, threats, blockers []geometry.Point) []geometry.Point {
	type opt struct {
		score float64
		index int
		pt    geometry.Point
	}
	var options []opt
	for idx, d := range dirs8 {
		pt := geometry.Point{
			X: start.X + float64(d.X*GridStep),
			Y: start.Y + float64(d.Y*GridStep),
		}
		if !walkEndMatches(nav.bm, start, pt, nil) {
			continue
		}
		if _, ok := nav.Nearest(pt); !ok {
			continue
		}
		blocked := false
		for _, b := range blockers {
			if geometry.Dist(pt, b) < math.Min(AllyClearRadius, geometry.Dist(start, b)) {
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		danger := 0.0
		for _, tp := range threats {
			if dd := geometry.Dist(pt, tp); dd < 360.0 {
				danger += 1.0 - dd/360.0
			}
		}
		options = append(options, opt{
			score: geometry.Dist(pt, goal) + danger*48.0,
			index: idx,
			pt:    pt,
		})
	}
	if len(options) == 0 {
		return nil
	}
	best := options[0]
	for _, o := range options[1:] {
		if o.score < best.score || (o.score == best.score && o.index < best.index) {
			best = o
		}
	}
	onward := ProPathPoints(nav, best.pt, goal, threats, blockers)
	res := make([]geometry.Point, 0, 2+len(onward))
	res = append(res, start, best.pt)
	res = append(res, onward...)
	return res
}

func proWalkStep(nav *Navigation, start geometry.Point, route []geometry.Point) (geometry.Point, bool) {
	idx := 0
	for idx < len(route) && geometry.Dist(start, route[idx]) < 18.0 {
		idx++
	}
	remaining := route[idx:]
	if len(remaining) == 0 {
		return geometry.Point{}, false
	}
	type choice struct {
		score float64
		dir   int
		pt    geometry.Point
	}
	limit := len(remaining)
	if limit > 2 {
		limit = 2
	}
	for i := 0; i < limit; i++ {
		if i > 0 && geometry.Dist(start, remaining[0]) >= 24.0 {
			break
		}
		wp := remaining[i]
		distance := geometry.Dist(start, wp)
		var choices [8]choice
		for dIdx, d := range dirs8 {
			pt := geometry.Point{
				X: start.X + float64(d.X*GridStep),
				Y: start.Y + float64(d.Y*GridStep),
			}
			choices[dIdx] = choice{
				score: geometry.Dist(pt, wp),
				dir:   dIdx,
				pt:    pt,
			}
		}
		sort.SliceStable(choices[:], func(a, b int) bool {
			if choices[a].score != choices[b].score {
				return choices[a].score < choices[b].score
			}
			return choices[a].dir < choices[b].dir
		})
		for _, c := range choices {
			if c.score < distance && walkEndMatches(nav.bm, start, c.pt, nil) {
				return c.pt, true
			}
		}
	}
	return geometry.Point{}, false
}

type nativeAStarNode struct {
	pt  geometry.Point
	f   float64
	g   float64
	idx int
}

type nativeAStarHeap []*nativeAStarNode

func (h nativeAStarHeap) Len() int { return len(h) }
func (h nativeAStarHeap) Less(i, j int) bool {
	if h[i].f != h[j].f {
		return h[i].f < h[j].f
	}
	if h[i].g != h[j].g {
		return h[i].g < h[j].g
	}
	if h[i].pt.X != h[j].pt.X {
		return h[i].pt.X < h[j].pt.X
	}
	return h[i].pt.Y < h[j].pt.Y
}
func (h nativeAStarHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].idx = i
	h[j].idx = j
}
func (h *nativeAStarHeap) Push(x any) {
	nd := x.(*nativeAStarNode)
	nd.idx = len(*h)
	*h = append(*h, nd)
}
func (h *nativeAStarHeap) Pop() any {
	old := *h
	nd := old[len(old)-1]
	old[len(old)-1] = nil
	nd.idx = -1
	*h = old[:len(old)-1]
	return nd
}

func proNativeRoute(nav *Navigation, start, goal geometry.Point, threats, blockers []geometry.Point) []geometry.Point {
	end := geometry.Point{
		X: start.X + float64(GridStep)*float64(pycompat.Round((goal.X-start.X)/GridStep)),
		Y: start.Y + float64(GridStep)*float64(pycompat.Round((goal.Y-start.Y)/GridStep)),
	}
	estimate := func(p geometry.Point) float64 {
		dx := math.Abs(p.X - end.X)
		dy := math.Abs(p.Y - end.Y)
		if dx < dy {
			dx, dy = dy, dx
		}
		return dx + (math.Sqrt2-1)*dy
	}

	cost := map[geometry.Point]float64{start: 0}
	parent := make(map[geometry.Point]geometry.Point, 256)
	best := start
	bestDist := geometry.Dist(start, goal)

	var open nativeAStarHeap
	heap.Push(&open, &nativeAStarNode{
		pt: start,
		f:  estimate(start),
		g:  0,
	})

	for iter := 0; iter < MaxPathNodes && open.Len() > 0; iter++ {
		cur := heap.Pop(&open).(*nativeAStarNode)
		if cur.g != cost[cur.pt] {
			continue
		}
		dGoal := geometry.Dist(cur.pt, goal)
		if dGoal < bestDist {
			best = cur.pt
			bestDist = dGoal
		}
		if dGoal < 18.0 {
			best = cur.pt
			break
		}
		for _, d := range dirs8 {
			q := geometry.Point{
				X: cur.pt.X + float64(d.X*GridStep),
				Y: cur.pt.Y + float64(d.Y*GridStep),
			}
			if !walkEndMatches(nav.bm, cur.pt, q, nil) || AllyBlockedEdge(cur.pt, q, blockers) {
				continue
			}
			stepCost := float64(GridStep)
			if d.X != 0 && d.Y != 0 {
				stepCost = GridStep * math.Sqrt2
			}
			danger := 0.0
			for _, tp := range threats {
				if dd := geometry.Dist(q, tp); dd < 360.0 {
					danger += 1.0 - dd/360.0
				}
			}
			ng := cur.g + stepCost + danger*48.0
			if oldG, ok := cost[q]; !ok || ng < oldG {
				cost[q] = ng
				parent[q] = cur.pt
				heap.Push(&open, &nativeAStarNode{
					pt: q,
					f:  ng + estimate(q),
					g:  ng,
				})
			}
		}
	}

	if best == start {
		return nil
	}
	rev := make([]geometry.Point, 0, 64)
	p := best
	for p != start {
		rev = append(rev, p)
		p = parent[p]
	}
	rev = append(rev, start)
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// ProPathPoints computes the pro navigation route matching server/domain/bots/bot_pro_navigation.py:path.
func ProPathPoints(nav *Navigation, start, goal geometry.Point, threats, blockers []geometry.Point) []geometry.Point {
	if nav == nil || nav.bm == nil {
		return nil
	}
	var route []geometry.Point
	if _, ok := nav.Nearest(start); !ok {
		route = proNativeEscape(nav, start, goal, threats, blockers)
	} else {
		grid := nav.gridPath(start, goal, threats, blockers, true)
		route = make([]geometry.Point, len(grid))
		for i, gp := range grid {
			route[i] = ptF(gp)
		}
	}
	if geometry.Dist(start, goal) < 20.0 {
		return route
	}
	if _, ok := proWalkStep(nav, start, route); ok {
		return route
	}
	hasFar := false
	for _, p := range route {
		if geometry.Dist(start, p) >= 18.0 {
			hasFar = true
			break
		}
	}
	if !hasFar {
		return route
	}
	destination := goal
	if len(route) > 0 && geometry.Dist(start, route[len(route)-1]) >= 18.0 {
		destination = route[len(route)-1]
	}
	if native := proNativeRoute(nav, start, destination, threats, blockers); len(native) > 0 {
		return native
	}
	return route
}

// ProPath computes a route matching server/domain/bots/bot_pro_navigation.py.
func ProPath(
	a *arena.Arena,
	actor *arena.TankActor,
	nav *Navigation,
	goal geometry.Point,
	danger []geometry.Point,
	friends []geometry.Point,
	nowMS int64,
) []geometry.IntPoint {
	if a == nil || a.Map == nil || actor == nil || nav == nil {
		return nil
	}
	pos := actor.PositionAt(nowMS)
	pts := ProPathPoints(nav, pos, goal, danger, friends)
	if len(pts) == 0 {
		return nil
	}
	out := make([]geometry.IntPoint, len(pts))
	for i, p := range pts {
		out[i] = geometry.IntPoint{
			X: int(pycompat.Round(p.X)),
			Y: int(pycompat.Round(p.Y)),
		}
	}
	return out
}
