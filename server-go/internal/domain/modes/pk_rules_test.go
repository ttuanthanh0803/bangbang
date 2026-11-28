package modes_test

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"math/rand"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func newTestArena(t *testing.T, mapID int) (*arena.Arena, []*arena.TankActor) {
	t.Helper()
	bmap := geometry.NewBattleMap(&geometry.MapData{
		ID:     mapID,
		Width:  1600,
		Height: 1200,
	})
	a, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "test-pk",
		SceneID: 42,
		Mode:    "pk_robo",
		MapID:   mapID,
		Map:     bmap,
		Clock:   clock.NewFake(time.UnixMilli(1000)),
		RNG:     rand.New(rand.NewSource(7)), //nolint:gosec // deterministic unit test RNG
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	actors := []*arena.TankActor{
		arena.NewTankActor(arena.TankActorConfig{
			ID: 1, AcctID: 101, Name: "Alpha", TankID: 10000001, TankLevel: 5, Camp: 1, Human: true,
			Position: geometry.IntPoint{X: 100, Y: 200},
		}),
		arena.NewTankActor(arena.TankActorConfig{
			ID: 2, AcctID: 102, Name: "Bravo", TankID: 10000019, TankLevel: 5, Camp: 1, Human: true,
			Position: geometry.IntPoint{X: 150, Y: 200},
		}),
		arena.NewTankActor(arena.TankActorConfig{
			ID: 3, AcctID: 201, Name: "Charlie", TankID: 10000056, TankLevel: 6, Camp: 2, Human: false,
			Position: geometry.IntPoint{X: 800, Y: 200},
		}),
	}
	for _, actor := range actors {
		actor.MaxHP = pycompat.DecimalFromInt(1000)
		actor.HP = pycompat.DecimalFromInt(1000)
		actor.Alive = true
		actor.Generation = 1
		a.AddActor(actor, 1000)
	}
	return a, actors
}

func TestDurationAndMapPredicates(t *testing.T) {
	if got := modes.DurationSeconds(30); got != 150 {
		t.Errorf("DurationSeconds(30) = %d, want 150", got)
	}
	if got := modes.DurationSeconds(169); got != 900 {
		t.Errorf("DurationSeconds(169) = %d, want 900", got)
	}
	if got := modes.DurationSeconds(7); got != 600 {
		t.Errorf("DurationSeconds(7) = %d, want 600", got)
	}
	if got := modes.DurationSeconds(18); got != 210 {
		t.Errorf("DurationSeconds(18) = %d, want 210", got)
	}
	if got := modes.DurationSeconds(19); got != 240 {
		t.Errorf("DurationSeconds(19) = %d, want 240", got)
	}

	if !modes.IsBaseMap(12) || !modes.IsBaseMap(169) || modes.IsBaseMap(19) {
		t.Error("IsBaseMap mismatch")
	}
	if !modes.IsOccupyMap(7) || !modes.IsOccupyMap(170) || modes.IsOccupyMap(19) {
		t.Error("IsOccupyMap mismatch")
	}
	if !modes.IsDeathModeMap(30) || !modes.IsDeathModeMap(40) || modes.IsDeathModeMap(19) {
		t.Error("IsDeathModeMap mismatch")
	}
	if !modes.IsStandardPKMap(19) || modes.IsStandardPKMap(12) || modes.IsStandardPKMap(7) || modes.IsStandardPKMap(70) || modes.IsStandardPKMap(30) {
		t.Error("IsStandardPKMap mismatch")
	}
}

