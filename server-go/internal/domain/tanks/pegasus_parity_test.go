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

func setupPegasusArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "pegasus-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1035, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sPeg, err := cat.TankStats(10000035, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000035): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Pegasus", TankID: 10000035, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sPeg, Loadout: loadout, Behavior: tanks.NewBehavior(10000035, cat),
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

func TestPegasusParityChargesAndCrystalCDR(t *testing.T) {
	ar, fc, peg, _ := setupPegasusArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := peg.Behavior.(*tanks.PegasusBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Cast R (slot 10): consumes 1 charge, 6000ms regen with 20% crystal CDR -> 4800ms
	ar.HandleInput(peg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	cs10, ok := peg.Cooldowns.Get(10)
	if !ok || cs10.Charges == nil || cs10.Charges.Available != 1 {
		t.Fatalf("expected slot 10 Charges.Available == 1, got %+v", cs10)
	}
	if cs10.NextCharge.AtMS-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on R charge regen (4800), got %d", cs10.NextCharge.AtMS-now)
	}

	// Cast Space (slot 2): IsReady() during 150ms windup, 20000ms with 20% CDR -> 16000ms
	ar.HandleInput(peg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during Space windup")
	}
	if peg.CooldownEnd(2)-now != 16000 {
		t.Fatalf("expected 20%% crystal CDR on Space cooldown (16000), got %d", peg.CooldownEnd(2)-now)
	}
	if pkt := beh.CooldownPacket(ar, peg, 10, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 10")
	}
}
