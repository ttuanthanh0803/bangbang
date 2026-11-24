package lobby_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/app/lobby"
	"github.com/bangbang/server-go/internal/app/rooms"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
	"github.com/bangbang/server-go/internal/transport/httpserver"
	"github.com/bangbang/server-go/internal/transport/wsbridge"
	"github.com/jackc/pgx/v5/pgxpool"
)

type wsGateClient struct {
	profileID int64
	charUUID  string
	ws        *websocket.Conn
	dec       *protocol.StreamDecoder
}

func setupRoomsTestServer(t *testing.T) (*pgxpool.Pool, *gamedata.Catalog, *lobby.Service, *wsbridge.Handler, *httptest.Server, clock.Clock) {
	t.Helper()
	pool, _ := pgtest.OpenTestDB(t)
	catalog := loadRealCatalog(t)
	clk := clock.NewFake(time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC))
	cache := session.NewCache()
	registry := session.NewOnlineRegistry()

	authCfg := auth.DefaultConfig()
	authCfg.Hasher = auth.PasswordHasher{Time: 1, Memory: 16 * 1024, Threads: 1, KeyLen: 32, SaltLen: 16}
	authCfg.OnUserRegistered = func(ctx context.Context, q *sqlcdb.Queries, username string) error {
		_, err := lobby.EnsureProfileInTx(ctx, q, catalog, clk, username)
		return err
	}
	authSvc := auth.NewService(pool, cache, clk, authCfg)
	lobbySvc := lobby.NewService(pool, catalog, authSvc, cache, registry, clk, nil, "127.0.0.1", 19083)
	wsHandler := wsbridge.NewHandler(wsbridge.DefaultConfig(), authSvc, cache, lobbySvc, lobbySvc, clk, nil)
	lobbySvc.SetSessionCleanupRegistrar(wsHandler.RegisterCleanup)

	mux := httpserver.NewMux(httpserver.Options{
		Pool:      pool,
		Catalog:   catalog,
		AuthSvc:   authSvc,
		WSHandler: wsHandler,
		Clock:     clk,
		WWWDir:    filepath.Join("..", "..", "..", "..", "www"),
		LaunchID:  "rooms-e2e-test",
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		wsHandler.CloseAll()
		lobbySvc.Close()
		srv.Close()
	})
	return pool, catalog, lobbySvc, wsHandler, srv, clk
}

func connectGateAccount(t *testing.T, ctx context.Context, srvURL, username, password string) wsGateClient {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}

	regBody, _ := json.Marshal(map[string]string{"username": username, "password": password})
	resp, err := client.Post(srvURL+"/api/register", "application/json", bytes.NewReader(regBody))
	if err != nil {
		t.Fatalf("POST /api/register (%s): %v", username, err)
	}
	_ = resp.Body.Close()

	sessResp, err := client.Post(srvURL+"/api/session", "application/json", bytes.NewReader([]byte("{}")))
	if err != nil {
		t.Fatalf("POST /api/session (%s): %v", username, err)
	}
	var sessOut auth.ResponseBody
	if err := json.NewDecoder(sessResp.Body).Decode(&sessOut); err != nil {
		t.Fatal(err)
	}
	_ = sessResp.Body.Close()

	parsedURL, _ := url.Parse(srvURL)
	cookies := jar.Cookies(parsedURL)

	authWS := dialWS(t, ctx, srvURL, "AUTH", cookies)
	var authDec protocol.StreamDecoder
	if err := authWS.Write(ctx, websocket.MessageBinary, encodeC52("curVersion=1.0.1.8480")); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, authWS, &authDec, protocol.MsgSVersionOK)
	if err := authWS.Write(ctx, websocket.MessageBinary, encodeC51(username, sessOut.LoginToken)); err != nil {
		t.Fatal(err)
	}
	authReplies := readFramesUntil(t, ctx, authWS, &authDec, protocol.MsgSServerList)
	var gameToken uint32
	var profileID int64
	for _, f := range authReplies {
		if f.MsgID == protocol.MsgSAuthOK {
			r := protocol.NewReader(f.Payload)
			gameToken, _ = r.ReadU32()
			_, _ = r.ReadU32()
			_, _ = r.ReadU32()
			pid32, _ := r.ReadU32()
			profileID = int64(pid32)
		}
	}
	_ = authWS.Close(websocket.StatusNormalClosure, "done")

	gateWS := dialWS(t, ctx, srvURL, "GATE", cookies)
	gateDec := &protocol.StreamDecoder{}
	if err := gateWS.Write(ctx, websocket.MessageBinary, encodeC52("1.0.1.8480")); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSVersionOK)

	if err := gateWS.Write(ctx, websocket.MessageBinary, encodeC54(gameToken, profileID)); err != nil {
		t.Fatal(err)
	}
	pickFrames := readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSCharPickApproved)
	charUUID, _ := protocol.NewReader(pickFrames[len(pickFrames)-1].Payload).ReadPString()

	if err := gateWS.Write(ctx, websocket.MessageBinary, encodeC56(charUUID, profileID)); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSSettingFlags)

	if err := gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCClientReady, nil)); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSGarageList)

	if err := gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCFinalSync, nil)); err != nil {
		t.Fatal(err)
	}
	if err := gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPing, nil)); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSPingReply)

	return wsGateClient{profileID: profileID, charUUID: charUUID, ws: gateWS, dec: gateDec}
}

