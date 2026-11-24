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

func setupTsubasaParityArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "tsubasa-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1111, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sTS, err := cat.TankStats(10000111, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000111): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Tsubasa", TankID: 10000111, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sTS, Loadout: loadout, Behavior: tanks.NewBehavior(10000111, cat),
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

func TestTsubasaParityCapabilitiesChargesAndCrystalCDR(t *testing.T) {
	ar, fc, ts, _ := setupTsubasaParityArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := ts.Behavior.(*tanks.TsubasaBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}
	cs1, ok := ts.Cooldowns.Get(1)
	if !ok || cs1 == nil || cs1.Charges == nil || cs1.Charges.Available != 2 {
		t.Fatalf("expected slot 1 charges=2 on spawn, got %+v", cs1)
	}

	now := fc.Now().UnixMilli()
	// Cast slot 1 (E): charge regen 6000ms * 0.8 = 4800ms; inter-cast 3000ms.
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	cs1After, _ := ts.Cooldowns.Get(1)
	if cs1After.Charges.Available != 1 || cs1After.NextCharge.AtMS != now+4800 {
		t.Fatalf("expected E charge=1, nextCharge=%d, got %+v", now+4800, cs1After)
	}
	if ts.CooldownEnd(1)-now != 3000 {
		t.Fatalf("expected inter-cast CD 3000 on charge slot 1, got %d", ts.CooldownEnd(1)-now)
	}
	if pkt := beh.CooldownPacket(ar, ts, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}
