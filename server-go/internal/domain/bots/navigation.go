package bots

import (
	"math"
	"sync"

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

type staticNavGraph struct {
	walkable      map[geometry.IntPoint]bool
	neighborEdges map[geometry.IntPoint][]geometry.IntPoint
	compID        map[geometry.IntPoint]int
	compNodes     map[int][]geometry.IntPoint
	compSets      map[int]map[geometry.IntPoint]bool
	nextComp      int
}

type staticNavEntry struct {
	once  sync.Once
	graph *staticNavGraph
}

var staticNavCache sync.Map

func getStaticNavGraph(md *geometry.MapData) *staticNavGraph {
	if md == nil {
		return nil
	}
	v, ok := staticNavCache.Load(md)
	if !ok {
		actual, _ := staticNavCache.LoadOrStore(md, &staticNavEntry{})
		v = actual
	}
	entry := v.(*staticNavEntry)
	entry.once.Do(func() {
		entry.graph = buildStaticNavGraph(md)
	})
	return entry.graph
}

func buildStaticNavGraph(md *geometry.MapData) *staticNavGraph {
	tmpBM := geometry.NewBattleMap(md)
	cols := md.Width/GridStep + 1
	rows := md.Height/GridStep + 1
	gridCap := max(256, cols*rows)
	walkable := make(map[geometry.IntPoint]bool, gridCap)
	neighborEdges := make(map[geometry.IntPoint][]geometry.IntPoint, gridCap)
	compID := make(map[geometry.IntPoint]int, gridCap)
	compNodes := make(map[int][]geometry.IntPoint, 16)
	compSets := make(map[int]map[geometry.IntPoint]bool, 16)

	for x := 12; x <= md.Width; x += GridStep {
		for y := 12; y <= md.Height; y += GridStep {
			pt := geometry.IntPoint{X: x, Y: y}
			walkable[pt] = tmpBM.CanWalkTo(ptF(pt))
		}
	}

	tmpNav := &Navigation{
		bm:            tmpBM,
		walkable:      walkable,
		neighborEdges: neighborEdges,
	}
	computeEdges := func(pt geometry.IntPoint) []geometry.IntPoint {
		if edges, ok := neighborEdges[pt]; ok {
			return edges
		}
		pf := ptF(pt)
		var out []geometry.IntPoint
		for _, d := range dirs8 {
			np := geometry.IntPoint{X: pt.X + d.X*GridStep, Y: pt.Y + d.Y*GridStep}
			if tmpNav.Clear(pf, ptF(np)) {
				out = append(out, np)
			}
		}
		neighborEdges[pt] = out
		return out
	}

	for x := 12; x <= md.Width; x += GridStep {
		for y := 12; y <= md.Height; y += GridStep {
			pt := geometry.IntPoint{X: x, Y: y}
			if walkable[pt] {
				computeEdges(pt)
			}
		}
	}

	nextComp := 0
	for x := 12; x <= md.Width; x += GridStep {
		for y := 12; y <= md.Height; y += GridStep {
			src := geometry.IntPoint{X: x, Y: y}
			if !walkable[src] {
				continue
			}
			if _, ok := compID[src]; ok {
				continue
			}
			nextComp++
			cid := nextComp
			queue := []geometry.IntPoint{src}
			seen := map[geometry.IntPoint]bool{src: true}
			compID[src] = cid
			for head := 0; head < len(queue); head++ {
				p := queue[head]
				for _, q := range computeEdges(p) {
					if seen[q] {
						continue
					}
					seen[q] = true
					compID[q] = cid
					queue = append(queue, q)
				}
			}
			compSets[cid] = seen
			compNodes[cid] = queue
		}
	}

	return &staticNavGraph{
		walkable:      walkable,
		neighborEdges: neighborEdges,
		compID:        compID,
		compNodes:     compNodes,
		compSets:      compSets,
		nextComp:      nextComp,
	}
}

// Navigation precomputes/caches walkability and runs bounded A* on a 24px lattice.
type Navigation struct {
	bm            *geometry.BattleMap
	static        *staticNavGraph
	walkable      map[geometry.IntPoint]bool
	neighborEdges map[geometry.IntPoint][]geometry.IntPoint
	compID        map[geometry.IntPoint]int
	compNodes     map[int][]geometry.IntPoint
	compSets      map[int]map[geometry.IntPoint]bool
	nextComp      int
	scratchCost   map[geometry.IntPoint]float64
	scratchParent map[geometry.IntPoint]geometry.IntPoint
	scratchOpen   []astarEntry
}

// NewNavigation builds a 24px navigation graph for bm matching Python Navigation.
func NewNavigation(bm *geometry.BattleMap) *Navigation {
	if bm != nil && bm.IsPristineCatalogMap() {
		if g := getStaticNavGraph(bm.Data); g != nil {
			return &Navigation{
				bm:     bm,
				static: g,
			}
		}
	}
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
	n.static = nil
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
	if n.static != nil {
		if ok, cached := n.static.walkable[pt]; cached {
			return ok
		}
	}
	if n.walkable != nil {
		if ok, cached := n.walkable[pt]; cached {
			return ok
		}
	}
	ok := n.bm.CanWalkTo(ptF(pt))
	if n.walkable == nil {
		n.walkable = make(map[geometry.IntPoint]bool, 64)
	}
	n.walkable[pt] = ok
	return ok
}

// Neighbors returns deterministic 8-way traversable neighbors for pt matching Python Navigation._neighbors.
func (n *Navigation) Neighbors(pt geometry.IntPoint) []geometry.IntPoint {
	if n.bm == nil {
		return nil
	}
	if n.static != nil {
		if cached, ok := n.static.neighborEdges[pt]; ok {
			return cached
		}
		if w, ok := n.static.walkable[pt]; ok && !w {
			return nil
		}
	}
	if fastClearMaps[n.bm.ID] && n.neighborEdges != nil {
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
			n.neighborEdges = make(map[geometry.IntPoint][]geometry.IntPoint, 64)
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
	var choices [49]cand
	count := 0
	for dx := -3; dx <= 3; dx++ {
		for dy := -3; dy <= 3; dy++ {
			p := geometry.IntPoint{
				X: center.X + dx*GridStep,
				Y: center.Y + dy*GridStep,
			}
			choices[count] = cand{
				pt:   p,
				dist: geometry.Dist(pos, ptF(p)),
			}
			count++
		}
	}
	// Stable insertion sort matching sort.SliceStable without heap allocation.
	for i := 1; i < len(choices); i++ {
		x := choices[i]
		j := i - 1
		for j >= 0 && x.dist < choices[j].dist {
			choices[j+1] = choices[j]
			j--
		}
		choices[j+1] = x
	}
	for i := 0; i < len(choices); i++ {
		c := choices[i]
		pf := ptF(c.pt)
		if n.Clear(pf, pf) && n.Clear(pos, pf) {
			return c.pt, true
		}
	}
	return geometry.IntPoint{}, false
}

func (n *Navigation) reachable(source geometry.IntPoint) (map[geometry.IntPoint]bool, []geometry.IntPoint) {
	if n.static != nil {
		if cid, ok := n.static.compID[source]; ok {
			return n.static.compSets[cid], n.static.compNodes[cid]
		}
	}
	if n.compID != nil {
		if cid, ok := n.compID[source]; ok {
			return n.compSets[cid], n.compNodes[cid]
		}
	}
	if n.compID == nil {
		n.compID = make(map[geometry.IntPoint]int, 64)
		n.compNodes = make(map[int][]geometry.IntPoint, 4)
		n.compSets = make(map[int]map[geometry.IntPoint]bool, 4)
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
	if n.static != nil && a == b &&
		a.X == float64(pycompat.Round(a.X)) && a.Y == float64(pycompat.Round(a.Y)) {
		return n.CanWalk(geometry.IntPoint{X: int(a.X), Y: int(a.Y)})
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

type astarEntry struct {
	pt geometry.IntPoint
	f  float64
	g  float64
}

func astarLess(h []astarEntry, i, j int) bool {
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

func pushAStarHeap(h *[]astarEntry, nd astarEntry) {
	s := append(*h, nd)
	i := len(s) - 1
	for i > 0 {
		parent := (i - 1) / 2
		if !astarLess(s, i, parent) {
			break
		}
		s[parent], s[i] = s[i], s[parent]
		i = parent
	}
	*h = s
}

func popAStarHeap(h *[]astarEntry) astarEntry {
	s := *h
	top := s[0]
	n := len(s) - 1
	if n > 0 {
		s[0] = s[n]
		i := 0
		for {
			left := 2*i + 1
			if left >= n {
				break
			}
			smallest := left
			if right := left + 1; right < n && astarLess(s, right, left) {
				smallest = right
			}
			if !astarLess(s, smallest, i) {
				break
			}
			s[i], s[smallest] = s[smallest], s[i]
			i = smallest
		}
	}
	*h = s[:n]
	return top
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

	if n.scratchCost == nil {
		n.scratchCost = make(map[geometry.IntPoint]float64, 512)
	} else {
		clear(n.scratchCost)
	}
	if n.scratchParent == nil {
		n.scratchParent = make(map[geometry.IntPoint]geometry.IntPoint, 512)
	} else {
		clear(n.scratchParent)
	}
	cost := n.scratchCost
	cost[src] = 0
	parent := n.scratchParent
	best := src
	bestDist := geometry.Dist(ptF(src), ptF(dst))

	open := n.scratchOpen[:0]
	pushAStarHeap(&open, astarEntry{
		pt: src,
		f:  octileEstimate(src, dst),
		g:  0,
	})
	defer func() {
		n.scratchOpen = open[:0]
	}()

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
	var bLimitsBuf [16]blockerLim
	var bLimits []blockerLim
	if len(avoidAllies) > 0 {
		if len(avoidAllies) <= len(bLimitsBuf) {
			bLimits = bLimitsBuf[:len(avoidAllies)]
		} else {
			bLimits = make([]blockerLim, len(avoidAllies))
		}
	}

	for iter := 0; iter < MaxPathNodes && len(open) > 0; iter++ {
		cur := popAStarHeap(&open)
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
				pushAStarHeap(&open, astarEntry{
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