func TestTwoAccountsFullRoomPrebattleAndLoadingBarrierViaWS(t *testing.T) {
	t.Parallel()
	pool, _, lobbySvc, _, srv, _ := setupRoomsTestServer(t)

	var barrierCalls atomic.Int32
	var barrierScene atomic.Uint32
	lobbySvc.SetOnBarrierOpen(func(_ uint32, res rooms.BarrierResult) {
		barrierCalls.Add(1)
		barrierScene.Store(res.SceneID)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	alpha := connectGateAccount(t, ctx, srv.URL, "room_alpha", "password123")
	defer func() { _ = alpha.ws.CloseNow() }()
	beta := connectGateAccount(t, ctx, srv.URL, "room_beta", "password123")
	defer func() { _ = beta.ws.CloseNow() }()

	q := sqlcdb.New(pool)
	betaProfBefore, err := q.GetProfileByID(ctx, beta.profileID)
	if err != nil {
		t.Fatal(err)
	}
	betaGarageBefore, err := q.ListGarageTanksByProfile(ctx, beta.profileID)
	if err != nil || len(betaGarageBefore) < 2 {
		t.Fatalf("expected starter garage to contain >=2 tanks for prebattle C215 test, got %d (err=%v)", len(betaGarageBefore), err)
	}
	altTank := betaGarageBefore[0]
	for _, g := range betaGarageBefore {
		if g.Uuid != betaProfBefore.SelectedTankUuid {
			altTank = g
			break
		}
	}

	// 1. Alpha creates a room via C60006.
	createFrame, err := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "create", "request_id": "alpha-create",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, createFrame); err != nil {
		t.Fatal(err)
	}
	alphaCreateFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	var roomCode string
	var roomID uint32
	for _, fr := range alphaCreateFrames {
		if fr.MsgID == protocol.MsgSRoomsV1Reply {
			raw, err := protocol.DecodeRoomsV1Payload(fr.Payload, protocol.RoomsV1MaxReplyBytes)
			if err != nil {
				t.Fatalf("Decode S60007: %v", err)
			}
			var rep rooms.RoomsV1Reply
			if err := json.Unmarshal(raw, &rep); err != nil {
				t.Fatal(err)
			}
			if rep.OK && rep.Room != nil {
				roomCode = rep.Room.Code
				roomID = rep.Room.RoomID
			}
		}
	}
	if roomCode == "" || roomID == 0 {
		t.Fatal("failed to read created room code/id from S60007")
	}

	// 2. Beta lists hall (C607) -> sees Alpha's room, then joins via C60006.
	hallReq := protocol.NewWriter(5)
	hallReq.WriteI32(0)
	hallReq.WriteU8(1)
	if err := beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCHallDisplay, hallReq.Bytes())); err != nil {
		t.Fatal(err)
	}
	hallReplies := readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSHallDisplayList)
	hallBody := hallReplies[len(hallReplies)-1].Payload
	if roomCount := binary.LittleEndian.Uint16(hallBody[0:2]); roomCount < 1 {
		t.Fatalf("S1724 hall roomCount = %d, want >= 1", roomCount)
	}

	joinFrame, _ := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "join", "request_id": "beta-join", "code": roomCode, "camp": 2,
	})
	if err := beta.ws.Write(ctx, websocket.MessageBinary, joinFrame); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSEnterRoomOK)
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)

	// 3. Beta readies up (C602 op=2), Alpha begins selection (C602 op=24) -> both receive S1721.
	wReady := protocol.NewWriter(5)
	wReady.WriteU8(2)
	wReady.WriteU32(uint32(beta.profileID))
	if err := beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wReady.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)

	wStart := protocol.NewWriter(5)
	wStart.WriteU8(24)
	wStart.WriteU32(uint32(alpha.profileID))
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wStart.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSPrebattlePair)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSPrebattlePair)

	// 4. Beta selects alternate owned tank via C215 -> both receive S1727, Postgres primary UUID stays untouched!
	w215 := protocol.NewWriter(13)
	w215.WriteU32(roomID)
	w215.WriteU32(uint32(altTank.TankID))
	w215.WriteU32(0)
	w215.WriteU8(2)
	if err := beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleSelect, w215.Bytes())); err != nil {
		t.Fatal(err)
	}
	selAlpha := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSPrebattleSelected)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSPrebattleSelected)
	selPayload := selAlpha[len(selAlpha)-1].Payload
	if gotTank := binary.LittleEndian.Uint32(selPayload[4:8]); gotTank != uint32(altTank.TankID) {
		t.Fatalf("S1727 tankID = %d, want %d", gotTank, altTank.TankID)
	}
	betaProfAfterSelect, _ := q.GetProfileByID(ctx, beta.profileID)
	if betaProfAfterSelect.SelectedTankUuid != betaProfBefore.SelectedTankUuid {
		t.Fatalf("prebattle C215 mutated primary SelectedTankUuid: %q -> %q",
			betaProfBefore.SelectedTankUuid, betaProfAfterSelect.SelectedTankUuid)
	}

	// 5. Alpha & Beta lock (C614) -> both receive S1728 + S1705 NotifyStartGame.
	wLock := protocol.NewWriter(4)
	wLock.WriteU32(roomID)
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleLock, wLock.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSPrebattleLocked)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSPrebattleLocked)

	if err := beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleLock, wLock.Bytes())); err != nil {
		t.Fatal(err)
	}
	startA := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSStartGame)
	startB := readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSStartGame)
	sceneA := binary.LittleEndian.Uint32(startA[len(startA)-1].Payload[0:4])
	sceneB := binary.LittleEndian.Uint32(startB[len(startB)-1].Payload[0:4])
	if sceneA == 0 || sceneA != sceneB {
		t.Fatalf("S1705 scene mismatch: alpha=%d beta=%d", sceneA, sceneB)
	}

	// 6. Alpha sends C605 progress=50 -> both see S1709.
	w605 := protocol.NewWriter(16)
	w605.WriteU32(sceneA)
	w605.WriteU32(uint32(alpha.profileID))
	w605.WriteU32(15)
	w605.WriteU32(50)
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomLoadProgress, w605.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSLoadedRate)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSLoadedRate)

	// 7. Alpha sends C552 -> barrier does NOT open yet!
	w552 := protocol.NewWriter(4)
	w552.WriteU32(sceneA)
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSceneReady, w552.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSLoadedRate)
	if barrierCalls.Load() != 0 {
		t.Fatalf("barrier opened before Beta sent C552! calls=%d", barrierCalls.Load())
	}

	// 8. Beta sends C552 -> barrier opens ONCE and BOTH receive S1564 battle scene frame simultaneously!
	if err := beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSceneReady, w552.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSBattleScene)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSBattleScene)

	if barrierCalls.Load() != 1 || barrierScene.Load() != sceneA {
		t.Fatalf("unexpected barrier trigger: calls=%d scene=%d wantScene=%d", barrierCalls.Load(), barrierScene.Load(), sceneA)
	}
}

