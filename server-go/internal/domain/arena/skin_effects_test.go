package arena_test

import (
	"bytes"
	"encoding/hex"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/protocol"
)

func mustDecodeHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("hex.DecodeString: %v", err)
	}
	return b
}

func TestTranslateSkinPacketsPythonGoldenVectors(t *testing.T) {
	cat := loadTestCatalog(t)
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "skin-golden",
		SceneID: 10,
		Map:     loadMap101(t, cat),
		Catalog: cat,
		Clock:   clock.NewFake(time.UnixMilli(1000)),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}

	stats, err := cat.TankStats(10000060, 1, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	viewer := arena.NewTankActor(arena.TankActorConfig{
		ID:     1,
		TankID: 10000060,
		Camp:   1,
		Human:  true,
		Stats:  stats,
	})

	fighters := map[int]arena.SkinFighter{
		1: {TankID: 10000060, TankExt: 10508},
		2: {TankID: 10000001, TankExt: 0},
	}

	vectors := []struct {
		name  string
		msgID uint16
		inHex string
		exHex string
	}{
		{
			name:  "1564_scene_fire_and_skill",
			msgID: protocol.MsgSBattleScene,
			inHex: "0100010000000a001400b4000401020029230000010000000a00140032003c009001fc1c05002a230000020000000a00140032003c0090015c8a050001000100000002000000c51d05000a00140032003c0001000000000000000000000000000000",
			exHex: "0100010000000a001400b4000401020029230000010000000a00140032003c009001dc4506002a230000020000000a00140032003c0090015c8a050001000100000002000000a54606000a00140032003c0001000000000000000000000000000000",
		},
		{
			name:  "1558_buff_add_by_caster",
			msgID: protocol.MsgSBattleBuffAdd,
			inHex: "02000000fd1c05004d000000010100000088130000",
			exHex: "02000000dd4506004d000000010100000088130000",
		},
		{
			name:  "1556_minion_20007_npc_and_335321_caster_3000_to_owner",
			msgID: protocol.MsgSBattleSpawnObj,
			inHex: "0a00000089130000274e00007800dc00f401000001f401000001000000000000000300d91d05000b00000001b80b0000cf1d05000c00000001010000005d8a05000d0000000102000000",
			exHex: "0a00000089130000294e00007800dc00f401000001f401000001000000000000000300b94606000b00000001b80b0000af4606000c00000001010000005d8a05000d0000000102000000",
		},
		{
			name:  "1556_scene_object",
			msgID: protocol.MsgSBattleSpawnObj,
			inHex: "0a0000008a130000c51d05009600fa0064000000016400000001000000000000000000",
			exHex: "0a0000008a130000a54606009600fa0064000000016400000001000000000000000000",
		},
		{
			name:  "1558_from_spawned_npc_5001",
			msgID: protocol.MsgSBattleBuffAdd,
			inHex: "02000000ff1c05004e0000000189130000d0070000",
			exHex: "02000000df4506004e0000000189130000d0070000",
		},
		{
			name:  "1572_cooldown",
			msgID: protocol.MsgSBattleCooldown,
			inHex: "611d05000101e803000000000000000000000000000001000000",
			exHex: "414606000101e803000000000000000000000000000001000000",
		},
		{
			name:  "1579_cooldown_chg",
			msgID: protocol.MsgSBattleCooldownChg,
			inHex: "c51d05000201d0070000000000000000000000000000",
			exHex: "a54606000201d0070000000000000000000000000000",
		},
		{
			name:  "1583_interrupt",
			msgID: protocol.MsgSBattleInterrupt,
			inHex: "01000000291e0500",
			exHex: "0100000009470600",
		},
		{
			name:  "1550_self_data",
			msgID: protocol.MsgSBattleSelfData,
			inHex: "01000000bc9698006400c800e8030000e80300000101020050310100fd1c05000100000001010000006400640000000101b40000000100000001000000f401b4000200fc1c050000ff00000000000000000000000000000000291e0500030188130000000000000000000000000000",
			exHex: "01000000bc9698006400c800e8030000e80300000101020050310100dd4506000100000001010000006400640000000101b40000000100000001000000f401b4000200dc45060000ff0000000000000000000000000000000009470600030188130000000000000000000000000000",
		},
		{
			name:  "1551_other_list",
			msgID: protocol.MsgSBattleOtherList,
			inHex: "020001000000bc9698006400c800e8030000e80300000101020050310100071d05000200000001010000006400640000000101b4000000010000000100000002000000819698006400c800e8030000e803000001010200503201005d8a05000300000001020000006400640000000101b40000000100000001000000",
			exHex: "020001000000bc9698006400c800e8030000e80300000101020050310100e74506000200000001010000006400640000000101b4000000010000000100000002000000819698006400c800e8030000e803000001010200503201005d8a05000300000001020000006400640000000101b40000000100000001000000",
		},
		{
			name:  "1552_other_enter",
			msgID: protocol.MsgSBattleOtherEnter,
			inHex: "01000000bc9698006400c800e8030000e803000001010200503101002a1e05000400000002010000006400640000000101b40000000100000001000000",
			exHex: "01000000bc9698006400c800e8030000e803000001010200503101000a4706000400000002010000006400640000000101b40000000100000001000000",
		},
	}

	inPkts := make([]arena.Packet, len(vectors))
	origCopies := make([][]byte, len(vectors))
	for i, v := range vectors {
		raw := mustDecodeHex(t, v.inHex)
		inPkts[i] = arena.Packet{MsgID: v.msgID, Payload: raw}
		origCopies[i] = bytes.Clone(raw)
	}

	outPkts := arena.TranslateSkinPackets(inPkts, fighters, ar, viewer)
	if len(outPkts) != len(vectors) {
		t.Fatalf("got %d packets, want %d", len(outPkts), len(vectors))
	}
	for i, v := range vectors {
		want := mustDecodeHex(t, v.exHex)
		if !bytes.Equal(outPkts[i].Payload, want) {
			t.Errorf("%s (%d):\ngot  %x\nwant %x", v.name, v.msgID, outPkts[i].Payload, want)
		}
		if !bytes.Equal(inPkts[i].Payload, origCopies[i]) {
			t.Errorf("%s mutated input payload in place", v.name)
		}
	}
}

