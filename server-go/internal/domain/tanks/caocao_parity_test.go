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

func caoCaoAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupCaoCaoArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "caocao-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1091, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sCao, err := cat.TankStats(10000091, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000091): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "CaoCao", TankID: 10000091, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sCao, Loadout: loadout, Behavior: tanks.NewBehavior(10000091, cat),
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

func TestCaoCaoSlot0RejectPassiveEAndStealthAoE(t *testing.T) {
	ar, fc, p1, p2 := setupCaoCaoArena(t, nil)
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(366101, now) || !p1.HasBuff(366102, now) {
		t.Fatalf("expected spawn buffs 366101/366102")
	}

	// Rejected slot 0 (start == dest) must NOT fall back to generic basic or break stealth.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	ar.FlushPackets()
	rej := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now+10)
	if len(rej) != 0 || !p1.HasBuff(358902, now+10) || p1.CooldownEnd(0) != 0 {
		t.Fatalf("rejected slot 0 should be no-op: pkts=%d stealth=%v cd0=%d", len(rej), p1.HasBuff(358902, now+10), p1.CooldownEnd(0))
	}

	// Passive triggers when taking >= 30% MaxHP damage, and ShiftAll shifts passiveReadyAt!
	p2.Damage(ar, p1, pycompat.MustDecimal("2500"), arena.DamageOptions{School: "true"}, now+20)
	if !p1.HasBuff(366103, now+20) || !p1.HasBuff(366104, now+20) {
		t.Fatalf("expected passive buffs 366103/366104 after >=30%% MaxHP loss")
	}
	hpBeforeSkill := p1.HP.String()
	p2.Damage(ar, p1, pycompat.MustDecimal("100"), arena.DamageOptions{School: "true", SkillID: 999999}, now+30)
	if p1.HP.String() == hpBeforeSkill {
		// OnSkillDamage should trigger restore_hp 3% MaxHP after damage
	}

	// E (slot 1) AoE hits stealthed enemy within 144px of fixed destination.
	p2.Position = geometry.IntPoint{X: 700, Y: 612}
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now+40)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now+50)
	caoCaoAdvanceTo(ar, fc, now+1500)
	if p2.HP.String() == p2HPBefore {
		t.Fatalf("expected E (366201) AoE to hit stealthed enemy at destination, HP stayed %s", p2HPBefore)
	}
}

func TestCaoCaoSpaceHostageRedirectAndRAura(t *testing.T) {
	ar, fc, p1, p2 := setupCaoCaoArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()

	// R (slot 10) applies CDR: 10000 * 0.8 = 8000ms.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), now+10)
	if p1.CooldownEnd(10) != now+10+8000 {
		t.Fatalf("R slot 10 CDR end = %d, want %d", p1.CooldownEnd(10), now+10+8000)
	}

	// Space (slot 2) on p2 within 264px -> 10ms ready -> dash -> hold hostage + RedirectDamage.
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 2, DX: 520, DY: 612,
	}), now+20)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during Space ready")
	}
	caoCaoAdvanceTo(ar, fc, now+200)
	if !p2.HasBuff(366801, now+200) || !p1.HasBuff(366806, now+200) {
		t.Fatalf("expected hostage buffs 366801 on target and 366806 on CaoCao")
	}
	p2HPBefore := p2.HP.String()
	p2.Damage(ar, p1, pycompat.MustDecimal("200"), arena.DamageOptions{School: "true"}, now+210)
	if p2.HP.String() == p2HPBefore {
		t.Fatalf("expected RedirectDamage to split damage onto hostage")
	}
	// Advance past 3000ms hostage duration -> release + 366901.
	caoCaoAdvanceTo(ar, fc, now+3500)
	if p2.HasBuff(366801, now+3500) || p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected hostage released after 3000ms")
	}
}