func TestPKStateAssistsMultiKillAndReflectionCompliance(t *testing.T) {
	a, actors := newTestArena(t, 19)
	pk := modes.NewPKState(a, 1000)
	if err := arena.ValidateNoUnregisteredTimeFields(pk); err != nil {
		t.Fatalf("reflection check failed: %v", err)
	}

	alpha, bravo, charlie := actors[0], actors[1], actors[2]

	// Bravo hits Charlie at t=1000ms (200 dmg).
	before := pycompat.DecimalFromInt(1000)
	charlie.HP = pycompat.DecimalFromInt(800)
	pk.RecordHP(a, charlie, before, bravo.ID, bravo.Generation, 1000)

	// Alpha finishes Charlie at t=5500ms -> within 5000ms assist window -> Bravo gets assist!
	before = pycompat.DecimalFromInt(800)
	charlie.HP = pycompat.DecimalFromInt(0)
	pk.RecordHP(a, charlie, before, alpha.ID, alpha.Generation, 5500)

	pkts := pk.OnDeath(a, charlie, alpha, 101001, false, 5500)
	if len(pkts) < 3 {
		t.Fatalf("expected kill feed + score + scoreboard packets, got %d", len(pkts))
	}
	kf := pkts[0]
	if kf.MsgID != protocol.MsgSBattleKillFeed {
		t.Fatalf("first packet MsgID = %d, want %d", kf.MsgID, protocol.MsgSBattleKillFeed)
	}
	// Header: killerID(4), victimID(4), skillID(4), x(2), y(2), multi(1), streak(1), deadStreak(1), first(1), assistCount(2)
	if len(kf.Payload) != 22+4 {
		t.Fatalf("kill feed payload len = %d, want 26 (1 assistant)", len(kf.Payload))
	}
	if got := kf.Payload[16]; got != 1 {
		t.Errorf("multi-kill count = %d, want 1", got)
	}
	if got := kf.Payload[19]; got != 1 {
		t.Errorf("first blood flag = %d, want 1", got)
	}
	if assistCnt := binary.LittleEndian.Uint16(kf.Payload[20:22]); assistCnt != 1 {
		t.Errorf("assist count = %d, want 1", assistCnt)
	}
	if assistID := binary.LittleEndian.Uint32(kf.Payload[22:26]); assistID != uint32(bravo.ID) {
		t.Errorf("assistant actor ID = %d, want %d", assistID, bravo.ID)
	}

	// Respawn Charlie at gen 2; Bravo hits at t=6000, Alpha kills at t=11500 (>5000ms later -> NO assist, BUT within 8000ms multi-kill!).
	charlie.Generation = 2
	charlie.HP = pycompat.DecimalFromInt(500)
	pk.RecordHP(a, charlie, pycompat.DecimalFromInt(1000), bravo.ID, bravo.Generation, 6000)
	charlie.HP = pycompat.DecimalFromInt(0)
	pkts2 := pk.OnDeath(a, charlie, alpha, 101001, false, 11500)
	kf2 := pkts2[0]
	if got := kf2.Payload[16]; got != 2 {
		t.Errorf("second kill multi = %d, want 2 (Double Kill within 8000ms)", got)
	}
	if got := kf2.Payload[17]; got != 2 {
		t.Errorf("kill streak = %d, want 2", got)
	}
	if assistCnt := binary.LittleEndian.Uint16(kf2.Payload[20:22]); assistCnt != 0 {
		t.Errorf("expired assist count = %d, want 0", assistCnt)
	}

	if pk.Scores[1] != 2 || pk.Stats[alpha.ID][modes.StatKills] != 2 || pk.Stats[bravo.ID][modes.StatAssists] != 1 {
		t.Errorf("unexpected PK stats/scores: scores=%v alphaKills=%d bravoAssists=%d",
			pk.Scores, pk.Stats[alpha.ID][modes.StatKills], pk.Stats[bravo.ID][modes.StatAssists])
	}
}

