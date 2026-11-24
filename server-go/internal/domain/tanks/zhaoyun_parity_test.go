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

func setupZhaoYunArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "zhaoyun-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1067, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sZY, err := cat.TankStats(10000067, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000067): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "ZhaoYun", TankID: 10000067, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sZY, Loadout: loadout, Behavior: tanks.NewBehavior(10000067, cat),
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

func TestZhaoYunParityChargesCrystalCDRAndIsReady(t *testing.T) {
	ar, fc, zy, _ := setupZhaoYunArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := zy.Behavior.(*tanks.ZhaoYunBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}
	for _, slot := range []int{1, 10} {
		cs, ok := zy.Cooldowns.Get(slot)
		if !ok || cs == nil || cs.Charges == nil || cs.Charges.Available != 2 {
			t.Fatalf("expected slot %d charges=2 on spawn, got %+v", slot, cs)
		}
	}

	now := fc.Now().UnixMilli()
	// Cast slot 2 (Space): IsReady() during 100ms windup, 25000ms * 0.8 = 20000ms crystal CDR.
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during slot 2 windup")
	}
	if zy.CooldownEnd(2)-now != 20000 {
		t.Fatalf("expected 20%% crystal CDR on Space (20000), got %d", zy.CooldownEnd(2)-now)
	}
	// Advance past slot 2 windup (100ms) so dash (slot 1) is not blocked.
	fc.Advance(150 * time.Millisecond)
	now2 := fc.Now().UnixMilli()
	ar.Step(now2)

	// Cast slot 1 (E): charge regen 8000ms * 0.8 = 6400ms; inter-cast 1500ms.
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now2)
	cs1After, _ := zy.Cooldowns.Get(1)
	if cs1After.Charges.Available != 1 || cs1After.NextCharge.AtMS != now2+6400 {
		t.Fatalf("expected E charge=1, nextCharge=%d, got %+v", now2+6400, cs1After)
	}
	if zy.CooldownEnd(1)-now2 != 1500 {
		t.Fatalf("expected inter-cast CD 1500 on charge slot 1, got %d", zy.CooldownEnd(1)-now2)
	}
	if pkt := beh.CooldownPacket(ar, zy, 1, now2); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}
