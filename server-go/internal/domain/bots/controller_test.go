package bots_test

import (
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/pycompat"
)

func TestValidateNoUnregisteredTimeFieldsBots(t *testing.T) {
	typesToCheck := []any{
		bots.Controller{},
		bots.Brain{},
		bots.TeamDirector{},
		bots.TeamCampPlan{},
		bots.TeamOrder{},
		bots.FirePlan{},
		bots.ContactSample{},
		bots.HazardSample{},
		bots.BulletSample{},
	}
	for _, sample := range typesToCheck {
		if err := arena.ValidateNoUnregisteredTimeFields(sample); err != nil {
			t.Fatalf("ValidateNoUnregisteredTimeFields(%T): %v", sample, err)
		}
	}
}

func TestController4v4LegacyVsEliteM2(t *testing.T) {
	cat := loadCatalogForBots(t)
	bm, err := geometry.LoadBattleMap(cat, 19)
	if err != nil {
		t.Fatalf("LoadBattleMap(19): %v", err)
	}
	fc := clock.NewFake(time.Date(2026, 11, 22, 13, 0, 0, 0, time.UTC))

	var emittedPackets int
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "bots-4v4-sim", SceneID: 77, Mode: "pk_robo", MapID: 19, Map: bm,
		Catalog: cat, Clock: fc, RNG: pycompat.NewPythonRandom(42, nil), KillTarget: 15,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}

	camp1Tanks := []int{10000001, 10000019, 10000056, 10000054} // IronMan, Gundam, QuanVu, Noel
	camp2Tanks := []int{10000055, 10000052, 10000079, 10000048} // Kakashi, Pumpkin, ThuyTinh, Assassin

	actors := make([]*arena.TankActor, 0, 8)
	initPos := make(map[int]geometry.IntPoint, 8)
	addTeam := func(baseID, camp int, tids []int) {
		for idx, tid := range tids {
			id := baseID + idx
			stats, err := cat.TankStats(tid, 5, 0)
			if err != nil {
				t.Fatalf("TankStats(%d): %v", tid, err)
			}
			spawn := bm.Spawn(camp, idx, false)
			actor := arena.NewTankActor(arena.TankActorConfig{
				ID: id, AcctID: uint32(1000 + id), Name: "bot", TankID: tid, TankLevel: 5,
				Camp: camp, Human: false, Position: spawn, Stats: stats,
				Behavior: tanks.NewBehavior(tid, cat),
			})
			ar.AddActor(actor, fc.NowMillis())
			actors = append(actors, actor)
			initPos[id] = spawn
		}
	}
	addTeam(1, 1, camp1Tanks)
	addTeam(5, 2, camp2Tanks)

	pk := modes.NewPKState(ar, fc.NowMillis())
	ar.SetHPHook(func(a *arena.Arena, target *arena.TankActor, beforeHP *apd.Decimal, src *arena.TankActor, nowMS int64) {
		cid, cgen := target.ID, target.Generation
		if src != nil {
			cid, cgen = src.ID, src.Generation
		}
		pk.RecordHP(a, target, beforeHP, cid, cgen, nowMS)
	})
	ar.SetDeathHook(func(a *arena.Arena, victim, killer *arena.TankActor, nowMS int64) {
		pk.OnDeath(a, victim, killer, 0, false, nowMS)
	})

	ctrl := bots.NewController(ar, bots.PolicyLegacy, map[int]bots.Policy{
		1: bots.PolicyLegacy,
		2: bots.PolicyElite,
	})
	ar.SetTickHook(ctrl.Tick)

	for i := 0; i < 400; i++ {
		fc.Advance(20 * time.Millisecond)
		pkts := ar.Step(fc.NowMillis())
		emittedPackets += len(pkts)
	}

	moved := 0
	for _, ac := range actors {
		if ac.PositionAt(fc.NowMillis()) != (geometry.Point{X: float64(initPos[ac.ID].X), Y: float64(initPos[ac.ID].Y)}) {
			moved++
		}
	}
	if moved < 6 {
		t.Fatalf("expected bots to navigate across map, only %d/8 moved", moved)
	}
	if emittedPackets == 0 {
		t.Fatal("expected emitted packets from 4v4 bot movement/combat")
	}

	// Verify pause/resume ShiftAll properly shifts registered Brain deadlines without panicking or leaking.
	br1, ok := ctrl.BrainOf(1)
	if !ok {
		t.Fatal("expected brain initialized for actor 1")
	}
	beforeNotice := br1.NoticeAt.AtMS
	ar.Deadlines.ShiftAll(5000)
	if br1.NoticeAt.AtMS != beforeNotice+5000 {
		t.Fatalf("NoticeAt after ShiftAll(5000) = %d, want %d", br1.NoticeAt.AtMS, beforeNotice+5000)
	}
	fc.Advance(5000 * time.Millisecond)
	_ = ar.Step(fc.NowMillis())
}
