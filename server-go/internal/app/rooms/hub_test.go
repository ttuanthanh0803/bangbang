package rooms_test

import (
	"encoding/binary"
	"encoding/json"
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
