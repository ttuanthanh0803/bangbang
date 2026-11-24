package tanks_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

type scenarioActorSpec struct {
	ObjectID     int    `json:"object_id"`
	TankID       int    `json:"tank_id"`
	TankLevel    int    `json:"tank_level"`
	TankStrength int    `json:"tank_strength"`
	Camp         int    `json:"camp"`
	Name         string `json:"name"`
	Position     [2]int `json:"position"`
}

type scenarioInputSpec struct {
	AtMS      int64  `json:"at_ms"`
	ActorID   int    `json:"actor_id"`
	Kind      string `json:"kind"`
	Direction uint8  `json:"direction"`
	Slot      uint8  `json:"slot"`
	TargetID  uint32 `json:"target_id"`
	Start     []int  `json:"start"`
	Dest      []int  `json:"dest"`
}

type scenarioSpec struct {
	Name         string `json:"name"`
	MapID        int    `json:"map_id"`
	StartMS      int64  `json:"start_ms"`
	EndMS        int64  `json:"end_ms"`
	StepMS       int64  `json:"step_ms"`
	Seed         int64  `json:"seed"`
	RNGOverrides *struct {
		RandomFloats []float64 `json:"random_floats"`
	} `json:"rng_overrides"`
	Actors []scenarioActorSpec `json:"actors"`
	Inputs []scenarioInputSpec `json:"inputs"`
}

type goldenFrame struct {
	AtMS    int64                   `json:"at_ms"`
	Trigger string                  `json:"trigger"`
	Actors  []arena.ObservableActor `json:"actors"`
}

type goldenTrace struct {
	Scenario string        `json:"scenario"`
	MapID    int           `json:"map_id"`
	Seed     int64         `json:"seed"`
	StartMS  int64         `json:"start_ms"`
	Frames   []goldenFrame `json:"frames"`
}

var (
	tankTestCatOnce sync.Once
	tankTestCat     *gamedata.Catalog
	tankTestCatErr  error
)

func loadCatalogForTanks(t *testing.T) *gamedata.Catalog {
	t.Helper()
	tankTestCatOnce.Do(func() {
		tankTestCat, tankTestCatErr = gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	})
	if tankTestCatErr != nil {
		t.Fatalf("gamedata.Load: %v", tankTestCatErr)
	}
	return tankTestCat
}

func runGoldenDiffScenario(t *testing.T, cat *gamedata.Catalog, name string) {
	t.Helper()
	scPath := filepath.Join("..", "..", "..", "..", "tools", "golden_capture", "scenarios", name+".json")
	trPath := filepath.Join("..", "..", "..", "testdata", "golden", "combat", name+".trace.json")

	scRaw, err := os.ReadFile(scPath)
	if err != nil {
		t.Fatalf("read scenario %s: %v", scPath, err)
	}
	trRaw, err := os.ReadFile(trPath)
	if err != nil {
		t.Fatalf("read trace %s: %v", trPath, err)
	}

	var sc scenarioSpec
	if err := json.Unmarshal(scRaw, &sc); err != nil {
		t.Fatalf("parse scenario %s: %v", name, err)
	}
	var tr goldenTrace
	if err := json.Unmarshal(trRaw, &tr); err != nil {
		t.Fatalf("parse trace %s: %v", name, err)
	}

	bm, err := geometry.LoadBattleMap(cat, sc.MapID)
	if err != nil {
		t.Fatalf("LoadBattleMap(%d): %v", sc.MapID, err)
	}
	var overrides []float64
	if sc.RNGOverrides != nil {
		overrides = sc.RNGOverrides.RandomFloats
	}
	fc := clock.NewFake(time.UnixMilli(sc.StartMS))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID:       "diff-" + name,
		SceneID:       1001,
		Mode:          "diff",
		MapID:         sc.MapID,
		Map:           bm,
		Catalog:       cat,
		Clock:         fc,
		RNG:           pycompat.NewPythonRandom(sc.Seed, overrides),
		MaxDurationMS: sc.EndMS + 60000,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}

	for _, ac := range sc.Actors {
		stats, err := cat.TankStats(ac.TankID, ac.TankLevel, ac.TankStrength)
		if err != nil {
			t.Fatalf("TankStats(%d): %v", ac.TankID, err)
		}
		acctID := uint32(88888888)
		human := false
		if ac.ObjectID == 1 {
			acctID = 30000791
			human = true
		}
		actor := arena.NewTankActor(arena.TankActorConfig{
			ID:           ac.ObjectID,
			AcctID:       acctID,
			Name:         ac.Name,
			TankID:       ac.TankID,
			TankLevel:    ac.TankLevel,
			TankStrength: ac.TankStrength,
			Camp:         ac.Camp,
			Human:        human,
			Position:     geometry.IntPoint{X: ac.Position[0], Y: ac.Position[1]},
			Stats:        stats,
			Behavior:     tanks.NewBehavior(ac.TankID, cat),
		})
		ar.AddActorQueued(actor, sc.StartMS)
	}

	inputsByMS := make(map[int64][]scenarioInputSpec)
	for _, inp := range sc.Inputs {
		inputsByMS[inp.AtMS] = append(inputsByMS[inp.AtMS], inp)
	}
	framesByKey := make(map[int64]goldenFrame, len(tr.Frames))
	for _, f := range tr.Frames {
		framesByKey[f.AtMS] = f
	}

	// Step through init at start_ms, then every 20ms step + input timestamp identically to combat_runner.py.
	ar.Step(sc.StartMS)
	if f, ok := framesByKey[sc.StartMS]; ok {
		assertSnapshotMatches(t, name, f, ar.Snapshot(sc.StartMS))
	}

	endMS := sc.StartMS + sc.EndMS
	tickSet := make(map[int64]struct{})
	for ts := sc.StartMS + sc.StepMS; ts <= endMS; ts += sc.StepMS {
		tickSet[ts] = struct{}{}
	}
	for ts := range inputsByMS {
		if ts > sc.StartMS && ts <= endMS {
			tickSet[ts] = struct{}{}
		}
	}
	allTicks := make([]int64, 0, len(tickSet))
	for ts := range tickSet {
		allTicks = append(allTicks, ts)
	}
	for i := 0; i < len(allTicks); i++ {
		for j := i + 1; j < len(allTicks); j++ {
			if allTicks[j] < allTicks[i] {
				allTicks[i], allTicks[j] = allTicks[j], allTicks[i]
			}
		}
	}

	for _, now := range allTicks {
		fc.Set(time.UnixMilli(now))
		ar.Step(now)
		for _, inp := range inputsByMS[now] {
			if inp.Kind == "tick" {
				continue
			}
			actor, ok := ar.Actor(inp.ActorID)
			if !ok {
				t.Fatalf("%s at %dms: missing actor %d", name, now, inp.ActorID)
			}
			mid, payload := encodeScenarioInput(t, inp, actor, ar.SceneID, now)
			ar.HandleInput(inp.ActorID, mid, payload, now)
		}
		if f, ok := framesByKey[now]; ok {
			assertSnapshotMatches(t, name, f, ar.Snapshot(now))
		}
	}

	fc.Set(time.UnixMilli(endMS))
	ar.Step(endMS)
	if len(tr.Frames) > 0 {
		last := tr.Frames[len(tr.Frames)-1]
		assertSnapshotMatches(t, name, last, ar.Snapshot(last.AtMS))
	}
}

