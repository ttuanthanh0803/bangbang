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

func deadpoolAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupDeadpoolArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "deadpool-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1070, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sDP, err := cat.TankStats(10000070, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000070): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Deadpool", TankID: 10000070, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sDP, Loadout: loadout, Behavior: tanks.NewBehavior(10000070, cat),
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

func TestDeadpoolSlot0RejectEMarkFollowSpacePushAndRRebirth(t *testing.T) {
	ar, fc, p1, p2 := setupDeadpoolArena(t, &arena.LoadoutInfo{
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

	// E (slot 1) sets 4800ms CDR (6000*0.8), hits p2 -> applies 344212 follow-up -> recast blinks.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 564, DY: 612,
	}), now+20)
	if p1.CooldownEnd(1) != now+20+4800 {
		t.Fatalf("slot 1 CDR = %d, want %d", p1.CooldownEnd(1), now+20+4800)
	}
	deadpoolAdvanceTo(ar, fc, now+300)
	if !p1.HasBuff(344212, now+300) || !p2.HasBuff(344211, now+300) {
		t.Fatalf("expected E mark 344211 on p2 and 344212 on Deadpool")
	}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 1, DX: 564, DY: 612,
	}), now+310)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during 50ms E follow-up")
	}
	deadpoolAdvanceTo(ar, fc, now+370)
	if !p2.HasBuff(344205, now+370) {
		t.Fatalf("expected E follow-up blink to apply 344205 on p2")
	}

	// R (slot 10) grants 344101 -> lethal hit triggers 1000ms rebirth stasis (IsReady() == true, HP=1) -> returns at 50% MaxHP.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 564, DY: 612,
	}), now+400)
	if !p1.HasBuff(344101, now+400) {
		t.Fatalf("expected R buff 344101")
	}
	p2.Damage(ar, p1, pycompat.MustDecimal("99999"), arena.DamageOptions{School: "true"}, now+410)
	if !p1.Alive || !p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.HP.String() != "1.000" {
		t.Fatalf("expected rebirth rescue: alive=%v ready=%v HP=%s", p1.Alive, p1.Behavior.(interface{ IsReady() bool }).IsReady(), p1.HP.String())
	}
	deadpoolAdvanceTo(ar, fc, now+1420)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p1.HasBuff(344112, now+1420) {
		t.Fatalf("expected rebirth return after 1000ms with 344112")
	}
}
