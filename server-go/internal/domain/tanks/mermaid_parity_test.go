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

func mermaidAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupMermaidArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "mermaid-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1065, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sMermaid, err := cat.TankStats(10000065, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000065): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Mermaid", TankID: 10000065, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sMermaid, Loadout: loadout, Behavior: tanks.NewBehavior(10000065, cat),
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

func TestMermaidBehaviorCapabilitiesAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupMermaidArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("MermaidBehavior must implement HandlesSlot0Cast() == true")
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
		t.Fatalf("MermaidBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 1 (E) -> 20% crystal CDR (8000ms -> 6400ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+6400 {
		t.Fatalf("expected 20%% crystal CDR on slot 1 (%d), got %d", now+6400, cdEnd)
	}

	// Slot 2 (Space) -> IsReady() == true during 500ms windup, 20% crystal CDR (25000ms -> 20000ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Mermaid IsReady() == true during Space windup")
	}
	if cdEnd := p1.CooldownEnd(2); cdEnd != now+100+20000 {
		t.Fatalf("expected 20%% crystal CDR on slot 2 (%d), got %d", now+100+20000, cdEnd)
	}
	_ = mermaidAdvanceTo(ar, fc, now+1000)
}

func TestMermaidSlot1GeyserLifecycle(t *testing.T) {
	ar, fc, p1, p2 := setupMermaidArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.FlushPackets()

	castPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if len(castPkts) == 0 {
		t.Fatalf("expected cast packets for slot 1")
	}

	// Advance to 1000800ms when geyser triggers.
	stepPkts := mermaidAdvanceTo(ar, fc, now+800)

	var (
		sawExpireWarn bool
		spawnIndex    = -1
		removeIndex   = -1
		spawnObjID    uint32
	)

	for idx, p := range stepPkts {
		switch p.MsgID {
		case protocol.MsgSBattleScene:
			u, err := arena.DecodeSceneUpdate(p.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate error: %v", err)
			}
			if len(u.ExpiredBullets) > 0 {
				sawExpireWarn = true
			}
			if len(u.Removed) > 0 {
				for _, rem := range u.Removed {
					if spawnObjID != 0 && rem == spawnObjID {
						removeIndex = idx
					}
				}
			}
		case protocol.MsgSBattleSpawnObj:
			sp, err := arena.DecodeSpawnObject(p.Payload)
			if err != nil {
				t.Fatalf("DecodeSpawnObject error: %v", err)
			}
			if sp.TemplateID == 340202 {
				spawnIndex = idx
				spawnObjID = sp.ObjectID
			}
		}
	}

	if !sawExpireWarn {
		t.Fatalf("expected warning object (340201) to be expired in step packets")
	}
	if spawnIndex < 0 {
		t.Fatalf("expected geyser object (340202) spawn packet")
	}
	if removeIndex < 0 {
		t.Fatalf("expected geyser object (340202) remove packet")
	}
	if spawnIndex >= removeIndex {
		t.Fatalf("geyser spawn packet (index %d) must precede remove packet (index %d) so client removes the circle", spawnIndex, removeIndex)
	}
}
