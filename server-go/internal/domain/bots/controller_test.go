package bots_test

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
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

func TestFastfoodMascotPatrolHealAndSnapshot(t *testing.T) {
	cat := loadCatalogForBots(t)
	bm, err := geometry.LoadBattleMap(cat, 17)
	if err != nil {
		t.Fatalf("LoadBattleMap(17): %v", err)
	}
	fc := clock.NewFake(time.Date(2026, 11, 27, 19, 0, 0, 0, time.UTC))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID:       "fastfood-mascot-test",
		SceneID:       1,
		Mode:          "pk_fastfood",
		MapID:         17,
		IsPK:          true,
		Map:           bm,
		Catalog:       cat,
		Clock:         fc,
		KillTarget:    15,
		MaxDurationMS: 600_000,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}

	nowMS := fc.NowMillis()
	arena.InstallMapObjects(ar, nowMS)
	pk := modes.NewPKState(ar, nowMS)
	rt := modes.InstallPKRuntime(ar, pk, nowMS)
	mc := modes.InstallModeActors(ar, pk, rt, nowMS)
	if len(mc.MascotActors) != 2 {
		t.Fatalf("expected 2 mascot actors on map 17, got %d", len(mc.MascotActors))
	}

	// Entry snapshot must include S1556 spawn packets for both mascots.
	staticPkts := modes.StaticModePackets(ar, rt, nowMS)
	spawnedIDs := make(map[int]bool)
	for _, p := range staticPkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj && len(p.Payload) >= 8 {
			id := int(binary.LittleEndian.Uint32(p.Payload[4:8]))
			spawnedIDs[id] = true
		}
	}
	for _, m := range mc.MascotActors {
		if !spawnedIDs[m.ID] {
			t.Fatalf("expected StaticModePackets to include mascot %d", m.ID)
		}
	}

	// Place an injured Camp 1 human tank near Camp 1 mascot's patrol lane (612, 612)
	// and an enemy Camp 2 human tank nearby to verify mascot never attacks enemies.
	allyStats, _ := cat.TableRow("TankBaseTemplate_table.xml", map[string]string{"nTankId": "10000001"})
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID:        1,
		AcctID:    1001,
		Name:      "Ally",
		TankID:    10000001,
		TankLevel: 1,
		Camp:      1,
		Human:     true,
		Position:  geometry.IntPoint{X: 612, Y: 612},
		Stats:     allyStats,
	})
	enemy := arena.NewTankActor(arena.TankActorConfig{
		ID:        2,
		AcctID:    1002,
		Name:      "Enemy",
		TankID:    10000001,
		TankLevel: 1,
		Camp:      2,
		Human:     true,
		Position:  geometry.IntPoint{X: 660, Y: 612},
		Stats:     allyStats,
	})
	ar.AddActor(ally, nowMS)
	ar.AddActor(enemy, nowMS)
	ally.HP = pycompat.DecimalFromInt(500)
	enemyBeforeHP := enemy.HP.String()

	ctrl := bots.NewController(ar, bots.PolicyLegacy, nil)
	ar.SetTickHook(func(a *arena.Arena, ts int64) {
		mc.Tick(a, ts)
		ctrl.Tick(a, ts)
	})

	// Advance 12s (past 5s intro and past 10s first heal tick).
	for i := 0; i < 240; i++ {
		fc.Advance(50 * time.Millisecond)
		_ = ar.Step(fc.NowMillis())
	}

	curMS := fc.NowMillis()
	for _, m := range mc.MascotActors {
		pos := m.PositionAt(curMS)
		spawn := geometry.Point{X: float64(m.Spawn.X), Y: float64(m.Spawn.Y)}
		if geometry.Dist(pos, spawn) < 20 {
			t.Fatalf("expected mascot %d (camp %d) to patrol away from spawn %v, still at %v", m.ID, m.Camp, spawn, pos)
		}
	}
	if ally.HP.Cmp(pycompat.DecimalFromInt(500)) <= 0 {
		t.Fatalf("expected injured ally to be healed by Camp 1 mascot, HP stayed %s", ally.HP.String())
	}
	if enemy.HP.String() != enemyBeforeHP {
		t.Fatalf("expected mascot never to attack enemy, enemy HP changed %s -> %s", enemyBeforeHP, enemy.HP.String())
	}
}

func TestBaseRobotWavePatrolAndSnapshotM50(t *testing.T) {
	cat := loadCatalogForBots(t)
	bm, err := geometry.LoadBattleMap(cat, 50)
	if err != nil {
		t.Fatalf("LoadBattleMap(50): %v", err)
	}
	if len(bm.Data.BaseWaves) == 0 || len(bm.Data.BaseWaves[0].Paths) == 0 || len(bm.Data.BaseWaves[0].Logic) == 0 {
		t.Fatalf("expected Map 50 BaseWaves to parse Paths and Logic")
	}
	fc := clock.NewFake(time.Date(2026, 11, 27, 19, 30, 0, 0, time.UTC))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID:       "base-robot-patrol-test",
		SceneID:       1,
		Mode:          "pk_base",
		MapID:         50,
		IsPK:          true,
		Map:           bm,
		Catalog:       cat,
		Clock:         fc,
		KillTarget:    15,
		MaxDurationMS: 600_000,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	nowMS := fc.NowMillis()
	arena.InstallMapObjects(ar, nowMS)
	pk := modes.NewPKState(ar, nowMS)
	rt := modes.InstallPKRuntime(ar, pk, nowMS)
	ctrl := bots.NewController(ar, bots.PolicyLegacy, nil)
	ar.SetTickHook(func(a *arena.Arena, ts int64) {
		rt.Tick(a, pk, ts)
		ctrl.Tick(a, ts)
	})

	// Advance past intro (5s) + first base wave begin_seconds so robots spawn and start patrolling.
	maxBegin := int64(0)
	for _, w := range bm.Data.BaseWaves {
		if w.BeginSeconds > maxBegin {
			maxBegin = w.BeginSeconds
		}
	}
	steps := int((5000 + maxBegin*1000 + 3000) / 50)
	for i := 0; i < steps; i++ {
		fc.Advance(50 * time.Millisecond)
		_ = ar.Step(fc.NowMillis())
	}

	curMS := fc.NowMillis()
	var spawned []*arena.TankActor
	for _, act := range ar.ActorsInOrder() {
		if act.Stats != nil && act.Stats["base_robot"] == "1" {
			spawned = append(spawned, act)
		}
	}
	if len(spawned) == 0 {
		t.Fatal("expected BaseRobot actors to spawn from BaseWaves")
	}
	// Verify StaticModePackets includes BaseRobotBehavior actors.
	staticPkts := modes.StaticModePackets(ar, rt, curMS)
	seen := make(map[int]bool)
	for _, p := range staticPkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj && len(p.Payload) >= 8 {
			seen[int(binary.LittleEndian.Uint32(p.Payload[4:8]))] = true
		}
	}
	moved := 0
	for _, r := range spawned {
		if !seen[r.ID] {
			t.Fatalf("expected StaticModePackets to include BaseRobot %d", r.ID)
		}
		if geometry.Dist(r.PositionAt(curMS), geometry.Point{X: float64(r.Spawn.X), Y: float64(r.Spawn.Y)}) >= 20 {
			moved++
		}
	}
	if moved == 0 {
		t.Fatalf("expected spawned BaseRobots to patrol along BaseWaves routes, 0/%d moved", len(spawned))
	}
}