func TestRationalMVPAndSettlementPackets(t *testing.T) {
	a, actors := newTestArena(t, 19)
	pk := modes.NewPKState(a, 1000)
	alpha, bravo := actors[0], actors[1]

	pk.Winner = 1
	pk.Scores[1] = 25
	pk.Scores[2] = 10

	// Alpha KDA: (4+1)/max(1,2) = 5/2 = 2.50 (higher dmg)
	// Bravo KDA: (3+2)/max(1,1) = 5/1 = 5.00 -> Bravo MUST win MVP even with fewer kills and lower dmg!
	pk.Stats[alpha.ID][modes.StatKills] = 4
	pk.Stats[alpha.ID][modes.StatAssists] = 1
	pk.Stats[alpha.ID][modes.StatDeaths] = 2
	pk.Stats[alpha.ID][modes.StatDamageDealt] = 9000

	pk.Stats[bravo.ID][modes.StatKills] = 3
	pk.Stats[bravo.ID][modes.StatAssists] = 2
	pk.Stats[bravo.ID][modes.StatDeaths] = 1
	pk.Stats[bravo.ID][modes.StatDamageDealt] = 4000

	if mvp := pk.ComputeMVPAcctID(a); mvp != bravo.AcctID {
		t.Fatalf("ComputeMVPAcctID = %d, want %d (bravo 5/1 > alpha 5/2)", mvp, bravo.AcctID)
	}

	sb := pk.EncodeScoreboard(a)
	if sb.MsgID != protocol.MsgSBattleScoreboard {
		t.Errorf("scoreboard MsgID = %d, want %d", sb.MsgID, protocol.MsgSBattleScoreboard)
	}
	if rowCount := binary.LittleEndian.Uint16(sb.Payload[0:2]); rowCount != 3 {
		t.Errorf("scoreboard rowCount = %d, want 3", rowCount)
	}
	if len(sb.Payload) != 2+3*91 {
		t.Errorf("scoreboard len = %d, want %d", len(sb.Payload), 2+3*91)
	}

	settle := pk.Finish(a, "match-uuid-123", true, map[uint32]modes.RankDeltaInfo{
		alpha.AcctID: {Old: 1000, New: 1150, Section: 4},
		bravo.AcctID: {Old: 1150, New: 1300, Section: 7},
	}, 26000)

	if settle.MsgID != protocol.MsgSBattleSettlement {
		t.Fatalf("settlement MsgID = %d, want %d", settle.MsgID, protocol.MsgSBattleSettlement)
	}
	if settle.Payload[12] != 9 {
		t.Errorf("ranked modeFlag = %d, want 9", settle.Payload[12])
	}
	if settle.Payload[13] != 1 {
		t.Errorf("winner = %d, want 1", settle.Payload[13])
	}
	if got := binary.LittleEndian.Uint32(settle.Payload[8:12]); got != 25 {
		t.Errorf("elapsedSec = %d, want 25", got)
	}
	if !pk.Finished || pk.ElapsedSec != 25 {
		t.Errorf("pk state not finalized properly: finished=%v elapsed=%d", pk.Finished, pk.ElapsedSec)
	}

	// Verify exact S1708 settlement row byte layout parity (bytes 106..113).
	// Header len = 21, rowLen = 126.
	// Row 0: Alpha (Camp 1, Human, Won, Section 4, Level 5, CampCount 2)
	row0 := settle.Payload[21 : 21+126]
	if row0[106] != 0 {
		t.Errorf("row0[106] = %d, want 0", row0[106])
	}
	if row0[107] != 1 {
		t.Errorf("row0[107] (winner==camp) = %d, want 1", row0[107])
	}
	if row0[108] != 0 {
		t.Errorf("row0[108] (!human) = %d, want 0", row0[108])
	}
	if row0[109] != 4 {
		t.Errorf("row0[109] (section) = %d, want 4", row0[109])
	}
	if row0[110] != 5 {
		t.Errorf("row0[110] (tank_level) = %d, want 5", row0[110])
	}
	if row0[111] != 2 {
		t.Errorf("row0[111] (camp_count) = %d, want 2", row0[111])
	}
	if row0[112] != 1 {
		t.Errorf("row0[112] (camp) = %d, want 1", row0[112])
	}

	// Row 2: Charlie (Camp 2, Bot, Lost, Level 6, CampCount 1)
	row2 := settle.Payload[21+2*126 : 21+3*126]
	if row2[107] != 0 {
		t.Errorf("row2[107] (winner==camp) = %d, want 0", row2[107])
	}
	if row2[108] != 1 {
		t.Errorf("row2[108] (!human) = %d, want 1", row2[108])
	}
	if row2[110] != 6 {
		t.Errorf("row2[110] (tank_level) = %d, want 6", row2[110])
	}
	if row2[111] != 1 {
		t.Errorf("row2[111] (camp_count) = %d, want 1", row2[111])
	}
	if row2[112] != 2 {
		t.Errorf("row2[112] (camp) = %d, want 2", row2[112])
	}

	// Losing MVP calculation
	if losingMVP := pk.ComputeLosingMVPAcctID(a); losingMVP != actors[2].AcctID {
		t.Fatalf("ComputeLosingMVPAcctID = %d, want %d", losingMVP, actors[2].AcctID)
	}
}

