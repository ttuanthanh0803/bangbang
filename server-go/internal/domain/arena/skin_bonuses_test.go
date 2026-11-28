package arena_test

import (
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
)

func TestSkinStatsAndRespawnSpeedBuff(t *testing.T) {
	cat, err := gamedata.Load("../../../../data")
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	baseStats, err := cat.TankStats(10000001, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}

	fc := clock.NewFake(time.Unix(1000, 0))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "skin-bonus-test",
		Catalog: cat,
		Clock:   fc,
		Map:     &geometry.BattleMap{Data: &geometry.MapData{ID: 101, Width: 1600, Height: 1200}},
		IsPK:    true,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}

	// Baseline actor without skin bonuses
	baseActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, TankLevel: 5, Camp: 1, Human: true,
		Stats:   baseStats.Clone(),
		Loadout: &arena.LoadoutInfo{Human: true},
	})
	// Actor with +8% HP (attr 12), +8% Attack (attr 1), and respawn speed buff 10200629
	skinActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, TankID: 10000001, TankLevel: 5, Camp: 2, Human: true,
		Stats: baseStats.Clone(),
		Loadout: &arena.LoadoutInfo{
			Human: true,
			SkinAttrs: []arena.CrystalAttr{
				{AttrType: 12, ValueType: 2, Value: "0.08"},
				{AttrType: 1, ValueType: 2, Value: "0.08"},
			},
			SkinBornBuffs: []int{10200629},
		},
	})
	ar.AddActor(baseActor, fc.NowMillis())
	ar.AddActor(skinActor, fc.NowMillis())

	if skinActor.MaxHP.Cmp(baseActor.MaxHP) <= 0 {
		t.Fatalf("expected skinActor MaxHP (%s) > baseActor MaxHP (%s)", skinActor.MaxHP.String(), baseActor.MaxHP.String())
	}
	baseAtk := baseActor.CombatStat(ar, "iAttack", fc.NowMillis())
	skinAtk := skinActor.CombatStat(ar, "iAttack", fc.NowMillis())
	if skinAtk.Cmp(baseAtk) <= 0 {
		t.Fatalf("expected skinActor iAttack (%s) > baseActor iAttack (%s)", skinAtk.String(), baseAtk.String())
	}

	baseSpeed := skinActor.Speed(ar, fc.NowMillis())
	skinActor.Respawn(ar, fc.NowMillis())
	if !skinActor.HasBuff(10200629, fc.NowMillis()) {
		t.Fatal("expected buff 10200629 active immediately after Respawn")
	}
	boostedSpeed := skinActor.Speed(ar, fc.NowMillis())
	if boostedSpeed < baseSpeed*1.99 {
		t.Fatalf("expected +100%% respawn speed: base=%v boosted=%v", baseSpeed, boostedSpeed)
	}
	// Expires after 3000ms
	afterExpiry := skinActor.Speed(ar, fc.NowMillis()+3001)
	if afterExpiry != baseSpeed {
		t.Fatalf("expected speed to return to base (%v) after 3s, got %v", baseSpeed, afterExpiry)
	}
}
