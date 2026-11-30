package tanks_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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

type m6VectorFile struct {
	Count   int             `json:"count"`
	Vectors []m6VectorEntry `json:"vectors"`
}

type m6VectorEntry struct {
	TankID    int          `json:"tank_id"`
	Module    string       `json:"module"`
	ClassName string       `json:"class_name"`
	Scenario  scenarioSpec `json:"scenario"`
	Trace     goldenTrace  `json:"trace"`
}

func TestAll91PlayableTanksRegisteredAndDeadlineSafe(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	baseType := reflect.TypeOf(&arena.BaseBehavior{})

	for _, spec := range tanks.PlayableTanks {
		beh := tanks.NewBehavior(spec.ID, cat)
		if beh == nil {
			t.Fatalf("NewBehavior(%d %s) returned nil", spec.ID, spec.ClassName)
		}
		if reflect.TypeOf(beh) == baseType {
			t.Fatalf("NewBehavior(%d %s) returned *arena.BaseBehavior; expected concrete behavior", spec.ID, spec.ClassName)
		}
		if err := arena.ValidateNoUnregisteredTimeFields(beh); err != nil {
			t.Fatalf("ValidateNoUnregisteredTimeFields(%d %s) before spawn: %v", spec.ID, spec.ClassName, err)
		}

		fc := clock.NewFake(time.UnixMilli(1_000_000))
		ar, err := arena.NewArena(arena.ArenaConfig{
			MatchID: fmt.Sprintf("refl-%d", spec.ID),
			SceneID: 1,
			MapID:   101,
			Map:     bm,
			Catalog: cat,
			Clock:   fc,
		})
		if err != nil {
			t.Fatalf("NewArena(%d): %v", spec.ID, err)
		}
		stats, err := cat.TankStats(spec.ID, 5, 0)
		if err != nil {
			t.Fatalf("TankStats(%d): %v", spec.ID, err)
		}
		p2Stats, _ := cat.TankStats(10000019, 5, 0)
		p1 := arena.NewTankActor(arena.TankActorConfig{
			ID: 1, TankID: spec.ID, TankLevel: 5, Camp: 1, Human: true,
			Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats, Behavior: beh,
		})
		p2 := arena.NewTankActor(arena.TankActorConfig{
			ID: 2, TankID: 10000019, TankLevel: 5, Camp: 2,
			Position: geometry.IntPoint{X: 540, Y: 612}, Stats: p2Stats,
		})
		ar.AddActor(p1, 1_000_000)
		ar.AddActor(p2, 1_000_000)

		ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: 1, SX: 444, SY: 612, DX: 540, DY: 612,
		}), 1_000_020)
		ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: 1, TargetID: 2, Slot: 1, DX: 540, DY: 612,
		}), 1_000_040)
		ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: 1, TargetID: 2, Slot: 2, DX: 540, DY: 612,
		}), 1_000_060)
		ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: 1, TargetID: 2, Slot: 10, DX: 540, DY: 612,
		}), 1_000_080)
		ar.Step(1_000_120)

		for _, actor := range ar.ActorsInOrder() {
			if err := arena.ValidateNoUnregisteredTimeFields(actor); err != nil {
				t.Fatalf("ValidateNoUnregisteredTimeFields(%d %s) after skills on actor %d: %v", spec.ID, spec.ClassName, actor.ID, err)
			}
		}
	}
}

func runVectorDiff(t *testing.T, cat *gamedata.Catalog, sc scenarioSpec, tr goldenTrace) {
	t.Helper()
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
		MatchID:       "diff-" + sc.Name,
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

	ar.Step(sc.StartMS)
	if f, ok := framesByKey[sc.StartMS]; ok {
		assertSnapshotMatches(t, sc.Name, f, ar.Snapshot(sc.StartMS))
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
				t.Fatalf("%s at %dms: missing actor %d", sc.Name, now, inp.ActorID)
			}
			mid, payload := encodeScenarioInput(t, inp, actor, ar.SceneID, now)
			ar.HandleInput(inp.ActorID, mid, payload, now)
		}
		if f, ok := framesByKey[now]; ok {
			assertSnapshotMatches(t, sc.Name, f, ar.Snapshot(now))
		}
	}

	fc.Set(time.UnixMilli(endMS))
	ar.Step(endMS)
	if len(tr.Frames) > 0 {
		last := tr.Frames[len(tr.Frames)-1]
		assertSnapshotMatches(t, sc.Name, last, ar.Snapshot(last.AtMS))
	}
}

func TestGoldenDiffAll81M6Tanks(t *testing.T) {
	cat := loadCatalogForTanks(t)
	vecPath := filepath.Join("..", "..", "..", "testdata", "golden", "tanks_m6_vectors.json")
	raw, err := os.ReadFile(vecPath)
	if err != nil {
		t.Fatalf("read %s: %v", vecPath, err)
	}
	var vf m6VectorFile
	if err := json.Unmarshal(raw, &vf); err != nil {
		t.Fatalf("parse %s: %v", vecPath, err)
	}
	if len(vf.Vectors) != 81 {
		t.Fatalf("len(Vectors) = %d, want 81", len(vf.Vectors))
	}
	for _, entry := range vf.Vectors {
		entry := entry
		t.Run(fmt.Sprintf("%d_%s", entry.TankID, entry.ClassName), func(t *testing.T) {
			if entry.TankID == 10000067 {
				t.Skip("ZhaoYun (10000067) Go behavior was intentionally updated beyond the legacy Python oracle; covered by zhaoyun_parity_test.go")
			}
			runVectorDiff(t, cat, entry.Scenario, entry.Trace)
		})
	}
}
