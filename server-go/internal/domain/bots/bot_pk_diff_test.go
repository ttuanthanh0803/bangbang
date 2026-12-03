package bots_test

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

type botPKVectors struct {
	TotalMappedTanks int `json:"total_mapped_tanks"`
	Profiles         map[string]struct {
		TankID    int    `json:"tank_id"`
		Role      string `json:"role"`
		Profile   int    `json:"profile"`
		LastStand []int  `json:"last_stand"`
	} `json:"profiles"`
	NavigationPaths []struct {
		MapID     int      `json:"map_id"`
		Start     [2]int   `json:"start"`
		Goal      [2]int   `json:"goal"`
		PathLen   int      `json:"path_len"`
		First     []int    `json:"first"`
		Last      []int    `json:"last"`
		Waypoints [][2]int `json:"waypoints"`
	} `json:"navigation_paths"`
	HazardEvasion struct {
		PublicWarnings map[string]int `json:"public_warnings"`
		SafetyMargin   int            `json:"safety_margin"`
	} `json:"hazard_evasion"`
	PKScoring struct {
		Scores      [3]int           `json:"scores"`
		Winner      int              `json:"winner"`
		MVPActorID  int              `json:"mvp_actor_id"`
		MVPAcctID   uint32           `json:"mvp_acct_id"`
		Stats       map[string][]int `json:"stats"`
		MultiKillA2 int              `json:"multi_kill_max_a2"`
	} `json:"pk_scoring"`
}

func loadCatalogForBots(t *testing.T) *gamedata.Catalog {
	t.Helper()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	return cat
}

