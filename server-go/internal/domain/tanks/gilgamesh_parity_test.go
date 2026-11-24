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

func gilgameshAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupGilgameshArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "gilgamesh-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1088, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sGil, err := cat.TankStats(10000088, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000088): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Gilgamesh", TankID: 10000088, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sGil, Loadout: loadout, Behavior: tanks.NewBehavior(10000088, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestGilgameshSlot0RejectEFieldStealthSpaceWeaponsAndRShield(t *testing.T) {
	ar, fc, p1, p2 := setupGilgameshArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(362101, now) || !p1.HasBuff(362102, now) {
		t.Fatalf("expected spawn buffs 362101/362102")
	}

	// Rejected slot 0 (start == dest) must NOT fall back to generic basic or break stealth.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	ar.FlushPackets()
	rej := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now+10)
	if len(rej) != 0 || !p1.HasBuff(358902, now+10) || p1.CooldownEnd(0) != 0 {
		t.Fatalf("rejected slot 0 should be no-op")
	}

	// E (slot 1) field hits stealthed p2 within 144px and uses 6400ms CDR (8000*0.8).
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now+15)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+20)
	if p1.CooldownEnd(1) != now+20+6400 {
		t.Fatalf("expected E CDR = %d, got %d", now+20+6400, p1.CooldownEnd(1))
	}
	gilgameshAdvanceTo(ar, fc, now+400)
	if p2.HP.String() == p2HPBefore || !p2.HasBuff(362203, now+400) {
		t.Fatalf("expected E field to hit stealthed p2 and apply 362203")
	}

	// R (slot 10) grants 20% MaxHP shield 362402 and 6400ms CDR; Space (slot 2) fires weapons + 20000ms CDR.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), now+410)
	if !p1.HasBuff(362402, now+410) || p1.CooldownEnd(10) != now+410+6400 {
		t.Fatalf("expected R shield 362402 and 6400ms CDR; cd=%d", p1.CooldownEnd(10))
	}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+420)
	if p1.CooldownEnd(2) != now+420+20000 {
		t.Fatalf("expected Space CDR = %d, got %d", now+420+20000, p1.CooldownEnd(2))
	}
}
