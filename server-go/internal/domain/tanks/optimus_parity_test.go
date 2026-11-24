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

func setupOptimusArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "optimus-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1062, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sOpt, err := cat.TankStats(10000062, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000062): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Optimus", TankID: 10000062, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sOpt, Loadout: loadout, Behavior: tanks.NewBehavior(10000062, cat),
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

func TestOptimusParityCooldownAndStealthAoE(t *testing.T) {
	ar, fc, opt, enemy := setupOptimusArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := opt.Behavior.(*tanks.OptimusBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Cast R (slot 10) onto stealthed enemy
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()
	ar.HandleInput(opt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	if opt.CooldownEnd(10)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on R cooldown (6400), got %d", opt.CooldownEnd(10)-now)
	}
	mulanAdvanceTo(ar, fc, now+600)
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Optimus sword land AoE to hit stealthed enemy, HP stayed %s", hpBefore)
	}
	if pkt := beh.CooldownPacket(ar, opt, 0, fc.Now().UnixMilli()); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 0")
	}
}
