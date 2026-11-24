package battle_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/battle"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func hasFrameMsgID(frames [][]byte, want uint16) bool {
	for _, f := range frames {
		if protocol.FrameMsgID(f) == want {
			return true
		}
	}
	return false
}

func TestSingleActiveMatchPerProfileAndSoloReconnect120s(t *testing.T) {
	t.Parallel()
	cat := loadCatalog(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Clock:   clk,
	})
	defer mgr.Close()

	h1, err := mgr.StartSoloMatch(ctx, battle.SoloMatchRequest{
		MatchID: "solo-rec-1", MapID: 101, ProfileID: 30000810, PlayerName: "Hero",
		PlayerTankID: 10000001, PlayerLevel: 1, BotTankID: 10000001, BotLevel: 1,
		KillTarget: 5, MaxDurationMS: 60000, TickInterval: 10 * time.Millisecond, SkipDBCommit: true,
	})
	if err != nil {
		t.Fatalf("StartSoloMatch: %v", err)
	}

	// Second concurrent match for SAME profile MUST fail with ErrAlreadyInMatch.
	if _, err := mgr.StartSoloMatch(ctx, battle.SoloMatchRequest{
		MatchID: "solo-rec-dup", MapID: 101, ProfileID: 30000810, PlayerName: "Hero",
		PlayerTankID: 10000001, PlayerLevel: 1, BotTankID: 10000001, BotLevel: 1,
		SkipDBCommit: true,
	}); !errors.Is(err, battle.ErrAlreadyInMatch) {
		t.Fatalf("expected ErrAlreadyInMatch, got %v", err)
	}

	// Disconnect pauses Solo Arena; reconnect at +60s (<120s) resumes and emits full snapshot.
	if _, ok := mgr.DisconnectPlayer(30000810); !ok {
		t.Fatal("DisconnectPlayer failed")
	}
	if !h1.Arena.IsPaused() {
		t.Fatal("expected solo Arena to pause when sole human disconnected")
	}
	clk.Advance(60 * time.Second)
	snap, ok := mgr.ReconnectPlayer(30000810)
	if !ok {
		t.Fatal("ReconnectPlayer at +60s failed")
	}
	if h1.Arena.IsPaused() {
		t.Fatal("expected solo Arena to resume after ReconnectPlayer")
	}
	if !hasFrameMsgID(snap.Frames, protocol.MsgSBattleEnter) ||
		!hasFrameMsgID(snap.Frames, protocol.MsgSBattleSelfData) ||
		!hasFrameMsgID(snap.Frames, protocol.MsgSBattleOtherList) ||
		!hasFrameMsgID(snap.Frames, protocol.MsgSBattleScoreboard) {
		t.Fatalf("reconnect snapshot missing expected frames: got %d frames", len(snap.Frames))
	}

	// Disconnect > 120s -> SweepDisconnects abandons solo match cleanly and frees profile.
	if _, ok := mgr.DisconnectPlayer(30000810); !ok {
		t.Fatal("second DisconnectPlayer failed")
	}
	clk.Advance(121 * time.Second)
	if swept := mgr.SweepDisconnects(ctx); swept != 1 {
		t.Fatalf("SweepDisconnects = %d, want 1", swept)
	}
	<-h1.Done()
	res, ok := h1.Arena.Result()
	if !ok || !res.Abandoned {
		t.Fatalf("expected Abandoned solo match result after >120s, got ok=%v res=%+v", ok, res)
	}
	if _, active := mgr.ActiveMatchForProfile(30000810); active {
		t.Fatal("profile should no longer be marked active after abandon")
	}
}

