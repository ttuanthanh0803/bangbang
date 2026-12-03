// Package geometry implements BangBang swept-AABB and circle-contact geometry
// plus 192px spatial indexing ported from geometry.cpp, combat_geometry.py, and battle_map.py.
package geometry

import (
	"math"

	"github.com/bangbang/server-go/internal/pycompat"
)

const (
	// TankContactRadius is the actor contact circle radius in pixels.
	TankContactRadius = 36.0
	// TankMoveHalf is half the 72x72 tank movement footprint.
	TankMoveHalf = 36.0
	// BinSize is the broad-phase spatial index cell width in pixels (192px).
	BinSize = 192.0
	// WalkGridStep is the native tile movement grid pitch (24px).
	WalkGridStep = 24.0
	// WalkBodyPadding is the full-body clearance inset used in walk checks.
	WalkBodyPadding = 35.999

	maxBinEntries = 2_000_000
)

// Point holds continuous 2D pixel coordinates.
type Point struct {
	X float64
	Y float64
}

// IntPoint holds discrete integer pixel coordinates.
type IntPoint struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// Rect holds an axis-aligned rectangle [Left, Top, Right, Bottom].
type Rect struct {
	Left   float64
	Top    float64
	Right  float64
	Bottom float64
}

// PointAt returns the linear interpolation along start -> end at fraction.
func PointAt(start, end Point, fraction float64) Point {
	return Point{
		X: start.X + (end.X-start.X)*fraction,
		Y: start.Y + (end.Y-start.Y)*fraction,
	}
}

// Dist returns Euclidean distance between a and b.
func Dist(a, b Point) float64 {
	return math.Hypot(b.X-a.X, b.Y-a.Y)
}

// RectContact returns the earliest intersection fraction in [0, 1] of segment start->end
// against padded axis-aligned rectangles, matching combat_geometry.rect_contact and geometry.cpp.
func RectContact(start, end Point, rects []Rect, padding float64) (float64, bool) {
	x, y := start.X, start.Y
	dx, dy := end.X-x, end.Y-y
	first := -1.0

	for i := range rects {
		c := rectangleContact(x, y, dx, dy, rects[i], padding)
		if c >= 0.0 && (first < 0.0 || c < first) {
			first = c
			if first == 0.0 {
				return 0.0, true
			}
		}
	}
	if first < 0.0 {
		return 0, false
	}
	return first, true
}

// Keep operations and comparisons in the exact Python/C++ order without reciprocal multiplication.
func rectangleContact(x, y, dx, dy float64, r Rect, padding float64) float64 {
	low := 0.0
	high := 1.0
	if dx == 0.0 {
		if !(r.Left-padding <= x && x <= r.Right+padding) {
			return -1.0
		}
	} else {
		t1 := (r.Left - padding - x) / dx
		t2 := (r.Right + padding - x) / dx
		if t1 > t2 {
			t1, t2 = t2, t1
		}
		if t1 > low {
			low = t1
		}
		if t2 < high {
			high = t2
		}
		if low > high {
			return -1.0
		}
	}

	if dy == 0.0 {
		if !(r.Top-padding <= y && y <= r.Bottom+padding) {
			return -1.0
		}
	} else {
		t1 := (r.Top - padding - y) / dy
		t2 := (r.Bottom + padding - y) / dy
		if t1 > t2 {
			t1, t2 = t2, t1
		}
		if t1 > low {
			low = t1
		}
		if t2 < high {
			high = t2
		}
		if low > high {
			return -1.0
		}
	}
	return low
}

// CircleContact computes the earliest contact fraction in [0, 1] between two linearly
// moving points within distance radius, matching combat_geometry.circle_contact.
func CircleContact(start, end, centerStart, centerEnd Point, radius float64) (float64, bool) {
	x := start.X - centerStart.X
	y := start.Y - centerStart.Y
	dx := (end.X - start.X) - (centerEnd.X - centerStart.X)
	dy := (end.Y - start.Y) - (centerEnd.Y - centerStart.Y)
	c := x*x + y*y - radius*radius
	if c <= 0 {
		return 0.0, true
	}
	a := dx*dx + dy*dy
	b := 2 * (x*dx + y*dy)
	disc := b*b - 4*a*c
	if a == 0 || disc < 0 {
		return 0, false
	}
	t := (-b - math.Sqrt(disc)) / (2 * a)
	if t >= 0 && t <= 1 {
		return t, true
	}
	return 0, false
}

