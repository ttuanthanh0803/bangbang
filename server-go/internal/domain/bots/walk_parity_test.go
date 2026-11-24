package bots_test

import (
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func TestBotWalkSmoothStepCadence(t *testing.T) {
	cat := loadCatalogForBots(t)
	bm, err := geometry.LoadBattleMap(cat, 19)
	if err != nil {
		t.Fatalf("LoadBattleMap(19): %v", err)
	}
	fc := clock.NewFake(time.Date(2026, 11, 22, 13, 0, 0, 0, time.UTC))

	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "test-smooth-walk", SceneID: 77, Mode: "pk_robo", MapID: 19, Map: bm,
		Catalog: cat, Clock: fc, RNG: pycompat.NewPythonRandom(42, nil), KillTarget: 15,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}

	spawn := bm.Spawn(1, 0, false)
	stats, _ := cat.TankStats(10000001, 5, 0)
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "bot1", TankID: 10000001, TankLevel: 5,
		Camp: 1, Human: false, Position: spawn, Stats: stats,
		Behavior: tanks.NewBehavior(10000001, cat),
	})
	ar.AddActor(actor, fc.NowMillis())

	ctrl := bots.NewController(ar, bots.PolicyLegacy, nil)
	ar.SetTickHook(ctrl.Tick)

	type moveRecord struct {
		tickMS int64
		x, y   int16
		dir    uint8
		spd    int16
	}
	var moves []moveRecord

	for i := 0; i < 150; i++ {
		fc.Advance(20 * time.Millisecond)
		nowMS := fc.NowMillis()
		pkts := ar.Step(nowMS)
		for _, p := range pkts {
			if p.MsgID == protocol.MsgSBattleScene {
				u, err := arena.DecodeSceneUpdate(p.Payload)
				if err == nil {
					for _, m := range u.Moves {
						if m.Owner == 1 {
							moves = append(moves, moveRecord{
								tickMS: int64(i * 20),
								x:      m.X,
								y:      m.Y,
								dir:    m.Direction,
								spd:    m.Speed,
							})
						}
					}
				}
			}
		}
	}

	if len(moves) == 0 {
		t.Fatal("expected moves emitted for bot")
	}

	// Verify intervals between consecutive move events:
	// A 24px step at ~170 speed takes >= 141ms (or ~200ms for diagonal).
	// Under NO circumstances should two move events be emitted within < 100ms.
	for i := 1; i < len(moves); i++ {
		diff := moves[i].tickMS - moves[i-1].tickMS
		if diff < 100 {
			t.Fatalf("moves[%d] and moves[%d] emitted only %d ms apart (spamming packets mid-stride): %+v vs %+v",
				i-1, i, diff, moves[i-1], moves[i])
		}
	}

	// Verify coordinates are strictly aligned to the 24px grid (Spawn is 516, 372)
	for i, m := range moves {
		if (m.x-int16(spawn.X))%24 != 0 || (m.y-int16(spawn.Y))%24 != 0 {
			t.Fatalf("move[%d] has off-grid coordinates (%d, %d), expected multiples of 24 from spawn (%d, %d)",
				i, m.x, m.y, spawn.X, spawn.Y)
		}
	}
}
