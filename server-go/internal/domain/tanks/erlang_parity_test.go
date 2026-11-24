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

func erlangAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupErlangArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "erlang-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1087, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sErl, err := cat.TankStats(10000087, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000087): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Erlang", TankID: 10000087, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sErl, Loadout: loadout, Behavior: tanks.NewBehavior(10000087, cat),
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

func TestErlangSlot0RejectDogBlinkSpacePhasesAndRStealthAoE(t *testing.T) {
	ar, fc, p1, p2 := setupErlangArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(361101, now) || !p1.HasBuff(361102, now) {
		t.Fatalf("expected spawn buffs 361101/361102")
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

	// R (slot 10) hits stealthed p2 within 192px, applies 361403, and uses 4800ms CDR (6000*0.8).
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now+15)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now+20)
	if p2.HP.String() == p2HPBefore || !p2.HasBuff(361403, now+20) || p1.CooldownEnd(10) != now+20+4800 {
		t.Fatalf("expected R to hit stealthed p2 and apply 4800ms CDR; cd=%d", p1.CooldownEnd(10))
	}

	// E (slot 1) throws dog (6400ms CDR) -> second cast enters 50ms IsReady() -> blinks and hits.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now+30)
	if !p1.HasBuff(361201, now+30) || p1.CooldownEnd(1) != now+30+6400 {
		t.Fatalf("expected E dog buff 361201 and 6400ms CDR; cd=%d", p1.CooldownEnd(1))
	}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now+50)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during 50ms E blink")
	}
	erlangAdvanceTo(ar, fc, now+120)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p1.HasBuff(361803, now+120) {
		t.Fatalf("expected E blink resolved at +120ms")
	}

	// Space (slot 2) phase 1 sets 12000ms CDR (15000*0.8) and advances to phase 2 after 100ms ready.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+130)
	if p1.CooldownEnd(2) != now+130+12000 {
		t.Fatalf("expected Space phase 1 CDR = %d, got %d", now+130+12000, p1.CooldownEnd(2))
	}
	erlangAdvanceTo(ar, fc, now+250)
	if !p1.HasBuff(361303, now+250) {
		t.Fatalf("expected Space phase 2 buff 361303")
	}
}
