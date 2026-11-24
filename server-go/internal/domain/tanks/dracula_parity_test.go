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

func draculaAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupDraculaArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "dracula-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1057, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sDrac, err := cat.TankStats(10000057, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000057): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Dracula", TankID: 10000057, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sDrac, Loadout: loadout, Behavior: tanks.NewBehavior(10000057, cat),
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

func TestDraculaSlot0RejectBatStealthHitLinkLoansAndSpaceSwap(t *testing.T) {
	ar, fc, p1, p2 := setupDraculaArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(332101, now) || !p1.HasBuff(332103, now) {
		t.Fatalf("expected spawn buffs 332101..332103")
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

	// E (slot 1) burst hits stealthed p2 within 120px and sets 6400ms CDR.
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 3000, HasDuration: true}, now+15)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+20)
	if p2.HP.String() == p2HPBefore || p1.CooldownEnd(1) != now+20+6400 {
		t.Fatalf("expected E initial burst to hit stealthed p2 and set 6400ms CDR; cd=%d", p1.CooldownEnd(1))
	}

	// End bat form after 500ms, then Space (slot 2) enters 1500ms ritual (IsReady() == true) and swaps HP% on completion.
	draculaAdvanceTo(ar, fc, now+550)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+550)
	p2.RemoveBuffByTemplate(ar, 358902, now+550)
	p1.HP = pycompat.MustDecimal("1000")
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 2, DX: 520, DY: 612,
	}), now+560)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.CooldownEnd(2) != now+560+24000 {
		t.Fatalf("expected Space IsReady() and 24000ms CDR; cd=%d", p1.CooldownEnd(2))
	}
	draculaAdvanceTo(ar, fc, now+2100)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.HP.Cmp(pycompat.MustDecimal("1000")) <= 0 {
		t.Fatalf("expected Space swap to heal Dracula above 1000, got HP=%s", p1.HP.String())
	}
}

func TestDraculaCleanseTargetObserver(t *testing.T) {
	ar, fc, p1, p2 := setupDraculaArena(t, nil)
	now := fc.Now().UnixMilli()

	obs, ok := p1.Behavior.(arena.CleanseTargetObserver)
	if !ok {
		t.Fatalf("DraculaBehavior must implement arena.CleanseTargetObserver")
	}

	// Calling Cleanse on p2 must trigger Dracula's OnTargetCleanse without crashing
	p2.Cleanse(ar, now+100)
	obs.OnTargetCleanse(ar, p1, p2, now+100)
}