func encodeScenarioInput(t *testing.T, inp scenarioInputSpec, actor *arena.TankActor, sceneID uint32, nowMS int64) (uint16, []byte) {
	t.Helper()
	pos := actor.PositionAt(nowMS)
	sx, sy := int(pycompat.Round(pos.X)), int(pycompat.Round(pos.Y))
	if len(inp.Start) == 2 {
		sx, sy = inp.Start[0], inp.Start[1]
	}
	dx, dy := sx, sy
	if len(inp.Dest) == 2 {
		dx, dy = inp.Dest[0], inp.Dest[1]
	}
	switch inp.Kind {
	case "move":
		return protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
			X:         uint16(sx),
			Y:         uint16(sy),
			Direction: inp.Direction,
			SceneID:   sceneID,
		})
	case "basic":
		return protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: sceneID,
			SX:      int16(sx),
			SY:      int16(sy),
			DX:      int16(dx),
			DY:      int16(dy),
		})
	case "skill":
		return protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID:  sceneID,
			TargetID: inp.TargetID,
			Slot:     inp.Slot,
			DX:       int16(dx),
			DY:       int16(dy),
		})
	default:
		t.Fatalf("unsupported scenario input kind %q", inp.Kind)
		return 0, nil
	}
}

func assertSnapshotMatches(t *testing.T, scenario string, want goldenFrame, got arena.ObservableFrame) {
	t.Helper()
	if len(got.Actors) != len(want.Actors) {
		t.Fatalf("%s @ %dms (%s): actor count mismatch got=%d want=%d", scenario, want.AtMS, want.Trigger, len(got.Actors), len(want.Actors))
	}
	for i, w := range want.Actors {
		g := got.Actors[i]
		sameObj := g.ObjectID == w.ObjectID
		if !sameObj && w.ObjectID >= (1<<26) && g.ObjectID >= (1<<26) {
			sameObj = (g.ObjectID >> 26) == (w.ObjectID >> 26)
		}
		if !sameObj || g.TankID != w.TankID || g.Camp != w.Camp || g.Alive != w.Alive {
			t.Fatalf("%s @ %dms actor[%d]: identity/alive mismatch got=%+v want=%+v", scenario, want.AtMS, i, g, w)
		}
		if g.HP != w.HP || g.MaxHP != w.MaxHP {
			t.Fatalf("%s @ %dms actor[%d] (tank=%d): bit-exact HP mismatch got=%s/%s want=%s/%s",
				scenario, want.AtMS, i, w.TankID, g.HP, g.MaxHP, w.HP, w.MaxHP)
		}
		dx := g.Position[0] - w.Position[0]
		dy := g.Position[1] - w.Position[1]
		if dx < -1 || dx > 1 || dy < -1 || dy > 1 {
			t.Fatalf("%s @ %dms actor[%d] (tank=%d): position out of +-1px tolerance got=%v want=%v",
				scenario, want.AtMS, i, w.TankID, g.Position, w.Position)
		}
		if len(g.Shields) != len(w.Shields) {
			t.Fatalf("%s @ %dms actor[%d]: shields len got=%+v want=%+v", scenario, want.AtMS, i, g.Shields, w.Shields)
		}
		for sIdx, ws := range w.Shields {
			gs := g.Shields[sIdx]
			if gs != ws {
				t.Fatalf("%s @ %dms actor[%d] shield[%d]: got=%+v want=%+v", scenario, want.AtMS, i, sIdx, gs, ws)
			}
		}
		if len(g.Buffs) != len(w.Buffs) {
			t.Fatalf("%s @ %dms actor[%d]: buffs len got=%+v want=%+v", scenario, want.AtMS, i, g.Buffs, w.Buffs)
		}
		for bIdx, wb := range w.Buffs {
			gb := g.Buffs[bIdx]
			if gb != wb {
				t.Fatalf("%s @ %dms actor[%d] buff[%d]: got=%+v want=%+v", scenario, want.AtMS, i, bIdx, gb, wb)
			}
		}
		if len(g.Cooldowns) != len(w.Cooldowns) {
			t.Fatalf("%s @ %dms actor[%d] cooldowns len: got=%v want=%v",
				scenario, want.AtMS, i, g.Cooldowns, w.Cooldowns)
		}
		for k, wVal := range w.Cooldowns {
			gVal, ok := g.Cooldowns[k]
			if !ok || gVal != wVal {
				t.Fatalf("%s @ %dms actor[%d] cooldown[%s]: got=%d want=%d (all got=%v want=%v)",
					scenario, want.AtMS, i, k, gVal, wVal, g.Cooldowns, w.Cooldowns)
			}
		}
	}
}