// DistanceToSegment returns the shortest Euclidean distance from pt to line segment [start, end].
// Mirrors Python bot_pro_hazards._segment_distance.
func DistanceToSegment(start, end, pt Point) float64 {
	dx := end.X - start.X
	dy := end.Y - start.Y
	lenSq := dx*dx + dy*dy
	if lenSq == 0 {
		return Dist(start, pt)
	}
	frac := ((pt.X-start.X)*dx + (pt.Y-start.Y)*dy) / lenSq
	frac = math.Max(0.0, math.Min(1.0, frac))
	proj := Point{
		X: start.X + dx*frac,
		Y: start.Y + dy*frac,
	}
	return Dist(proj, pt)
}

// StripHitCircleDistance computes the shortest Euclidean distance from pos to an oriented strip
// extending from start toward dest of length maxLen and half-width halfWidth.
// When distance is <= radius, a circle at pos with that radius intersects the strip (capsule hit test).
// Matches Python gundam_actions and ironman_actions collision math.
func StripHitCircleDistance(pos, start, dest Point, maxLen, halfWidth float64) float64 {
	dx, dy := dest.X-start.X, dest.Y-start.Y
	length := math.Hypot(dx, dy)
	if length == 0 {
		d := Dist(pos, start)
		return math.Max(0.0, d-halfWidth)
	}
	ax, ay := pos.X-start.X, pos.Y-start.Y
	along := (ax*dx + ay*dy) / length
	side := (-ax*dy + ay*dx) / length
	outX := math.Max(0.0, math.Max(-along, along-maxLen))
	outY := math.Max(0.0, math.Abs(side)-halfWidth)
	return math.Hypot(outX, outY)
}

// StripHitCircle performs a capsule hit test: returns true if a circle of given radius centered
// at pos intersects an oriented strip from start toward dest of length maxLen and half-width halfWidth.
func StripHitCircle(pos, start, dest Point, maxLen, halfWidth, radius float64) bool {
	return StripHitCircleDistance(pos, start, dest, maxLen, halfWidth) <= radius
}

// InStrip returns true if point pos lies inside the oriented rectangle extending from start
// toward dest with length and width (exact Python melee_common.in_strip parity).
func InStrip(pos, start, dest Point, length, width float64) bool {
	dx, dy := dest.X-start.X, dest.Y-start.Y
	dist := math.Hypot(dx, dy)
	if dist == 0 {
		return false
	}
	x, y := pos.X-start.X, pos.Y-start.Y
	along := (x*dx + y*dy) / dist
	side := math.Abs(x*dy-y*dx) / dist
	return along >= 0 && along <= length && side <= width/2.0
}

// InCone returns true if point pos is within a circular cone of given radius and angle (in degrees),
// centered at start and pointing toward dest (exact Python melee_common.in_cone parity).
func InCone(pos, start, dest Point, radius, degrees float64) bool {
	if Dist(start, pos) > radius {
		return false
	}
	angle := math.Atan2(pos.Y-start.Y, pos.X-start.X) - math.Atan2(dest.Y-start.Y, dest.X-start.X)
	diff := math.Atan2(math.Sin(angle), math.Cos(angle))
	return math.Abs(diff) <= (degrees/2.0)*(math.Pi/180.0)
}

// AimedPoint returns the continuous point along ray start -> dest at distance.
// If fixed is false, the distance is clamped to at most Dist(start, dest).
// Matches Python melee_common.aimed.
func AimedPoint(start, dest Point, distance float64, fixed bool) Point {
	length := Dist(start, dest)
	if length == 0 {
		return start
	}
	frac := distance / length
	if !fixed && frac > 1.0 {
		frac = 1.0
	}
	return PointAt(start, dest, frac)
}

// Aimed returns discrete integer coordinates along ray start -> dest at distance,
// with half-to-even bankers rounding matching Python melee_common.aimed.
func Aimed(start, dest Point, distance float64, fixed bool) IntPoint {
	pt := AimedPoint(start, dest, distance, fixed)
	return IntPoint{
		X: int(pycompat.Round(pt.X)),
		Y: int(pycompat.Round(pt.Y)),
	}
}

