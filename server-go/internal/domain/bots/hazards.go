package bots

import (
	"math"
	"sort"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

// PublicHazardRadius maps known public-warning hazard templates to evasion radii (bot_pro_hazards.py).
var PublicHazardRadius = map[int]float64{
	388311: 120.0,
}

const hazardSafetyMargin = 24.0

// HazardSample captures a delayed warning/trap sighting.
type HazardSample struct {
	ID         uint32
	TemplateID int
	Pos        geometry.Point
	Radius     float64
	ObservedAt arena.Deadline
}

// BulletSample captures an enemy projectile observation for delayed evasion.
type BulletSample struct {
	ID         uint32
	OwnerID    int
	Pos        geometry.Point
	VelX       float64
	VelY       float64
	Radius     float64
	ObservedAt arena.Deadline
}

// ObserveHazards records hostile or public hazard zones visible at nowMS.
func ObserveHazards(a *arena.Arena, actor *arena.TankActor, nowMS int64) []HazardSample {
	if a == nil || actor == nil {
		return nil
	}
	active := a.ActiveHazards()
	if len(active) == 0 {
		return nil
	}
	pos := actor.PositionAt(nowMS)
	out := make([]HazardSample, 0, len(active))
	for _, h := range active {
		if h.Camp == actor.Camp && h.Camp != 0 {
			continue
		}
		hp := ptF(h.Pos)
		if geometry.Dist(pos, hp) > 960 {
			continue
		}
		radius := h.Radius
		if radius <= 0 {
			if r, ok := PublicHazardRadius[h.TemplateID]; ok {
				radius = r
			} else {
				radius = 96.0
			}
		}
		var obs arena.Deadline
		obs.Set(nowMS)
		out = append(out, HazardSample{
			ID:         h.ID,
			TemplateID: h.TemplateID,
			Pos:        hp,
			Radius:     radius,
			ObservedAt: obs,
		})
	}
	return out
}

// MatureHazards returns hazard samples aged within [180ms, 1000ms].
func MatureHazards(samples []HazardSample, nowMS int64) []HazardSample {
	if len(samples) == 0 {
		return nil
	}
	var out []HazardSample
	for _, s := range samples {
		age := nowMS - s.ObservedAt.AtMS
		if age >= 180 && age <= 1000 {
			out = append(out, s)
		}
	}
	return out
}

func hazardScore(pt geometry.Point, hazards []HazardSample) (inside bool, clearance float64) {
	minClear := math.Inf(1)
	for _, h := range hazards {
		safe := h.Radius + hazardSafetyMargin
		d := geometry.Dist(pt, h.Pos) - safe
		if d < 0 {
			inside = true
		}
		if d < minClear {
			minClear = d
		}
	}
	return inside, minClear
}

// EvadeHazards returns an immediate sidestep if actor stands inside any mature warning ring.
func EvadeHazards(
	a *arena.Arena,
	actor *arena.TankActor,
	goal geometry.Point,
	hazards []HazardSample,
	friends []geometry.Point,
	nowMS int64,
) (geometry.IntPoint, bool) {
	if a == nil || a.Map == nil || actor == nil || len(hazards) == 0 {
		return geometry.IntPoint{}, false
	}
	pos := actor.PositionAt(nowMS)
	inDanger, curClear := hazardScore(pos, hazards)
	if !inDanger {
		return geometry.IntPoint{}, false
	}
	water := a.WaterWallRects(nowMS)
	rings := [3]float64{96, 168, 240}
	type cand struct {
		inside   bool
		clearNeg float64
		goalDist float64
		idx      int
		pt       geometry.IntPoint
	}
	var cands []cand
	for rIdx, r := range rings {
		for dIdx, d := range dirs8 {
			norm := math.Max(1.0, math.Hypot(float64(d.X), float64(d.Y)))
			dest := geometry.IntPoint{
				X: int(pycompat.Round(pos.X + float64(d.X)*r/norm)),
				Y: int(pycompat.Round(pos.Y + float64(d.Y)*r/norm)),
			}
			end := a.Map.WalkEnd(pos, ptF(dest), water)
			if end != dest {
				continue
			}
			if AllyBlocked(ptF(end), friends) {
				continue
			}
			ins, clr := hazardScore(ptF(end), hazards)
			if clr <= curClear {
				continue
			}
			cands = append(cands, cand{
				inside:   ins,
				clearNeg: -clr,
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
		if cands[i].inside != cands[j].inside {
			return !cands[i].inside
		}
		if cands[i].clearNeg != cands[j].clearNeg {
			return cands[i].clearNeg < cands[j].clearNeg
		}
		if cands[i].goalDist != cands[j].goalDist {
			return cands[i].goalDist < cands[j].goalDist
		}
		return cands[i].idx < cands[j].idx
	})
	return cands[0].pt, true
}

// ProjectileRisk scores trajectory overlap risk for PRO V3 bullet evasion (bot_elite._projectile_risk).
func ProjectileRisk(start, end geometry.Point, shots []BulletSample, nowMS int64, speed float64) float64 {
	if len(shots) == 0 {
		return 0
	}
	moveDist := geometry.Dist(start, end)
	moveSec := 0.0
	if speed > 0 {
		moveSec = moveDist / speed
	}
	risk := 0.0
	for _, s := range shots {
		ageSec := math.Max(0, float64(nowMS-s.ObservedAt.AtMS)/1000.0)
		bx := s.Pos.X + s.VelX*ageSec
		by := s.Pos.Y + s.VelY*ageSec
		vLen := math.Hypot(s.VelX, s.VelY)
		if vLen < 1 {
			continue
		}
		dx := end.X - bx
		dy := end.Y - by
		// Project onto bullet velocity direction over lookahead window.
		horizon := math.Min(0.85, moveSec+0.45)
		ux := s.VelX / vLen
		uy := s.VelY / vLen
		proj := dx*ux + dy*uy
		if proj < -36 || proj > vLen*horizon+36 {
			continue
		}
		perp := math.Abs(dx*uy - dy*ux)
		threshold := s.Radius + 36.0 + 18.0
		if perp < threshold {
			risk += (threshold - perp) * 1.5
		}
	}
	return risk
}