func TestTwoAccountsRankedMatchmakingPairAndELOInvariantViaWS(t *testing.T) {
	t.Parallel()
	pool, _, lobbySvc, _, srv, clk := setupRoomsTestServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	p1 := connectGateAccount(t, ctx, srv.URL, "rank_diamond", "password123")
	defer func() {
		if p1.ws != nil {
			_ = p1.ws.CloseNow()
		}
	}()
	p2 := connectGateAccount(t, ctx, srv.URL, "rank_bronze", "password123")
	defer func() { _ = p2.ws.CloseNow() }()

	// Promote p1 to 1650 (Kim Cương II -> elite_v1 PRO V3) in Postgres before queueing.
	q := sqlcdb.New(pool)
	nowUnix := clk.Now().Unix()
	seasonID := ranked.SeasonNumber(nowUnix)
	startsAt, endsAt := ranked.SeasonBounds(seasonID)
	_ = q.InsertRankSeasonIfAbsent(ctx, sqlcdb.InsertRankSeasonIfAbsentParams{
		SeasonID: seasonID, StartsAt: startsAt, EndsAt: endsAt,
	})
	_ = q.EnsureRankEntry(ctx, sqlcdb.EnsureRankEntryParams{
		SeasonID:  seasonID,
		EntryKey:  "human:" + jsonNumber(p1.profileID),
		ProfileID: p1.profileID,
		ObjectID:  10000001,
		Rating:    1650,
		UpdatedMs: nowUnix * 1000,
		Data:      []byte(`{}`),
	})
	// Refresh p1's hub ELO by re-entering or updating via RankBrief before queue:
	// Disconnect p1 gracefully and reconnect so C165 reads 1650 rating from Postgres.
	_ = p1.ws.Close(websocket.StatusNormalClosure, "refresh")
	p1.ws = nil

	// Re-login p1 via fresh WS using existing user.
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	loginBody, _ := json.Marshal(map[string]string{"username": "rank_diamond", "password": "password123"})
	resp, err := client.Post(srv.URL+"/api/login", "application/json", bytes.NewReader(loginBody))
	if err != nil {
		t.Fatal(err)
	}
	var loginOut auth.ResponseBody
	_ = json.NewDecoder(resp.Body).Decode(&loginOut)
	_ = resp.Body.Close()
	parsedURL, _ := url.Parse(srv.URL)
	cookies := jar.Cookies(parsedURL)

	authWS := dialWS(t, ctx, srv.URL, "AUTH", cookies)
	var authDec protocol.StreamDecoder
	_ = authWS.Write(ctx, websocket.MessageBinary, encodeC52("curVersion=1.0.1.8480"))
	readFramesUntil(t, ctx, authWS, &authDec, protocol.MsgSVersionOK)
	_ = authWS.Write(ctx, websocket.MessageBinary, encodeC51("rank_diamond", loginOut.LoginToken))
	authReplies := readFramesUntil(t, ctx, authWS, &authDec, protocol.MsgSServerList)
	var tok uint32
	for _, f := range authReplies {
		if f.MsgID == protocol.MsgSAuthOK {
			tok, _ = protocol.NewReader(f.Payload).ReadU32()
		}
	}
	_ = authWS.Close(websocket.StatusNormalClosure, "done")

	gateWS := dialWS(t, ctx, srv.URL, "GATE", cookies)
	defer func() { _ = gateWS.CloseNow() }()
	dec := &protocol.StreamDecoder{}
	_ = gateWS.Write(ctx, websocket.MessageBinary, encodeC52("1.0.1.8480"))
	readFramesUntil(t, ctx, gateWS, dec, protocol.MsgSVersionOK)
	_ = gateWS.Write(ctx, websocket.MessageBinary, encodeC54(tok, p1.profileID))
	readFramesUntil(t, ctx, gateWS, dec, protocol.MsgSCharPickApproved)
	_ = gateWS.Write(ctx, websocket.MessageBinary, encodeC56(p1.charUUID, p1.profileID))
	readFramesUntil(t, ctx, gateWS, dec, protocol.MsgSSettingFlags)
	_ = gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCClientReady, nil))
	readFramesUntil(t, ctx, gateWS, dec, protocol.MsgSGarageList)
	_ = gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCFinalSync, nil))
	_ = gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPing, nil))
	readFramesUntil(t, ctx, gateWS, dec, protocol.MsgSPingReply)

	// Both players send C60006 rank_queue -> immediate FIFO pair -> both receive S1721 prebattle selection!
	q1Frame, _ := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "rank_queue", "request_id": "rq-1",
	})
	q2Frame, _ := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "rank_queue", "request_id": "rq-2",
	})
	if err := gateWS.Write(ctx, websocket.MessageBinary, q1Frame); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, dec, protocol.MsgSRoomsV1Reply)

	if err := p2.ws.Write(ctx, websocket.MessageBinary, q2Frame); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, dec, protocol.MsgSPrebattlePair)
	readFramesUntil(t, ctx, p2.ws, p2.dec, protocol.MsgSPrebattlePair)

	rd, ok := lobbySvc.RoomHub().RoomFor(p1.profileID)
	if !ok || !rd.View.Ranked {
		t.Fatalf("expected ranked room for paired players: ok=%v view=%+v", ok, rd.View)
	}
	if rd.View.BotAICamps["1"] != bots.PolicyElite || rd.View.BotAICamps["2"] != bots.PolicyLegacy {
		t.Fatalf("ranked AI policy invariant violated: %+v", rd.View.BotAICamps)
	}
}

