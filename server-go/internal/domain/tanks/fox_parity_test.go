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

func foxAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupFoxArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "fox-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1086, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sFox, err := cat.TankStats(10000086, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000086): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Fox", TankID: 10000086, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sFox, Loadout: loadout, Behavior: tanks.NewBehavior(10000086, cat),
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

func TestFoxSlot0RejectEChargesSpaceBlinkFoxfireAndR(t *testing.T) {
	ar, fc, p1, p2 := setupFoxArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(360101, now) {
		t.Fatalf("expected spawn buff 360101")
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

	// Space (slot 2): 50ms blink ready (IsReady() == true), 4800ms charge regen CDR, stacks foxfire.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now+20)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during 50ms Space blink")
	}
	cd := p1.CooldownPacket(ar, 2, now+20)
	dec, err := arena.DecodeCooldown(cd.Payload)
	if err != nil || dec.Count != 2 || dec.NextChargeMS != uint64(now+20+4800) {
		t.Fatalf("unexpected Space cooldown: err=%v dec=%+v", err, dec)
	}
	foxAdvanceTo(ar, fc, now+100)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p2.HasBuff(360302, now+100) {
		t.Fatalf("expected Space blink resolved and 360302 applied on p2")
	}

	// E (slot 1) fires 3 waves (360401) and R (slot 10) fires homing orb (360201) with 6400ms CDR.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+120)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 10, DX: 520, DY: 612,
	}), now+130)
	if p1.CooldownEnd(10) != now+130+6400 {
		t.Fatalf("expected R CDR = %d, got %d", now+130+6400, p1.CooldownEnd(10))
	}
	foxAdvanceTo(ar, fc, now+600)
	if !p2.HasBuff(360202, now+600) {
		t.Fatalf("expected R orb to hit p2 and apply 360202")
	}
}
