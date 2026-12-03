package rooms_test

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/rooms"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/protocol"
)

func wrapRoomsV1Payload(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	buf := make([]byte, 2+len(raw))
	binary.LittleEndian.PutUint16(buf[:2], uint16(len(raw)))
	copy(buf[2:], raw)
	return buf
}

func TestDecodeRoomsV1StrictValidation(t *testing.T) {
	valid := wrapRoomsV1Payload(t, map[string]any{
		"v":          1,
		"action":     "add_bot",
		"request_id": "req-1",
		"camp":       2,
		"level":      6,
		"revision":   1,
	})
	req, err := rooms.DecodeRoomsV1Request(valid)
	if err != nil {
		t.Fatalf("DecodeRoomsV1Request valid failed: %v", err)
	}
	if req.Action != "add_bot" || *req.Camp != 2 || *req.Level != 6 {
		t.Fatalf("unexpected decoded request: %+v", req)
	}

	// Reject duplicate keys.
	dupRaw := []byte(`{"v":1,"action":"status","request_id":"r1","request_id":"r2"}`)
	dupBuf := make([]byte, 2+len(dupRaw))
	binary.LittleEndian.PutUint16(dupBuf[:2], uint16(len(dupRaw)))
	copy(dupBuf[2:], dupRaw)
	if _, err := rooms.DecodeRoomsV1Request(dupBuf); err == nil {
		t.Fatal("expected error for duplicate JSON key")
	}

	// Reject floats explicitly serialized as 1.0.
	floatRaw := []byte(`{"v":1.0,"action":"status","request_id":"r1"}`)
	floatBuf := make([]byte, 2+len(floatRaw))
	binary.LittleEndian.PutUint16(floatBuf[:2], uint16(len(floatRaw)))
	copy(floatBuf[2:], floatRaw)
	if _, err := rooms.DecodeRoomsV1Request(floatBuf); err == nil {
		t.Fatal("expected error for float v=1.0")
	}

	// Reject unknown fields, missing revision, bad room code, bad policy.
	badPayloads := []any{
		map[string]any{"v": 1, "action": "status", "request_id": "r1", "extra": true},
		map[string]any{"v": 1, "action": "add_bot", "request_id": "r1", "camp": 1, "level": 5},
		map[string]any{"v": 1, "action": "join", "request_id": "r1", "code": "abc123"},
		map[string]any{"v": 1, "action": "bot_policy", "request_id": "r1", "camp": 1, "revision": 1, "bot_ai": "hack"},
	}
	for i, bad := range badPayloads {
		if _, err := rooms.DecodeRoomsV1Request(wrapRoomsV1Payload(t, bad)); err == nil {
			t.Errorf("case %d: expected strict decode error for %v", i, bad)
		}
	}
}

func TestRoomLifecyclePrebattleSelectionAndLoadingBarrier(t *testing.T) {
	clk := clock.NewFake(time.Unix(1700000000, 0))
	var barrierCalls atomic.Int32
	code := 100000
	hub := rooms.NewHub(rooms.HubConfig{
		Clock: clk,
		CodeFactory: func() int {
			code++
			return code
		},
		OnBarrierOpen: func(_ uint32, _ rooms.BarrierResult) {
			barrierCalls.Add(1)
		},
	})

	p1 := rooms.PeerProfile{
		ProfileID: 30000801, CharUUID: "u1", Name: "Alpha", Level: 36,
		TankID: 10000001, TankLevel: 5, SelectedTankUUID: "tank-u1-a",
	}
	p2 := rooms.PeerProfile{
		ProfileID: 30000802, CharUUID: "u2", Name: "Beta", Level: 36,
		TankID: 10000001, TankLevel: 5, SelectedTankUUID: "tank-u2-a",
	}
	g1, err := hub.Register(p1)
	if err != nil {
		t.Fatalf("Register p1: %v", err)
	}
	g2, err := hub.Register(p2)
	if err != nil {
		t.Fatalf("Register p2: %v", err)
	}

	cfg, botSpecs := rooms.BuildBotSpecs(bots.RoomScopeCustom, 1000, bots.DefaultSetup(), nil, "Custom")
	reqCreate, _ := rooms.DecodeRoomsV1Request(wrapRoomsV1Payload(t, map[string]any{
		"v": 1, "action": "create", "request_id": "create-1",
	}))
	reply, err := hub.Command(p1.ProfileID, g1, reqCreate, &cfg, botSpecs, nil)
	if err != nil || !reply.OK || reply.Room == nil {
		t.Fatalf("Command(create) failed: reply=%+v err=%v", reply, err)
	}
	roomCode := reply.Room.Code

	// Idempotent request replay succeeds; different payload with same request_id fails.
	replay, err := hub.Command(p1.ProfileID, g1, reqCreate, &cfg, botSpecs, nil)
	if err != nil || !replay.OK || replay.Room.Code != roomCode {
		t.Fatalf("idempotent create replay failed: %+v", replay)
	}
	reqReuse, _ := rooms.DecodeRoomsV1Request(wrapRoomsV1Payload(t, map[string]any{
		"v": 1, "action": "status", "request_id": "create-1",
	}))
	reuseReply, err := hub.Command(p1.ProfileID, g1, reqReuse, nil, nil, nil)
	if err != nil || reuseReply.OK || reuseReply.Error == nil || reuseReply.Error.Code != "request_id_reused" {
		t.Fatalf("expected request_id_reused error, got %+v", reuseReply)
	}

	// p2 joins by code -> seats in camp 2 (replacing one enemy bot).
	reqJoin, _ := rooms.DecodeRoomsV1Request(wrapRoomsV1Payload(t, map[string]any{
		"v": 1, "action": "join", "request_id": "join-1", "code": roomCode, "camp": 2,
	}))
	jReply, err := hub.Command(p2.ProfileID, g2, reqJoin, nil, nil, nil)
	if err != nil || !jReply.OK || jReply.Room.HumanCount != 2 {
		t.Fatalf("p2 join failed: reply=%+v err=%v", jReply, err)
	}

	// Owner cannot begin selection before p2 is ready.
	if _, err := hub.BeginSelection(p1.ProfileID, g1); err == nil {
		t.Fatal("expected error beginning selection while p2 unready")
	}

	reqReady, _ := rooms.DecodeRoomsV1Request(wrapRoomsV1Payload(t, map[string]any{
		"v": 1, "action": "ready", "request_id": "ready-1", "ready": true,
	}))
	if rReply, err := hub.Command(p2.ProfileID, g2, reqReady, nil, nil, nil); err != nil || !rReply.OK {
		t.Fatalf("p2 ready failed: %+v err=%v", rReply, err)
	}

	rd, err := hub.BeginSelection(p1.ProfileID, g1)
	if err != nil || rd.View.Phase != rooms.PhaseSelecting {
		t.Fatalf("BeginSelection failed: phase=%v err=%v", rd.View.Phase, err)
	}

	// p2 switches tank via C215 without mutating primary SelectedTankUUID.
	c215 := make([]byte, 13)
	binary.LittleEndian.PutUint32(c215[0:4], rd.View.RoomID)
	binary.LittleEndian.PutUint32(c215[4:8], 10000019) // Gundam
	binary.LittleEndian.PutUint32(c215[8:12], 0)
	c215[12] = uint8(rd.View.RoomType)

	garage2 := []protocol.GarageTank{
		{UUID: "tank-u2-a", TankID: 10000001, Level: 5, ExternalID: 101},
		{UUID: "tank-u2-b", TankID: 10000019, Level: 5, ExternalID: 395},
	}
	rd, chosen, err := hub.SelectTank(p2.ProfileID, g2, c215, garage2, map[int]bool{10000001: true, 10000019: true}, nil)
	if err != nil || chosen.TankID != 10000019 {
		t.Fatalf("SelectTank failed: chosen=%+v err=%v", chosen, err)
	}
	for _, m := range rd.Members {
		if m.ProfileID == p2.ProfileID {
			if m.Profile.SelectedTankUUID != "tank-u2-a" || m.Profile.MatchTankUUID != "tank-u2-b" {
				t.Fatalf("SelectTank overwrote primary UUID: selected=%q match=%q",
					m.Profile.SelectedTankUUID, m.Profile.MatchTankUUID)
			}
		}
	}

	// First lock stays in selecting; second lock transitions atomically to loading.
	_, startedLoading, err := hub.LockSelection(p1.ProfileID, g1, rd.View.RoomID)
	if err != nil || startedLoading {
		t.Fatalf("first LockSelection: startedLoading=%v err=%v", startedLoading, err)
	}
	rd, startedLoading, err = hub.LockSelection(p2.ProfileID, g2, rd.View.RoomID)
	if err != nil || !startedLoading || rd.View.Phase != rooms.PhaseLoading {
		t.Fatalf("second LockSelection: startedLoading=%v phase=%v err=%v", startedLoading, rd.View.Phase, err)
	}

	// Loading barrier waits until BOTH connected humans send SceneReady.
	if _, err := hub.ReportLoadProgress(p1.ProfileID, rd.SceneID, 50); err != nil {
		t.Fatalf("ReportLoadProgress: %v", err)
	}
	_, opened, err := hub.MarkSceneReady(p1.ProfileID, rd.SceneID)
	if err != nil || opened || barrierCalls.Load() != 0 {
		t.Fatalf("barrier opened too early: opened=%v calls=%d err=%v", opened, barrierCalls.Load(), err)
	}
	res, opened, err := hub.MarkSceneReady(p2.ProfileID, rd.SceneID)
	if err != nil || !opened || barrierCalls.Load() != 1 {
		t.Fatalf("barrier did not open cleanly on last player: opened=%v calls=%d err=%v", opened, barrierCalls.Load(), err)
	}
	if res.Room.View.Phase != rooms.PhaseBattle || len(res.HumanIDs) != 2 {
		t.Fatalf("unexpected barrier result: %+v", res)
	}
	// Idempotent duplicate SceneReady never fires OnBarrierOpen a second time.
	_, openedAgain, err := hub.MarkSceneReady(p2.ProfileID, rd.SceneID)
	if err != nil || !openedAgain || barrierCalls.Load() != 1 {
		t.Fatalf("duplicate SceneReady re-triggered barrier: opened=%v calls=%d err=%v", openedAgain, barrierCalls.Load(), err)
	}
}

