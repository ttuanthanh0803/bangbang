package geometry_test

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
)

type geometryVectors struct {
	RectContacts []struct {
		Name     string       `json:"name"`
		Start    [2]float64   `json:"start"`
		End      [2]float64   `json:"end"`
		Rects    [][4]float64 `json:"rects"`
		Padding  float64      `json:"padding"`
		Expected *float64     `json:"expected"`
	} `json:"rect_contacts"`
	CircleContacts []struct {
		Name        string     `json:"name"`
		Start       [2]float64 `json:"start"`
		End         [2]float64 `json:"end"`
		CenterStart [2]float64 `json:"center_start"`
		CenterEnd   [2]float64 `json:"center_end"`
		Radius      float64    `json:"radius"`
		Expected    *float64   `json:"expected"`
	} `json:"circle_contacts"`
	Maps []struct {
		MapID      int        `json:"map_id"`
		Width      int        `json:"width"`
		Height     int        `json:"height"`
		Bounds     [4]float64 `json:"bounds"`
		Spawn1     [2]int     `json:"spawn_1"`
		Spawn2     [2]int     `json:"spawn_2"`
		WalkProbes []struct {
			Start        [2]float64 `json:"start"`
			Dest         [2]float64 `json:"dest"`
			CanWalkStart bool       `json:"can_walk_start"`
			CanWalkDest  bool       `json:"can_walk_dest"`
			CanWalkStep  bool       `json:"can_walk_step"`
			WalkEnd      [2]int     `json:"walk_end"`
			ClampDest    [2]int     `json:"clamp_dest"`
			ClipMotion   [2]int     `json:"clip_motion"`
			ClearLanding [2]int     `json:"clear_landing"`
			RecoverWalk  *[2]int    `json:"recover_walk"`
		} `json:"walk_probes"`
		WallProbes []struct {
			Start    [2]float64 `json:"start"`
			Dest     [2]float64 `json:"dest"`
			Padding  float64    `json:"padding"`
			Bullets  bool       `json:"bullets"`
			Expected *float64   `json:"expected"`
		} `json:"wall_probes"`
	} `json:"maps"`
}

func assertOptFloatEqual(t *testing.T, label string, got float64, gotOK bool, want *float64) {
	t.Helper()
	if want == nil {
		if gotOK {
			t.Fatalf("%s: got hit %v, want miss", label, got)
		}
		return
	}
	if !gotOK {
		t.Fatalf("%s: got miss, want hit %v", label, *want)
	}
	if math.Abs(got-*want) > 1e-12 {
		t.Fatalf("%s: got %.15g, want %.15g", label, got, *want)
	}
}

func TestGeometryGoldenVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "geometry_vectors.json"))
	if err != nil {
		t.Fatalf("read geometry_vectors.json: %v", err)
	}
	var vec geometryVectors
	if err := json.Unmarshal(raw, &vec); err != nil {
		t.Fatalf("parse geometry_vectors.json: %v", err)
	}

	for _, tc := range vec.RectContacts {
		rects := make([]geometry.Rect, len(tc.Rects))
		for i, r := range tc.Rects {
			rects[i] = geometry.Rect{Left: r[0], Top: r[1], Right: r[2], Bottom: r[3]}
		}
		got, ok := geometry.RectContact(
			geometry.Point{X: tc.Start[0], Y: tc.Start[1]},
			geometry.Point{X: tc.End[0], Y: tc.End[1]},
			rects,
			tc.Padding,
		)
		assertOptFloatEqual(t, "RectContact/"+tc.Name, got, ok, tc.Expected)
	}

	for _, tc := range vec.CircleContacts {
		got, ok := geometry.CircleContact(
			geometry.Point{X: tc.Start[0], Y: tc.Start[1]},
			geometry.Point{X: tc.End[0], Y: tc.End[1]},
			geometry.Point{X: tc.CenterStart[0], Y: tc.CenterStart[1]},
			geometry.Point{X: tc.CenterEnd[0], Y: tc.CenterEnd[1]},
			tc.Radius,
		)
		assertOptFloatEqual(t, "CircleContact/"+tc.Name, got, ok, tc.Expected)
	}

	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load failed: %v", err)
	}

	for _, m := range vec.Maps {
		bm, err := geometry.LoadBattleMap(cat, m.MapID)
		if err != nil {
			t.Fatalf("LoadBattleMap(%d) failed: %v", m.MapID, err)
		}
		if bm.Width != m.Width || bm.Height != m.Height {
			t.Fatalf("map %d size = %dx%d, want %dx%d", m.MapID, bm.Width, bm.Height, m.Width, m.Height)
		}
		wantBounds := geometry.Rect{Left: m.Bounds[0], Top: m.Bounds[1], Right: m.Bounds[2], Bottom: m.Bounds[3]}
		if bm.Bounds != wantBounds {
			t.Fatalf("map %d bounds = %+v, want %+v", m.MapID, bm.Bounds, wantBounds)
		}
		if sp1 := bm.Spawn(1, 0, false); sp1.X != m.Spawn1[0] || sp1.Y != m.Spawn1[1] {
			t.Fatalf("map %d spawn1 = %+v, want %v", m.MapID, sp1, m.Spawn1)
		}
		if sp2 := bm.Spawn(2, 0, false); sp2.X != m.Spawn2[0] || sp2.Y != m.Spawn2[1] {
			t.Fatalf("map %d spawn2 = %+v, want %v", m.MapID, sp2, m.Spawn2)
		}

		for idx, wp := range m.WalkProbes {
			s := geometry.Point{X: wp.Start[0], Y: wp.Start[1]}
			d := geometry.Point{X: wp.Dest[0], Y: wp.Dest[1]}
			if got := bm.CanWalkTo(s); got != wp.CanWalkStart {
				t.Fatalf("map %d probe[%d] CanWalkTo(start)=%v, want %v", m.MapID, idx, got, wp.CanWalkStart)
			}
			if got := bm.CanWalkTo(d); got != wp.CanWalkDest {
				t.Fatalf("map %d probe[%d] CanWalkTo(dest)=%v, want %v", m.MapID, idx, got, wp.CanWalkDest)
			}
			if got := bm.CanWalkStep(s, d, nil); got != wp.CanWalkStep {
				t.Fatalf("map %d probe[%d] CanWalkStep=%v, want %v", m.MapID, idx, got, wp.CanWalkStep)
			}
			if got := bm.WalkEnd(s, geometry.Point{X: d.X + 96, Y: d.Y + 96}, nil); got.X != wp.WalkEnd[0] || got.Y != wp.WalkEnd[1] {
				t.Fatalf("map %d probe[%d] WalkEnd=%+v, want %v", m.MapID, idx, got, wp.WalkEnd)
			}
			if got := bm.ClampTankPosition(d); got.X != wp.ClampDest[0] || got.Y != wp.ClampDest[1] {
				t.Fatalf("map %d probe[%d] ClampTankPosition=%+v, want %v", m.MapID, idx, got, wp.ClampDest)
			}
			if got := bm.ClipTankMotion(s, geometry.Point{X: d.X + 500, Y: d.Y - 500}); got.X != wp.ClipMotion[0] || got.Y != wp.ClipMotion[1] {
				t.Fatalf("map %d probe[%d] ClipTankMotion=%+v, want %v", m.MapID, idx, got, wp.ClipMotion)
			}
			if got := bm.ClearTankLanding(s, geometry.Point{X: d.X + 200, Y: d.Y + 200}, nil); got.X != wp.ClearLanding[0] || got.Y != wp.ClearLanding[1] {
				t.Fatalf("map %d probe[%d] ClearTankLanding=%+v, want %v", m.MapID, idx, got, wp.ClearLanding)
			}
			rec, recOK := bm.RecoverWalkPosition(s, nil, nil)
			if wp.RecoverWalk == nil {
				if recOK {
					t.Fatalf("map %d probe[%d] RecoverWalk=%+v, want nil", m.MapID, idx, rec)
				}
			} else if !recOK || rec.X != (*wp.RecoverWalk)[0] || rec.Y != (*wp.RecoverWalk)[1] {
				t.Fatalf("map %d probe[%d] RecoverWalk=(%+v, %v), want %v", m.MapID, idx, rec, recOK, *wp.RecoverWalk)
			}
		}

		for idx, w := range m.WallProbes {
			got, ok := bm.WallContact(
				geometry.Point{X: w.Start[0], Y: w.Start[1]},
				geometry.Point{X: w.Dest[0], Y: w.Dest[1]},
				w.Padding,
				nil,
				w.Bullets,
			)
			assertOptFloatEqual(t, "WallProbe", got, ok, w.Expected)
			_ = idx
		}
	}
}

