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

func edwinaAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupEdwinaArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "edwina-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1066, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sEdw, err := cat.TankStats(10000066, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000066): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Edwina", TankID: 10000066, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sEdw, Loadout: loadout, Behavior: tanks.NewBehavior(10000066, cat),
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

func TestEdwinaSlot0RejectEAuraSpaceStealthFieldAndR(t *testing.T) {
	ar, fc, p1, p2 := setupEdwinaArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(341101, now) || !p1.HasBuff(341104, now) {
		t.Fatalf("expected spawn buffs 341101..341104")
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

	// Space (slot 2) 500ms ready (IsReady() == true), 20000ms CDR (25000*0.8), hits stealthed p2 in strip.
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now+15)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now+20)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.CooldownEnd(2) != now+20+20000 {
		t.Fatalf("expected Space IsReady() and 20000ms CDR; cd=%d", p1.CooldownEnd(2))
	}
	edwinaAdvanceTo(ar, fc, now+1100)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || p2.HP.String() == p2HPBefore || !p2.HasBuff(341311, now+1100) {
		t.Fatalf("expected Space field to hit stealthed p2 and apply 341311; p2HP=%s", p2.HP.String())
	}

	// R (slot 10) dash + 8000ms CDR (10000*0.8).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), now+1120)
	if !p1.HasBuff(341401, now+1120) || p1.CooldownEnd(10) != now+1120+8000 {
		t.Fatalf("expected R 341401 and 8000ms CDR; cd=%d", p1.CooldownEnd(10))
	}
}