func TestTranslateSkinPacketsTankMismatchAndNoop(t *testing.T) {
	cat := loadTestCatalog(t)
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "skin-mismatch",
		SceneID: 10,
		Map:     loadMap101(t, cat),
		Catalog: cat,
		Clock:   clock.NewFake(time.UnixMilli(1000)),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}

	// 10508 belongs to 10000060, not 10000001.
	fighters := map[int]arena.SkinFighter{
		1: {TankID: 10000001, TankExt: 10508},
	}
	pkt := arena.EncodeCooldown(335201, 1, 1, 1000, 0, 1)
	orig := bytes.Clone(pkt.Payload)
	out := arena.TranslateSkinPackets([]arena.Packet{pkt}, fighters, ar, nil)
	if len(out) != 1 || !bytes.Equal(out[0].Payload, orig) {
		t.Fatalf("expected mismatch tank_id to skip translation, got %x want %x", out[0].Payload, orig)
	}
}

func TestPresentPacketsPipeline(t *testing.T) {
	cat := loadTestCatalog(t)
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "present-pipeline",
		SceneID: 42,
		Map:     loadMap101(t, cat),
		Catalog: cat,
		Clock:   clock.NewFake(time.UnixMilli(1000)),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}

	stats1, err := cat.TankStats(10000060, 1, 0)
	if err != nil {
		t.Fatalf("TankStats 10000060: %v", err)
	}
	stats2, err := cat.TankStats(10000001, 1, 0)
	if err != nil {
		t.Fatalf("TankStats 10000001: %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{ID: 1, TankID: 10000060, Camp: 1, Human: true, Stats: stats1})
	p2 := arena.NewTankActor(arena.TankActorConfig{ID: 2, TankID: 10000001, Camp: 1, Human: true, Stats: stats2})
	ar.AddActor(p1, 1000)
	ar.AddActor(p2, 1000)

	fighters := map[int]arena.SkinFighter{
		1: {TankID: 10000060, TankExt: 10508},
		2: {TankID: 10000001, TankExt: 10126},
	}

	in := []arena.Packet{
		// Teammate non-space cooldown (dropped by TeamSpaceCooldowns)
		arena.EncodeCooldown(363201, 1, 1, 2000, 0, 2),
		// Teammate space cooldown (slot 2: kept + translated 363601 -> 663601)
		arena.EncodeCooldown(363601, 2, 1, 3000, 0, 2),
		// Immediate position snap inside 1564 (converted to 1554 by ImmediatePositions)
		arena.EncodeSceneUpdate(arena.SceneUpdate{
			Moves: []arena.MoveEvent{{Owner: 1, X: 120, Y: 240, Speed: 0, Direction: 8, Kind: 5}},
			Fires: []arena.FireEvent{{BulletID: 7001, Owner: 1, SX: 120, SY: 240, DX: 200, DY: 240, Speed: 400, SkillTemplate: 335100}},
		}),
	}

	out := arena.PresentPackets(in, fighters, ar, p1)
	// Expect:
	// 0: 1572 teammate space cooldown (663601)
	// 1: 1554 immediate stop move for actor 1 in scene 42
	// 2: 1564 with Fires translated (335100 -> 411100) and Moves stripped
	if len(out) != 3 {
		t.Fatalf("PresentPackets returned %d packets, want 3: %+v", len(out), out)
	}
	if out[0].MsgID != protocol.MsgSBattleCooldown {
		t.Fatalf("out[0].MsgID = %d, want 1572", out[0].MsgID)
	}
	cd, err := arena.DecodeCooldown(out[0].Payload)
	if err != nil || cd.SkillID != 663601 {
		t.Fatalf("teammate space cooldown = (%+v, %v), want SkillID=663601", cd, err)
	}
	if out[1].MsgID != protocol.MsgSBattleStopMove {
		t.Fatalf("out[1].MsgID = %d, want 1554", out[1].MsgID)
	}
	sm, err := arena.DecodeStopMove(out[1].Payload)
	if err != nil || sm.SceneID != 42 || sm.Owner != 1 || sm.X != 120 || sm.Y != 240 {
		t.Fatalf("stop move = (%+v, %v), want scene=42 owner=1 (120,240)", sm, err)
	}
	if out[2].MsgID != protocol.MsgSBattleScene {
		t.Fatalf("out[2].MsgID = %d, want 1564", out[2].MsgID)
	}
	sc, err := arena.DecodeSceneUpdate(out[2].Payload)
	if err != nil || len(sc.Moves) != 0 || len(sc.Fires) != 1 {
		t.Fatalf("scene update = (%+v, %v), want 0 moves and 1 fire", sc, err)
	}
	if sc.Fires[0].SkillTemplate != 411100 {
		t.Fatalf("fire event = %+v, want SkillTemplate=411100", sc.Fires[0])
	}
}

func TestTranslateSkinPacketsSpider10142Override(t *testing.T) {
	cat := loadTestCatalog(t)
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "spider-skin-10142",
		SceneID: 43,
		Map:     loadMap101(t, cat),
		Catalog: cat,
		Clock:   clock.NewFake(time.UnixMilli(1000)),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	fighters := map[int]arena.SkinFighter{
		1: {TankID: 10000008, TankExt: 10142},
	}
	in := []arena.Packet{
		arena.EncodeSceneUpdate(arena.SceneUpdate{
			Fires: []arena.FireEvent{
				{BulletID: 1, Owner: 1, SX: 100, SY: 100, DX: 200, DY: 100, Speed: 500, SkillTemplate: 303100},
				{BulletID: 2, Owner: 1, SX: 100, SY: 100, DX: 200, DY: 100, Speed: 500, SkillTemplate: 303131},
				{BulletID: 3, Owner: 1, SX: 100, SY: 100, DX: 200, DY: 100, Speed: 500, SkillTemplate: 303401},
			},
		}),
	}
	out := arena.TranslateSkinPackets(in, fighters, ar, nil)
	if len(out) != 1 {
		t.Fatalf("TranslateSkinPackets returned %d packets, want 1", len(out))
	}
	sc, err := arena.DecodeSceneUpdate(out[0].Payload)
	if err != nil || len(sc.Fires) != 3 {
		t.Fatalf("DecodeSceneUpdate = (%+v, %v), want 3 fires", sc, err)
	}
	if sc.Fires[0].SkillTemplate != 403100 || sc.Fires[1].SkillTemplate != 303131 || sc.Fires[2].SkillTemplate != 303401 {
		t.Fatalf("translated SkillTemplates = [%d, %d, %d], want [403100, 303131, 303401]",
			sc.Fires[0].SkillTemplate, sc.Fires[1].SkillTemplate, sc.Fires[2].SkillTemplate)
	}
}

func TestTranslateSkinPacketsDynamicSummonNPCTemplateID(t *testing.T) {
	cat := loadTestCatalog(t)
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "skin-dynamic-npc",
		SceneID: 44,
		Map:     loadMap101(t, cat),
		Catalog: cat,
		Clock:   clock.NewFake(time.UnixMilli(1000)),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000060, 1, 0)
	owner := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000060, Camp: 1, Human: true, Stats: stats,
	})
	summon := arena.NewTankActor(arena.TankActorConfig{
		ID: 5001, TankID: 10000060, Camp: 1, IsNPC: true, IsSummon: true, OwnerID: 1, NPCTemplateID: 20007, Stats: stats,
	})
	ar.AddActor(owner, 1000)
	ar.AddActor(summon, 1000)

	// Only owner is in fighters map; summon was spawned dynamically with NPCTemplateID=20007.
	fighters := map[int]arena.SkinFighter{
		1: {TankID: 10000060, TankExt: 10508},
	}
	in := []arena.Packet{
		arena.EncodeBuffAdd(2, 335103, 78, 1, 5001, 2000),
	}
	out := arena.TranslateSkinPackets(in, fighters, ar, owner)
	want := mustDecodeHex(t, "02000000df4506004e0000000189130000d0070000")
	if len(out) != 1 || !bytes.Equal(out[0].Payload, want) {
		t.Fatalf("dynamic summon NPC buff translation = %x, want %x", out[0].Payload, want)
	}
}
