package modes_test

import (
	"encoding/binary"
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
}
