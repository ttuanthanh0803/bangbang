package bots

import (
	"container/heap"
	"math"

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

// Navigation precomputes/caches walkability and runs bounded A* on a 24px lattice.
type Navigation struct {
	bm       *geometry.BattleMap
	walkable map[geometry.IntPoint]bool
	compID   map[geometry.IntPoint]int
	nextComp int
	allNodes []geometry.IntPoint
}

// NewNavigation builds a 24px navigation graph for bm matching Python Navigation.
func NewNavigation(bm *geometry.BattleMap) *Navigation {
	return &Navigation{
		bm:       bm,
		walkable: make(map[geometry.IntPoint]bool, 4096),
		compID:   make(map[geometry.IntPoint]int, 4096),
	}
}

func (n *Navigation) reset() {
	n.walkable = make(map[geometry.IntPoint]bool, 4096)
	n.compID = make(map[geometry.IntPoint]int, 4096)
	n.nextComp = 0
	n.allNodes = nil
}

// RemoveObstacles invalidates cached walkability when dynamic barriers break.
func (n *Navigation) RemoveObstacles() {
	n.reset()
}

// Snap converts pos onto the nearest 24px lattice vertex.
func Snap(pos geometry.Point) geometry.IntPoint {
	return geometry.IntPoint{
		X: int(pycompat.Round(pos.X/GridStep)) * GridStep,
		Y: int(pycompat.Round(pos.Y/GridStep)) * GridStep,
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

// Neighbors returns deterministic 8-way traversable neighbors for pt, guarding corner cuts.
func (n *Navigation) Neighbors(pt geometry.IntPoint) []geometry.IntPoint {
	var out []geometry.IntPoint
	for _, d := range dirs8 {
		nx := pt.X + d.X*GridStep
		ny := pt.Y + d.Y*GridStep
		np := geometry.IntPoint{X: nx, Y: ny}
		if !n.CanWalk(np) {
			continue
		}
		if d.X != 0 && d.Y != 0 {
			p1 := geometry.IntPoint{X: pt.X + d.X*GridStep, Y: pt.Y}
			p2 := geometry.IntPoint{X: pt.X, Y: pt.Y + d.Y*GridStep}
			if !n.CanWalk(p1) || !n.CanWalk(p2) {
				continue
			}
		}
		out = append(out, np)
	}
	return out
}

// Nearest finds the closest walkable 24px lattice node within radius rings up to 6 steps.
func (n *Navigation) Nearest(pos geometry.Point) (geometry.IntPoint, bool) {
	if n.bm == nil {
		return geometry.IntPoint{}, false
	}
	base := Snap(pos)
	if n.CanWalk(base) {
		return base, true
	}
	bestDist := math.Inf(1)
	var best geometry.IntPoint
	found := false
	for ring := 1; ring <= 6; ring++ {
		for dx := -ring; dx <= ring; dx++ {
			for dy := -ring; dy <= ring; dy++ {
				if dx != -ring && dx != ring && dy != -ring && dy != ring {
					continue
				}
				cand := geometry.IntPoint{
					X: base.X + dx*GridStep,
					Y: base.Y + dy*GridStep,
				}
				if !n.CanWalk(cand) {
					continue
				}
				d := geometry.Dist(pos, ptF(cand))
				if !found || d < bestDist {
					found = true
					bestDist = d
					best = cand
				}
			}
		}
		if found {
			return best, true
		}
	}
	return geometry.IntPoint{}, false
}

// SameComponent checks flood-fill connected component membership between start and goal.
func (n *Navigation) SameComponent(src, dst geometry.IntPoint) bool {
	if !n.CanWalk(src) || !n.CanWalk(dst) {
		return false
	}
	if src == dst {
		return true
	}
	if idS, okS := n.compID[src]; okS {
		if idD, okD := n.compID[dst]; okD {
			return idS == idD
		}
	}
	n.nextComp++
	cid := n.nextComp
	queue := []geometry.IntPoint{src}
	n.compID[src] = cid
	head := 0
	found := false
	for head < len(queue) {
		cur := queue[head]
		head++
		if cur == dst {
			found = true
		}
		for _, nxt := range n.Neighbors(cur) {
			if _, seen := n.compID[nxt]; seen {
				continue
			}
			n.compID[nxt] = cid
			queue = append(queue, nxt)
		}
	}
	return found
}

// Clear checks unobstructed tank line-of-sight on fast maps {14, 19, 70} or short hops.
func (n *Navigation) Clear(a, b geometry.Point) bool {
	if n.bm == nil {
		return false
	}
	_, hit := n.bm.WallContact(a, b, geometry.TankContactRadius, nil, false)
	return !hit
}

type astarNode struct {
	pt   geometry.IntPoint
	f    float64
	g    float64
	seq  int
	idx  int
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
	return h[i].seq < h[j].seq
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
	if n.bm == nil {
		return nil
	}
	src, okS := n.Nearest(start)
	dst, okD := n.Nearest(goal)
	if !okS || !okD {
		return nil
	}
	if src == dst {
		return []geometry.IntPoint{dst}
	}
	if len(danger) == 0 && len(avoidAllies) == 0 && fastClearMaps[n.bm.ID] && n.Clear(ptF(src), ptF(dst)) {
		return []geometry.IntPoint{dst}
	}
	if !n.SameComponent(src, dst) {
		return nil
	}

	gScore := map[geometry.IntPoint]float64{src: 0}
	parent := make(map[geometry.IntPoint]geometry.IntPoint, 256)
	closed := make(map[geometry.IntPoint]bool, 256)

	var open astarHeap
	seq := 0
	heap.Push(&open, &astarNode{
		pt:  src,
		f:   geometry.Dist(ptF(src), ptF(dst)),
		g:   0,
		seq: seq,
	})

	expansions := 0
	found := false
	for open.Len() > 0 && expansions < MaxPathNodes {
		cur := heap.Pop(&open).(*astarNode)
		if cur.pt == dst {
			found = true
			break
		}
		if closed[cur.pt] {
			continue
		}
		closed[cur.pt] = true
		expansions++

		for _, nxt := range n.Neighbors(cur.pt) {
			if closed[nxt] {
				continue
			}
			step := GridStep * 1.0
			if nxt.X != cur.pt.X && nxt.Y != cur.pt.Y {
				step = GridStep * math.Sqrt2
			}
			cost := step
			np := ptF(nxt)
			for _, ap := range avoidAllies {
				if geometry.Dist(np, ap) < AllyClearRadius {
					cost += 120.0
				}
			}
			for _, dp := range danger {
				if dd := geometry.Dist(np, dp); dd < 320.0 {
					cost += (320.0 - dd) * 0.6
				}
			}
			tentativeG := cur.g + cost
			if oldG, ok := gScore[nxt]; ok && tentativeG >= oldG {
				continue
			}
			gScore[nxt] = tentativeG
			parent[nxt] = cur.pt
			seq++
			heap.Push(&open, &astarNode{
				pt:  nxt,
				f:   tentativeG + geometry.Dist(np, ptF(dst)),
				g:   tentativeG,
				seq: seq,
			})
		}
	}

	if !found {
		return nil
	}

	rev := make([]geometry.IntPoint, 0, 64)
	cur := dst
	for cur != src {
		rev = append(rev, cur)
		prev, ok := parent[cur]
		if !ok {
			break
		}
		cur = prev
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	if len(rev) == 0 {
		return []geometry.IntPoint{dst}
	}
	return rev
}
