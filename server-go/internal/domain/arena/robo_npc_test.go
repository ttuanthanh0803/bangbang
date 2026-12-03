package arena_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func newTestArena(t *testing.T, startMS int64) (*arena.Arena, *clock.FakeClock, *gamedata.Catalog) {
	t.Helper()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(startMS))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "test-arena-robo",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	return ar, fc, cat
}

func TestRoboBehaviorBurstCastAndSpawn(t *testing.T) {
	ar, _, cat := newTestArena(t, 1_000_000)
	stats, err := cat.TankStats(10000001, 1, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}

	roboBeh := arena.NewRoboBehavior(9001)
	robo := arena.NewTankActor(arena.TankActorConfig{
		ID:       5,
		TankID:   10000019,
		Camp:     1,
		IsNPC:    true,
		Position: geometry.IntPoint{X: 444, Y: 612},
		Stats:    stats,
		Behavior: roboBeh,
	})

	// AddActor should trigger OnSpawn and emit S1556 spawn object packet
	ar.AddActor(robo, 1_000_000)

	pkts := ar.Step(1_000_000)
	spawnPktFound := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleSpawnObj {
			spawnPktFound = true
			break
		}
	}
	if !spawnPktFound {
		t.Fatalf("expected MsgSBattleSpawnObj (1556) on Robo OnSpawn")
	}

	// Cast slot 0 at (600, 612) -> fires shot 1 immediately, and schedules bursts at +300ms, +600ms
	ok := roboBeh.Cast(ar, robo, arena.CastRequest{
		Slot: 0,
		Dest: geometry.IntPoint{X: 600, Y: 612},
	}, 1_000_000)
	if !ok {
		t.Fatalf("expected RoboBehavior.Cast to succeed")
	}

	// Cooldown should now be active until 1_000_000 + 2250 = 1_002_250
	if roboBeh.Cast(ar, robo, arena.CastRequest{Slot: 0, Dest: geometry.IntPoint{X: 600, Y: 612}}, 1_000_100) {
		t.Fatalf("expected RoboBehavior.Cast to be on cooldown")
	}

	// At 1_000_000, 1 fire event emitted
	up1 := ar.QueueSceneUpdate()
	if len(up1.Fires) != 1 {
		t.Fatalf("expected 1 fire at 1_000_000, got %d", len(up1.Fires))
	}
	shot1 := up1.Fires[0]
	if shot1.SkillTemplate != 1000006 {
		t.Fatalf("expected SkillTemplate 1000006, got %d", shot1.SkillTemplate)
	}

	// Advance to 1_000_300 -> burst shot 2 fires and is flushed in stepPkts
	stepPkts2 := ar.Step(1_000_300)
	hasFire2 := false
	for _, pkt := range stepPkts2 {
		if pkt.MsgID == protocol.MsgSBattleScene {
			hasFire2 = true
			break
		}
	}
	if !hasFire2 {
		t.Fatalf("expected second burst fire in S1564 at 1_000_300")
	}

	// Advance to 1_000_600 -> burst shot 3 fires and is flushed in stepPkts
	stepPkts3 := ar.Step(1_000_600)
	hasFire3 := false
	for _, pkt := range stepPkts3 {
		if pkt.MsgID == protocol.MsgSBattleScene {
			hasFire3 = true
			break
		}
	}
	if !hasFire3 {
		t.Fatalf("expected third burst fire in S1564 at 1_000_600")
	}
}

