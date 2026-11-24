package bots

import (
	"container/heap"
	"math"
	"sort"

	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

const (
	// GridStep matches server/domain/bots/bot_ai.py Navigation 24px lattice step.
	GridStep = 24
	// MaxPathNodes bounds A* node expansions matching Navigation.path.
	MaxPathNodes = 4500
	// AllyClearRadius matches the 64px ally clearance penalty/avoidance band.
	AllyClearRadius = 64.0
)

var fastClearMaps = map[int]bool{
	14: true,
	19: true,
	70: true,
}

var siegeApproachMaps = map[int]bool{
	12:  true,
	14:  true,
	50:  true,
	169: true,
}

// Navigation precomputes/caches walkability and runs bounded A* on a 24px lattice.
type Navigation struct {
	bm            *geometry.BattleMap
	walkable      map[geometry.IntPoint]bool
	neighborEdges map[geometry.IntPoint][]geometry.IntPoint
	compID        map[geometry.IntPoint]int
	compNodes     map[int][]geometry.IntPoint
	compSets      map[int]map[geometry.IntPoint]bool
	nextComp      int
}

// NewNavigation builds a 24px navigation graph for bm matching Python Navigation.
func NewNavigation(bm *geometry.BattleMap) *Navigation {
	return &Navigation{
		bm:            bm,
		walkable:      make(map[geometry.IntPoint]bool, 4096),
		neighborEdges: make(map[geometry.IntPoint][]geometry.IntPoint, 1024),
		compID:        make(map[geometry.IntPoint]int, 4096),
		compNodes:     make(map[int][]geometry.IntPoint, 16),
		compSets:      make(map[int]map[geometry.IntPoint]bool, 16),
	}
}

func (n *Navigation) reset() {
	n.walkable = make(map[geometry.IntPoint]bool, 4096)
	n.neighborEdges = make(map[geometry.IntPoint][]geometry.IntPoint, 1024)
	n.compID = make(map[geometry.IntPoint]int, 4096)
	n.compNodes = make(map[int][]geometry.IntPoint, 16)
	n.compSets = make(map[int]map[geometry.IntPoint]bool, 16)
	n.nextComp = 0
}

// RemoveObstacles invalidates cached walkability when dynamic barriers break.
func (n *Navigation) RemoveObstacles() {
	n.reset()
}

// Snap converts pos onto the nearest 24px lattice vertex (24*k + 12).
func Snap(pos geometry.Point) geometry.IntPoint {
	return geometry.IntPoint{
		X: int(pycompat.Round((pos.X-12)/GridStep))*GridStep + 12,
		Y: int(pycompat.Round((pos.Y-12)/GridStep))*GridStep + 12,
	}
}

func ptF(p geometry.IntPoint) geometry.Point {
	return geometry.Point{X: float64(p.X), Y: float64(p.Y)}
}

// CanWalk reports whether grid vertex pt is traversable by a 36px-radius tank.
func (n *Navigation) CanWalk(pt geometry.IntPoint) bool {
	if n.bm == nil {
		return false
	}
	if ok, cached := n.walkable[pt]; cached {
		return ok
	}
	ok := n.bm.CanWalkTo(ptF(pt))
	n.walkable[pt] = ok
	return ok
}

// Neighbors returns deterministic 8-way traversable neighbors for pt matching Python Navigation._neighbors.
func (n *Navigation) Neighbors(pt geometry.IntPoint) []geometry.IntPoint {
	if n.bm == nil {
		return nil
	}
	if fastClearMaps[n.bm.ID] {
		if cached, ok := n.neighborEdges[pt]; ok {
			return cached
		}
	}
	var out []geometry.IntPoint
	pf := ptF(pt)
	for _, d := range dirs8 {
		np := geometry.IntPoint{X: pt.X + d.X*GridStep, Y: pt.Y + d.Y*GridStep}
		if n.Clear(pf, ptF(np)) {
			out = append(out, np)
		}
	}
	if fastClearMaps[n.bm.ID] {
		if n.neighborEdges == nil {
			n.neighborEdges = make(map[geometry.IntPoint][]geometry.IntPoint, 1024)
		}
		n.neighborEdges[pt] = out
	}
	return out
}

// Nearest finds the closest walkable and reachable 24px lattice node within [-3..3] grid steps.
func (n *Navigation) Nearest(pos geometry.Point) (geometry.IntPoint, bool) {
	if n.bm == nil {
		return geometry.IntPoint{}, false
	}
	center := Snap(pos)
	type cand struct {
		pt   geometry.IntPoint
		dist float64
	}
	choices := make([]cand, 0, 49)
	for dx := -3; dx <= 3; dx++ {
		for dy := -3; dy <= 3; dy++ {
			p := geometry.IntPoint{
				X: center.X + dx*GridStep,
				Y: center.Y + dy*GridStep,
			}
			choices = append(choices, cand{
				pt:   p,
				dist: geometry.Dist(pos, ptF(p)),
			})
		}
	}
	sort.SliceStable(choices, func(i, j int) bool {
		return choices[i].dist < choices[j].dist
	})
	for _, c := range choices {
		pf := ptF(c.pt)
		if n.Clear(pf, pf) && n.Clear(pos, pf) {
			return c.pt, true
		}
	}
	return geometry.IntPoint{}, false
}

func (n *Navigation) reachable(source geometry.IntPoint) (map[geometry.IntPoint]bool, []geometry.IntPoint) {
	if cid, ok := n.compID[source]; ok {
		return n.compSets[cid], n.compNodes[cid]
	}
	n.nextComp++
	cid := n.nextComp
	queue := []geometry.IntPoint{source}
	seen := map[geometry.IntPoint]bool{source: true}
	n.compID[source] = cid
	for head := 0; head < len(queue); head++ {
		p := queue[head]
		for _, q := range n.Neighbors(p) {
			if seen[q] {
				continue
			}
			seen[q] = true
			n.compID[q] = cid
			queue = append(queue, q)
		}
	}
	n.compSets[cid] = seen
	n.compNodes[cid] = queue
	return seen, queue
}

// SameComponent checks flood-fill connected component membership between start and goal.
func (n *Navigation) SameComponent(src, dst geometry.IntPoint) bool {
	if !n.CanWalk(src) || !n.CanWalk(dst) {
		return false
	}
	if src == dst {
		return true
	}
	seen, _ := n.reachable(src)
	return seen[dst]
}

// Clear checks unobstructed tank walk step matching Python Navigation._clear.
func (n *Navigation) Clear(a, b geometry.Point) bool {
	if n.bm == nil {
		return false
	}
	if fastClearMaps[n.bm.ID] &&
		math.Max(math.Abs(b.X-a.X), math.Abs(b.Y-a.Y)) <= GridStep &&
		a.X == float64(pycompat.Round(a.X)) && a.Y == float64(pycompat.Round(a.Y)) &&
		b.X == float64(pycompat.Round(b.X)) && b.Y == float64(pycompat.Round(b.Y)) {
		return n.CanWalk(geometry.IntPoint{X: int(a.X), Y: int(a.Y)}) &&
			n.CanWalk(geometry.IntPoint{X: int(b.X), Y: int(b.Y)})
	}
	if !n.bm.CanWalkTo(a) {
		return false
	}
	end := n.bm.WalkEnd(a, b, nil)
	return float64(end.X) == b.X && float64(end.Y) == b.Y
}

func octileEstimate(p, end geometry.IntPoint) float64 {
	dx := math.Abs(float64(p.X - end.X))
	dy := math.Abs(float64(p.Y - end.Y))
	if dx < dy {
		dx, dy = dy, dx
	}
	return dx + (math.Sqrt2-1)*dy
}

type astarNode struct {
	pt  geometry.IntPoint
	f   float64
	g   float64
	idx int
}

type astarHeap []*astarNode

func (h astarHeap) Len() int { return len(h) }
func (h astarHeap) Less(i, j int) bool {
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
func (h astarHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].idx = i
	h[j].idx = j
}
func (h *astarHeap) Push(x any) {
	nd := x.(*astarNode)
	nd.idx = len(*h)
	*h = append(*h, nd)
}
func (h *astarHeap) Pop() any {
	old := *h
	nd := old[len(old)-1]
	old[len(old)-1] = nil
	nd.idx = -1
	*h = old[:len(old)-1]
	return nd
}

// Path computes an A* grid path matching Python Navigation.path.
// danger and avoidAllies hold positions that add proximity cost / ally spacing.
func (n *Navigation) Path(
	start, goal geometry.Point,
	danger []geometry.Point,
	avoidAllies []geometry.Point,
) []geometry.IntPoint {
	return n.gridPath(start, goal, danger, avoidAllies, false)
}

func (n *Navigation) gridPath(
	start, goal geometry.Point,
	danger []geometry.Point,
	avoidAllies []geometry.Point,
	proBounds bool,
) []geometry.IntPoint {
	if n.bm == nil {
		return nil
	}
	src, okS := n.Nearest(start)
	if !okS {
		return nil
	}
	dst, okD := n.Nearest(goal)
	if !okD {
		center := Snap(goal)
		reachSet, reachList := n.reachable(src)
		var cells []geometry.IntPoint
		for dx := -6; dx <= 6; dx++ {
			for dy := -6; dy <= 6; dy++ {
				p := geometry.IntPoint{X: center.X + GridStep*dx, Y: center.Y + GridStep*dy}
				if reachSet[p] {
					cells = append(cells, p)
				}
			}
		}
		if len(cells) == 0 {
			if !siegeApproachMaps[n.bm.ID] {
				return nil
			}
			cells = reachList
		}
		if len(cells) == 0 {
			return nil
		}
		bestCell := cells[0]
		bestD := geometry.Dist(goal, ptF(bestCell))
		for _, c := range cells[1:] {
			if d := geometry.Dist(goal, ptF(c)); d < bestD {
				bestD = d
				bestCell = c
			}
		}
		dst = bestCell
	}
	if len(avoidAllies) > 0 {
		dstBlocked := false
		dstF := ptF(dst)
		for _, b := range avoidAllies {
			if geometry.Dist(dstF, b) < AllyClearRadius {
				dstBlocked = true
				break
			}
		}
		if dstBlocked {
			reachSet, _ := n.reachable(src)
			var cells []geometry.IntPoint
			for dx := -6; dx <= 6; dx++ {
				for dy := -6; dy <= 6; dy++ {
					p := geometry.IntPoint{X: dst.X + GridStep*dx, Y: dst.Y + GridStep*dy}
					if !reachSet[p] {
						continue
					}
					pf := ptF(p)
					ok := true
					for _, b := range avoidAllies {
						if geometry.Dist(pf, b) < AllyClearRadius {
							ok = false
							break
						}
					}
					if ok {
						cells = append(cells, p)
					}
				}
			}
			if len(cells) == 0 {
				return nil
			}
			bestCell := cells[0]
			bestD := geometry.Dist(goal, ptF(bestCell))
			for _, c := range cells[1:] {
				if d := geometry.Dist(goal, ptF(c)); d < bestD {
					bestD = d
					bestCell = c
				}
			}
			dst = bestCell
		}
	}

	cost := map[geometry.IntPoint]float64{src: 0}
	parent := make(map[geometry.IntPoint]geometry.IntPoint, 256)
	best := src
	bestDist := geometry.Dist(ptF(src), ptF(dst))

	var open astarHeap
	heap.Push(&open, &astarNode{
		pt: src,
		f:  octileEstimate(src, dst),
		g:  0,
	})

	originalBounds := fastClearMaps[n.bm.ID]
	hasBounds := false
	var minX, minY, maxX, maxY float64
	if len(avoidAllies) > 0 && (originalBounds || proBounds) {
		hasBounds = true
		minX, maxX = avoidAllies[0].X, avoidAllies[0].X
		minY, maxY = avoidAllies[0].Y, avoidAllies[0].Y
		for _, b := range avoidAllies[1:] {
			if b.X < minX {
				minX = b.X
			}
			if b.X > maxX {
				maxX = b.X
			}
			if b.Y < minY {
				minY = b.Y
			}
			if b.Y > maxY {
				maxY = b.Y
			}
		}
		minX -= AllyClearRadius
		minY -= AllyClearRadius
		maxX += AllyClearRadius
		maxY += AllyClearRadius
		if proBounds && !originalBounds {
			minX = math.Nextafter(minX, math.Inf(-1))
			minY = math.Nextafter(minY, math.Inf(-1))
			maxX = math.Nextafter(maxX, math.Inf(1))
			maxY = math.Nextafter(maxY, math.Inf(1))
		}
	}

	type blockerLim struct {
		pos   geometry.Point
		limit float64
	}
	var bLimits []blockerLim
	if len(avoidAllies) > 0 {
		bLimits = make([]blockerLim, len(avoidAllies))
	}

	for iter := 0; iter < MaxPathNodes && open.Len() > 0; iter++ {
		cur := heap.Pop(&open).(*astarNode)
		if cur.g != cost[cur.pt] {
			continue
		}
		if d := geometry.Dist(ptF(cur.pt), ptF(dst)); d < bestDist {
			best = cur.pt
			bestDist = d
		}
		if cur.pt == dst {
			break
		}

		pf := ptF(cur.pt)
		for i, b := range avoidAllies {
			bLimits[i] = blockerLim{
				pos:   b,
				limit: math.Min(AllyClearRadius, geometry.Dist(pf, b)),
			}
		}

		for _, nxt := range n.Neighbors(cur.pt) {
			qf := ptF(nxt)
			if len(avoidAllies) > 0 {
				inBounds := true
				if hasBounds {
					if originalBounds {
						inBounds = minX < qf.X && qf.X < maxX && minY < qf.Y && qf.Y < maxY
					} else {
						inBounds = minX <= qf.X && qf.X <= maxX && minY <= qf.Y && qf.Y <= maxY
					}
				}
				if inBounds {
					blocked := false
					for _, bl := range bLimits {
						if geometry.Dist(qf, bl.pos) < bl.limit {
							blocked = true
							break
						}
					}
					if blocked {
						continue
					}
				}
			}

			stepCost := float64(GridStep)
			if nxt.X != cur.pt.X && nxt.Y != cur.pt.Y {
				stepCost = GridStep * math.Sqrt2
			}
			dangerSum := 0.0
			for _, tp := range danger {
				if dd := geometry.Dist(qf, tp); dd < 360.0 {
					dangerSum += 1.0 - dd/360.0
				}
			}
			ng := cur.g + stepCost + dangerSum*48.0
			if oldG, ok := cost[nxt]; !ok || ng < oldG {
				cost[nxt] = ng
				parent[nxt] = cur.pt
				heap.Push(&open, &astarNode{
					pt: nxt,
					f:  ng + octileEstimate(nxt, dst),
					g:  ng,
				})
			}
		}
	}

	rev := make([]geometry.IntPoint, 0, 64)
	p := best
	for p != src {
		rev = append(rev, p)
		p = parent[p]
	}
	rev = append(rev, src)
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}
