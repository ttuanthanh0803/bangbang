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

func setupSasukeArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "sasuke-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1093, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSasuke, err := cat.TankStats(10000093, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000093): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Sasuke", TankID: 10000093, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSasuke, Loadout: loadout, Behavior: tanks.NewBehavior(10000093, cat),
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

func TestSasukeParityCapabilitiesCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, sas, enemy := setupSasukeArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := sas.Behavior.(*tanks.SasukeBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := sas.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}

	now := fc.Now().UnixMilli()
	// Cast E (slot 1): IsReady() during 100ms windup, 6000ms with 20% CDR -> 4800ms
	ar.HandleInput(sas.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during E windup")
	}
	if sas.CooldownEnd(1)-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on E cooldown (4800), got %d", sas.CooldownEnd(1)-now)
	}

	mulanAdvanceTo(ar, fc, now+600)
	now = fc.Now().UnixMilli()
	enemy.Position = sas.Position
	enemy.Position.X += 80
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()
	// Cast Space (slot 2): 20000ms with 20% CDR -> 16000ms, hits stealthed enemy
	ar.HandleInput(sas.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if sas.CooldownEnd(2)-now != 16000 {
		t.Fatalf("expected 20%% crystal CDR on Space cooldown (16000), got %d", sas.CooldownEnd(2)-now)
	}
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Sasuke Space AoE to hit stealthed enemy, HP stayed %s", hpBefore)
	}
	if pkt := beh.CooldownPacket(ar, sas, 2, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 2")
	}
}