func TestRoboBehaviorAutoAttackRangeAndStealth(t *testing.T) {
	ar, _, cat := newTestArena(t, 1_000_000)
	stats, err := cat.TankStats(10000001, 1, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}

	roboBeh := arena.NewRoboBehavior(9001)
	roboBeh.AutoAttack = true
	roboBeh.FireRange = 480
	robo := arena.NewTankActor(arena.TankActorConfig{
		ID:       5,
		TankID:   10000019,
		Camp:     1,
		IsNPC:    true,
		Position: geometry.IntPoint{X: 444, Y: 612},
		Stats:    stats,
		Behavior: roboBeh,
	})
	ar.AddActor(robo, 1_000_000)
	ar.Step(1_000_000)

	// Target 1: enemy beyond fire range (at 444 + 600 = 1044, dist = 600 > 480)
	enemyFar := arena.NewTankActor(arena.TankActorConfig{
		ID:       2,
		TankID:   10000001,
		Camp:     2,
		Position: geometry.IntPoint{X: 1044, Y: 612},
		Stats:    stats,
	})
	ar.AddActor(enemyFar, 1_000_000)

	// Update should NOT shoot far enemy
	roboBeh.Update(ar, robo, 1_000_000)
	if len(ar.QueueSceneUpdate().Fires) != 0 {
		t.Fatalf("expected no fire against target beyond fire range")
	}

	// Target 2: enemy in range (at 444 + 300 = 744, dist = 300 <= 480)
	enemyClose := arena.NewTankActor(arena.TankActorConfig{
		ID:       3,
		TankID:   10000001,
		Camp:     2,
		Position: geometry.IntPoint{X: 744, Y: 612},
		Stats:    stats,
	})
	ar.AddActor(enemyClose, 1_000_000)

	// Apply invisible stealth buff (26) without revealed (32)
	enemyClose.ApplyBuff(ar, arena.BuffSpec{
		TemplateID: 9926,
		EffectType: 26,
		DurationMS: 5000,
	}, 1_000_000)

	// Update should NOT shoot stealthed enemy
	roboBeh.Update(ar, robo, 1_000_000)
	if len(ar.QueueSceneUpdate().Fires) != 0 {
		t.Fatalf("expected no fire against stealthed enemy")
	}

	// Reveal enemy with buff 32
	enemyClose.ApplyBuff(ar, arena.BuffSpec{
		TemplateID: 9932,
		EffectType: 32,
		DurationMS: 5000,
	}, 1_000_000)

	// Update should now attack revealed enemy!
	roboBeh.Update(ar, robo, 1_000_000)
	if len(ar.QueueSceneUpdate().Fires) != 1 {
		t.Fatalf("expected fire against revealed enemy within fire range")
	}
}

func TestTurretBehaviorLockingAndConsecutiveHits(t *testing.T) {
	ar, _, cat := newTestArena(t, 1_000_000)
	stats, err := cat.TankStats(10000001, 1, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}

	// Prerequisite actor 10
	prereq := arena.NewTankActor(arena.TankActorConfig{
		ID:       10,
		TankID:   10000001,
		Camp:     1,
		Position: geometry.IntPoint{X: 300, Y: 612},
		Stats:    stats,
	})
	ar.AddActor(prereq, 1_000_000)

	// Turret 20, locked by 10
	turretBeh := arena.NewTurretBehavior(9002, 301, 1500, 600, pycompat.DecimalFromInt(100))
	turretBeh.UnlockedBy = []int{10}
	turret := arena.NewTankActor(arena.TankActorConfig{
		ID:       20,
		TankID:   10000019,
		Camp:     1,
		IsNPC:    true,
		Position: geometry.IntPoint{X: 444, Y: 612},
		Stats:    stats,
		Behavior: turretBeh,
	})
	ar.AddActor(turret, 1_000_000)

	// While prereq 10 is alive, turret 20 is locked and damage immune
	if !turretBeh.IsLocked(ar) {
		t.Fatalf("expected turret to be locked while prereq is alive")
	}
	if !turret.DamageImmune(ar, prereq, arena.DamageOptions{}, 1_000_000) {
		t.Fatalf("expected turret to be damage immune while locked")
	}

	// Kill prereq 10
	ar.RemoveActor(10)
	if turretBeh.IsLocked(ar) {
		t.Fatalf("expected turret to be unlocked after prereq removed")
	}
	if turret.DamageImmune(ar, nil, arena.DamageOptions{}, 1_000_000) {
		t.Fatalf("expected turret to take damage when unlocked")
	}

	// Enemy target
	enemy := arena.NewTankActor(arena.TankActorConfig{
		ID:       2,
		TankID:   10000001,
		Camp:     2,
		Position: geometry.IntPoint{X: 600, Y: 612},
		Stats:    stats,
	})
	ar.AddActor(enemy, 1_000_000)

	// Consecutive hits tracking
	proj := &arena.FlightProjectile{
		Context: &arena.TurretShotContext{Serial: turretBeh.ShotSerial},
	}
	turretBeh.OnBulletHit(ar, turret, enemy, proj, arena.HitOutcome{Applied: true}, 1_000_000)
	if turretBeh.Hits != 1 {
		t.Fatalf("expected Hits == 1, got %d", turretBeh.Hits)
	}

	for i := 2; i <= 5; i++ {
		turretBeh.OnBulletHit(ar, turret, enemy, proj, arena.HitOutcome{Applied: true}, 1_000_000)
	}
	if turretBeh.Hits != 5 {
		t.Fatalf("expected Hits == 5, got %d", turretBeh.Hits)
	}
}