func TestRoomLeaveOnCloseButtonViaWS(t *testing.T) {
	t.Parallel()
	_, _, lobbySvc, _, srv, _ := setupRoomsTestServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	user := fmt.Sprintf("leave_test_%d", time.Now().UnixNano()%1000000)
	client := connectGateAccount(t, ctx, srv.URL, user, "pass123")
	defer client.ws.Close(websocket.StatusNormalClosure, "done")

	// 1. Create casual room via C60006.
	createFrame, err := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "create", "request_id": "create-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.ws.Write(ctx, websocket.MessageBinary, createFrame); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSEnterRoomOK)

	if _, ok := lobbySvc.RoomHub().RoomFor(client.profileID); !ok {
		t.Fatal("expected player to be in room")
	}

	// 2. Click "x" button: Flash client sends C602 op=1 with target=0xFFFFFFFF (uint.MAX_VALUE).
	wLeave := protocol.NewWriter(5)
	wLeave.WriteU8(1)
	wLeave.WriteU32(0xFFFFFFFF)
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wLeave.Bytes())); err != nil {
		t.Fatal(err)
	}

	// 3. Must receive S1701 (MsgSRoomOp op=1) and must NOT receive S1017 (MsgSReturnLobby).
	leaveReplies := readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSRoomOp)
	foundOp1 := false
	for _, fr := range leaveReplies {
		if fr.MsgID == protocol.MsgSRoomOp && len(fr.Payload) >= 9 {
			op := fr.Payload[0]
			target := binary.LittleEndian.Uint32(fr.Payload[5:9])
			if op == 1 && target == uint32(client.profileID) {
				foundOp1 = true
			}
		}
		if fr.MsgID == protocol.MsgSReturnLobby {
			t.Fatalf("unexpected S1017 MsgSReturnLobby when leaving room; client expects to remain in room game hall")
		}
	}
	if !foundOp1 {
		t.Fatalf("expected S1701 op=1 target=%d, replies=%+v", client.profileID, leaveReplies)
	}

	if _, ok := lobbySvc.RoomHub().RoomFor(client.profileID); ok {
		t.Fatal("expected player to have left the room")
	}

	// 4. Also test Solo PvE waiting room leave:
	// C600 with room_type=4 and map=201 enters solo PvE waiting room.
	wSoloPvE := protocol.NewWriter(16)
	wSoloPvE.WriteU8(4)    // roomType
	wSoloPvE.WriteU8(1)    // mode
	wSoloPvE.WriteU32(201) // mapID
	wSoloPvE.WriteU32(0)
	wSoloPvE.WritePString("PvE Room")
	wSoloPvE.WriteU32(0)
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wSoloPvE.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSEnterRoomOK)

	// Send C602 op=1 with target=0xFFFFFFFF and 5 bytes of Blowfish TCP padding (10 bytes total).
	wLeavePadded := protocol.NewWriter(10)
	wLeavePadded.WriteU8(1)
	wLeavePadded.WriteU32(0xFFFFFFFF)
	wLeavePadded.WriteBytes([]byte{0, 0, 0, 0, 0})
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wLeavePadded.Bytes())); err != nil {
		t.Fatal(err)
	}
	pveLeaveReplies := readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSRoomOp)
	foundPveOp1 := false
	for _, fr := range pveLeaveReplies {
		if fr.MsgID == protocol.MsgSRoomOp && len(fr.Payload) >= 9 {
			op := fr.Payload[0]
			target := binary.LittleEndian.Uint32(fr.Payload[5:9])
			if op == 1 && target == uint32(client.profileID) {
				foundPveOp1 = true
			}
		}
		if fr.MsgID == protocol.MsgSReturnLobby {
			t.Fatalf("unexpected S1017 MsgSReturnLobby on solo PvE room leave; client expects to remain in PvE/chapter hall")
		}
	}
	if !foundPveOp1 {
		t.Fatalf("expected S1701 op=1 on solo PvE room leave, got %+v", pveLeaveReplies)
	}

	// 5. Test C602 op=20 (kick bot or player) via C602:
	// Create custom room with bots.
	wCustom := protocol.NewWriter(16)
	wCustom.WriteU8(1) // roomType = custom
	wCustom.WriteU8(1)
	wCustom.WriteU32(19) // mapID
	wCustom.WriteU32(0)
	wCustom.WritePString("Kick Test Room")
	wCustom.WriteU32(0)
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wCustom.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSEnterRoomOK)

	rdCustom, ok := lobbySvc.RoomHub().RoomFor(client.profileID)
	if !ok {
		t.Fatal("expected player to be in custom room")
	}
	var botID int64
	for _, seat := range rdCustom.View.Seats {
		if seat.Kind == rooms.SeatBot {
			botID = seat.AccountID
			break
		}
	}
	if botID == 0 {
		t.Fatal("expected at least one bot in custom room")
	}

	// Send C602 op=20 targeting bot with 5 bytes zero padding (10 bytes total)
	wKickBot := protocol.NewWriter(10)
	wKickBot.WriteU8(20)
	wKickBot.WriteU32(uint32(botID))
	wKickBot.WriteBytes([]byte{0, 0, 0, 0, 0})
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wKickBot.Bytes())); err != nil {
		t.Fatal(err)
	}
	// Prior to fix, this caused SIGSEGV nil pointer dereference!
	// With fix, it receives S1700 room snapshot with bot removed.
	readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSEnterRoomOK)
	rdAfterKick, ok := lobbySvc.RoomHub().RoomFor(client.profileID)
	if !ok {
		t.Fatal("expected room to still exist")
	}
	for _, seat := range rdAfterKick.View.Seats {
		if seat.AccountID == botID {
			t.Fatalf("expected bot %d to be removed from room", botID)
		}
	}
}

