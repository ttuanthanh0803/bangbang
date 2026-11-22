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
