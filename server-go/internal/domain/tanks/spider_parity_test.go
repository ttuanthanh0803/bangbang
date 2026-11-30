package tanks_test

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupSpiderArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "spider-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1008, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSpider, err := cat.TankStats(10000008, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000008): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Spider", TankID: 10000008, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSpider, Loadout: loadout, Behavior: tanks.NewBehavior(10000008, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestSpiderParityChargeSkillAndCrystalCDR(t *testing.T) {
	ar, fc, spd, _ := setupSpiderArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := spd.Behavior.(*tanks.SpiderBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	now := fc.Now().UnixMilli()

	cs10, ok := spd.Cooldowns.Get(10)
	if !ok || cs10 == nil || cs10.Charges == nil {
		t.Fatalf("expected slot 10 charges initialized on spawn, got %+v (ok=%v)", cs10, ok)
	}
	availBefore := cs10.Charges.Available

	ar.HandleInput(spd.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 500, DY: 612,
	}), now)
	cs10After, _ := spd.Cooldowns.Get(10)
	if cs10After.Charges.Available != availBefore-1 {
		t.Fatalf("expected slot 10 charge decrement, before=%d after=%d", availBefore, cs10After.Charges.Available)
	}
	if cs10After.NextCharge.AtMS <= now {
		t.Fatalf("expected slot 10 NextCharge.AtMS > now, got %+v", cs10After.NextCharge)
	}
	if pkt := beh.CooldownPacket(ar, spd, 10, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 10")
	}
}

func TestSpiderParityStealthAoE(t *testing.T) {
	ar, fc, spd, enemy := setupSpiderArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore, _ := enemy.HP.Float64()

	ar.HandleInput(spd.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for i := 0; i < 30; i++ {
		fc.Advance(50 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	hpAfter, _ := enemy.HP.Float64()
	if hpAfter >= hpBefore {
		t.Fatalf("expected Spider field/AoE to hit stealthed enemy, hpBefore=%.0f hpAfter=%.0f", hpBefore, hpAfter)
	}
}

func TestSpiderParitySlot0CooldownSwapOnRandBasic(t *testing.T) {
	ar, fc, spd, _ := setupSpiderArena(t, nil)
	now := fc.Now().UnixMilli()

	// Casting R (slot 10) grants buff 303113 and must emit S1579 swapping slot 0 to 303131.
	pktsR := ar.HandleInput(spd.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 500, DY: 612,
	}), now)
	var sawSwapTo303131 bool
	for _, p := range pktsR {
		if p.MsgID == protocol.MsgSBattleCooldownChg && len(p.Payload) >= 5 && p.Payload[4] == 0 {
			if binary.LittleEndian.Uint32(p.Payload[0:4]) == 303131 {
				sawSwapTo303131 = true
			}
		}
	}
	if !sawSwapTo303131 {
		t.Fatalf("expected S1579 slot 0 -> 303131 after casting R, got packets: %+v", pktsR)
	}

	// Advance past 303112 lock duration (250ms) and fire empowered slot 0; removing 303113 must emit S1579 swapping back to 303100.
	fc.Advance(300 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	pktsBasic := ar.HandleInput(spd.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(spd.Position.X),
		SY:      int16(spd.Position.Y),
		DX:      500,
		DY:      612,
	}), now)
	var sawSwapTo303100 bool
	for _, p := range pktsBasic {
		if p.MsgID == protocol.MsgSBattleCooldownChg && len(p.Payload) >= 5 && p.Payload[4] == 0 {
			if binary.LittleEndian.Uint32(p.Payload[0:4]) == 303100 {
				sawSwapTo303100 = true
			}
		}
	}
	if !sawSwapTo303100 {
		t.Fatalf("expected S1579 slot 0 -> 303100 after empowered basic attack, got packets: %+v", pktsBasic)
	}
}
