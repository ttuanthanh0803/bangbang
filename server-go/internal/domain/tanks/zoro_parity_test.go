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

func setupZoroArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "zoro-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1077, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sZoro, err := cat.TankStats(10000077, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000077): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Zoro", TankID: 10000077, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sZoro, Loadout: loadout, Behavior: tanks.NewBehavior(10000077, cat),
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

func TestZoroParityCapabilitiesChargesAndCrystalCDR(t *testing.T) {
	ar, fc, zoro, _ := setupZoroArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := zoro.Behavior.(*tanks.ZoroBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}
	cs2, ok := zoro.Cooldowns.Get(2)
	if !ok || cs2 == nil || cs2.Charges == nil || cs2.Charges.Available != 3 {
		t.Fatalf("expected slot 2 charges=3 on spawn, got %+v", cs2)
	}

	now := fc.Now().UnixMilli()
	// Cast slot 2 (Space): charge regen 10000ms * 0.8 = 8000ms; inter-cast 1500ms.
	ar.HandleInput(zoro.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	cs2After, _ := zoro.Cooldowns.Get(2)
	if cs2After.Charges.Available != 2 || cs2After.NextCharge.AtMS != now+8000 {
		t.Fatalf("expected Space charge=2, nextCharge=%d, got %+v", now+8000, cs2After)
	}
	if zoro.CooldownEnd(2)-now != 1500 {
		t.Fatalf("expected inter-cast CD 1500 on charge slot 2, got %d", zoro.CooldownEnd(2)-now)
	}

	// Cast slot 1 (E): IsReady() during 50ms windup, 10000ms * 0.8 = 8000ms crystal CDR.
	ar.HandleInput(zoro.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during slot 1 windup")
	}
	if zoro.CooldownEnd(1)-now != 8000 {
		t.Fatalf("expected 20%% crystal CDR on E (8000), got %d", zoro.CooldownEnd(1)-now)
	}
	if pkt := beh.CooldownPacket(ar, zoro, 2, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 2")
	}
}
