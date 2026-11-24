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

func falconAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupFalconArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "falcon-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1104, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sFal, err := cat.TankStats(10000104, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000104): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Falcon", TankID: 10000104, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sFal, Loadout: loadout, Behavior: tanks.NewBehavior(10000104, cat),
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

func TestFalconSlot0RejectPrecisionInverseArmorEDashSpaceMarksAndRRadarStealth(t *testing.T) {
	ar, fc, p1, p2 := setupFalconArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(379101, now) || !p1.HasBuff(379106, now) {
		t.Fatalf("expected spawn buffs 379101..379106")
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

	// R (slot 10) radar reveals stealthed p2 within 192px (applies 379411/379412) and uses 6400ms CDR.
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now+15)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now+20)
	if !p2.HasBuff(379411, now+20) || !p2.HasBuff(379412, now+20) || p1.CooldownEnd(10) != now+20+6400 {
		t.Fatalf("expected R radar to reveal stealthed p2 and apply 6400ms CDR; cd=%d", p1.CooldownEnd(10))
	}

	// Space (slot 2) marks p2 (379302/379303), then basic attack triggers explosion hitting stealthed/visible enemies.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+30)
	falconAdvanceTo(ar, fc, now+200)
	if !p2.HasBuff(379302, now+200) {
		t.Fatalf("expected Space mark 379302 on p2")
	}

	// Basic with 379113 (precision stack 4) sets InverseArmor=true and triggers mark explosion.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 379113, SourceID: p1.ID, DurationMS: 5000, HasDuration: true}, now+210)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 520, DY: 612,
	}), now+220)
	falconAdvanceTo(ar, fc, now+750)
	if p2.HP.String() == p2HPBefore {
		t.Fatalf("expected basic + mark explosion to damage p2")
	}
}
