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

func setupSwordGodArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "swordgod-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1081, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSG, err := cat.TankStats(10000081, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000081): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "SwordGod", TankID: 10000081, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSG, Loadout: loadout, Behavior: tanks.NewBehavior(10000081, cat),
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

func TestSwordGodParityChargesCrystalCDRAndRejectedSlot0(t *testing.T) {
	ar, fc, sg, _ := setupSwordGodArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := sg.Behavior.(*tanks.SwordGodBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	cs1, ok := sg.Cooldowns.Get(1)
	if !ok || cs1 == nil || cs1.Charges == nil || cs1.Charges.Available != 3 {
		t.Fatalf("expected slot 1 charges=3 on spawn, got %+v", cs1)
	}

	now := fc.Now().UnixMilli()
	// Rejected slot 0 (start == dest) must preserve stealth 358902.
	sg.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: sg.ID, DurationMS: 5000, HasDuration: true}, now)
	ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now)
	if !sg.HasBuff(358902, now) {
		t.Fatalf("expected rejected slot 0 cast to preserve stealth")
	}

	// Cast slot 1 (E): charge regen 6000ms * 0.8 = 4800ms; inter-cast 2000ms (no crystal CDR on charge slot 1).
	ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	cs1After, _ := sg.Cooldowns.Get(1)
	if cs1After.Charges.Available != 2 || cs1After.NextCharge.AtMS != now+4800 {
		t.Fatalf("expected E charge=2, nextCharge=%d, got %+v", now+4800, cs1After)
	}
	if sg.CooldownEnd(1)-now != 2000 {
		t.Fatalf("expected inter-cast CD 2000 on charge slot 1, got %d", sg.CooldownEnd(1)-now)
	}
	if pkt := beh.CooldownPacket(ar, sg, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}