// Angle returns the angle in radians of ray from -> to using math.Atan2(dy, dx).
func Angle(from, to Point) float64 {
	return math.Atan2(to.Y-from.Y, to.X-from.X)
}

// NormalizeAngle wraps an angle in radians into the interval [-pi, pi].
func NormalizeAngle(rad float64) float64 {
	return math.Atan2(math.Sin(rad), math.Cos(rad))
}

// AngleDiff computes the minimal angular difference a - b wrapped into [-pi, pi].
func AngleDiff(a, b float64) float64 {
	return math.Atan2(math.Sin(a-b), math.Cos(a-b))
}

// DegToRad converts degrees to radians.
func DegToRad(deg float64) float64 {
	return deg * (math.Pi / 180.0)
}

// RadToDeg converts radians to degrees.
func RadToDeg(rad float64) float64 {
	return rad * (180.0 / math.Pi)
}

// RotatePoint rotates pt around origin by rad radians counter-clockwise.
func RotatePoint(pt, origin Point, rad float64) Point {
	cosA := math.Cos(rad)
	sinA := math.Sin(rad)
	dx := pt.X - origin.X
	dy := pt.Y - origin.Y
	return Point{
		X: origin.X + dx*cosA - dy*sinA,
		Y: origin.Y + dx*sinA + dy*cosA,
	}
}

// PointsWithinTolerance reports whether two points are within the given pixel tolerance per axis (e.g. ±1px).
func PointsWithinTolerance(a, b Point, tol float64) bool {
	return math.Abs(a.X-b.X) <= tol && math.Abs(a.Y-b.Y) <= tol
}

// VectorAdd returns a + b.
func VectorAdd(a, b Point) Point {
	return Point{X: a.X + b.X, Y: a.Y + b.Y}
}

// VectorSub returns a - b.
func VectorSub(a, b Point) Point {
	return Point{X: a.X - b.X, Y: a.Y - b.Y}
}

// VectorScale returns p scaled by s.
func VectorScale(p Point, s float64) Point {
	return Point{X: p.X * s, Y: p.Y * s}
}

// VectorLen returns Euclidean length of vector p.
func VectorLen(p Point) float64 {
	return math.Hypot(p.X, p.Y)
}

// VectorNormalize returns the unit vector of p, or (0,0) if length is 0.
func VectorNormalize(p Point) Point {
	l := math.Hypot(p.X, p.Y)
	if l == 0 {
		return Point{}
	}
	return Point{X: p.X / l, Y: p.Y / l}
}

// RectIndex provides immutable 192px broad-phase slab contact acceleration matching geometry.cpp.
type RectIndex struct {
	rects  []Rect
	bins   map[uint64][]uint32
	linear bool
	minX   int32
	minY   int32
	maxX   int32
	maxY   int32
}

// NewRectIndex builds a spatial index over rects.
func NewRectIndex(rects []Rect) *RectIndex {
	idx := &RectIndex{
		rects: append([]Rect(nil), rects...),
		minX:  math.MaxInt32,
		minY:  math.MaxInt32,
		maxX:  math.MinInt32,
		maxY:  math.MinInt32,
	}
	if len(idx.rects) == 0 {
		idx.linear = true
		return idx
	}

	var entries uint64
	for _, r := range idx.rects {
		lx := binCoord(r.Left)
		ty := binCoord(r.Top)
		rx := binCoord(r.Right)
		by := binCoord(r.Bottom)
		if lx < idx.minX {
			idx.minX = lx
		}
		if ty < idx.minY {
			idx.minY = ty
		}
		if rx > idx.maxX {
			idx.maxX = rx
		}
		if by > idx.maxY {
			idx.maxY = by
		}
		if !idx.linear {
			entries += uint64(int64(rx)-int64(lx)+1) * uint64(int64(by)-int64(ty)+1)
			if entries > maxBinEntries {
				idx.linear = true
			}
		}
	}

	if !idx.linear {
		idx.bins = make(map[uint64][]uint32, len(idx.rects)*2)
		for i, r := range idx.rects {
			lx := binCoord(r.Left)
			ty := binCoord(r.Top)
			rx := binCoord(r.Right)
			by := binCoord(r.Bottom)
			for x := lx; x <= rx; x++ {
				for y := ty; y <= by; y++ {
					k := binKey(x, y)
					idx.bins[k] = append(idx.bins[k], uint32(i))
				}
			}
		}
	}
	return idx
}