func TestMapObjectBehaviorOrdinaryQuarterLimit(t *testing.T) {
	ar, _, cat := newTestArena(t, 1_000_000)
	stats, err := cat.TankStats(10000001, 1, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}

	mapObjBeh := arena.NewMapObjectBehavior(2001, geometry.Rect{Left: 400, Top: 600, Right: 440, Bottom: 640}, true)
	obstacle := arena.NewTankActor(arena.TankActorConfig{
		ID:       30,
		TankID:   10000019,
		Camp:     0,
		IsNPC:    true,
		Position: geometry.IntPoint{X: 420, Y: 620},
		Stats:    stats,
		Behavior: mapObjBeh,
	})
	obstacle.MaxHP = pycompat.DecimalFromInt(1000)
	obstacle.HP = pycompat.DecimalFromInt(1000)
	ar.AddActor(obstacle, 1_000_000)

	// An incoming hit of 800 damage should be clamped to 25% of 1000 = 250
	raw := pycompat.DecimalFromInt(800)
	limited := mapObjBeh.LimitHit(ar, obstacle, raw, nil, arena.DamageOptions{}, 1_000_000)

	expected := pycompat.DecimalFromInt(250)
	if limited.Cmp(expected) != 0 {
		t.Fatalf("expected damage limited to 250, got %s", limited.String())
	}

	// An incoming hit of 100 damage (< 250) should remain 100
	small := pycompat.DecimalFromInt(100)
	limitedSmall := mapObjBeh.LimitHit(ar, obstacle, small, nil, arena.DamageOptions{}, 1_000_000)
	if limitedSmall.Cmp(small) != 0 {
		t.Fatalf("expected small damage unchanged, got %s", limitedSmall.String())
	}
}

