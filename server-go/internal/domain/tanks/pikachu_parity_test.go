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

func setupPikachuArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "pikachu-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1047, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sPika, err := cat.TankStats(10000047, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000047): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Pikachu", TankID: 10000047, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sPika, Loadout: loadout, Behavior: tanks.NewBehavior(10000047, cat),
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

func TestPikachuParityChargesCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, pika, enemy := setupPikachuArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := pika.Behavior.(*tanks.PikachuBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Cast R (slot 10): consumes 1 charge, 6000ms regen with 20% crystal CDR -> 4800ms, IsReady() during windup
	ar.HandleInput(pika.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during R windup")
	}
	cs10, ok := pika.Cooldowns.Get(10)
	if !ok || cs10.Charges == nil || cs10.Charges.Available != 1 {
		t.Fatalf("expected slot 10 Charges.Available == 1, got %+v", cs10)
	}
	if cs10.NextCharge.AtMS-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on R charge regen (4800), got %d", cs10.NextCharge.AtMS-now)
	}

	mulanAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()
	// Cast Space (slot 2): 25000ms with 20% CDR -> 20000ms, hits stealthed enemy
	ar.HandleInput(pika.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if pika.CooldownEnd(2)-now != 20000 {
		t.Fatalf("expected 20%% crystal CDR on Space cooldown (20000), got %d", pika.CooldownEnd(2)-now)
	}
	mulanAdvanceTo(ar, fc, now+600)
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Pikachu Space discharge to hit stealthed enemy, HP stayed %s", hpBefore)
	}
}