func TestRankedMatchmakingELOInvariantAndTimeouts(t *testing.T) {
	clk := clock.NewFake(time.Unix(1700001000, 0))
	var barrierCalls atomic.Int32
	code := 200000
	hub := rooms.NewHub(rooms.HubConfig{
		Clock: clk,
		CodeFactory: func() int {
			code++
			return code
		},
		OnBarrierOpen: func(_ uint32, _ rooms.BarrierResult) {
			barrierCalls.Add(1)
		},
	})

	// High-ELO Diamond+ human vs Silver human: ranked room MUST use elite_v1 for Diamond camp
	// and legacy for Silver camp, completely ignoring custom saved setups (ADR-0008).
	savedCustom := bots.Setup{
		Mode: "test_desert", Allies: []int{6}, Enemies: []int{6},
		BotGuild: true, BotAI: bots.PolicyElite, BotAIAllies: bots.PolicyElite, BotAIEnemies: bots.PolicyElite,
	}
	pHigh := rooms.PeerProfile{ProfileID: 30000901, Name: "Diamond", ELO: 1650, TankID: 10000019, TankLevel: 5}
	pLow := rooms.PeerProfile{ProfileID: 30000902, Name: "Silver", ELO: 1150, TankID: 10000001, TankLevel: 5}
	gHigh, _ := hub.Register(pHigh)
	gLow, _ := hub.Register(pLow)

	_ = hub.EnqueueRank(pHigh.ProfileID, gHigh)
	_ = hub.EnqueueRank(pLow.ProfileID, gLow)
	groups := hub.ClaimRankGroups()
	if len(groups) != 1 || groups[0].Solo || len(groups[0].AccountIDs) != 2 {
		t.Fatalf("expected 1 paired rank group, got %+v", groups)
	}

	cfg, rankBots := rooms.BuildBotSpecs(bots.RoomScopeRanked, pHigh.ELO, savedCustom, nil, "Ranked")
	if cfg.BotGuild {
		t.Fatal("ADR-0008 violation: BuildBotSpecs leaked saved BotGuild into Ranked")
	}
	rd, err := hub.CreateRanked(groups[0].ReservationID, cfg, rankBots)
	if err != nil {
		t.Fatalf("CreateRanked: %v", err)
	}
	if !rd.View.Ranked || rd.View.RoomType != 9 || rd.View.Phase != rooms.PhaseSelecting {
		t.Fatalf("unexpected ranked room state: %+v", rd.View)
	}
	if rd.View.BotAICamps["1"] != bots.PolicyElite || rd.View.BotAICamps["2"] != bots.PolicyLegacy {
		t.Fatalf("unexpected ranked per-camp AI policies: %+v", rd.View.BotAICamps)
	}

	// Advance clock 60s -> prebattle timeout moves room into PhaseLoading automatically.
	clk.Advance(rooms.DefaultSelectTimeout)
	actions := hub.Sweep()
	if len(actions) != 1 || actions[0].Kind != "loading_started" {
		t.Fatalf("expected loading_started on 60s selection timeout, got %+v", actions)
	}

	// Advance clock 20s -> loading barrier timeout auto-opens battle even if clients haven't sent C552.
	clk.Advance(rooms.DefaultLoadingTimeout)
	actions = hub.Sweep()
	if len(actions) != 1 || actions[0].Kind != "battle_started" || barrierCalls.Load() != 1 {
		t.Fatalf("expected battle_started on 20s loading timeout, got actions=%+v calls=%d", actions, barrierCalls.Load())
	}

	// Test solo rank queue 5s fallback.
	pSolo := rooms.PeerProfile{ProfileID: 30000903, Name: "Solo", ELO: 1000, TankID: 10000001, TankLevel: 5}
	gSolo, _ := hub.Register(pSolo)
	_ = hub.EnqueueRank(pSolo.ProfileID, gSolo)
	if g := hub.ClaimRankGroups(); len(g) != 0 {
		t.Fatalf("solo should not match before 5s wait: %+v", g)
	}
	clk.Advance(rooms.DefaultRankWait)
	g := hub.ClaimRankGroups()
	if len(g) != 1 || !g[0].Solo {
		t.Fatalf("expected solo fallback after 5s wait, got %+v", g)
	}
}

