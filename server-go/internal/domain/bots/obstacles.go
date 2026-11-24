package bots

import (
	"math"
	"sort"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

// RouteBlocker tracks a destructible cover obstacle blocking the bot's native walk step.
type RouteBlocker struct {
	ID         int
	Generation int
	Goal       geometry.Point
	Origin     geometry.Point
}

// NoteBlockage records a barrier blocker hint when a 24px step toward waypoint is blocked by a destructible object.
func NoteBlockage(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	waypoint, goal geometry.Point,
	nowMS int64,
) {
	if a == nil || a.Map == nil || actor == nil || brain == nil || actor.IsNPC {
		return
	}
	pos := actor.PositionAt(nowMS)
	type obsPair struct {
		sample ContactSample
		rect   geometry.Rect
	}
	var observed []obsPair
	for _, s := range brain.Observations {
		if !s.Barrier {
			continue
		}
		target, ok := a.Actor(s.ID)
		if !ok || !target.Alive || target.Generation != s.Generation || target.Camp == actor.Camp {
			continue
		}
		mo, isMapObj := target.Behavior.(*arena.MapObjectBehavior)
		if !isMapObj || !mo.OrdinaryObstacle {
			continue
		}
		if geometry.Dist(pos, s.Pos) >= 480 {
			continue
		}
		r := mo.MapRect
		if !mo.HasMapRect {
			r = s.TurretRect
		}
		if r == (geometry.Rect{}) {
			r = geometry.Rect{
				Left:   s.Pos.X - 36,
				Top:    s.Pos.Y - 36,
				Right:  s.Pos.X + 36,
				Bottom: s.Pos.Y + 36,
			}
		}
		observed = append(observed, obsPair{sample: s, rect: r})
	}
	if len(observed) == 0 {
		return
	}
	water := a.WaterWallRects(nowMS)

	type stepCand struct {
		dist float64
		idx  int
		dest geometry.Point
	}
	curDist := geometry.Dist(pos, waypoint)
	var steps []stepCand
	for idx, d := range dirs8 {
		dest := geometry.Point{
			X: pos.X + float64(GridStep*d.X),
			Y: pos.Y + float64(GridStep*d.Y),
		}
		dist := geometry.Dist(dest, waypoint)
		if dist < curDist {
			steps = append(steps, stepCand{dist: dist, idx: idx, dest: dest})
		}
	}
	sort.SliceStable(steps, func(i, j int) bool {
		if steps[i].dist != steps[j].dist {
			return steps[i].dist < steps[j].dist
		}
		return steps[i].idx < steps[j].idx
	})

	for _, st := range steps {
		var blocked []obsPair
		var blockedRects []geometry.Rect
		for _, pair := range observed {
			if _, hit := geometry.RectContact(st.dest, st.dest, []geometry.Rect{pair.rect}, 35.999); hit {
				blocked = append(blocked, pair)
				blockedRects = append(blockedRects, pair.rect)
			}
		}
		if len(blocked) == 0 {
			continue
		}
		probe := probeMapWithout(a.Map, blockedRects)
		if !walkEndMatches(probe, pos, st.dest, water) {
			continue
		}
		var best *ContactSample
		bestDist := math.Inf(1)
		for i := range blocked {
			pair := blocked[i]
			if _, hit := a.Map.WallContact(pos, pair.sample.Pos, 12, []geometry.Rect{pair.rect}, true); hit {
				continue
			}
			d := geometry.Dist(pos, pair.sample.Pos)
			if best == nil || d < bestDist || (d == bestDist && pair.sample.ID < best.ID) {
				bestDist = d
				sCopy := pair.sample
				best = &sCopy
			}
		}
		if best != nil {
			brain.RouteBlocker = &RouteBlocker{
				ID:         best.ID,
				Generation: best.Generation,
				Goal:       goal,
				Origin:     pos,
			}
			return
		}
	}
}

// SelectedBlocker validates any previously queued route blocker hint against current observations and position.
func SelectedBlocker(
	brain *Brain,
	seen []ContactSample,
	objectiveGoal *geometry.Point,
	pos geometry.Point,
) *ContactSample {
	if brain == nil || brain.RouteBlocker == nil {
		return nil
	}
	hint := brain.RouteBlocker
	if (objectiveGoal != nil && geometry.Dist(hint.Goal, *objectiveGoal) > 96) ||
		geometry.Dist(pos, hint.Origin) > 96 {
		brain.RouteBlocker = nil
		return nil
	}
	for i := range seen {
		s := &seen[i]
		if s.ID == hint.ID && s.Generation == hint.Generation && s.Barrier {
			return s
		}
	}
	brain.RouteBlocker = nil
	return nil
}

func probeMapWithout(bm *geometry.BattleMap, extra []geometry.Rect) *geometry.BattleMap {
	if bm == nil || bm.Data == nil {
		return bm
	}
	curCounts := make(map[geometry.Rect]int, len(bm.MovementWalls))
	for _, r := range bm.MovementWalls {
		curCounts[r]++
	}
	var removed []geometry.Rect
	for _, r := range bm.Data.MovementWalls {
		if curCounts[r] > 0 {
			curCounts[r]--
		} else {
			removed = append(removed, r)
		}
	}
	removed = append(removed, extra...)
	probe := geometry.NewBattleMap(bm.Data)
	probe.RemoveObjects(removed)
	return probe
}
