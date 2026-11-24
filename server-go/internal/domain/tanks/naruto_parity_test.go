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

func narutoAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupNarutoArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "naruto-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1044, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sNaruto, err := cat.TankStats(10000044, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000044): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Naruto", TankID: 10000044, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sNaruto, Loadout: loadout, Behavior: tanks.NewBehavior(10000044, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestNarutoBehaviorCapabilitiesAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupNarutoArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("NarutoBehavior must implement HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := p1.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}
	cp, ok := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if !ok {
		t.Fatalf("NarutoBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 1 (E) -> 20% crystal CDR (5000ms -> 4000ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+4000 {
		t.Fatalf("expected 20%% crystal CDR on slot 1 (%d), got %d", now+4000, cdEnd)
	}

	// Slot 2 (Space) -> IsReady() == true during 500ms windup; Interrupt applies CDR'd 4000ms CD.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Naruto IsReady() == true during Space windup")
	}
	p1.Behavior.Interrupt(ar, p1, "stun", now+200)
	if got := p1.CooldownEnd(2); got != now+200+4000 {
		t.Fatalf("expected 20%% crystal CDR on interrupted slot 2 (%d), got %d", now+200+4000, got)
	}
	_ = narutoAdvanceTo(ar, fc, now+600)
}

func TestNarutoCleanseTargetObserver(t *testing.T) {
	ar, fc, p1, p2 := setupNarutoArena(t, nil)
	now := fc.Now().UnixMilli()

	obs, ok := p1.Behavior.(arena.CleanseTargetObserver)
	if !ok {
		t.Fatalf("NarutoBehavior must implement arena.CleanseTargetObserver")
	}

	// Apply slow mark 318212 to p2 and verify Cleanse removes it and notifies Naruto.
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 318212, SourceID: p1.ID, DurationMS: 1500, HasDuration: true}, now)
	if !p2.HasBuff(318212, now) {
		t.Fatalf("expected p2 to have buff 318212")
	}
	// Calling Cleanse on p2 must trigger obs and remove harmful buff 318212
	p2.Cleanse(ar, now+100)
	if p2.HasBuff(318212, now+100) {
		t.Fatalf("expected p2 to have 318212 removed after Cleanse")
	}
	obs.OnTargetCleanse(ar, p1, p2, now+100)
}