func TestSharedRankedReconnectAnd120sForfeitOnRealPostgres(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalog(t)
	clk := clock.NewFake(time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	pA := seedTestProfile(t, ctx, q, "shared_alpha")
	pB := seedTestProfile(t, ctx, q, "shared_beta")

	var mu sync.Mutex
	delivered := map[int64][][]byte{}
	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Pool:    pool,
		Clock:   clk,
		Sink: func(profileID int64, _ uint32, frames [][]byte) {
			mu.Lock()
			delivered[profileID] = append(delivered[profileID], frames...)
			mu.Unlock()
		},
	})
	defer mgr.Close()

	sh, err := mgr.StartSharedMatch(ctx, battle.SharedBattleRequest{
		MatchUUID: "shared-ranked-001", RoomID: 123456, SceneID: 123456, MapID: 19, RoomType: 9,
		Mode: "pk_robo", Ranked: true, KillTarget: 25, MaxDurationMS: 240000, TickInterval: 10 * time.Millisecond,
		Humans: []battle.SharedHumanSpec{
			{ProfileID: pA.ProfileID, AcctID: uint32(pA.ProfileID), ActorID: 1, Name: pA.Name, Camp: 1, TankID: 10000001, TankLevel: 5},
			{ProfileID: pB.ProfileID, AcctID: uint32(pB.ProfileID), ActorID: 2, Name: pB.Name, Camp: 2, TankID: 10000019, TankLevel: 5},
		},
	})
	if err != nil {
		t.Fatalf("StartSharedMatch: %v", err)
	}

	// Player B disconnects temporarily (<120s) while Player A stays active -> Arena does NOT pause.
	if _, ok := mgr.DisconnectPlayer(pB.ProfileID); !ok {
		t.Fatal("DisconnectPlayer(pB) failed")
	}
	if sh.Arena.IsPaused() {
		t.Fatal("Arena must remain running while Player A is connected")
	}
	clk.Advance(90 * time.Second)
	snapB, ok := mgr.ReconnectPlayer(pB.ProfileID)
	if !ok || !hasFrameMsgID(snapB.Frames, protocol.MsgSBattleSelfData) || !hasFrameMsgID(snapB.Frames, protocol.MsgSBattleOtherList) {
		t.Fatalf("pB reconnect <120s failed: ok=%v frames=%d", ok, len(snapB.Frames))
	}

	// Now Player B disconnects and exceeds 120s while Player A remains connected -> forfeit + atomic DB settlement!
	if _, ok := mgr.DisconnectPlayer(pB.ProfileID); !ok {
		t.Fatal("DisconnectPlayer(pB) #2 failed")
	}
	clk.Advance(121 * time.Second)
	if swept := mgr.SweepDisconnects(ctx); swept != 1 {
		t.Fatalf("SweepDisconnects = %d, want 1", swept)
	}
	<-sh.Done()

	out, err := sh.CommitResult()
	if err != nil {
		t.Fatalf("CommitResult: %v", err)
	}
	if out.HumanUpdates[pA.ProfileID].NewRating != 1150 || out.HumanUpdates[pB.ProfileID].NewRating != 1000 {
		t.Fatalf("unexpected ranked forfeit ratings: %+v", out.HumanUpdates)
	}
	briefA, _ := battle.GetRankBrief(ctx, pool, pA.ProfileID, clk.Now().Unix())
	briefB, _ := battle.GetRankBrief(ctx, pool, pB.ProfileID, clk.Now().Unix())
	if briefA.Rating != 1150 || briefA.Wins != 1 || briefB.Rating != 1000 || briefB.Losses != 1 {
		t.Fatalf("unexpected Postgres rank briefs: A=%+v B=%+v", briefA, briefB)
	}

	mu.Lock()
	alphaFrames := delivered[pA.ProfileID]
	mu.Unlock()
	if !hasFrameMsgID(alphaFrames, protocol.MsgSBattleSettlement) || !hasFrameMsgID(alphaFrames, protocol.MsgSRankAttrUpdate) {
		t.Fatalf("Alpha did not receive S1708 settlement + S85 rank update frames")
	}
}