func BenchmarkRectIndexContactMap19(b *testing.B) {
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		b.Fatal(err)
	}
	bm, err := geometry.LoadBattleMap(cat, 19)
	if err != nil {
		b.Fatal(err)
	}
	start := geometry.Point{X: 516, Y: 372}
	dest := geometry.Point{X: 2004, Y: 1860}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bm.WallContact(start, dest, 0, nil, true)
	}
}

func BenchmarkCanWalkStepMap19(b *testing.B) {
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		b.Fatal(err)
	}
	bm, err := geometry.LoadBattleMap(cat, 19)
	if err != nil {
		b.Fatal(err)
	}
	start := geometry.Point{X: 516, Y: 372}
	dest := geometry.Point{X: 540, Y: 372}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bm.CanWalkStep(start, dest, nil)
	}
}

func TestDistanceToSegment(t *testing.T) {
	start := geometry.Point{X: 0, Y: 0}
	end := geometry.Point{X: 100, Y: 0}

	// Point projecting onto the segment
	pt := geometry.Point{X: 50, Y: 30}
	if d := geometry.DistanceToSegment(start, end, pt); math.Abs(d-30.0) > 1e-9 {
		t.Fatalf("DistanceToSegment(50, 30) = %v, want 30.0", d)
	}

	// Point before start
	ptBefore := geometry.Point{X: -20, Y: 0}
	if d := geometry.DistanceToSegment(start, end, ptBefore); math.Abs(d-20.0) > 1e-9 {
		t.Fatalf("DistanceToSegment(-20, 0) = %v, want 20.0", d)
	}

	// Point after end
	ptAfter := geometry.Point{X: 130, Y: 40}
	if d := geometry.DistanceToSegment(start, end, ptAfter); math.Abs(d-50.0) > 1e-9 {
		t.Fatalf("DistanceToSegment(130, 40) = %v, want 50.0", d)
	}

	// Degenerate segment (start == end)
	if d := geometry.DistanceToSegment(start, start, pt); math.Abs(d-math.Hypot(50, 30)) > 1e-9 {
		t.Fatalf("DistanceToSegment(start, start, pt) = %v, want %v", d, math.Hypot(50, 30))
	}
}

func TestStripHitCircle(t *testing.T) {
	start := geometry.Point{X: 100, Y: 100}
	dest := geometry.Point{X: 500, Y: 100} // along X, length 400
	maxLen := 400.0
	halfW := 36.0
	radius := geometry.TankContactRadius // 36.0

	// Center inside the strip box
	inside := geometry.Point{X: 200, Y: 110}
	if d := geometry.StripHitCircleDistance(inside, start, dest, maxLen, halfW); d != 0.0 {
		t.Fatalf("StripHitCircleDistance(inside) = %v, want 0", d)
	}
	if !geometry.StripHitCircle(inside, start, dest, maxLen, halfW, radius) {
		t.Fatalf("StripHitCircle(inside) want true")
	}

	// Point outside by 20px perpendicularly (within radius 36)
	nearPerp := geometry.Point{X: 200, Y: 100 + halfW + 20}
	if d := geometry.StripHitCircleDistance(nearPerp, start, dest, maxLen, halfW); math.Abs(d-20.0) > 1e-9 {
		t.Fatalf("StripHitCircleDistance(nearPerp) = %v, want 20.0", d)
	}
	if !geometry.StripHitCircle(nearPerp, start, dest, maxLen, halfW, radius) {
		t.Fatalf("StripHitCircle(nearPerp) want true")
	}

	// Point outside beyond radius (50px > 36px)
	farPerp := geometry.Point{X: 200, Y: 100 + halfW + 50}
	if geometry.StripHitCircle(farPerp, start, dest, maxLen, halfW, radius) {
		t.Fatalf("StripHitCircle(farPerp) want false")
	}

	// Degenerate direction (start == dest)
	if d := geometry.StripHitCircleDistance(start, start, start, maxLen, halfW); d != 0.0 {
		t.Fatalf("StripHitCircleDistance(start == dest) = %v, want 0", d)
	}
}

