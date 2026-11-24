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

func captainAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupCaptainArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "captain-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1031, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sCap, err := cat.TankStats(10000031, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000031): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Captain", TankID: 10000031, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sCap, Loadout: loadout, Behavior: tanks.NewBehavior(10000031, cat),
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

func TestCaptainSlot0RejectEBoomerangCDRAndShiftAll(t *testing.T) {
	ar, fc, p1, p2, p3 := setupCaptainArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	ar.Step(now)
	if !p1.HasBuff(323101, now) || !p3.HasBuff(323102, now) {
		t.Fatalf("expected spawn buff 323101 and command aura 323102 on ally")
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

	// Cast E (slot 1): slot 1 inter-cast CD=4000ms (exempt from Crystal CDR for charge slot), charge regen=6400ms (20% CDR).
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now+20)
	cd := p1.CooldownPacket(ar, 1, now+20)
	dec, err := arena.DecodeCooldown(cd.Payload)
	if err != nil || dec.Count != 1 || dec.EndMS != uint64(now+20+4000) || dec.NextChargeMS != uint64(now+20+6400) {
		t.Fatalf("unexpected E cooldown after cast: err=%v dec=%+v (pkts=%d)", err, dec, len(pkts))
	}

	// Outbound + Return boomerang hits p2 and reduces eNextCharge by 1200ms on return hit.
	p2HPBefore := p2.HP.String()
	captainAdvanceTo(ar, fc, now+2000)
	if p2.HP.String() == p2HPBefore {
		t.Fatalf("expected Captain E boomerang to damage p2")
	}

	// ShiftAll (+10000ms) shifts eNextCharge cleanly.
	ar.ShiftAll(10_000)
	fc.Advance(10_000 * time.Millisecond)
	captainAdvanceTo(ar, fc, fc.Now().UnixMilli()+7000)
	cdAfter := p1.CooldownPacket(ar, 1, fc.Now().UnixMilli())
	decAfter, _ := arena.DecodeCooldown(cdAfter.Payload)
	if decAfter.Count != 2 {
		t.Fatalf("expected E charges restored to 2 after ShiftAll + regen, got %+v", decAfter)
	}
}

func TestCaptainSpaceCourageAndR(t *testing.T) {
	ar, fc, p1, _, p3 := setupCaptainArena(t, nil)
	now := fc.Now().UnixMilli()

	// R (slot 10) on ally p3 applies 323401/323402 for 1250ms.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p3.ID), Slot: 10, DX: 480, DY: 612,
	}), now+10)
	if !p1.HasBuff(323401, now+10) || !p3.HasBuff(323401, now+10) {
		t.Fatalf("expected R buffs 323401 on Captain and ally")
	}

	// Space (slot 2) ready 500ms -> shield 323301 on allies within 360px.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now+20)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during Space windup")
	}
	captainAdvanceTo(ar, fc, now+520)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p1.HasBuff(323301, now+520) || !p3.HasBuff(323301, now+520) {
		t.Fatalf("expected Space shield 323301 on allies after 500ms")
	}
}
