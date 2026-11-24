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

func doraemonAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupDoraemonArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "doraemon-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1080, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sDora, err := cat.TankStats(10000080, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000080): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Doraemon", TankID: 10000080, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sDora, Loadout: loadout, Behavior: tanks.NewBehavior(10000080, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 480, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	ar.AddActor(p3, now)
	return ar, fc, p1, p2, p3
}

func TestDoraemonSlot0RejectPassiveTrapSpaceStealthAndRPortal(t *testing.T) {
	ar, fc, p1, p2, p3 := setupDoraemonArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(354101, now) {
		t.Fatalf("expected spawn buff 354101")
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

	// Low-HP passive triggers 354121 untargetable; Space (slot 2) ends flight, checks IsReady(), hits stealthed p2, and applies CDR.
	p2.Damage(ar, p1, pycompat.MustDecimal("2600"), arena.DamageOptions{School: "true"}, now+20)
	if !p1.HasBuff(354121, now+20) || !p1.IsUntargetable(ar, now+20) {
		t.Fatalf("expected low-HP flight 354121 untargetable")
	}
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now+25)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), now+30)
	if p1.HasBuff(354121, now+30) || !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected Space cast to end 354121 flight and enter 50ms IsReady()")
	}
	if p1.CooldownEnd(2) != now+30+20000 {
		t.Fatalf("Space CDR = %d, want %d", p1.CooldownEnd(2), now+30+20000)
	}
	doraemonAdvanceTo(ar, fc, now+700)
	if p2.HP.String() == p2HPBefore || !p2.HasBuff(354303, now+700) {
		t.Fatalf("expected Space blast to hit stealthed p2 and apply 354303")
	}

	// R (slot 10) portal at (700,612) teleports ally p3 to Doraemon and heals.
	p3.Position = geometry.IntPoint{X: 700, Y: 612}
	p3.HP = pycompat.MustDecimal("1000")
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 700, DY: 612,
	}), now+720)
	doraemonAdvanceTo(ar, fc, now+3200)
	if p3.HP.Cmp(pycompat.MustDecimal("1000")) <= 0 {
		t.Fatalf("expected R portal to heal ally p3, got HP=%s", p3.HP.String())
	}
}
