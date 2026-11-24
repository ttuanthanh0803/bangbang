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

func setupPantherArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "panther-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1100, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sPanther, err := cat.TankStats(10000100, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000100): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Panther", TankID: 10000100, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sPanther, Loadout: loadout, Behavior: tanks.NewBehavior(10000100, cat),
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

func TestPantherParityCapabilitiesAndCrystalCDR(t *testing.T) {
	ar, fc, panther, _ := setupPantherArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := panther.Behavior.(*tanks.PantherBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := panther.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}

	now := fc.Now().UnixMilli()
	// Rejected cast (start == dest) must not set cooldown
	ar.HandleInput(panther.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(panther.Position.X), DY: int16(panther.Position.Y),
	}), now)
	if panther.CooldownEnd(1) != 0 {
		t.Fatalf("expected rejected E cast not to set cooldown, got %d", panther.CooldownEnd(1))
	}

	// Valid E cast (slot 1): 8000ms with 20% crystal CDR -> 6400ms
	ar.HandleInput(panther.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)
	if panther.CooldownEnd(1)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on E cooldown (6400), got %d", panther.CooldownEnd(1)-now)
	}
	if pkt := beh.CooldownPacket(ar, panther, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}