// Contact returns the earliest contact fraction in [0, 1] against any indexed rectangle.
func (idx *RectIndex) Contact(start, end Point, padding float64) (float64, bool) {
	if idx == nil || len(idx.rects) == 0 {
		return 0, false
	}
	dx, dy := end.X-start.X, end.Y-start.Y
	if idx.linear {
		return RectContact(start, end, idx.rects, padding)
	}

	left := max(idx.minX, binCoord(min(start.X, end.X)-padding))
	top := max(idx.minY, binCoord(min(start.Y, end.Y)-padding))
	right := min(idx.maxX, binCoord(max(start.X, end.X)+padding))
	bottom := min(idx.maxY, binCoord(max(start.Y, end.Y)+padding))
	if left > right || top > bottom {
		return 0, false
	}

	cells := uint64(int64(right)-int64(left)+1) * uint64(int64(bottom)-int64(top)+1)
	if cells > uint64(len(idx.bins))*4+64 {
		return RectContact(start, end, idx.rects, padding)
	}

	first := -1.0
	for x := left; x <= right; x++ {
		for y := top; y <= bottom; y++ {
			ids := idx.bins[binKey(x, y)]
			for _, id := range ids {
				c := rectangleContact(start.X, start.Y, dx, dy, idx.rects[id], padding)
				if c >= 0.0 && (first < 0.0 || c < first) {
					first = c
					if first == 0.0 {
						return 0.0, true
					}
				}
			}
		}
	}
	if first < 0.0 {
		return 0, false
	}
	return first, true
}

// ContactExcluding returns the earliest contact fraction while ignoring any rectangle equal to an entry in exclude.
func (idx *RectIndex) ContactExcluding(start, end Point, padding float64, exclude []Rect) (float64, bool) {
	if len(exclude) == 0 {
		return idx.Contact(start, end, padding)
	}
	if idx == nil || len(idx.rects) == 0 {
		return 0, false
	}
	excl := make(map[Rect]struct{}, len(exclude))
	for _, r := range exclude {
		excl[r] = struct{}{}
	}
	dx, dy := end.X-start.X, end.Y-start.Y
	if idx.linear {
		first := -1.0
		for _, r := range idx.rects {
			if _, skip := excl[r]; skip {
				continue
			}
			c := rectangleContact(start.X, start.Y, dx, dy, r, padding)
			if c >= 0.0 && (first < 0.0 || c < first) {
				first = c
				if first == 0.0 {
					return 0.0, true
				}
			}
		}
		if first < 0.0 {
			return 0, false
		}
		return first, true
	}

	left := max(idx.minX, binCoord(min(start.X, end.X)-padding))
	top := max(idx.minY, binCoord(min(start.Y, end.Y)-padding))
	right := min(idx.maxX, binCoord(max(start.X, end.X)+padding))
	bottom := min(idx.maxY, binCoord(max(start.Y, end.Y)+padding))
	if left > right || top > bottom {
		return 0, false
	}

	cells := uint64(int64(right)-int64(left)+1) * uint64(int64(bottom)-int64(top)+1)
	if cells > uint64(len(idx.bins))*4+64 {
		first := -1.0
		for _, r := range idx.rects {
			if _, skip := excl[r]; skip {
				continue
			}
			c := rectangleContact(start.X, start.Y, dx, dy, r, padding)
			if c >= 0.0 && (first < 0.0 || c < first) {
				first = c
				if first == 0.0 {
					return 0.0, true
				}
			}
		}
		if first < 0.0 {
			return 0, false
		}
		return first, true
	}

	first := -1.0
	for x := left; x <= right; x++ {
		for y := top; y <= bottom; y++ {
			for _, id := range idx.bins[binKey(x, y)] {
				r := idx.rects[id]
				if _, skip := excl[r]; skip {
					continue
				}
				c := rectangleContact(start.X, start.Y, dx, dy, r, padding)
				if c >= 0.0 && (first < 0.0 || c < first) {
					first = c
					if first == 0.0 {
						return 0.0, true
					}
				}
			}
		}
	}
	if first < 0.0 {
		return 0, false
	}
	return first, true
}

func binCoord(v float64) int32 {
	return int32(math.Floor(v / BinSize))
}

func binKey(x, y int32) uint64 {
	return (uint64(uint32(x)) << 32) | uint64(uint32(y))
}