func TestDetachIfDisconnectedAndModeKey(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 11, 24, 5, 0, 0, 0, time.UTC))
	hub := rooms.NewHub(rooms.HubConfig{
		Clock:          clk,
		ReconnectGrace: 120 * time.Second,
	})

	saved := bots.Setup{Mode: "death_city", Allies: []int{2, 2}, Enemies: []int{2, 2}}
	cfg, specBots := rooms.BuildBotSpecs(bots.RoomScopeCustom, 1000, saved, nil, "DeathRoom")
	if cfg.ModeKey != "death_city" || cfg.Mode != 1 {
		t.Fatalf("expected ModeKey=death_city Mode=1, got %+v", cfg)
	}

	p1 := rooms.PeerProfile{ProfileID: 30000911, Name: "A", TankID: 10000001, TankLevel: 1}
	p2 := rooms.PeerProfile{ProfileID: 30000912, Name: "B", TankID: 10000001, TankLevel: 1}
	g1, _ := hub.Register(p1)
	g2, _ := hub.Register(p2)
	v, err := hub.Create(p1.ProfileID, g1, cfg, specBots)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hub.Join(p2.ProfileID, g2, v.Code, nil); err != nil {
		t.Fatal(err)
	}
	ready := true
	if _, err := hub.Command(p2.ProfileID, g2, rooms.RoomsV1Request{
		V: 1, RequestID: "rdy2", Action: "ready", Ready: &ready,
	}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.BeginSelection(p1.ProfileID, g1); err != nil {
		t.Fatal(err)
	}

	// p2 drops and reconnects before SweepRooms calls DetachIfDisconnected -> must NOT detach reconnected p2!
	hub.Unregister(p2.ProfileID, g2)
	clk.Advance(121 * time.Second)
	actions := hub.Sweep()
	if len(actions) == 0 {
		t.Fatal("expected peer_grace_expired sweep action")
	}
	if _, err := hub.Register(p2); err != nil {
		t.Fatalf("reconnect p2: %v", err)
	}
	hub.DetachIfDisconnected(p2.ProfileID, "disconnected")
	rd, ok := hub.RoomFor(p2.ProfileID)
	if !ok {
		t.Fatal("DetachIfDisconnected wrongly detached a reconnected peer")
	}
	if len(rd.Members) != 2 {
		t.Fatalf("expected 2 members still in room, got %d", len(rd.Members))
	}
}