func TestRoomLeaveAfterBattleExitS1707(t *testing.T) {
	_, _, lobbySvc, _, ts, _ := setupRoomsTestServer(t)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	user := fmt.Sprintf("exit_test_%d", time.Now().UnixNano()%1000000)
	client := connectGateAccount(t, ctx, ts.URL, user, "pass123")
	defer client.ws.Close(websocket.StatusNormalClosure, "done")

	// 1. Create a custom room.
	wCreate := protocol.NewWriter(16)
	wCreate.WriteU8(1)
	wCreate.WriteU8(1)
	wCreate.WriteU32(19)
	wCreate.WriteU32(0)
	wCreate.WritePString("Battle Exit Test Room")
	wCreate.WriteU32(0)
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wCreate.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSEnterRoomOK)

	rd, ok := lobbySvc.RoomHub().RoomFor(client.profileID)
	if !ok {
		t.Fatal("expected room to exist")
	}

	// 2. Test C613 with BE_T_BACK (2) -> must return S1707 + S1700, NOT S1017, and keep player in room.
	wC613Back := []byte{2}
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleExitAfterEnd, wC613Back)); err != nil {
		t.Fatal(err)
	}
	frames := readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSEnterRoomOK)
	var saw1707 bool
	for _, f := range frames {
		if f.MsgID == protocol.MsgSLeaveBattle {
			saw1707 = true
		}
		if f.MsgID == protocol.MsgSReturnLobby {
			t.Fatal("unexpected S1017 on C613 BE_T_BACK; player should return to waiting room, not main")
		}
	}
	if !saw1707 {
		t.Fatal("expected S1707 MsgSLeaveBattle on C613 BE_T_BACK to clear Flash's isInBattle")
	}

	// Player is still in room.
	if _, stillInRoom := lobbySvc.RoomHub().RoomFor(client.profileID); !stillInRoom {
		t.Fatal("expected player to remain in room after C613 BE_T_BACK")
	}

	// 3. Test leaving room via C602 op=1 after match -> must receive S1707 + S1702, NOT S1017.
	wLeave := protocol.NewWriter(5)
	wLeave.WriteU8(1) // Leave
	wLeave.WriteU32(uint32(client.profileID))
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wLeave.Bytes())); err != nil {
		t.Fatal(err)
	}
	leaveFrames := readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSRoomOp)
	saw1707OnLeave := false
	for _, f := range leaveFrames {
		if f.MsgID == protocol.MsgSLeaveBattle {
			saw1707OnLeave = true
		}
		if f.MsgID == protocol.MsgSReturnLobby {
			t.Fatal("unexpected S1017 on C602 op=1; client expects to return to room hall")
		}
	}
	if !saw1707OnLeave {
		t.Fatal("expected S1707 MsgSLeaveBattle on room leave to ensure Flash clears isInBattle")
	}

	// Player has left room.
	if _, inRoomAfter := lobbySvc.RoomHub().RoomFor(client.profileID); inRoomAfter {
		t.Fatal("expected player to have left room")
	}

	// 4. Test C613 with BE_T_EXIT_HALL (3) -> player wants to exit to hall, must get S1707 + S1017.
	// Create another room first.
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wCreate.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSEnterRoomOK)

	wC613Hall := []byte{3}
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleExitAfterEnd, wC613Hall)); err != nil {
		t.Fatal(err)
	}
	hallFrames := readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSReturnLobby)
	saw1707Hall := false
	for _, f := range hallFrames {
		if f.MsgID == protocol.MsgSLeaveBattle {
			saw1707Hall = true
		}
	}
	if !saw1707Hall {
		t.Fatal("expected S1707 on C613 BE_T_EXIT_HALL")
	}
	if _, inRoomAfterHall := lobbySvc.RoomHub().RoomFor(client.profileID); inRoomAfterHall {
		t.Fatal("expected player to have left room after BE_T_EXIT_HALL")
	}
	_ = rd
}

func jsonNumber(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