func TestInStripAndInCone(t *testing.T) {
	start := geometry.Point{X: 0, Y: 0}
	dest := geometry.Point{X: 100, Y: 0}

	// InStrip tests
	if !geometry.InStrip(geometry.Point{X: 50, Y: 10}, start, dest, 100, 40) {
		t.Fatalf("InStrip(50, 10) want true")
	}
	if geometry.InStrip(geometry.Point{X: 50, Y: 25}, start, dest, 100, 40) {
		t.Fatalf("InStrip(50, 25) want false (side 25 > width/2 20)")
	}
	if geometry.InStrip(geometry.Point{X: -5, Y: 0}, start, dest, 100, 40) {
		t.Fatalf("InStrip(-5, 0) want false (behind)")
	}
	if geometry.InStrip(geometry.Point{X: 105, Y: 0}, start, dest, 100, 40) {
		t.Fatalf("InStrip(105, 0) want false (beyond length)")
	}
	if geometry.InStrip(geometry.Point{X: 0, Y: 0}, start, start, 100, 40) {
		t.Fatalf("InStrip(start == dest) want false")
	}

	// InCone tests: cone pointing along +X (angle 0)
	if !geometry.InCone(geometry.Point{X: 50, Y: 0}, start, dest, 100, 90) {
		t.Fatalf("InCone(50, 0) want true")
	}
	// At 45 degrees (half of 90 deg cone)
	at45 := geometry.Point{X: 50, Y: 50} // angle = 45 deg = 90/2
	if !geometry.InCone(at45, start, dest, 100, 90.001) {
		t.Fatalf("InCone(at45) want true")
	}
	// At 60 degrees (> 45 deg)
	at60 := geometry.Point{X: 50, Y: 50 * math.Sqrt(3)}
	if geometry.InCone(at60, start, dest, 200, 90) {
		t.Fatalf("InCone(at60) want false")
	}
	// Beyond radius
	tooFar := geometry.Point{X: 150, Y: 0}
	if geometry.InCone(tooFar, start, dest, 100, 90) {
		t.Fatalf("InCone(tooFar) want false")
	}
}

func TestAimedAndVectorMath(t *testing.T) {
	start := geometry.Point{X: 10, Y: 10}
	dest := geometry.Point{X: 110, Y: 10} // length 100

	// Aimed clamped vs fixed
	ptClamped := geometry.Aimed(start, dest, 50, false)
	if ptClamped.X != 60 || ptClamped.Y != 10 {
		t.Fatalf("Aimed(50, false) = %+v, want (60, 10)", ptClamped)
	}

	ptOverClamped := geometry.Aimed(start, dest, 150, false)
	if ptOverClamped.X != 110 || ptOverClamped.Y != 10 {
		t.Fatalf("Aimed(150, false) = %+v, want (110, 10)", ptOverClamped)
	}

	ptOverFixed := geometry.Aimed(start, dest, 150, true)
	if ptOverFixed.X != 160 || ptOverFixed.Y != 10 {
		t.Fatalf("Aimed(150, true) = %+v, want (160, 10)", ptOverFixed)
	}

	// Angle and NormalizeAngle
	ang := geometry.Angle(start, dest)
	if math.Abs(ang) > 1e-9 {
		t.Fatalf("Angle = %v, want 0", ang)
	}
	if math.Abs(geometry.NormalizeAngle(3*math.Pi)-(-math.Pi)) > 1e-9 && math.Abs(geometry.NormalizeAngle(3*math.Pi)-math.Pi) > 1e-9 {
		t.Fatalf("NormalizeAngle(3pi) = %v", geometry.NormalizeAngle(3*math.Pi))
	}

	// RotatePoint by 90 degrees (pi/2)
	rot := geometry.RotatePoint(geometry.Point{X: 1, Y: 0}, geometry.Point{X: 0, Y: 0}, math.Pi/2)
	if math.Abs(rot.X) > 1e-9 || math.Abs(rot.Y-1.0) > 1e-9 {
		t.Fatalf("RotatePoint = %+v, want (0, 1)", rot)
	}

	// Tolerance check (±1px)
	p1 := geometry.Point{X: 100.5, Y: 200.8}
	p2 := geometry.Point{X: 101.2, Y: 200.1}
	if !geometry.PointsWithinTolerance(p1, p2, 1.0) {
		t.Fatalf("PointsWithinTolerance(p1, p2, 1.0) want true")
	}
	p3 := geometry.Point{X: 100.5, Y: 202.5}
	if geometry.PointsWithinTolerance(p1, p3, 1.0) {
		t.Fatalf("PointsWithinTolerance(p1, p3, 1.0) want false")
	}

	// Vector operations
	v1 := geometry.Point{X: 3, Y: 4}
	if l := geometry.VectorLen(v1); math.Abs(l-5.0) > 1e-9 {
		t.Fatalf("VectorLen = %v, want 5", l)
	}
	vn := geometry.VectorNormalize(v1)
	if math.Abs(vn.X-0.6) > 1e-9 || math.Abs(vn.Y-0.8) > 1e-9 {
		t.Fatalf("VectorNormalize = %+v, want (0.6, 0.8)", vn)
	}
}