func TestGoldenDiffAllM2Scenarios(t *testing.T) {
	cat := loadCatalogForTanks(t)
	scenarios := []string{
		"sample_1v1_basic",
		"sample_1v1_buff",
		"sample_1v1_skill",
		"ironman_10000001",
		"gundam_10000019",
		"quanvu_10000056",
		"panther_10000100",
		"assassin_10000048",
		"pumpkin_10000052",
		"thuytinh_10000079",
		"aquaman_10000110",
		"noel_10000054",
		"kakashi_10000055",
	}
	for _, sc := range scenarios {
		sc := sc
		t.Run(sc, func(t *testing.T) {
			runGoldenDiffScenario(t, cat, sc)
		})
	}
}

func TestReflectionAllM2TankStates(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap: %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	tankIDs := []int{
		10000001, 10000019, 10000056, 10000100, 10000048,
		10000052, 10000079, 10000110, 10000054, 10000055,
	}

	for _, tid := range tankIDs {
		ar, err := arena.NewArena(arena.ArenaConfig{
			MatchID: "refl", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
		})
		if err != nil {
			t.Fatalf("NewArena: %v", err)
		}
		stats, _ := cat.TankStats(tid, 5, 0)
		beh := tanks.NewBehavior(tid, cat)
		p1 := arena.NewTankActor(arena.TankActorConfig{
			ID: 1, TankID: tid, TankLevel: 5, Camp: 1, Human: true,
			Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats, Behavior: beh,
		})
		p2 := arena.NewTankActor(arena.TankActorConfig{
			ID: 2, TankID: 10000019, TankLevel: 5, Camp: 2,
			Position: geometry.IntPoint{X: 540, Y: 612}, Stats: stats,
		})
		ar.AddActor(p1, 1_000_000)
		ar.AddActor(p2, 1_000_000)
		// Trigger skills across multiple timestamps so active cast/dash/mark/ready structs are inspected too.
		ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: 1, TargetID: 2, Slot: 1, DX: 540, DY: 612,
		}), 1_000_020)
		ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: 1, TargetID: 2, Slot: 10, DX: 540, DY: 612,
		}), 1_000_040)
		ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: 1, TargetID: 2, Slot: 2, DX: 540, DY: 612,
		}), 1_000_060)
		ar.Step(1_000_100)

		for _, actor := range ar.ActorsInOrder() {
			if err := arena.ValidateNoUnregisteredTimeFields(actor); err != nil {
				t.Fatalf("reflection check failed for tank %d actor %d: %v", tid, actor.ID, err)
			}
		}
	}

	// Explicitly check summon behavior structs too.
	for _, beh := range []arena.TankBehavior{
		&tanks.PumpkinGhostBehavior{},
		&tanks.NoelBoxBehavior{},
		&tanks.KakashiWoodBehavior{},
	} {
		if err := arena.ValidateNoUnregisteredTimeFields(beh); err != nil {
			t.Fatalf("reflection check failed for summon %T: %v", beh, err)
		}
	}
}
