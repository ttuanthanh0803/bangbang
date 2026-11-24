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

func daredevilAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupDaredevilArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "daredevil-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1115, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sDare, err := cat.TankStats(10000115, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000115): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Daredevil", TankID: 10000115, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sDare, Loadout: loadout, Behavior: tanks.NewBehavior(10000115, cat),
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

func TestDaredevilSlot0RejectLedgerSpaceStealthAndChargeCDR(t *testing.T) {
	ar, fc, p1, p2 := setupDaredevilArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(391101, now) || !p1.HasBuff(391105, now) {
		t.Fatalf("expected spawn buffs 391101..391105")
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

	// Space (slot 2) opens ledger (391113), 100ms ready (IsReady()==true), hits stealthed enemy within 192px, and sets 6400ms charge regen CDR.
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 3000, HasDuration: true}, now+15)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now+20)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p1.HasBuff(391113, now+20) {
		t.Fatalf("expected IsReady() and ledger buff 391113")
	}
	cd := p1.CooldownPacket(ar, 2, now+20)
	dec, err := arena.DecodeCooldown(cd.Payload)
	if err != nil || dec.Count != 2 || dec.NextChargeMS != uint64(now+20+6400) {
		t.Fatalf("unexpected Space cooldown: err=%v dec=%+v", err, dec)
	}
	daredevilAdvanceTo(ar, fc, now+120)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || p2.HP.String() == p2HPBefore || !p1.HasBuff(391307, now+120) {
		t.Fatalf("expected Space blast to hit stealthed enemy and grant 391307; p2HP=%s", p2.HP.String())
	}

	// ShiftAll (+10000ms) shifts charge regen and ledger end cleanly.
	ar.ShiftAll(10_000)
	fc.Advance(10_000 * time.Millisecond)
	daredevilAdvanceTo(ar, fc, fc.Now().UnixMilli()+7000)
	cdAfter := p1.CooldownPacket(ar, 2, fc.Now().UnixMilli())
	decAfter, _ := arena.DecodeCooldown(cdAfter.Payload)
	if decAfter.Count != 3 || p1.HasBuff(391113, fc.Now().UnixMilli()) {
		t.Fatalf("expected Space charges restored to 3 and ledger settled after ShiftAll, got %+v", decAfter)
	}
}