func TestBattleMapPortalsAndBounds(t *testing.T) {
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}

	// Map 35 Portals
	bm35, err := geometry.LoadBattleMap(cat, 35)
	if err != nil {
		t.Fatalf("LoadBattleMap(35): %v", err)
	}
	if len(bm35.Portals) != 4 {
		t.Fatalf("map 35 portals count = %d, want 4", len(bm35.Portals))
	}
	p1, ok1 := bm35.Portal(1)
	if !ok1 || p1.Position.X != 318 || p1.Position.Y != 1314 || p1.State != 1 || p1.CooldownMS != 5000 || len(p1.Destinations) != 1 || p1.Destinations[0] != 2 {
		t.Fatalf("map 35 portal 1 = %+v, ok=%v", p1, ok1)
	}
	p2, ok2 := bm35.Portal(2)
	if !ok2 || p2.Position.X != 318 || p2.Position.Y != 765 || p2.State != 0 || len(p2.Destinations) != 0 {
		t.Fatalf("map 35 portal 2 = %+v, ok=%v", p2, ok2)
	}
	p3, ok3 := bm35.Portal(3)
	if !ok3 || p3.Position.X != 2085 || p3.Position.Y != 1098 || p3.State != 1 || len(p3.Destinations) != 1 || p3.Destinations[0] != 4 {
		t.Fatalf("map 35 portal 3 = %+v, ok=%v", p3, ok3)
	}
	p4, ok4 := bm35.Portal(4)
	if !ok4 || p4.Position.X != 2085 || p4.Position.Y != 1664 || p4.State != 0 || len(p4.Destinations) != 0 {
		t.Fatalf("map 35 portal 4 = %+v, ok=%v", p4, ok4)
	}
	if _, okInvalid := bm35.Portal(999); okInvalid {
		t.Fatalf("map 35 portal 999 should not exist")
	}

	// Map 40 Portals
	bm40, err := geometry.LoadBattleMap(cat, 40)
	if err != nil {
		t.Fatalf("LoadBattleMap(40): %v", err)
	}
	if len(bm40.Portals) != 2 {
		t.Fatalf("map 40 portals count = %d, want 2", len(bm40.Portals))
	}
	p40_1, ok40_1 := bm40.Portal(1)
	if !ok40_1 || p40_1.Position.X != 1092 || p40_1.Position.Y != 132 || p40_1.CooldownMS != 1000 || len(p40_1.Destinations) != 1 || p40_1.Destinations[0] != 2 {
		t.Fatalf("map 40 portal 1 = %+v, ok=%v", p40_1, ok40_1)
	}

	// Map 1 Air Drops
	bm1, err := geometry.LoadBattleMap(cat, 1)
	if err != nil {
		t.Fatalf("LoadBattleMap(1): %v", err)
	}
	if len(bm1.AirDrops) != 3 {
		t.Fatalf("map 1 air drops count = %d, want 3", len(bm1.AirDrops))
	}
	wantAirDrops := []geometry.IntPoint{{X: 1092, Y: 708}, {X: 1884, Y: 276}, {X: 276, Y: 1140}}
	for i, want := range wantAirDrops {
		if bm1.AirDrops[i] != want {
			t.Fatalf("map 1 air drop %d = %+v, want %+v", i, bm1.AirDrops[i], want)
		}
	}

	// Inside, InsideInt, WalkBounds, ClampTankPositionInt
	if !bm1.Inside(geometry.Point{X: 100, Y: 100}) || !bm1.InsideInt(geometry.IntPoint{X: 100, Y: 100}) {
		t.Fatalf("Inside(100, 100) want true")
	}
	if bm1.Inside(geometry.Point{X: -1, Y: 100}) || bm1.InsideInt(geometry.IntPoint{X: -1, Y: 100}) {
		t.Fatalf("Inside(-1, 100) want false")
	}
	if bm1.Inside(geometry.Point{X: float64(bm1.Width + 1), Y: 100}) || bm1.InsideInt(geometry.IntPoint{X: bm1.Width + 1, Y: 100}) {
		t.Fatalf("Inside(width+1, 100) want false")
	}
	if !bm1.WalkBounds(geometry.Point{X: 100, Y: 100}) {
		t.Fatalf("WalkBounds(100, 100) want true")
	}
	clamped := bm1.ClampTankPositionInt(geometry.IntPoint{X: 0, Y: 0})
	if clamped.X != int(bm1.Bounds.Left) || clamped.Y != int(bm1.Bounds.Top) {
		t.Fatalf("ClampTankPositionInt(0, 0) = %+v, want (%d, %d)", clamped, int(bm1.Bounds.Left), int(bm1.Bounds.Top))
	}

	// Map 402 PVE Barriers
	bm402, err := geometry.LoadBattleMap(cat, 402)
	if err != nil {
		t.Fatalf("LoadBattleMap(402): %v", err)
	}
	if len(bm402.Data.PVEBarriers) != 1 {
		t.Fatalf("map 402 PVEBarriers count = %d, want 1", len(bm402.Data.PVEBarriers))
	}
	if bm402.Data.PVEBarriers[0].Point != 3 {
		t.Fatalf("map 402 PVEBarrier point = %d, want 3", bm402.Data.PVEBarriers[0].Point)
	}
}