func TestBothPlayersDisconnectOver120sAbandonsWithoutPenalty(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalog(t)
	clk := clock.NewFake(time.Date(2026, 11, 2, 14, 0, 0, 0, time.UTC))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	pA := seedTestProfile(t, ctx, q, "abandon_alpha")
	pB := seedTestProfile(t, ctx, q, "abandon_beta")

	mgr := battle.NewManager(battle.ManagerConfig{Catalog: cat, Pool: pool, Clock: clk})
	defer mgr.Close()

	sh, err := mgr.StartSharedMatch(ctx, battle.SharedBattleRequest{
		MatchUUID: "shared-abandon-001", RoomID: 234567, SceneID: 234567, MapID: 19, RoomType: 9,
		Mode: "pk_robo", Ranked: true, TickInterval: 10 * time.Millisecond,
		Humans: []battle.SharedHumanSpec{
			{ProfileID: pA.ProfileID, AcctID: uint32(pA.ProfileID), ActorID: 1, Name: pA.Name, Camp: 1, TankID: 10000001, TankLevel: 5},
			{ProfileID: pB.ProfileID, AcctID: uint32(pB.ProfileID), ActorID: 2, Name: pB.Name, Camp: 2, TankID: 10000019, TankLevel: 5},
		},
	})
	if err != nil {
		t.Fatalf("StartSharedMatch: %v", err)
	}

	mgr.DisconnectPlayer(pA.ProfileID)
	mgr.DisconnectPlayer(pB.ProfileID)
	if !sh.Arena.IsPaused() {
		t.Fatal("expected shared Arena to pause when all humans disconnected")
	}
	clk.Advance(121 * time.Second)
	mgr.SweepDisconnects(ctx)
	<-sh.Done()

	res, ok := sh.Arena.Result()
	if !ok || !res.Abandoned {
		t.Fatalf("expected Abandoned result when all humans expired >120s, got %+v", res)
	}
	briefA, _ := battle.GetRankBrief(ctx, pool, pA.ProfileID, clk.Now().Unix())
	if briefA.Rating != ranked.InitialRating || briefA.Played != 0 {
		t.Fatalf("abandoned match must not alter ELO or played count: %+v", briefA)
	}
}

func TestSharedMatch4v4BotAIRace(t *testing.T) {
	t.Parallel()
	cat := loadCatalog(t)
	clk := clock.NewReal()
	ctx := context.Background()

	var mu sync.Mutex
	var frameCount int
	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Clock:   clk,
		Sink: func(pid int64, sceneID uint32, frames [][]byte) {
			mu.Lock()
			frameCount += len(frames)
			mu.Unlock()
		},
	})
	defer mgr.Close()

	sh, err := mgr.StartSharedMatch(ctx, battle.SharedBattleRequest{
		MatchUUID:    "shared-4v4-bot-race",
		RoomID:       345678,
		SceneID:      345678,
		MapID:        19,
		RoomType:     2,
		Mode:         "pk_robo",
		TickInterval: 10 * time.Millisecond,
		EnableBotAI:  true,
		BotAICamps: map[int]string{
			1: "legacy",
			2: "elite_v1",
		},
		SkipDBCommit: true,
		Humans: []battle.SharedHumanSpec{
			{ProfileID: 9001, AcctID: 9001, ActorID: 1, Name: "Human1", Camp: 1, TankID: 10000001, TankLevel: 5},
		},
		Bots: []battle.SharedBotSpec{
			{OwnerProfileID: 9001, AcctID: 9101, ActorID: 2, Name: "BotC1_A", Camp: 1, TankID: 10000019, TankLevel: 5},
			{OwnerProfileID: 9001, AcctID: 9102, ActorID: 3, Name: "BotC1_B", Camp: 1, TankID: 10000056, TankLevel: 5},
			{OwnerProfileID: 9001, AcctID: 9103, ActorID: 4, Name: "BotC1_C", Camp: 1, TankID: 10000054, TankLevel: 5},
			{OwnerProfileID: 9001, AcctID: 9201, ActorID: 5, Name: "BotC2_A", Camp: 2, TankID: 10000055, TankLevel: 5},
			{OwnerProfileID: 9001, AcctID: 9202, ActorID: 6, Name: "BotC2_B", Camp: 2, TankID: 10000052, TankLevel: 5},
			{OwnerProfileID: 9001, AcctID: 9203, ActorID: 7, Name: "BotC2_C", Camp: 2, TankID: 10000079, TankLevel: 5},
			{OwnerProfileID: 9001, AcctID: 9204, ActorID: 8, Name: "BotC2_D", Camp: 2, TankID: 10000048, TankLevel: 5},
		},
	})
	if err != nil {
		t.Fatalf("StartSharedMatch: %v", err)
	}

	// Let 4v4 real-time Arena goroutine + Bot AI run briefly under -race.
	time.Sleep(350 * time.Millisecond)
	sh.Arena.ForceFinish(1, false)
	<-sh.Done()

	mu.Lock()
	gotFrames := frameCount
	mu.Unlock()
	if gotFrames == 0 {
		t.Fatal("expected emitted frames from concurrent 4v4 Bot AI match")
	}
}