func TestPrebattleOraclePacketBytesAndLifecycle(t *testing.T) {
	// 1. Exact Python struct.pack golden byte checks for C215, S1721, S1727, S1728.
	c215Valid, _ := hex.DecodeString("a1860100939698000000000002")
	sceneID, tankID, cont, rt, err := rooms.ParsePrebattleSelect(c215Valid)
	if err != nil || sceneID != 100001 || tankID != 10000019 || cont != 0 || rt != 2 {
		t.Fatalf("ParsePrebattleSelect valid mismatch: scene=%d tank=%d cont=%d rt=%d err=%v", sceneID, tankID, cont, rt, err)
	}
	c215PadOK, _ := hex.DecodeString("a1860100939698000000000002000000")
	if _, _, _, _, err := rooms.ParsePrebattleSelect(c215PadOK); err != nil {
		t.Fatalf("ParsePrebattleSelect zero-padded failed: %v", err)
	}
	c215PadBad, _ := hex.DecodeString("a18601009396980000000000020001")
	if _, _, _, _, err := rooms.ParsePrebattleSelect(c215PadBad); err == nil {
		t.Fatal("ParsePrebattleSelect must reject trailing non-zero bytes")
	}

	s1721Frame := protocol.EncodePrebattlePair(100001, 19, 2, [][]byte{{0xaa, 0xbb}}, []uint32{30000801, 30000802}, 60)
	wantS1721Body, _ := hex.DecodeString("a186010013000000020100aabb0200a1c6c901a2c6c9013c000000")
	if !bytes.Equal(s1721Frame[protocol.HeaderSize:], wantS1721Body) {
		t.Fatalf("S1721 body mismatch:\n got: %x\nwant: %x", s1721Frame[protocol.HeaderSize:], wantS1721Body)
	}
	s1727Frame := protocol.EncodePrebattleSelected(30000801, 10000019, 395, 2, 77001)
	wantS1727Body, _ := hex.DecodeString("a1c6c90193969800000000008b01000002000000c92c0100")
	if !bytes.Equal(s1727Frame[protocol.HeaderSize:], wantS1727Body) {
		t.Fatalf("S1727 body mismatch:\n got: %x\nwant: %x", s1727Frame[protocol.HeaderSize:], wantS1727Body)
	}
	s1728Frame := protocol.EncodePrebattleLocked(30000801, 10000019)
	wantS1728Body, _ := hex.DecodeString("a1c6c9019396980000000000")
	if !bytes.Equal(s1728Frame[protocol.HeaderSize:], wantS1728Body) {
		t.Fatalf("S1728 body mismatch:\n got: %x\nwant: %x", s1728Frame[protocol.HeaderSize:], wantS1728Body)
	}

	// 2. RefreshSelectingTank + UpdatePeer during PhaseSelecting preserves MatchTankUUID & updates seat,
	// and loading barrier opens on Sweep when the last unready human disconnects.
	clk := clock.NewFake(time.Unix(1700002000, 0))
	var barrierCalls atomic.Int32
	code := 300000
	hub := rooms.NewHub(rooms.HubConfig{
		Clock: clk,
		CodeFactory: func() int {
			code++
			return code
		},
		OnBarrierOpen: func(_ uint32, _ rooms.BarrierResult) {
			barrierCalls.Add(1)
		},
	})
	p1 := rooms.PeerProfile{
		ProfileID: 30000811, CharUUID: "u11", Name: "Alpha", Level: 36,
		TankID: 10000001, TankLevel: 1, ExternalID: 101, SelectedTankUUID: "tank-1",
	}
	p2 := rooms.PeerProfile{
		ProfileID: 30000812, CharUUID: "u12", Name: "Beta", Level: 36,
		TankID: 10000001, TankLevel: 1, ExternalID: 101, SelectedTankUUID: "tank-2",
	}
	g1, _ := hub.Register(p1)
	g2, _ := hub.Register(p2)
	cfg, specBots := rooms.BuildBotSpecs(bots.RoomScopeCustom, 1000, bots.DefaultSetup(), nil, "Test")
	v, err := hub.Create(p1.ProfileID, g1, cfg, specBots)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hub.Join(p2.ProfileID, g2, v.Code, nil); err != nil {
		t.Fatal(err)
	}
	ready := true
	_, _ = hub.Command(p2.ProfileID, g2, rooms.RoomsV1Request{V: 1, RequestID: "r2", Action: "ready", Ready: &ready}, nil, nil, nil)
	rd, err := hub.BeginSelection(p1.ProfileID, g1)
	if err != nil {
		t.Fatal(err)
	}

	// p1 selects tank-1b (10000019) via C215, then upgrades it while in PhaseSelecting.
	c215 := make([]byte, 13)
	binary.LittleEndian.PutUint32(c215[0:4], rd.View.RoomID)
	binary.LittleEndian.PutUint32(c215[4:8], 10000019)
	c215[12] = uint8(rd.View.RoomType)
	garage1 := []protocol.GarageTank{
		{UUID: "tank-1", TankID: 10000001, Level: 1, ExternalID: 101},
		{UUID: "tank-1b", TankID: 10000019, Level: 1, ExternalID: 391},
	}
	if _, _, err := hub.SelectTank(p1.ProfileID, g1, c215, garage1, map[int]bool{10000001: true, 10000019: true}, nil); err != nil {
		t.Fatalf("SelectTank: %v", err)
	}
	// Simulate UpdatePeer from primary tank refresh + RefreshSelectingTank for upgraded tank-1b.
	if err := hub.UpdatePeer(p1.ProfileID, g1, p1); err != nil {
		t.Fatalf("UpdatePeer: %v", err)
	}
	garage1Upgraded := []protocol.GarageTank{
		{UUID: "tank-1", TankID: 10000001, Level: 1, ExternalID: 101},
		{UUID: "tank-1b", TankID: 10000019, Level: 5, ExternalID: 395, HaloID: 88, SkinFrameType: 2},
	}
	rd2, chosen, updated, err := hub.RefreshSelectingTank(p1.ProfileID, g1, garage1Upgraded, nil)
	if err != nil || !updated || chosen.Level != 5 {
		t.Fatalf("RefreshSelectingTank failed: updated=%v chosen=%+v err=%v", updated, chosen, err)
	}
	for _, m := range rd2.Members {
		if m.ProfileID == p1.ProfileID {
			if m.Profile.MatchTankUUID != "tank-1b" || m.Profile.SelectedTankUUID != "tank-1" || m.Profile.TankLevel != 5 || m.Profile.HaloID != 88 {
				t.Fatalf("unexpected selecting member profile after refresh: %+v", m.Profile)
			}
		}
	}

	// Verify RestorePrimaryTank restores primary fields and clears MatchTankUUID.
	restored := p1
	restored.MatchTankUUID = "tank-1b"
	restored.TankID = 10000019
	rooms.RestorePrimaryTank(&restored, garage1Upgraded, nil)
	if restored.MatchTankUUID != "" || restored.TankID != 10000001 {
		t.Fatalf("RestorePrimaryTank failed: %+v", restored)
	}

	// Lock both -> p1 sends C552 -> p2 disconnects in PhaseLoading -> Sweep opens barrier immediately.
	_, _, _ = hub.LockSelection(p1.ProfileID, g1, rd.View.RoomID)
	rdLoad, started, err := hub.LockSelection(p2.ProfileID, g2, rd.View.RoomID)
	if err != nil || !started {
		t.Fatalf("LockSelection: started=%v err=%v", started, err)
	}
	if _, opened, err := hub.MarkSceneReady(p1.ProfileID, rdLoad.SceneID); err != nil || opened {
		t.Fatalf("MarkSceneReady p1: opened=%v err=%v", opened, err)
	}
	hub.Unregister(p2.ProfileID, g2)
	actions := hub.Sweep()
	if barrierCalls.Load() != 1 || len(actions) == 0 || actions[0].Kind != "battle_started" {
		t.Fatalf("expected barrier to open immediately after unready p2 disconnected: calls=%d actions=%+v", barrierCalls.Load(), actions)
	}
}

