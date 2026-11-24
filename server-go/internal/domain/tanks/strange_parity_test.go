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

func setupStrangeArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "strange-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1083, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sStrange, err := cat.TankStats(10000083, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000083): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Strange", TankID: 10000083, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sStrange, Loadout: loadout, Behavior: tanks.NewBehavior(10000083, cat),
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

func TestStrangeParityCapabilitiesCrystalCDRAndRejectedSlot0(t *testing.T) {
	ar, fc, stg, _ := setupStrangeArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := stg.Behavior.(*tanks.StrangeBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}

	now := fc.Now().UnixMilli()
	// Rejected slot 0 (start == dest) must preserve stealth 358902.
	stg.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: stg.ID, DurationMS: 5000, HasDuration: true}, now)
	ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now)
	if !stg.HasBuff(358902, now) {
		t.Fatalf("expected rejected slot 0 cast to preserve stealth")
	}

	// Cast slot 10 (R): 6000ms * 0.8 = 4800ms crystal CDR.
	ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if stg.CooldownEnd(10)-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on R (4800), got %d", stg.CooldownEnd(10)-now)
	}

	// Cast slot 1 (E): IsReady() during 50ms windup.
	ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during slot 1 windup")
	}
	if pkt := beh.CooldownPacket(ar, stg, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}
