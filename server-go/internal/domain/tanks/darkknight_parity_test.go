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

func darkKnightAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupDarkKnightArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "darkknight-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1030, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sDK, err := cat.TankStats(10000030, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000030): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "DarkKnight", TankID: 10000030, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sDK, Loadout: loadout, Behavior: tanks.NewBehavior(10000030, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestDarkKnightSlot0RejectStealthCDRPoisonSpaceStealthAndRChannel(t *testing.T) {
	ar, fc, p1, p2 := setupDarkKnightArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()

	// Rejected slot 0 (start == dest) must NOT fall back to generic basic or break stealth.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	ar.FlushPackets()
	rej := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now+10)
	if len(rej) != 0 || !p1.HasBuff(358902, now+10) || p1.CooldownEnd(0) != 0 {
		t.Fatalf("rejected slot 0 should be no-op")
	}

	// E (slot 1) enters stealth (305202); breaking stealth via R (slot 10) starts 6400ms CDR (8000*0.8) on slot 1, and R starts 4800ms CDR (6000*0.8).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+20)
	if !p1.HasBuff(305202, now+20) || !p1.IsUntargetable(ar, now+20) {
		t.Fatalf("expected E stealth 305202 and untargetable")
	}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 564, DY: 612,
	}), now+30)
	if p1.HasBuff(305202, now+30) || !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected R to break E stealth and enter channel (IsReady)")
	}
	if p1.CooldownEnd(1) != now+30+6400 || p1.CooldownEnd(10) != now+30+4800 {
		t.Fatalf("unexpected CDR cooldowns: slot1=%d (want %d) slot10=%d (want %d)",
			p1.CooldownEnd(1), now+30+6400, p1.CooldownEnd(10), now+30+4800)
	}
	darkKnightAdvanceTo(ar, fc, now+1100)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p2.HasBuff(305112, now+1100) {
		t.Fatalf("expected R channel ended and poison 305112 applied on p2")
	}

	// Space (slot 2) cone hits stealthed enemy and applies 305301.
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 3000, HasDuration: true}, now+1110)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), now+1120)
	if !p2.HasBuff(305301, now+1120) {
		t.Fatalf("expected Space cone to hit stealthed p2 and apply 305301")
	}
}