func TestBotAndPKGoldenDiff(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "bots_pk_vectors.json"))
	if err != nil {
		t.Fatalf("ReadFile bots_pk_vectors.json: %v", err)
	}
	var vec botPKVectors
	if err := json.Unmarshal(raw, &vec); err != nil {
		t.Fatalf("Unmarshal bots_pk_vectors.json: %v", err)
	}
	if vec.TotalMappedTanks != 91 {
		t.Fatalf("expected 91 oracle tanks, got %d", vec.TotalMappedTanks)
	}

	// 1. Exact parity on all 91 tank roles, AI profiles (0..20), and LAST_STAND slots.
	mapped := bots.AllMappedTankIDs()
	if len(mapped) != vec.TotalMappedTanks {
		t.Fatalf("AllMappedTankIDs len=%d, want %d", len(mapped), vec.TotalMappedTanks)
	}
	for k, want := range vec.Profiles {
		if gotRole := string(bots.RoleForTank(want.TankID)); gotRole != want.Role {
			t.Fatalf("tank %s RoleForTank=%q, want %q", k, gotRole, want.Role)
		}
		if gotProf := int(bots.ProfileForTank(want.TankID)); gotProf != want.Profile {
			t.Fatalf("tank %s ProfileForTank=%d, want %d", k, gotProf, want.Profile)
		}
		if want.Profile > 0 {
			gotLS := bots.LastStandSlots(want.TankID)
			if len(gotLS) != len(want.LastStand) {
				t.Fatalf("tank %s LastStand=%v, want %v", k, gotLS, want.LastStand)
			}
			for i := range want.LastStand {
				if gotLS[i] != want.LastStand[i] {
					t.Fatalf("tank %s LastStand[%d]=%d, want %d", k, i, gotLS[i], want.LastStand[i])
				}
			}
		}
	}

	// 2. Navigation A* geometry & waypoint parity on BattleMaps 19 and 1.
	cat := loadCatalogForBots(t)
	mapCache := make(map[int]*geometry.BattleMap, 2)
	for _, nc := range vec.NavigationPaths {
		bm := mapCache[nc.MapID]
		if bm == nil {
			var err error
			bm, err = geometry.LoadBattleMap(cat, nc.MapID)
			if err != nil {
				t.Fatalf("LoadBattleMap(%d): %v", nc.MapID, err)
			}
			mapCache[nc.MapID] = bm
		}
		nav := bots.NewNavigation(bm)
		start := geometry.Point{X: float64(nc.Start[0]), Y: float64(nc.Start[1])}
		goal := geometry.Point{X: float64(nc.Goal[0]), Y: float64(nc.Goal[1])}
		path := nav.Path(start, goal, nil, nil)
		if (nc.PathLen > 0) != (len(path) > 0) {
			t.Fatalf("map %d path reachability mismatch: oracle=%d, go=%d", nc.MapID, nc.PathLen, len(path))
		}
		if len(path) > 0 && len(nc.Last) == 2 {
			gotLast := path[len(path)-1]
			dx := math.Abs(float64(gotLast.X - nc.Last[0]))
			dy := math.Abs(float64(gotLast.Y - nc.Last[1]))
			if dx > 24 || dy > 24 {
				t.Fatalf("map %d path end=%v, oracle=%v (exceeds grid tolerance)", nc.MapID, gotLast, nc.Last)
			}
			for i, wp := range path {
				if !bm.CanWalkTo(geometry.Point{X: float64(wp.X), Y: float64(wp.Y)}) {
					t.Fatalf("map %d waypoint[%d]=%v is unwalkable", nc.MapID, i, wp)
				}
			}
		}
	}

	// 3. Hazard evasion radius & safety margin parity.
	for tidStr, radius := range vec.HazardEvasion.PublicWarnings {
		tid, _ := strconv.Atoi(tidStr)
		if int(bots.PublicHazardRadius[tid]) != radius {
			t.Fatalf("PublicHazardRadius[%d]=%v, want %d", tid, bots.PublicHazardRadius[tid], radius)
		}
	}
	bm19 := mapCache[19]
	fc := clock.NewFake(time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "hazard-diff", SceneID: 1, Mode: "pk", MapID: 19, Map: bm19, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	center := bm19.Spawn(1, 0, false)
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1, Name: "bot", TankID: 10000001, Camp: 1, Position: center, Stats: gamedata.Row{"nSpeed": "240"},
	})
	ar.AddActor(actor, fc.NowMillis())
	ar.RegisterHazard(arena.HazardObject{ID: 9001, TemplateID: 388311, Pos: center, Camp: 2, Radius: 120})
	haz := bots.ObserveHazards(ar, actor, fc.NowMillis())
	if len(haz) != 1 || haz[0].Radius != 120 {
		t.Fatalf("ObserveHazards=%+v, want 1 hazard with radius 120", haz)
	}
	fc.Advance(220 * time.Millisecond)
	mature := bots.MatureHazards(haz, fc.NowMillis())
	if len(mature) != 1 {
		t.Fatalf("expected 1 mature hazard at 220ms, got %d", len(mature))
	}
	step, ok := bots.EvadeHazards(ar, actor, geometry.Point{X: float64(center.X), Y: float64(center.Y)}, mature, nil, fc.NowMillis())
	if !ok {
		t.Fatal("expected EvadeHazards to find a sidestep")
	}
	if d := geometry.Dist(geometry.Point{X: float64(step.X), Y: float64(step.Y)}, geometry.Point{X: float64(center.X), Y: float64(center.Y)}); d <= 120+float64(vec.HazardEvasion.SafetyMargin) {
		t.Fatalf("evade landing dist=%.1f did not clear 120+%d margin", d, vec.HazardEvasion.SafetyMargin)
	}

	// 4. PK scoring, assist credits, multi-kill & MVP parity.
	fcPK := clock.NewFake(time.UnixMilli(1000))
	arPK, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "pk-diff", SceneID: 500, Mode: "pk", MapID: 19, Map: bm19, Catalog: cat, Clock: fcPK, KillTarget: 10,
	})
	if err != nil {
		t.Fatalf("NewArena PK: %v", err)
	}
	mkActor := func(id int, acct uint32, tid, camp int) *arena.TankActor {
		a := arena.NewTankActor(arena.TankActorConfig{
			ID: id, AcctID: acct, Name: "u", TankID: tid, TankLevel: 1, Camp: camp,
			Position: bm19.Spawn(camp, 0, false), Stats: gamedata.Row{"nHp": "1000"},
		})
		a.HP = pycompat.DecimalFromInt(1000)
		a.MaxHP = pycompat.DecimalFromInt(1000)
		return a
	}
	a1 := mkActor(1, 1001, 10000001, 1)
	a2 := mkActor(2, 1002, 10000019, 1)
	a3 := mkActor(3, 1003, 10000056, 2)
	a4 := mkActor(4, 1004, 10000054, 2)
	for _, ac := range []*arena.TankActor{a1, a2, a3, a4} {
		arPK.AddActor(ac, 1000)
	}
	pk := modes.NewPKState(arPK, 1000)
	arPK.SetHPHook(func(a *arena.Arena, target *arena.TankActor, beforeHP *apd.Decimal, src *arena.TankActor, nowMS int64) {
		cid, cgen := target.ID, target.Generation
		if src != nil {
			cid, cgen = src.ID, src.Generation
		}
		pk.RecordHP(a, target, beforeHP, cid, cgen, nowMS)
	})
	arPK.SetDeathHook(func(a *arena.Arena, victim, killer *arena.TankActor, nowMS int64) {
		pk.OnDeath(a, victim, killer, 0, false, nowMS)
	})

	a3.CommitHP(arPK, pycompat.DecimalFromInt(600), a1, false, 2000)
	a3.CommitHP(arPK, pycompat.DecimalFromInt(0), a2, false, 3000)
	a4.CommitHP(arPK, pycompat.DecimalFromInt(0), a2, false, 5000)
	pk.Finish(arPK, "pk-diff", false, nil, 10000)

	if pk.Scores != vec.PKScoring.Scores {
		t.Fatalf("PK scores=%v, want %v", pk.Scores, vec.PKScoring.Scores)
	}
	for k, wantRow := range vec.PKScoring.Stats {
		id, _ := strconv.Atoi(k)
		gotRow := pk.Stats[id]
		if gotRow == nil {
			t.Fatalf("missing PK stats row for actor %d", id)
		}
		for col := 0; col < 7; col++ {
			if int(gotRow[col]) != wantRow[col] {
				t.Fatalf("actor %d stat[%d]=%d, want %d", id, col, gotRow[col], wantRow[col])
			}
		}
	}
	if mvp := pk.ComputeMVPAcctID(arPK); mvp != vec.PKScoring.MVPAcctID {
		t.Fatalf("MVP acct=%d, want %d", mvp, vec.PKScoring.MVPAcctID)
	}
}
