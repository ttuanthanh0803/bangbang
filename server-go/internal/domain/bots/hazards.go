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

const (
	hazardSafetyMargin = 24.0
	hazardSensorRadius = 600.0
	hazardMinAgeMS     = 180
	hazardMaxAgeMS     = 1000
)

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
	return ObserveHazardsWithPrior(a, actor, nil, nowMS)
}

// ObserveHazardsWithPrior records hostile or public hazard zones visible at nowMS,
// reusing prior sample timestamps for unchanged stationary warnings and retaining
// recently seen hazards up to 1000ms (bot_pro_hazards.observe).
func ObserveHazardsWithPrior(a *arena.Arena, actor *arena.TankActor, prior []HazardSample, nowMS int64) []HazardSample {
	if a == nil || actor == nil {
		return nil
	}
	active := a.ActiveHazards()
	if len(active) == 0 && len(prior) == 0 {
		return nil
	}
	prevMap := make(map[uint32]HazardSample, len(prior))
	for _, s := range prior {
		prevMap[s.ID] = s
	}
	pos := actor.PositionAt(nowMS)
	out := make([]HazardSample, 0, len(active))
	found := make(map[uint32]bool, len(active))
	for _, h := range active {
		if h.Camp != 1 && h.Camp != 2 {
			continue
		}
		if h.Camp == actor.Camp {
			continue
		}
		hp := ptF(h.Pos)
		if geometry.Dist(pos, hp) > hazardSensorRadius {
			continue
		}
		if a.Map != nil {
			if _, blocked := a.Map.WallContact(pos, hp, 0, nil, false); blocked {
				continue
			}
		}
		radius, ok := PublicHazardRadius[h.TemplateID]
		if !ok {
			continue
		}
		if h.Radius > 0 {
			radius = h.Radius
		}
		if old, ok := prevMap[h.ID]; ok && old.TemplateID == h.TemplateID && old.Pos == hp {
			out = append(out, old)
		} else {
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
		found[h.ID] = true
	}
	for _, s := range prior {
		if found[s.ID] {
			continue
		}
		age := nowMS - s.ObservedAt.AtMS
		if age >= 0 && age <= hazardMaxAgeMS {
			out = append(out, s)
		}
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

func segmentDist(start, end, point geometry.Point) float64 {
	dx, dy := end.X-start.X, end.Y-start.Y
	length2 := dx*dx + dy*dy
	fraction := 0.0
	if length2 > 0 {
		fraction = math.Max(0.0, math.Min(1.0, ((point.X-start.X)*dx+(point.Y-start.Y)*dy)/length2))
	}
	return geometry.Dist(geometry.Point{X: start.X + dx*fraction, Y: start.Y + dy*fraction}, point)
}

func hazardRisk(pt geometry.Point, hazards []HazardSample) float64 {
	total := 0.0
	for _, h := range hazards {
		r := h.Radius + hazardSafetyMargin - geometry.Dist(pt, h.Pos)
		if r > 0 {
			total += r
		}
	}
	return total
}

func hazardsCrossed(start, end geometry.Point, hazards []HazardSample) bool {
	for _, h := range hazards {
		if segmentDist(start, end, h.Pos) < h.Radius+hazardSafetyMargin {
			return true
		}
	}
	return false
}

// EvadeHazards returns an immediate sidestep if actor stands inside or walks across any mature warning ring.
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
	if actor.Speed(a, nowMS) <= 0 {
		return geometry.IntPoint{}, false
	}
	pos := actor.PositionAt(nowMS)
	dist := geometry.Dist(pos, goal)
	lookahead := pos
	if dist > 0 {
		frac := math.Min(1.0, 240.0/dist)
		lookahead = geometry.Point{
			X: pos.X + (goal.X-pos.X)*frac,
			Y: pos.Y + (goal.Y-pos.Y)*frac,
		}
	}
	stayRisk := hazardRisk(pos, hazards)
	if stayRisk == 0 && !hazardsCrossed(pos, lookahead, hazards) {
		return geometry.IntPoint{}, false
	}
	water := a.WaterWallRects(nowMS)
	legal := func(pt geometry.Point) bool {
		end := a.Map.WalkEnd(pos, pt, water)
		if float64(end.X) != pt.X || float64(end.Y) != pt.Y {
			return false
		}
		for _, f := range friends {
			if segmentDist(pos, pt, f)+0.01 < math.Min(64.0, geometry.Dist(pos, f)) {
				return false
			}
		}
		if stayRisk == 0 && hazardsCrossed(pos, pt, hazards) {
			return false
		}
		return true
	}

	var points []geometry.Point
	if stayRisk == 0 {
		points = append(points, pos)
	}
	rings := [3]float64{96, 168, 240}
	for _, r := range rings {
		for _, d := range dirs8 {
			norm := math.Max(1.0, math.Hypot(float64(d.X), float64(d.Y)))
			points = append(points, geometry.Point{
				X: float64(pycompat.Round(pos.X + float64(d.X)*r/norm)),
				Y: float64(pycompat.Round(pos.Y + float64(d.Y)*r/norm)),
			})
		}
	}
	type cand struct {
		risk    float64
		penalty float64
		pt      geometry.IntPoint
	}
	var cands []cand
	for _, pt := range points {
		risk := hazardRisk(pt, hazards)
		if !legal(pt) || (stayRisk > 0 && risk > math.Max(0, stayRisk-24.0)) {
			continue
		}
		pen := geometry.Dist(pos, pt)*0.05 + geometry.Dist(pt, goal)*0.025
		cands = append(cands, cand{
			risk:    risk,
			penalty: pen,
			pt:      geometry.IntPoint{X: int(pycompat.Round(pt.X)), Y: int(pycompat.Round(pt.Y))},
		})
	}
	if len(cands) == 0 {
		return geometry.IntPoint{}, false
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].risk != cands[j].risk {
			return cands[i].risk < cands[j].risk
		}
		if cands[i].penalty != cands[j].penalty {
			return cands[i].penalty < cands[j].penalty
		}
		if cands[i].pt.X != cands[j].pt.X {
			return cands[i].pt.X < cands[j].pt.X
		}
		return cands[i].pt.Y < cands[j].pt.Y
	})
	return cands[0].pt, true
}

