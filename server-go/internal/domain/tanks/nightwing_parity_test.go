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

func setupNightWingArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "nightwing-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1114, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sNW, err := cat.TankStats(10000114, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000114): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "NightWing", TankID: 10000114, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sNW, Loadout: loadout, Behavior: tanks.NewBehavior(10000114, cat),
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

func TestNightWingParityCooldownAndRCharges(t *testing.T) {
	ar, fc, nw, _ := setupNightWingArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := nw.Behavior.(*tanks.NightWingBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	ar.HandleInput(nw.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(nw.Position.X), DY: int16(nw.Position.Y),
	}), now)
	pkt0 := beh.CooldownPacket(ar, nw, 0, now)
	if pkt0 == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 0")
	}
	if nw.CooldownEnd(1)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on E cooldown (6400), got %d", nw.CooldownEnd(1)-now)
	}

	ar.HandleInput(nw.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during R windup")
	}
	cs10, ok := nw.Cooldowns.Get(10)
	if !ok || cs10.Charges == nil || cs10.Charges.Available != 1 {
		t.Fatalf("expected slot 10 Charges.Available == 1, got %+v", cs10)
	}
	if cs10.NextCharge.AtMS-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on R charge regen (6400), got %d", cs10.NextCharge.AtMS-now)
	}
}
