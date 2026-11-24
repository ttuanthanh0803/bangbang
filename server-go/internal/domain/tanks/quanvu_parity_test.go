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

func setupQuanVuArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "quanvu-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1056, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sQV, err := cat.TankStats(10000056, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000056): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "QuanVu", TankID: 10000056, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sQV, Loadout: loadout, Behavior: tanks.NewBehavior(10000056, cat),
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

func TestQuanVuParityChargesAndCrystalCDR(t *testing.T) {
	ar, fc, qv, _ := setupQuanVuArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := qv.Behavior.(*tanks.QuanVuBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Rejected E cast (start == dest) must not set cooldown
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(qv.Position.X), DY: int16(qv.Position.Y),
	}), now)
	if qv.CooldownEnd(1) != 0 {
		t.Fatalf("expected rejected E cast not to set cooldown, got %d", qv.CooldownEnd(1))
	}

	// Cast R (slot 10): consumes 1 charge, applies 20% crystal CDR to charge regen
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	cs10, ok := qv.Cooldowns.Get(10)
	if !ok || cs10.Charges == nil || cs10.Charges.Available != cs10.Charges.Maximum-1 {
		t.Fatalf("expected slot 10 Charges.Available == Max-1, got %+v", cs10)
	}
	if cs10.NextCharge.AtMS <= now {
		t.Fatalf("expected active NextCharge on R cast")
	}
	if pkt := beh.CooldownPacket(ar, qv, 10, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 10")
	}
}
