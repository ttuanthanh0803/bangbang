package bots_test

import (
	"path/filepath"
	"sync"
	"testing"

	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
)

func loadCatalogForNav(tb testing.TB) *gamedata.Catalog {
	tb.Helper()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		tb.Fatalf("gamedata.Load: %v", err)
	}
	return cat
}

func TestStaticNavGraphCopyOnWriteIsolation(t *testing.T) {
	cat := loadCatalogForNav(t)
	bm1, err := geometry.LoadBattleMap(cat, 19)
	if err != nil {
		t.Fatalf("LoadBattleMap(19): %v", err)
	}
	bm2, err := geometry.LoadBattleMap(cat, 19)
	if err != nil {
		t.Fatalf("LoadBattleMap(19) #2: %v", err)
	}
	if len(bm1.Data.WalkObjectRects) == 0 {
		t.Fatal("expected map 19 to have dynamic WalkObjectRects")
	}

	nav1 := bots.NewNavigation(bm1)
	nav2 := bots.NewNavigation(bm2)

	// Remove dynamic obstacles in arena 1 only; find a grid point that was blocked
	// by dynamic WalkObjectRects before removal and becomes walkable afterwards.
	bm1.RemoveObjects(bm1.Data.WalkObjectRects)
	nav1.RemoveObstacles()

	var obsGrid geometry.IntPoint
	foundObs := false
	for _, r := range bm1.Data.WalkObjectRects {
		cx := bots.Snap(geometry.Point{X: (r.Left + r.Right) / 2, Y: (r.Top + r.Bottom) / 2})
		for dx := -2; dx <= 2 && !foundObs; dx++ {
			for dy := -2; dy <= 2 && !foundObs; dy++ {
				cand := geometry.IntPoint{X: cx.X + dx*bots.GridStep, Y: cx.Y + dy*bots.GridStep}
				if !nav2.CanWalk(cand) && nav1.CanWalk(cand) {
					obsGrid = cand
					foundObs = true
				}
			}
		}
		if foundObs {
			break
		}
	}
	if !foundObs {
		t.Fatal("failed to find a WalkObjectRects grid point freed by RemoveObjects on map 19")
	}

	if bm1.IsPristineCatalogMap() {
		t.Fatal("expected bm1.IsPristineCatalogMap() == false after RemoveObjects")
	}
	if !bm2.IsPristineCatalogMap() {
		t.Fatal("expected bm2.IsPristineCatalogMap() == true")
	}
	if !nav1.CanWalk(obsGrid) {
		t.Fatalf("expected nav1.CanWalk(%+v) == true after RemoveObjects + RemoveObstacles", obsGrid)
	}
	if nav2.CanWalk(obsGrid) {
		t.Fatalf("expected nav2.CanWalk(%+v) to remain false without static graph pollution", obsGrid)
	}

	var wg sync.WaitGroup
	start := geometry.Point{X: float64(bm2.Spawn(1, 0, false).X), Y: float64(bm2.Spawn(1, 0, false).Y)}
	goal := geometry.Point{X: float64(bm2.Spawn(2, 0, false).X), Y: float64(bm2.Spawn(2, 0, false).Y)}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			localBM, err := geometry.LoadBattleMap(cat, 19)
			if err != nil {
				t.Errorf("LoadBattleMap concurrent: %v", err)
				return
			}
			localNav := bots.NewNavigation(localBM)
			if localNav.CanWalk(obsGrid) {
				t.Errorf("expected fresh Navigation on map 19 to remain blocked at %+v", obsGrid)
			}
			if p := localNav.Path(start, goal, nil, nil); len(p) == 0 {
				t.Errorf("expected non-empty path on map 19")
			}
		}()
	}
	wg.Wait()
}

func BenchmarkNewNavigationAndPath(b *testing.B) {
	cat := loadCatalogForNav(b)
	bmTemplate, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		b.Fatalf("LoadBattleMap(101): %v", err)
	}
	start := geometry.Point{X: float64(bmTemplate.Spawn(1, 0, false).X), Y: float64(bmTemplate.Spawn(1, 0, false).Y)}
	goal := geometry.Point{X: float64(bmTemplate.Spawn(2, 0, false).X), Y: float64(bmTemplate.Spawn(2, 0, false).Y)}
	// Warm up static cache once before measuring per-call NewNavigation + Path cost.
	warmNav := bots.NewNavigation(bmTemplate)
	_ = warmNav.Path(start, goal, nil, nil)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bm := geometry.NewBattleMap(bmTemplate.Data)
		nav := bots.NewNavigation(bm)
		path := nav.Path(start, goal, nil, nil)
		if len(path) == 0 {
			b.Fatal("empty path")
		}
	}
}