func TestSummonDeathIgnoredInPK(t *testing.T) {
	a, actors := newTestArena(t, 19)
	pk := modes.NewPKState(a, 1000)
	alpha := actors[0]

	summon := arena.NewTankActor(arena.TankActorConfig{
		ID:       99,
		AcctID:   999,
		TankID:   20006,
		Camp:     2,
		IsSummon: true,
	})
	summon.Alive = true
	summon.MaxHP = pycompat.DecimalFromInt(100)
	summon.HP = pycompat.DecimalFromInt(100)
	a.AddActor(summon, 1000)

	pkts := pk.OnDeath(a, summon, alpha, 101001, false, 2000)
	if len(pkts) != 0 {
		t.Fatalf("expected 0 packets for summon death in PK, got %d", len(pkts))
	}
	if pk.Scores[1] != 0 {
		t.Errorf("pk.Scores[1] = %d, want 0 (summon death must not award score)", pk.Scores[1])
	}
}

func TestScorePacketsEscortAndDeathMode(t *testing.T) {
	// Escort Map 70: must return only scoreboard packet (no S1710/S1731)
	a70, _ := newTestArena(t, 70)
	pk70 := modes.NewPKState(a70, 1000)
	pkts70 := pk70.ScorePackets(a70)
	if len(pkts70) != 1 || pkts70[0].MsgID != protocol.MsgSBattleScoreboard {
		t.Fatalf("Map 70 ScorePackets = %v, want exactly 1 scoreboard packet", pkts70)
	}

	// Death Mode Map 30: must emit S1733 (MsgSBattleScoreDeath), S1736 (alive count), and S1561 (scoreboard)
	a30, _ := newTestArena(t, 30)
	pk30 := modes.NewPKState(a30, 1000)
	pk30.Scores[1] = 1
	pk30.Scores[2] = 0
	pkts30 := pk30.ScorePackets(a30)
	if len(pkts30) != 3 || pkts30[0].MsgID != protocol.MsgSBattleScoreDeath || pkts30[1].MsgID != 1736 || pkts30[2].MsgID != protocol.MsgSBattleScoreboard {
		t.Fatalf("Map 30 ScorePackets = %v, want [1733, 1736, 1561]", pkts30)
	}
	want1733, _ := hex.DecodeString("0100000000000000")
	want1736, _ := hex.DecodeString("0200000001000000")
	if !bytes.Equal(pkts30[0].Payload, want1733) {
		t.Errorf("S1733 payload = %x, want %x", pkts30[0].Payload, want1733)
	}
	if !bytes.Equal(pkts30[1].Payload, want1736) {
		t.Errorf("S1736 payload = %x, want %x", pkts30[1].Payload, want1736)
	}
}