func TestMultipleMapObjectsStayRemovedOnSequentialDeath(t *testing.T) {
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	rect1 := geometry.Rect{Left: 500, Top: 500, Right: 540, Bottom: 540}
	rect2 := geometry.Rect{Left: 650, Top: 500, Right: 690, Bottom: 540}
	bm := geometry.NewBattleMap(&geometry.MapData{
		ID:            101,
		Width:         1440,
		Height:        936,
		Bounds:        geometry.Rect{Left: 252, Top: 108, Right: 1188, Bottom: 828},
		Walls:         []geometry.Rect{rect1, rect2},
		MovementWalls: []geometry.Rect{rect1, rect2},
		Spawns:        map[int][]geometry.IntPoint{1: {{X: 300, Y: 520}}, 2: {{X: 800, Y: 520}}},
		Respawns:      map[int][]geometry.IntPoint{1: {{X: 300, Y: 520}}, 2: {{X: 800, Y: 520}}},
	})
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "test-multi-mapobj",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)

	beh1 := arena.NewMapObjectBehavior(2001, rect1, false)
	obs1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 30, TankID: 10000019, Camp: 0, IsNPC: true,
		Position: geometry.IntPoint{X: 520, Y: 520}, Stats: stats, Behavior: beh1,
	})
	obs1.MaxHP = pycompat.DecimalFromInt(100)
	obs1.HP = pycompat.DecimalFromInt(100)

	beh2 := arena.NewMapObjectBehavior(2001, rect2, false)
	obs2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 31, TankID: 10000019, Camp: 0, IsNPC: true,
		Position: geometry.IntPoint{X: 670, Y: 520}, Stats: stats, Behavior: beh2,
	})
	obs2.MaxHP = pycompat.DecimalFromInt(100)
	obs2.HP = pycompat.DecimalFromInt(100)

	attacker := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, Camp: 1,
		Position: geometry.IntPoint{X: 300, Y: 520}, Stats: stats,
	})
	ar.AddActor(attacker, 1_000_000)
	ar.AddActor(obs1, 1_000_000)
	ar.AddActor(obs2, 1_000_000)

	// Destroy obstacle 1 -> rect1 removed, rect2 still blocks.
	_, _ = attacker.Damage(ar, obs1, pycompat.DecimalFromInt(200), arena.DamageOptions{School: "true"}, 1_000_020)
	if obs1.Alive {
		t.Fatal("expected obs1 to die")
	}
	if _, hit := ar.Map.WallContact(geometry.Point{X: 450, Y: 520}, geometry.Point{X: 600, Y: 520}, 0, nil, true); hit {
		t.Fatal("expected rect1 wall to be removed after obs1 death")
	}
	if _, hit := ar.Map.WallContact(geometry.Point{X: 600, Y: 520}, geometry.Point{X: 750, Y: 520}, 0, nil, true); !hit {
		t.Fatal("expected rect2 wall to remain while obs2 is alive")
	}

	// Destroy obstacle 2 -> BOTH rect1 and rect2 MUST stay removed!
	_, _ = attacker.Damage(ar, obs2, pycompat.DecimalFromInt(200), arena.DamageOptions{School: "true"}, 1_000_040)
	if obs2.Alive {
		t.Fatal("expected obs2 to die")
	}
	if _, hit := ar.Map.WallContact(geometry.Point{X: 450, Y: 520}, geometry.Point{X: 600, Y: 520}, 0, nil, true); hit {
		t.Fatal("regression: rect1 wall was restored after obs2 died")
	}
	if _, hit := ar.Map.WallContact(geometry.Point{X: 600, Y: 520}, geometry.Point{X: 750, Y: 520}, 0, nil, true); hit {
		t.Fatal("expected rect2 wall to be removed after obs2 death")
	}
}

func TestRoboBehaviorShiftAllDeadlines(t *testing.T) {
	ar, _, cat := newTestArena(t, 1_000_000)
	stats, err := cat.TankStats(10000001, 1, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	roboBeh := arena.NewRoboBehavior(9001)
	robo := arena.NewTankActor(arena.TankActorConfig{
		ID:       5,
		TankID:   10000019,
		Camp:     1,
		IsNPC:    true,
		Position: geometry.IntPoint{X: 444, Y: 612},
		Stats:    stats,
		Behavior: roboBeh,
	})
	ar.AddActor(robo, 1_000_000)
	if !roboBeh.Cast(ar, robo, arena.CastRequest{Slot: 0, Dest: geometry.IntPoint{X: 600, Y: 612}}, 1_000_000) {
		t.Fatal("expected RoboBehavior.Cast to succeed")
	}
	wantBefore := int64(1_002_250)
	if roboBeh.NextShot.AtMS != wantBefore {
		t.Fatalf("NextShot.AtMS = %d, want %d", roboBeh.NextShot.AtMS, wantBefore)
	}
	ar.Deadlines.ShiftAll(5_000)
	if roboBeh.NextShot.AtMS != wantBefore+5_000 {
		t.Fatalf("after ShiftAll(5000), NextShot.AtMS = %d, want %d", roboBeh.NextShot.AtMS, wantBefore+5_000)
	}
}