func TestPrebattleReconnectPreservesMatchTankAndTimeoutAdvancesToLoading(t *testing.T) {
	clk := clock.NewFake(time.Unix(1700000500, 0))
	hub := rooms.NewHub(rooms.HubConfig{Clock: clk})

	p1 := rooms.PeerProfile{
		ProfileID: 201, CharUUID: "u201", Name: "Alpha", Level: 36,
		TankID: 10000001, TankLevel: 1, SelectedTankUUID: "tank-1",
	}
	p2 := rooms.PeerProfile{
		ProfileID: 202, CharUUID: "u202", Name: "Beta", Level: 36,
		TankID: 10000001, TankLevel: 1, SelectedTankUUID: "tank-2",
	}
	g1, err := hub.Register(p1)
	if err != nil {
		t.Fatalf("Register p1: %v", err)
	}
	g2, err := hub.Register(p2)
	if err != nil {
		t.Fatalf("Register p2: %v", err)
	}
	cfg, botSpecs := rooms.BuildBotSpecs(bots.RoomScopeCustom, 1000, bots.DefaultSetup(), nil, "ReconPrebattle")
	reqCreate, _ := rooms.DecodeRoomsV1Request(wrapRoomsV1Payload(t, map[string]any{
		"v": 1, "action": "create", "request_id": "rc-1",
	}))
	createRep, err := hub.Command(p1.ProfileID, g1, reqCreate, &cfg, botSpecs, nil)
	if err != nil || !createRep.OK {
		t.Fatalf("Command(create): %+v err=%v", createRep, err)
	}
	reqJoin, _ := rooms.DecodeRoomsV1Request(wrapRoomsV1Payload(t, map[string]any{
		"v": 1, "action": "join", "request_id": "rj-1", "code": createRep.Room.Code, "camp": 2,
	}))
	if jRep, err := hub.Command(p2.ProfileID, g2, reqJoin, nil, nil, nil); err != nil || !jRep.OK {
		t.Fatalf("Command(join): %+v err=%v", jRep, err)
	}
	reqReady, _ := rooms.DecodeRoomsV1Request(wrapRoomsV1Payload(t, map[string]any{
		"v": 1, "action": "ready", "request_id": "rr-1", "ready": true,
	}))
	if rRep, err := hub.Command(p2.ProfileID, g2, reqReady, nil, nil, nil); err != nil || !rRep.OK {
		t.Fatalf("Command(ready): %+v err=%v", rRep, err)
	}
	rd, err := hub.BeginSelection(p1.ProfileID, g1)
	if err != nil {
		t.Fatalf("BeginSelection: %v", err)
	}

	// p1 selects tank-1b (10000019) via C215.
	c215 := make([]byte, 13)
	binary.LittleEndian.PutUint32(c215[0:4], rd.View.RoomID)
	binary.LittleEndian.PutUint32(c215[4:8], 10000019)
	c215[12] = uint8(rd.View.RoomType)
	garage1 := []protocol.GarageTank{
		{UUID: "tank-1", TankID: 10000001, Level: 1},
		{UUID: "tank-1b", TankID: 10000019, Level: 1},
	}
	if _, _, err := hub.SelectTank(p1.ProfileID, g1, c215, garage1, map[int]bool{10000001: true, 10000019: true}, nil); err != nil {
		t.Fatalf("SelectTank: %v", err)
	}

	// p1 disconnects and reconnects during PhaseSelecting.
	hub.Unregister(p1.ProfileID, g1)
	g1b, err := hub.Register(p1)
	if err != nil {
		t.Fatalf("Register p1 reconnect: %v", err)
	}
	garage1Upgraded := []protocol.GarageTank{
		{UUID: "tank-1", TankID: 10000001, Level: 1},
		{UUID: "tank-1b", TankID: 10000019, Level: 5, StthLevel: 2},
	}
	rd2, chosen, updated, err := hub.RefreshSelectingTank(p1.ProfileID, g1b, garage1Upgraded, nil)
	if err != nil || !updated || chosen.TankID != 10000019 || chosen.Level != 5 {
		t.Fatalf("RefreshSelectingTank after reconnect failed: updated=%v chosen=%+v err=%v", updated, chosen, err)
	}
	if rd2.Members[0].Profile.MatchTankUUID != "tank-1b" {
		t.Fatalf("expected MatchTankUUID=tank-1b after reconnect, got %q", rd2.Members[0].Profile.MatchTankUUID)
	}

	// Advancing 60s without locking transitions PhaseSelecting -> PhaseLoading.
	clk.Advance(60 * time.Second)
	actions := hub.Sweep()
	if len(actions) == 0 || actions[0].Kind != "loading_started" {
		t.Fatalf("expected loading_started after 60s timeout, got %+v", actions)
	}
	rdAfter, ok := hub.RoomData(rd.View.RoomID)
	if !ok || rdAfter.View.Phase != rooms.PhaseLoading {
		t.Fatalf("expected PhaseLoading after 60s timeout, got %+v", rdAfter.View.Phase)
	}
}

func TestRoomKickPlayerAndBotWithoutSlotNilPointerSafety(t *testing.T) {
	clk := clock.NewFake(time.Unix(1700000000, 0))
	hub := rooms.NewHub(rooms.HubConfig{
		Clock: clk,
		CodeFactory: func() int { return 100001 },
	})

	p1 := rooms.PeerProfile{
		ProfileID: 30000801, CharUUID: "u1", Name: "Alpha", Level: 36,
		TankID: 10000001, TankLevel: 5, SelectedTankUUID: "tank-u1-a",
	}
	p2 := rooms.PeerProfile{
		ProfileID: 30000802, CharUUID: "u2", Name: "Beta", Level: 36,
		TankID: 10000001, TankLevel: 5, SelectedTankUUID: "tank-u2-a",
	}
	g1, err := hub.Register(p1)
	if err != nil {
		t.Fatalf("Register p1: %v", err)
	}
	g2, err := hub.Register(p2)
	if err != nil {
		t.Fatalf("Register p2: %v", err)
	}

	cfg, botSpecs := rooms.BuildBotSpecs(bots.RoomScopeCustom, 1000, bots.DefaultSetup(), nil, "Custom")
	reqCreate := rooms.RoomsV1Request{
		V:         1,
		RequestID: "create-1",
		Action:    "create",
	}
	reply, err := hub.Command(p1.ProfileID, g1, reqCreate, &cfg, botSpecs, nil)
	if err != nil || !reply.OK {
		t.Fatalf("create failed: %+v err=%v", reply, err)
	}
	rd, _ := hub.RoomFor(p1.ProfileID)

	// p2 joins.
	reqJoin := rooms.RoomsV1Request{
		V:         1,
		RequestID: "join-2",
		Action:    "join",
		Code:      rd.View.Code,
	}
	jReply, err := hub.Command(p2.ProfileID, g2, reqJoin, nil, nil, nil)
	if err != nil || !jReply.OK {
		t.Fatalf("p2 join failed: %+v err=%v", jReply, err)
	}

	// 1. Kick human p2 WITHOUT specifying Slot (Slot is nil, ExpectedAccountID is set)
	// Prior to fix, this panicked with SIGSEGV at hub.go:1611!
	rdAfterJoin, _ := hub.RoomFor(p1.ProfileID)
	rev := rdAfterJoin.View.Revision
	reqKickHuman := rooms.RoomsV1Request{
		V:                 1,
		RequestID:         "kick-p2",
		Action:            "kick",
		Slot:              nil, // nil Slot
		ExpectedAccountID: &p2.ProfileID,
		Revision:          &rev,
	}
	kReply, err := hub.Command(p1.ProfileID, g1, reqKickHuman, nil, nil, nil)
	if err != nil || !kReply.OK {
		t.Fatalf("kick p2 failed: %+v err=%v", kReply, err)
	}
	if _, ok := hub.RoomFor(p2.ProfileID); ok {
		t.Fatalf("expected p2 to be kicked out of room")
	}

	// 2. Kick a bot WITHOUT specifying Slot (Slot is nil)
	rdAfterKick, _ := hub.RoomFor(p1.ProfileID)
	var botAcct int64
	for _, seat := range rdAfterKick.View.Seats {
		if seat.Kind == rooms.SeatBot {
			botAcct = seat.AccountID
			break
		}
	}
	if botAcct == 0 {
		t.Fatalf("expected at least one bot in room")
	}
	rev2 := rdAfterKick.View.Revision
	reqKickBot := rooms.RoomsV1Request{
		V:                 1,
		RequestID:         "kick-bot",
		Action:            "kick",
		Slot:              nil, // nil Slot
		ExpectedAccountID: &botAcct,
		Revision:          &rev2,
	}
	kbReply, err := hub.Command(p1.ProfileID, g1, reqKickBot, nil, nil, nil)
	if err != nil || !kbReply.OK {
		t.Fatalf("kick bot failed: %+v err=%v", kbReply, err)
	}

	// 3. Kick non-existent account -> must return occupant_changed without panicking
	reqKickNone := rooms.RoomsV1Request{
		V:                 1,
		RequestID:         "kick-none",
		Action:            "kick",
		Slot:              nil,
		ExpectedAccountID: &p2.ProfileID, // already left
	}
	knReply, err := hub.Command(p1.ProfileID, g1, reqKickNone, nil, nil, nil)
	if err != nil {
		t.Fatalf("unexpected command error: %v", err)
	}
	if knReply.OK || knReply.Error == nil || knReply.Error.Code != "occupant_changed" {
		t.Fatalf("expected occupant_changed error, got: %+v", knReply)
	}
}

