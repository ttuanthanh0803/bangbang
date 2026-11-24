package tanks_test

import (
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupWolfArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "wolf-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1040, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sWolf, err := cat.TankStats(10000040, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000040): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Wolf", TankID: 10000040, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sWolf, Loadout: loadout, Behavior: tanks.NewBehavior(10000040, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestWolfParityChargesCrystalCDRAndDeadlines(t *testing.T) {
	ar, fc, wlf, _ := setupWolfArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := wlf.Behavior.(*tanks.WolfBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	cs10, ok := wlf.Cooldowns.Get(10)
	if !ok || cs10 == nil || cs10.Charges == nil || cs10.Charges.Available != 2 {
		t.Fatalf("expected slot 10 charges=2 on spawn, got %+v", cs10)
	}

	now := fc.Now().UnixMilli()
	// Cast slot 10 (R): charge regen 8000ms * 0.8 = 6400ms; inter-cast 4000ms.
	ar.HandleInput(wlf.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	cs10After, _ := wlf.Cooldowns.Get(10)
	if cs10After.Charges.Available != 1 || cs10After.NextCharge.AtMS != now+6400 {
		t.Fatalf("expected R charge=1, nextCharge=%d, got %+v", now+6400, cs10After)
	}
	if wlf.CooldownEnd(10)-now != 4000 {
		t.Fatalf("expected inter-cast CD 4000 on charge slot 10, got %d", wlf.CooldownEnd(10)-now)
	}
	// ShiftAll on pause/resume shifts rNextCharge registered in OnSpawn.
	ar.ShiftAll(1000)
	cs10Shifted, _ := wlf.Cooldowns.Get(10)
	if cs10Shifted.NextCharge.AtMS != now+7400 {
		t.Fatalf("expected ShiftAll to shift rNextCharge to %d, got %d", now+7400, cs10Shifted.NextCharge.AtMS)
	}
	if pkt := beh.CooldownPacket(ar, wlf, 10, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 10")
	}
}
