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

func setupTransformerArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "transformer-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1049, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sTR, err := cat.TankStats(10000049, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000049): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Transformer", TankID: 10000049, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sTR, Loadout: loadout, Behavior: tanks.NewBehavior(10000049, cat),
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

func TestTransformerParityChargesCrystalCDRAndIsReady(t *testing.T) {
	ar, fc, tr, _ := setupTransformerArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := tr.Behavior.(*tanks.TransformerBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}
	cs10, ok := tr.Cooldowns.Get(10)
	if !ok || cs10 == nil || cs10.Charges == nil || cs10.Charges.Available != 2 {
		t.Fatalf("expected slot 10 charges=2 on spawn, got %+v", cs10)
	}

	now := fc.Now().UnixMilli()
	// Cast slot 10 (R): charge regen 6000ms * 0.8 = 4800ms; inter-cast 3000ms; IsReady() during 100ms windup.
	ar.HandleInput(tr.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during slot 10 windup")
	}
	cs10After, _ := tr.Cooldowns.Get(10)
	if cs10After.Charges.Available != 1 || cs10After.NextCharge.AtMS != now+4800 {
		t.Fatalf("expected R charge=1, nextCharge=%d, got %+v", now+4800, cs10After)
	}
	if tr.CooldownEnd(10)-now != 3000 {
		t.Fatalf("expected inter-cast CD 3000 on charge slot 10, got %d", tr.CooldownEnd(10)-now)
	}
	if pkt := beh.CooldownPacket(ar, tr, 10, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 10")
	}
}
