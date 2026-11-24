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

func setupSpongeArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "sponge-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1045, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSponge, err := cat.TankStats(10000045, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000045): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Sponge", TankID: 10000045, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSponge, Loadout: loadout, Behavior: tanks.NewBehavior(10000045, cat),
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

func TestSpongeParityCapabilitiesCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, spg, enemy := setupSpongeArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := spg.Behavior.(*tanks.SpongeBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if _, ok := spg.Cooldowns.Get(10); ok {
		t.Fatalf("expected slot 10 deleted on spawn for Sponge")
	}

	now := fc.Now().UnixMilli()
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore, _ := enemy.HP.Float64()

	// Cast slot 2 (Space): 20000ms * 0.8 = 16000ms crystal CDR, and AoE hits stealthed enemy.
	ar.HandleInput(spg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now)
	if spg.CooldownEnd(2)-now != 16000 {
		t.Fatalf("expected 20%% crystal CDR on slot 2 (16000), got %d", spg.CooldownEnd(2)-now)
	}
	hpAfter, _ := enemy.HP.Float64()
	if hpAfter >= hpBefore {
		t.Fatalf("expected Sponge Space AoE to hit stealthed enemy, hpBefore=%.0f hpAfter=%.0f", hpBefore, hpAfter)
	}
	if pkt := beh.CooldownPacket(ar, spg, 2, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 2")
	}
}