// ProjectileRisk scores trajectory overlap risk for PRO V3 bullet evasion (bot_elite._projectile_risk).
func ProjectileRisk(start, end geometry.Point, shots []BulletSample, nowMS int64, speed float64) float64 {
	if len(shots) == 0 {
		return 0
	}
	walkTime := math.Max(0.05, geometry.Dist(start, end)/math.Max(1.0, speed))
	risk := 0.0
	for _, s := range shots {
		age := float64(nowMS-s.ObservedAt.AtMS) / 1000.0
		if age < float64(hazardMinAgeMS)/1000.0 || age > 0.8 {
			continue
		}
		speed2 := s.VelX*s.VelX + s.VelY*s.VelY
		if speed2 == 0 {
			continue
		}
		bx := s.Pos.X + s.VelX*age
		by := s.Pos.Y + s.VelY*age
		arrival := ((start.X-bx)*s.VelX + (start.Y-by)*s.VelY) / speed2
		if arrival < -0.1 || arrival > 0.65 {
			continue
		}
		for _, future := range [4]float64{0.12, 0.28, 0.45, 0.60} {
			frac := math.Min(1.0, future/walkTime)
			tx := start.X + (end.X-start.X)*frac
			ty := start.Y + (end.Y-start.Y)*frac
			gap := math.Hypot(tx-(bx+s.VelX*future), ty-(by+s.VelY*future))
			if gap < 88.0 {
				risk += (88.0 - gap) * (1.0 - future*0.5)
			}
		}
	}
	return risk
}