func TestCombatGeometryPythonOracle(t *testing.T) {
	// Python oracle:
	// strip_dist((250, 210), (100, 100), (300, 300), 250, 36) == 0.0
	// in_strip((250, 210), (100, 100), (300, 300), 250, 72) == True
	// in_cone((250, 210), (100, 100), (300, 300), 300, 60) == True
	pos := geometry.Point{X: 250, Y: 210}
	start := geometry.Point{X: 100, Y: 100}
	dest := geometry.Point{X: 300, Y: 300}
	if d := geometry.StripHitCircleDistance(pos, start, dest, 250, 36); d != 0.0 {
		t.Fatalf("StripHitCircleDistance diag = %v, want 0.0", d)
	}
	if !geometry.InStrip(pos, start, dest, 250, 72) {
		t.Fatalf("InStrip diag want true")
	}
	if !geometry.InCone(pos, start, dest, 300, 60) {
		t.Fatalf("InCone diag want true")
	}
	// Python half-even rounding in Aimed: 100.5 -> 100, 101.5 -> 102 (with power-of-2 dest=256)
	if got := geometry.Aimed(geometry.Point{X: 0, Y: 0}, geometry.Point{X: 256, Y: 0}, 100.5, true); got.X != 100 {
		t.Fatalf("Aimed(100.5).X = %d, want 100 (banker's rounding)", got.X)
	}
	if got := geometry.Aimed(geometry.Point{X: 0, Y: 0}, geometry.Point{X: 256, Y: 0}, 101.5, true); got.X != 102 {
		t.Fatalf("Aimed(101.5).X = %d, want 102 (banker's rounding)", got.X)
	}
}
