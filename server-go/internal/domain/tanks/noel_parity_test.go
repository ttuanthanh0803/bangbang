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

func setupNoelArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "noel-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1054, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sNoel, err := cat.TankStats(10000054, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000054): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Noel", TankID: 10000054, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sNoel, Loadout: loadout, Behavior: tanks.NewBehavior(10000054, cat),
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

func TestNoelParityChargesAndCrystalCDR(t *testing.T) {
	ar, fc, noel, _ := setupNoelArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := noel.Behavior.(*tanks.NoelBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Rejected cast (start == dest) must not trigger cooldown
	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(noel.Position.X), DY: int16(noel.Position.Y),
	}), now)
	if noel.CooldownEnd(2) != 0 {
		t.Fatalf("expected rejected Space cast not to set cooldown, got %d", noel.CooldownEnd(2))
	}

	// Cast E (slot 1): consumes 1 charge, 6000ms regen with 20% crystal CDR -> 4800ms
	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during E windup")
	}
	cs1, ok := noel.Cooldowns.Get(1)
	if !ok || cs1.Charges == nil || cs1.Charges.Available != 2 {
		t.Fatalf("expected slot 1 Charges.Available == 2, got %+v", cs1)
	}
	if cs1.NextCharge.AtMS-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on E charge regen (4800), got %d", cs1.NextCharge.AtMS-now)
	}
}