func TestBattleEntryGoldenBinaryPackets(t *testing.T) {
	t.Parallel()
	cat := loadCatalog(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "entry-golden",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	s1, err := cat.TankStats(10000001, 5, 0)
	if err != nil {
		t.Fatalf("TankStats 1: %v", err)
	}
	s2, err := cat.TankStats(10000019, 6, 0)
	if err != nil {
		t.Fatalf("TankStats 2: %v", err)
	}
	a1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Hero", TankID: 10000001, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: s1,
	})
	a1.HP = pycompat.DecimalFromInt(2911)
	a1.MaxHP = pycompat.DecimalFromInt(2911)
	a1.MP = 150
	a1.MaxMP = 150

	a2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Gundam", TankID: 10000019, TankLevel: 6,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 780, Y: 804}, Stats: s2,
	})
	a2.HP = pycompat.DecimalFromInt(3100)
	a2.MaxHP = pycompat.DecimalFromInt(3100)
	a2.MP = 100
	a2.MaxMP = 100
	a2.Shields = append(a2.Shields, combatmath.Shield{
		ShieldID:  "s1",
		Remaining: pycompat.DecimalFromInt(50),
		School:    combatmath.ShieldAll,
		ExpiresMS: clk.NowMillis() + 5000,
	})

	ar.AddActor(a1, clk.NowMillis())
	ar.AddActor(a2, clk.NowMillis())

	// Golden bytes from Python server/domain/battle/battle_entry.py::_tank_info
	wantT1, _ := hex.DecodeString("01000000e9030000bc0164025f0b00005f0b0000000104004865726f0000ffff000000000105960000009600000000000000")
	wantT2, _ := hex.DecodeString("02000000ea0300000c0324031c0c00001c0c00000002060047756e64616d0100993a0000fdffff1b0102000000ffff000000000106640000006400000032000000")
	gotT1 := modes.EncodeTankInfo(a1, clk.NowMillis())
	gotT2 := modes.EncodeTankInfo(a2, clk.NowMillis())
	if !bytes.Equal(gotT1, wantT1) {
		t.Fatalf("EncodeTankInfo(a1) mismatch:\ngot : %x\nwant: %x", gotT1, wantT1)
	}
	if !bytes.Equal(gotT2, wantT2) {
		t.Fatalf("EncodeTankInfo(a2, lv6+shield) mismatch:\ngot : %x\nwant: %x", gotT2, wantT2)
	}

	pkts := modes.BuildEntrySnapshot(ar, nil, a1, clk.NowMillis(), "entry-golden", false, nil)
	want1586, _ := hex.DecodeString("00f1536500")
	want1551, _ := hex.DecodeString("010002000000ea0300000c0324031c0c00001c0c00000002060047756e64616d0100993a0000fdffff1b0102000000ffff000000000106640000006400000032000000")
	var got1586, got1551, got1550 []byte
	for _, p := range pkts {
		switch p.MsgID {
		case protocol.MsgSBattleEnter:
			got1586 = p.Payload
		case protocol.MsgSBattleOtherList:
			got1551 = p.Payload
		case protocol.MsgSBattleSelfData:
			got1550 = p.Payload
		}
	}
	if !bytes.Equal(got1586, want1586) {
		t.Fatalf("S1586 mismatch: got=%x want=%x", got1586, want1586)
	}
	if !bytes.Equal(got1551, want1551) {
		t.Fatalf("S1551 mismatch: got=%x want=%x", got1551, want1551)
	}
	want1550, _ := hex.DecodeString("01000000e9030000bc0164025f0b00005f0b0000000104004865726f0000ffff0000000001059600000096000000000000008403aa0005005c8a050000ff00000000000000000000000000000000c18a050001ff00000000000000000000000000000000258b050002ff000000000000000000000000000000005d8a050003ff00000000000000000000000000000000898b05000aff000000000000000000000000000000000000000000")
	if !bytes.Equal(got1550, want1550) {
		t.Fatalf("S1550 mismatch:\ngot : %x\nwant: %x", got1550, want1550)
	}
}