func TestOwnerCanStartWithoutReady(t *testing.T) {
	clk := clock.NewFake(time.Unix(1700000000, 0))
	hub := rooms.NewHub(rooms.HubConfig{
		Clock:       clk,
		CodeFactory: func() int { return 100002 },
	})
	p1 := rooms.PeerProfile{
		ProfileID: 30000901, CharUUID: "u1", Name: "Owner", Level: 36,
		TankID: 10000001, TankLevel: 5, SelectedTankUUID: "tank-u1-a",
	}
	p2 := rooms.PeerProfile{
		ProfileID: 30000902, CharUUID: "u2", Name: "Guest", Level: 36,
		TankID: 10000001, TankLevel: 5, SelectedTankUUID: "tank-u2-a",
	}
	g1, err := hub.Register(p1)
	if err != nil {
		t.Fatalf("Register p1: %v", err)
	}
	g2, err := hub.Register(p2)
	if err != nil {
		t.Fatalf("Register p2: %v", err)
	}

	view, err := hub.Create(p1.ProfileID, g1, rooms.RoomConfig{MapID: 101, Mode: 1, Camp: 1}, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	camp2 := 2
	if _, err := hub.Join(p2.ProfileID, g2, view.Code, &camp2); err != nil {
		t.Fatalf("Join: %v", err)
	}

	// Owner explicitly unreadies; guest readies.
	unready := false
	reqUnready := rooms.RoomsV1Request{V: 1, RequestID: "owner-unready", Action: "ready", Ready: &unready}
	if rep, err := hub.Command(p1.ProfileID, g1, reqUnready, nil, nil, nil); err != nil || !rep.OK {
		t.Fatalf("owner unready: %+v err=%v", rep, err)
	}
	ready := true
	reqReady := rooms.RoomsV1Request{V: 1, RequestID: "guest-ready", Action: "ready", Ready: &ready}
	if rep, err := hub.Command(p2.ProfileID, g2, reqReady, nil, nil, nil); err != nil || !rep.OK {
		t.Fatalf("guest ready: %+v err=%v", rep, err)
	}

	// Owner can still begin selection without being marked ready.
	if _, err := hub.BeginSelection(p1.ProfileID, g1); err != nil {
		t.Fatalf("BeginSelection failed when owner not ready: %v", err)
	}
}

func TestRoomFreelyMapSelectPasswordAndBotCampSwap(t *testing.T) {
	clk := clock.NewFake(time.Unix(1700000000, 0))
	hub := rooms.NewHub(rooms.HubConfig{
		Clock:       clk,
		CodeFactory: func() int { return 200001 },
	})

	p1 := rooms.PeerProfile{
		ProfileID: 30001001, CharUUID: "f1", Name: "Host", Level: 36,
		TankID: 10000001, TankLevel: 5, SelectedTankUUID: "t-f1",
	}
	g1, err := hub.Register(p1)
	if err != nil {
		t.Fatalf("Register p1: %v", err)
	}

	cfg, specs := rooms.BuildBotSpecs(bots.RoomScopeCustom, 1200, bots.DefaultSetup(), nil, "Tu Do")
	cfg.RoomType = 1
	cfg.MaxPlayers = 10
	cfg.MinPlayers = 2
	cfg.MapID = 0
	cfg.RandomMap = true
	cfg.Password = 1234
	view, err := hub.Create(p1.ProfileID, g1, cfg, specs)
	if err != nil {
		t.Fatalf("Create ROOM_FREELY: %v", err)
	}
	if view.RoomType != 1 || view.MaxPlayers != 10 || !view.HasPassword || view.BotCount != 9 {
		t.Fatalf("unexpected ROOM_FREELY view: %+v", view)
	}

	// Password check: 0 prompts, wrong errors, 1234 succeeds.
	needPrompt, _, _, _, err := hub.CheckJoinAccess(view.Code, 0)
	if !needPrompt || err != nil {
		t.Fatalf("CheckJoinAccess(0) = needPrompt=%v err=%v", needPrompt, err)
	}
	if _, _, _, _, err := hub.CheckJoinAccess(view.Code, 9999); err == nil {
		t.Fatal("expected wrong_password error for 9999")
	}
	if needPrompt, _, _, _, err := hub.CheckJoinAccess(view.Code, 1234); needPrompt || err != nil {
		t.Fatalf("CheckJoinAccess(1234) = needPrompt=%v err=%v", needPrompt, err)
	}

	// Camp switch in full 5v5 bot room swaps a Camp 2 bot into Camp 1 instead of deleting it.
	camp2 := 2
	rev := view.Revision
	rep, err := hub.Command(p1.ProfileID, g1, rooms.RoomsV1Request{
		V: 1, RequestID: "swap-camp", Action: "team", Camp: &camp2, Revision: &rev,
	}, nil, nil, nil)
	if err != nil || !rep.OK {
		t.Fatalf("team swap failed: %+v err=%v", rep, err)
	}
	if rep.Room.BotCount != 9 {
		t.Fatalf("BotCount after camp swap = %d, want 9 (bot should swap back to old slot)", rep.Room.BotCount)
	}

	// SetMap specific + 0 (random).
	rd, err := hub.SetMap(p1.ProfileID, g1, 14)
	if err != nil || rd.View.MapID != 14 || rd.Config.ModeKey != "base_ruins" {
		t.Fatalf("SetMap(14) = %+v err=%v", rd.Config, err)
	}
	rd, err = hub.SetMap(p1.ProfileID, g1, 0)
	if err != nil || rd.View.MapID != 0 || !rd.Config.RandomMap {
		t.Fatalf("SetMap(0) = %+v err=%v", rd.Config, err)
	}
}

func TestRoomPvPPartyAndMatchmakingQueue(t *testing.T) {
	clk := clock.NewFake(time.Unix(1700000000, 0))
	var nextCode atomic.Int32
	nextCode.Store(300000)
	hub := rooms.NewHub(rooms.HubConfig{
		Clock:       clk,
		PvPWait:     2 * time.Second,
		CodeFactory: func() int { return int(nextCode.Add(1)) },
	})

	p1 := rooms.PeerProfile{
		ProfileID: 30001101, CharUUID: "p1", Name: "P1", Level: 36,
		TankID: 10000001, TankLevel: 5, SelectedTankUUID: "t-p1", BattleMode: 1 << 2, // MODE_OCCUPY
	}
	p2 := rooms.PeerProfile{
		ProfileID: 30001102, CharUUID: "p2", Name: "P2", Level: 36,
		TankID: 10000001, TankLevel: 5, SelectedTankUUID: "t-p2", BattleMode: 1 << 2, // MODE_OCCUPY
	}
	g1, _ := hub.Register(p1)
	g2, _ := hub.Register(p2)

	// p1 creates a 5-slot ROOM_PVP party room (Camp 1 only, 0 bots).
	view, err := hub.Create(p1.ProfileID, g1, rooms.RoomConfig{
		Name: "Party PvP", RoomType: 2, MaxPlayers: 5, MinPlayers: 1, RandomMap: true, PartyRoom: true,
	}, nil)
	if err != nil {
		t.Fatalf("Create ROOM_PVP: %v", err)
	}
	if view.MaxPlayers != 5 || view.BotCount != 0 {
		t.Fatalf("unexpected party room view: %+v", view)
	}
	// Map editing & camp switching must be rejected in party room.
	if _, err := hub.SetMap(p1.ProfileID, g1, 19); err == nil {
		t.Fatal("expected SetMap to fail in ROOM_PVP party room")
	}
	camp2 := 2
	if _, err := hub.Join(p2.ProfileID, g2, view.Code, &camp2); err == nil {
		t.Fatal("expected Join camp 2 to fail in ROOM_PVP party room")
	}

	// p1 queues party, p2 queues solo -> compatible MODE_OCCUPY matches immediately!
	if _, err := hub.EnqueuePvP(p1.ProfileID, g1); err != nil {
		t.Fatalf("EnqueuePvP p1: %v", err)
	}
	// Queued party room must be hidden from hall browser and reject direct joins.
	if listed := hub.ListRooms(); len(listed) != 0 {
		t.Fatalf("expected queued party room to be excluded from ListRooms, got %+v", listed)
	}
	if _, err := hub.Join(p2.ProfileID, g2, view.Code, nil); err == nil {
		t.Fatal("expected Join to reject a party room currently in PvP queue")
	}
	if _, err := hub.EnqueuePvP(p2.ProfileID, g2); err != nil {
		t.Fatalf("EnqueuePvP p2: %v", err)
	}
	groups := hub.ClaimPvPGroups()
	if len(groups) != 1 || len(groups[0].Team1IDs) != 1 || len(groups[0].Team2IDs) != 1 {
		t.Fatalf("unexpected ClaimPvPGroups: %+v", groups)
	}
	botPool := rooms.BuildPvPMatchBotSpecs(nil, 42)
	rdMatch, err := hub.CreatePvPMatch(groups[0].ReservationID, botPool)
	if err != nil {
		t.Fatalf("CreatePvPMatch: %v", err)
	}
	if rdMatch.View.Phase != rooms.PhaseSelecting || len(rdMatch.Bots) != 8 || len(rdMatch.Members) != 2 {
		t.Fatalf("unexpected match state: phase=%s bots=%d members=%d", rdMatch.View.Phase, len(rdMatch.Bots), len(rdMatch.Members))
	}
	info, ok := rooms.LookupPvPMap(rdMatch.View.MapID)
	if !ok || info.BattleMode != 2 {
		t.Fatalf("expected MODE_OCCUPY map, got map=%d info=%+v", rdMatch.View.MapID, info)
	}

	// EndBattle strips ephemeral bots & guest p2, restoring p1's clean 5-slot party room.
	afterView, err := hub.EndBattle(rdMatch.View.RoomID)
	if err != nil || afterView == nil {
		t.Fatalf("EndBattle: %v", err)
	}
	if afterView.HumanCount != 1 || afterView.BotCount != 0 || afterView.MapID != 0 {
		t.Fatalf("party room not restored cleanly: %+v", afterView)
	}
	if _, inRoom := hub.RoomFor(p2.ProfileID); inRoom {
		t.Fatal("expected ephemeral guest p2 to be detached after EndBattle")
	}

	// Solo ephemeral ROOM_PVP match: hidden from ListRooms, and Detach during PhaseSelecting closes it cleanly.
	p3 := rooms.PeerProfile{
		ProfileID: 30001103, CharUUID: "p3", Name: "P3", Level: 36,
		TankID: 10000001, TankLevel: 5, SelectedTankUUID: "t-p3", BattleMode: 1,
	}
	g3, _ := hub.Register(p3)
	if _, err := hub.EnqueuePvP(p3.ProfileID, g3); err != nil {
		t.Fatalf("EnqueuePvP p3: %v", err)
	}
	clk.Advance(3 * time.Second)
	soloGroups := hub.ClaimPvPGroups()
	if len(soloGroups) != 1 {
		t.Fatalf("expected 1 solo PvP reservation, got %+v", soloGroups)
	}
	rdSolo, err := hub.CreatePvPMatch(soloGroups[0].ReservationID, rooms.BuildPvPMatchBotSpecs(nil, 7))
	if err != nil {
		t.Fatalf("CreatePvPMatch solo: %v", err)
	}
	if listed := hub.ListRooms(); len(listed) != 1 || listed[0].RoomID != view.RoomID {
		t.Fatalf("expected only waiting party room in ListRooms, got %+v", listed)
	}
	hub.Detach(p3.ProfileID, g3, "left")
	if _, exists := hub.RoomData(rdSolo.View.RoomID); exists {
		t.Fatal("expected ephemeral ROOM_PVP match to close on Detach during PhaseSelecting")
	}
}

func TestAdjustMaxPlayersAndBotDeltaEvents(t *testing.T) {
	clk := clock.NewFake(time.Unix(1700000000, 0))
	hub := rooms.NewHub(rooms.HubConfig{Clock: clk})
	p1 := rooms.PeerProfile{ProfileID: 30002001, CharUUID: "p1", Name: "P1", Level: 10, TankID: 10000001, TankLevel: 1}
	p2 := rooms.PeerProfile{ProfileID: 30002002, CharUUID: "p2", Name: "P2", Level: 10, TankID: 10000001, TankLevel: 1}
	p3 := rooms.PeerProfile{ProfileID: 30002003, CharUUID: "p3", Name: "P3", Level: 10, TankID: 10000001, TankLevel: 1}
	g1, _ := hub.Register(p1)
	g2, _ := hub.Register(p2)
	g3, _ := hub.Register(p3)

	// Create 10-player custom room, close down to 2 players (1 per camp).
	view, err := hub.Create(p1.ProfileID, g1, rooms.RoomConfig{
		Name: "CloseSlot", MapID: 19, Mode: 3, RoomType: 1, MaxPlayers: 10, MinPlayers: 2,
	}, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for i := 0; i < 4; i++ {
		rd, aErr := hub.AdjustMaxPlayers(p1.ProfileID, g1, true)
		if aErr != nil {
			t.Fatalf("AdjustMaxPlayers(close %d): %v", i, aErr)
		}
		if rd.View.MaxPlayers != 10-(i+1)*2 {
			t.Fatalf("MaxPlayers = %d, want %d", rd.View.MaxPlayers, 10-(i+1)*2)
		}
	}
	// Cannot close below MinPlayers=2.
	if _, err := hub.AdjustMaxPlayers(p1.ProfileID, g1, true); err == nil {
		t.Fatal("expected error closing below MinPlayers")
	}
	// p2 joins camp 2 (allowed), p3 cannot join camp 1 or 2 because slots are closed.
	camp2 := 2
	if _, err := hub.Join(p2.ProfileID, g2, view.Code, &camp2); err != nil {
		t.Fatalf("p2 Join camp 2: %v", err)
	}
	if _, err := hub.Join(p3.ProfileID, g3, view.Code, nil); err == nil {
		t.Fatal("expected p3 Join to fail when slots are closed")
	}
	// Open 2 slots -> p3 can now join.
	if rd, err := hub.AdjustMaxPlayers(p1.ProfileID, g1, false); err != nil || rd.View.MaxPlayers != 4 {
		t.Fatalf("AdjustMaxPlayers(open): rd=%+v err=%v", rd.View, err)
	}
	if _, err := hub.Join(p3.ProfileID, g3, view.Code, nil); err != nil {
		t.Fatalf("p3 Join after open: %v", err)
	}
	// Drain prior events, then test add_bot / remove_bot emit bot AccountID.
	_, _ = hub.DrainEvents(p1.ProfileID, g1, 128)
	rev := 0
	if rd, ok := hub.RoomData(view.RoomID); ok {
		rev = rd.View.Revision
	}
	c2 := 2
	lvl := 1
	botSpec := &rooms.BotSpec{
		AccountID: 39000001, CharUUID: "bot1", Name: "Bot1", Level: 10, TankID: 10000001, TankLevel: 1, Camp: 2, Side: "enemies",
	}
	reply, err := hub.Command(p1.ProfileID, g1, rooms.RoomsV1Request{
		V: 1, RequestID: "add-bot-1", Action: "add_bot", Camp: &c2, Level: &lvl, Revision: &rev,
	}, nil, nil, botSpec)
	if err != nil || !reply.OK {
		t.Fatalf("add_bot: reply=%+v err=%v", reply, err)
	}
	evs, _ := hub.DrainEvents(p1.ProfileID, g1, 128)
	var addedBotID int64
	for _, ev := range evs {
		if ev.Kind == "room_changed" && ev.Reason == "bot_added" {
			addedBotID = ev.AccountID
		}
	}
	if addedBotID <= 0 || addedBotID == p1.ProfileID {
		t.Fatalf("expected bot_added AccountID to be bot ID, got %d", addedBotID)
	}
	rev++
	reply, err = hub.Command(p1.ProfileID, g1, rooms.RoomsV1Request{
		V: 1, RequestID: "rm-bot-1", Action: "remove_bot", ExpectedAccountID: &addedBotID, Revision: &rev,
	}, nil, nil, nil)
	if err != nil || !reply.OK {
		t.Fatalf("remove_bot: reply=%+v err=%v", reply, err)
	}
	evs, _ = hub.DrainEvents(p1.ProfileID, g1, 128)
	var removedBotID int64
	for _, ev := range evs {
		if ev.Kind == "room_changed" && ev.Reason == "bot_removed" {
			removedBotID = ev.AccountID
		}
	}
	if removedBotID != addedBotID {
		t.Fatalf("expected bot_removed AccountID=%d, got %d", addedBotID, removedBotID)
	}
}

func TestHub2000PeersDirtyEventsCapAndGC(t *testing.T) {
	hub := rooms.NewHub(rooms.HubConfig{Clock: clock.NewFake(time.Unix(1794000000, 0))})
	const totalPeers = 2000

	gens := make(map[int64]string, totalPeers)
	for i := 1; i <= totalPeers; i++ {
		pid := int64(200000 + i)
		gen, err := hub.Register(rooms.PeerProfile{
			ProfileID: pid,
			Name:      fmt.Sprintf("Peer%04d", i),
			Level:     20,
			Avatar:    2801001,
		})
		if err != nil {
			t.Fatalf("Register(%d): %v", i, err)
		}
		gens[pid] = gen
	}
	if got := hub.PeerCount(); got != totalPeers {
		t.Fatalf("PeerCount = %d, want %d", got, totalPeers)
	}
	// Registering 2,000 peers must not broadcast presence_changed storms.
	if batches := hub.DrainDirtyEvents(rooms.MaxPeerEvents); len(batches) != 0 {
		t.Fatalf("expected 0 dirty batches after registrations, got %d", len(batches))
	}

	// Snapshot must cap Online <= 100 and encode well under 60KB.
	p1 := int64(200001)
	snap, err := hub.Snapshot(p1, gens[p1], "req-snap", "status")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap.Online) > 100 {
		t.Fatalf("len(Online) = %d, want <= 100", len(snap.Online))
	}
	frame, err := rooms.EncodeRoomsV1Reply(snap)
	if err != nil {
		t.Fatalf("EncodeRoomsV1Reply at 2000 CCU: %v", err)
	}
	if len(frame) >= protocol.RoomsV1MaxReplyBytes {
		t.Fatalf("S60007 frame len = %d >= %d", len(frame), protocol.RoomsV1MaxReplyBytes)
	}

	// Create room for p1 and join p2 -> only p1 and p2 become dirty.
	p2 := int64(200002)
	rv, err := hub.Create(p1, gens[p1], rooms.RoomConfig{
		Name: "StormCheck", MapID: 101, Mode: 1, ModeKey: "pk_robo", RoomType: 1, MaxPlayers: 10, MinPlayers: 1,
	}, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := hub.Join(p2, gens[p2], rv.Code, nil); err != nil {
		t.Fatalf("Join: %v", err)
	}
	batches := hub.DrainDirtyEvents(rooms.MaxPeerEvents)
	if len(batches) != 2 {
		t.Fatalf("DrainDirtyEvents len = %d, want 2 (only room members)", len(batches))
	}

	// Unregister all 2,000 peers -> PeerCount must drop to 0.
	for i := 1; i <= totalPeers; i++ {
		pid := int64(200000 + i)
		hub.Unregister(pid, gens[pid])
	}
	if got := hub.PeerCount(); got != 0 {
		t.Fatalf("PeerCount after all Unregister = %d, want 0", got)
	}
}