func TestPKGoldenBinaryAndStructureHPFilter(t *testing.T) {
	// 1. S1561 / S1708 golden byte parity against Python struct.pack
	bmap := geometry.NewBattleMap(&geometry.MapData{ID: 19, Width: 1600, Height: 1200})
	a, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "golden-pk",
		SceneID: 42,
		Mode:    "pk_robo",
		MapID:   19,
		Map:     bmap,
		Clock:   clock.NewFake(time.UnixMilli(1000)),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 101, Name: "P1", TankID: 10000001, TankLevel: 5, Camp: 1, Human: true,
		Position: geometry.IntPoint{X: 100, Y: 200},
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 201, Name: "P2", TankID: 10000056, TankLevel: 6, Camp: 2, Human: false,
		Position: geometry.IntPoint{X: 800, Y: 200},
	})
	for _, actor := range []*arena.TankActor{p1, p2} {
		actor.MaxHP = pycompat.DecimalFromInt(1000)
		actor.HP = pycompat.DecimalFromInt(1000)
		actor.Alive = true
		actor.Generation = 1
		a.AddActor(actor, 1000)
	}
	pk := modes.NewPKState(a, 1000)
	pk.Winner = 1
	pk.Scores[1] = 25
	pk.Scores[2] = 10
	*pk.Stats[1] = [21]int32{1, 4, 5, 2, 0, 0, 9000, 350, 0, 0, 0, 0, 0, 1200}
	*pk.Stats[3] = [21]int32{2, 1, 1, 0, 0, 0, 2500, 0, 0, 0, 0, 0, 0, 4000}

	sb := pk.EncodeScoreboard(a)
	want1561, _ := hex.DecodeString("0200650000001500010000000400000005000000020000000000000000000000282300005e0100000000000000000000000000000000000000000000b00400000000000000000000000000000000000000000000000000000000000005c90000001500020000000100000001000000000000000000000000000000c4090000000000000000000000000000000000000000000000000000a00f00000000000000000000000000000000000000000000000000000000000006")
	if !bytes.Equal(sb.Payload, want1561) {
		t.Fatalf("S1561 mismatch:\n got: %x\nwant: %x", sb.Payload, want1561)
	}

	kf := modes.EncodeKillFeed(1, 3, 101001, 800, 200, 2, 3, 1, 1, []int{2})
	want1566, _ := hex.DecodeString("0100000003000000898a01002003c80002030101010002000000")
	if !bytes.Equal(kf.Payload, want1566) {
		t.Fatalf("S1566 mismatch:\n got: %x\nwant: %x", kf.Payload, want1566)
	}

	settle := pk.Finish(a, "match-uuid-123", true, map[uint32]modes.RankDeltaInfo{
		101: {Old: 1000, New: 1150, Section: 4},
		201: {Old: 1200, New: 1050, Section: 3},
	}, 26000)
	want1708, _ := hex.DecodeString("2a000000130000001900000009010119000a00020065000000819698001500010000000400000005000000020000000000000000000000282300005e0100000000000000000000000000000000000000000000b0040000000000000000000000000000000000000000000000000000000000000000e8037e040000000000000001000405010100000000000000000000000000c9000000b89698001500020000000100000001000000000000000000000000000000c4090000000000000000000000000000000000000000000000000000a00f0000000000000000000000000000000000000000000000000000000000000000b0041a04000000000000000001030601020000000000000000000000000000000000803f0000803f00000000006500000065000000650000000000000065000000000000000e006d617463682d757569642d313233")
	if !bytes.Equal(settle.Payload, want1708) {
		t.Fatalf("S1708 mismatch:\n got: %x\nwant: %x", settle.Payload, want1708)
	}

	// 2. RecordStructureHP must credit base/map_turret NPCs but NOT wave BaseRobot NPCs.
	bmapBase := geometry.NewBattleMap(&geometry.MapData{ID: 50, Width: 1600, Height: 1200})
	aBase, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "base-struct", SceneID: 50, Mode: "pk_robo", MapID: 50, Map: bmapBase,
		Clock: clock.NewFake(time.UnixMilli(1000)),
	})
	if err != nil {
		t.Fatalf("NewArena base: %v", err)
	}
	attacker := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 101, Camp: 1, Human: true, TankID: 10000001, TankLevel: 1,
	})
	attacker.Alive = true
	attacker.Generation = 1
	waveRobot := arena.NewTankActor(arena.TankActorConfig{
		ID: 500, Camp: 2, IsNPC: true, Name: "Robot Siêu Cấp",
	})
	waveRobot.HP = pycompat.DecimalFromInt(2000)
	turret := arena.NewTankActor(arena.TankActorConfig{
		ID: 501, Camp: 2, IsNPC: true, Name: "map_turret",
	})
	turret.HP = pycompat.DecimalFromInt(4000)
	aBase.AddActor(attacker, 1000)
	aBase.AddActor(waveRobot, 1000)
	aBase.AddActor(turret, 1000)

	pkBase := modes.NewPKState(aBase, 1000)
	pkBase.RecordStructureHP(aBase, waveRobot, pycompat.DecimalFromInt(2598), attacker.ID, attacker.Generation)
	if pkBase.Stats[attacker.ID][modes.StatStructureDamage] != 0 {
		t.Fatalf("wave robot damage must not count as structure damage, got %d", pkBase.Stats[attacker.ID][modes.StatStructureDamage])
	}
	pkBase.RecordStructureHP(aBase, turret, pycompat.DecimalFromInt(4500), attacker.ID, attacker.Generation)
	if pkBase.Stats[attacker.ID][modes.StatStructureDamage] != 500 {
		t.Fatalf("turret damage = %d, want 500", pkBase.Stats[attacker.ID][modes.StatStructureDamage])
	}
}

