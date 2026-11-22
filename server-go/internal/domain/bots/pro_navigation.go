package bots

import (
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

// WalkStep checks if one 24px step from pos to step is unobstructed by terrain and water walls.
func WalkStep(bm *geometry.BattleMap, pos, step geometry.Point, water []geometry.Rect) bool {
	if bm == nil {
		return false
	}
	return bm.CanWalkStep(pos, step, water)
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
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].goalDist != cands[j].goalDist {
			return cands[i].goalDist < cands[j].goalDist
		}
		return cands[i].idx < cands[j].idx
	})
	return cands[0].pt, true
}

// ProPath computes a water-aware & ally-aware route matching server/domain/bots/bot_pro_navigation.py.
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
	water := a.WaterWallRects(nowMS)

	// If no active water hazards affect direct grid pathing, use Navigation.Path directly.
	rawPath := nav.Path(pos, goal, danger, friends)
	if len(rawPath) == 0 {
		if esc, ok := NativeEscape(a, actor, goal, friends, water, nowMS); ok {
			return []geometry.IntPoint{esc}
		}
		return nil
	}
	if len(water) == 0 {
		return rawPath
	}

	// Verify first waypoint does not run straight into an active temporary water wall.
	first := ptF(rawPath[0])
	if WalkStep(a.Map, pos, first, water) {
		return rawPath
	}
	if esc, ok := NativeEscape(a, actor, goal, friends, water, nowMS); ok {
		return []geometry.IntPoint{esc}
	}
	return rawPath
}