func TestEncodeSettlementWithAwards(t *testing.T) {
	t.Parallel()
	bmap := geometry.NewBattleMap(&geometry.MapData{ID: 19, Width: 1600, Height: 1200})
	a, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "award-test", SceneID: 77, Mode: "pk_robo", MapID: 19, Map: bmap,
		Clock: clock.NewFake(time.UnixMilli(1000)),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	a1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 101, Camp: 1, Human: true, TankID: 10000001, TankLevel: 5,
	})
	a.AddActor(a1, 1000)

	pk := modes.NewPKState(a, 1000)
	pk.Stats[1][modes.StatExp] = 380
	pk.Stats[1][modes.StatCoins] = 120

	// nil awards MUST match EncodeSettlementWithRoomType byte-for-byte.
	pNil := pk.EncodeSettlementWithAwards(a, "uuid-1", 2, nil, nil)
	pLegacy := pk.EncodeSettlementWithRoomType(a, "uuid-1", 2, nil)
	if !bytes.Equal(pNil.Payload, pLegacy.Payload) {
		t.Fatalf("nil awards payload mismatch with EncodeSettlementWithRoomType")
	}

	awards := map[uint32]modes.PlayerSettleAwards{
		101: {
			HasAward: true,
			Exp:      []modes.SettleGroup{{Type: 0, Value: 380}},
			Coin:     []modes.SettleGroup{{Type: 0, Value: 120}},
			TankExp:  []modes.SettleGroup{{Type: 0, Value: 255}},
		},
	}
	pAw := pk.EncodeSettlementWithAwards(a, "uuid-1", 2, nil, awards)
	// Header (21 bytes) + 1 row (113 fixed + 3*(2+8) vectors + 2 itemVec len + 5 evalPve = 150) + tail (41 + 6 = 47) = 218.
	if len(pAw.Payload) != 218 {
		t.Fatalf("award settlement payload len = %d, want 218", len(pAw.Payload))
	}
	row := pAw.Payload[21 : 21+150]
	if row[106] != 1 {
		t.Fatalf("m_bAward = %d, want 1", row[106])
	}
	// m_expVec: len=1, type=0, val=380
	if binary.LittleEndian.Uint16(row[113:115]) != 1 || binary.LittleEndian.Uint32(row[119:123]) != 380 {
		t.Fatalf("unexpected m_expVec bytes: %x", row[113:123])
	}
	// m_coinVec: len=1, type=0, val=120
	if binary.LittleEndian.Uint16(row[123:125]) != 1 || binary.LittleEndian.Uint32(row[129:133]) != 120 {
		t.Fatalf("unexpected m_coinVec bytes: %x", row[123:133])
	}
	// m_tankExpVec: len=1, type=0, val=255
	if binary.LittleEndian.Uint16(row[133:135]) != 1 || binary.LittleEndian.Uint32(row[139:143]) != 255 {
		t.Fatalf("unexpected m_tankExpVec bytes: %x", row[133:143])
	}
}
