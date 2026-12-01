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
	"slices"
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
	alphaJoinFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	var sawRoomAdd bool
	for _, fr := range alphaJoinFrames {
		if fr.MsgID == protocol.MsgSNotifyRoomAdd {
			if len(fr.Payload) < 5 {
				t.Fatalf("S1702 payload too short: %d", len(fr.Payload))
			}
			if gotID := int64(binary.LittleEndian.Uint32(fr.Payload[:4])); gotID != beta.profileID {
				t.Fatalf("S1702 CharBrief acctID = %d, want %d", gotID, beta.profileID)
			}
			if gotObs := fr.Payload[len(fr.Payload)-1]; gotObs != 0 {
				t.Fatalf("S1702 isObserver = %d, want 0", gotObs)
			}
			sawRoomAdd = true
		}
	}
	if !sawRoomAdd {
		t.Fatal("alpha did not receive S1702 MsgSNotifyRoomAdd before S1700 when beta joined")
	}

	// 3b. Flash RoomTool.syncRoomDelay sends C605(sceneID=0, acctID, delay=28, loaded=0) in waiting room:
	// server must broadcast S1710 (MsgSLoadedRate) with delay=28, loaded=0 and NO MsgSTip error.
	wSync := protocol.NewWriter(16)
	wSync.WriteU32(0)
	wSync.WriteU32(uint32(alpha.profileID))
	wSync.WriteU32(28)
	wSync.WriteU32(0)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomLoadProgress, wSync.Bytes()))
	syncFramesA := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSLoadedRate)
	for _, fr := range syncFramesA {
		if fr.MsgID == protocol.MsgSTip {
			t.Fatalf("unexpected MsgSTip on C605 waiting-room ping sync")
		}
	}
	s1710 := syncFramesA[len(syncFramesA)-1].Payload
	if binary.LittleEndian.Uint32(s1710[0:4]) != uint32(alpha.profileID) ||
		binary.LittleEndian.Uint32(s1710[4:8]) != 28 ||
		binary.LittleEndian.Uint32(s1710[8:12]) != 0 {
		t.Fatalf("unexpected S1710 payload for room ping sync: %x", s1710)
	}
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSLoadedRate)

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

func TestPostBattleScoreboardSuppressesS1700UntilC613Exit(t *testing.T) {
	t.Parallel()
	_, _, lobbySvc, _, srv, clk := setupRoomsTestServer(t)
	fakeClk := clk.(*clock.FakeClock)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	alpha := connectGateAccount(t, ctx, srv.URL, "post_alpha", "password123")
	defer func() { _ = alpha.ws.CloseNow() }()
	beta := connectGateAccount(t, ctx, srv.URL, "post_beta", "password123")
	defer func() { _ = beta.ws.CloseNow() }()

	// 1. Create custom room (MapID 19), Beta joins, Beta readies, Alpha starts selection, both lock & load.
	wCreate := protocol.NewWriter(16)
	wCreate.WriteU8(1)
	wCreate.WriteU8(1)
	wCreate.WriteU32(19)
	wCreate.WriteU32(0)
	wCreate.WritePString("Scoreboard Test Room")
	wCreate.WriteU32(0)
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wCreate.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)

	rd, ok := lobbySvc.RoomHub().RoomFor(alpha.profileID)
	if !ok {
		t.Fatal("expected alpha room to exist")
	}

	joinFrame, _ := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "join", "request_id": "beta-join", "code": rd.View.Code, "camp": 2,
	})
	if err := beta.ws.Write(ctx, websocket.MessageBinary, joinFrame); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSEnterRoomOK)
	alphaJoinFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	var sawRoomAdd bool
	for _, fr := range alphaJoinFrames {
		if fr.MsgID == protocol.MsgSNotifyRoomAdd {
			if len(fr.Payload) < 5 {
				t.Fatalf("S1702 payload too short: %d", len(fr.Payload))
			}
			if gotID := int64(binary.LittleEndian.Uint32(fr.Payload[:4])); gotID != beta.profileID {
				t.Fatalf("S1702 CharBrief acctID = %d, want %d", gotID, beta.profileID)
			}
			if gotObs := fr.Payload[len(fr.Payload)-1]; gotObs != 0 {
				t.Fatalf("S1702 isObserver = %d, want 0", gotObs)
			}
			sawRoomAdd = true
		}
	}
	if !sawRoomAdd {
		t.Fatal("alpha did not receive S1702 MsgSNotifyRoomAdd before S1700 when beta joined")
	}

	// 3b. Flash RoomTool.syncRoomDelay sends C605(sceneID=0, acctID, delay=28, loaded=0) in waiting room:
	// server must broadcast S1710 (MsgSLoadedRate) with delay=28, loaded=0 and NO MsgSTip error.
	wSync := protocol.NewWriter(16)
	wSync.WriteU32(0)
	wSync.WriteU32(uint32(alpha.profileID))
	wSync.WriteU32(28)
	wSync.WriteU32(0)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomLoadProgress, wSync.Bytes()))
	syncFramesA := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSLoadedRate)
	for _, fr := range syncFramesA {
		if fr.MsgID == protocol.MsgSTip {
			t.Fatalf("unexpected MsgSTip on C605 waiting-room ping sync")
		}
	}
	s1710 := syncFramesA[len(syncFramesA)-1].Payload
	if binary.LittleEndian.Uint32(s1710[0:4]) != uint32(alpha.profileID) ||
		binary.LittleEndian.Uint32(s1710[4:8]) != 28 ||
		binary.LittleEndian.Uint32(s1710[8:12]) != 0 {
		t.Fatalf("unexpected S1710 payload for room ping sync: %x", s1710)
	}
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSLoadedRate)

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

	wLock := protocol.NewWriter(4)
	wLock.WriteU32(rd.View.RoomID)
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleLock, wLock.Bytes())); err != nil {
		t.Fatal(err)
	}
	if err := beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleLock, wLock.Bytes())); err != nil {
		t.Fatal(err)
	}
	startA := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSStartGame)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSStartGame)
	sceneID := binary.LittleEndian.Uint32(startA[len(startA)-1].Payload[0:4])

	w552 := protocol.NewWriter(4)
	w552.WriteU32(sceneID)
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSceneReady, w552.Bytes())); err != nil {
		t.Fatal(err)
	}
	if err := beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSceneReady, w552.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSBattleScene)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSBattleScene)

	// 2. Advance fake clock past match duration so the shared match finishes naturally with S1708.
	fakeClk.Advance(10 * time.Minute)
	settleA := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSBattleSettlement)
	settleB := readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSBattleSettlement)

	// Flush any trailing frames via Ping/Pong and assert NO S1700, S1707, or S1017 were sent prematurely.
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPing, nil)); err != nil {
		t.Fatal(err)
	}
	if err := beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPing, nil)); err != nil {
		t.Fatal(err)
	}
	settleA = append(settleA, readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSPingReply)...)
	settleB = append(settleB, readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSPingReply)...)
	for _, fr := range settleA {
		if fr.MsgID == protocol.MsgSEnterRoomOK || fr.MsgID == protocol.MsgSLeaveBattle || fr.MsgID == protocol.MsgSReturnLobby {
			t.Fatalf("alpha received premature frame %d before C613 exit", fr.MsgID)
		}
	}
	for _, fr := range settleB {
		if fr.MsgID == protocol.MsgSEnterRoomOK || fr.MsgID == protocol.MsgSLeaveBattle || fr.MsgID == protocol.MsgSReturnLobby {
			t.Fatalf("beta received premature frame %d before C613 exit", fr.MsgID)
		}
	}

	// 3. Beta clicks "Quay lại" (C613 BE_T_BACK=2) -> Beta gets S1707 (with sceneID) + S1700, NOT S1017.
	if err := beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleExitAfterEnd, []byte{2})); err != nil {
		t.Fatal(err)
	}
	betaExitFrames := readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSEnterRoomOK)
	var betaSaw1707 bool
	for _, fr := range betaExitFrames {
		if fr.MsgID == protocol.MsgSLeaveBattle {
			if len(fr.Payload) >= 8 && binary.LittleEndian.Uint32(fr.Payload[4:8]) == sceneID {
				betaSaw1707 = true
			}
		}
		if fr.MsgID == protocol.MsgSReturnLobby {
			t.Fatal("beta received unexpected S1017 on C613 BE_T_BACK")
		}
	}
	if !betaSaw1707 {
		t.Fatalf("beta missing S1707 with sceneID=%d on C613 BE_T_BACK", sceneID)
	}

	// 4. Beta toggles Ready in waiting room -> Alpha (still viewing scoreboard) must STILL not receive S1700.
	if err := beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wReady.Bytes())); err != nil {
		t.Fatal(err)
	}
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPing, nil)); err != nil {
		t.Fatal(err)
	}
	alphaWhileViewing := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSPingReply)
	for _, fr := range alphaWhileViewing {
		if fr.MsgID == protocol.MsgSEnterRoomOK {
			t.Fatal("alpha received S1700 while still viewing post-battle scoreboard after beta readied")
		}
	}

	// 5. Alpha now clicks "Quay lại" (C613 BE_T_BACK=2) -> Alpha gets S1707 (with sceneID) + S1700, NOT S1017.
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleExitAfterEnd, []byte{2})); err != nil {
		t.Fatal(err)
	}
	alphaExitFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	var alphaSaw1707 bool
	for _, fr := range alphaExitFrames {
		if fr.MsgID == protocol.MsgSLeaveBattle {
			if len(fr.Payload) >= 8 && binary.LittleEndian.Uint32(fr.Payload[4:8]) == sceneID {
				alphaSaw1707 = true
			}
		}
		if fr.MsgID == protocol.MsgSReturnLobby {
			t.Fatal("alpha received unexpected S1017 on C613 BE_T_BACK")
		}
	}
	if !alphaSaw1707 {
		t.Fatalf("alpha missing S1707 with sceneID=%d on C613 BE_T_BACK", sceneID)
	}

	// 6. Leave casual room, then verify Ranked post-battle C613 returns S1707 + S1017 (not S1700) and detaches.
	wLeave := protocol.NewWriter(5)
	wLeave.WriteU8(1)
	wLeave.WriteU32(0xFFFFFFFF)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wLeave.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSRoomOp)
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wLeave.Bytes()))
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSRoomOp)

	q1Frame, _ := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "rank_queue", "request_id": "rq-post-1",
	})
	q2Frame, _ := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "rank_queue", "request_id": "rq-post-2",
	})
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, q1Frame); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSRoomsV1Reply)
	if err := beta.ws.Write(ctx, websocket.MessageBinary, q2Frame); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSPrebattlePair)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSPrebattlePair)

	rdRank, ok := lobbySvc.RoomHub().RoomFor(alpha.profileID)
	if !ok || !rdRank.View.Ranked {
		t.Fatal("expected ranked room")
	}
	wRankLock := protocol.NewWriter(4)
	wRankLock.WriteU32(rdRank.View.RoomID)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleLock, wRankLock.Bytes()))
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleLock, wRankLock.Bytes()))
	rankStartA := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSStartGame)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSStartGame)
	rankSceneID := binary.LittleEndian.Uint32(rankStartA[len(rankStartA)-1].Payload[0:4])

	wRank552 := protocol.NewWriter(4)
	wRank552.WriteU32(rankSceneID)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSceneReady, wRank552.Bytes()))
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSceneReady, wRank552.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSBattleScene)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSBattleScene)

	fakeClk.Advance(10 * time.Minute)
	rankSettleA := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSRankAttrUpdate)
	var rankSaw1708 bool
	for _, fr := range rankSettleA {
		if fr.MsgID == protocol.MsgSBattleSettlement {
			rankSaw1708 = true
		}
		if fr.MsgID == protocol.MsgSEnterRoomOK || fr.MsgID == protocol.MsgSLeaveBattle || fr.MsgID == protocol.MsgSReturnLobby {
			t.Fatalf("alpha received premature ranked frame %d before C613", fr.MsgID)
		}
	}
	if !rankSaw1708 {
		t.Fatal("alpha missing S1708 on ranked match finish")
	}

	if err := alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleExitAfterEnd, []byte{2})); err != nil {
		t.Fatal(err)
	}
	rankExitA := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSReturnLobby)
	var rankSaw1707 bool
	for _, fr := range rankExitA {
		if fr.MsgID == protocol.MsgSLeaveBattle {
			if len(fr.Payload) >= 8 && binary.LittleEndian.Uint32(fr.Payload[4:8]) == rankSceneID {
				rankSaw1707 = true
			}
		}
		if fr.MsgID == protocol.MsgSEnterRoomOK {
			t.Fatal("alpha received unexpected S1700 on ranked C613 exit")
		}
	}
	if !rankSaw1707 {
		t.Fatalf("alpha missing S1707 with rankSceneID=%d on ranked C613 exit", rankSceneID)
	}
	if _, stillInRoom := lobbySvc.RoomHub().RoomFor(alpha.profileID); stillInRoom {
		t.Fatal("expected alpha to be detached from ephemeral ranked room after C613 exit")
	}
}

func TestPrimaryTankInLobbyAndRejectedDuringPrebattle(t *testing.T) {
	t.Parallel()
	pool, _, _, _, srv, _ := setupRoomsTestServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client := connectGateAccount(t, ctx, srv.URL, "primary_lobby_player", "password123")
	defer func() { _ = client.ws.CloseNow() }()

	q := sqlcdb.New(pool)
	profBefore, err := q.GetProfileByID(ctx, client.profileID)
	if err != nil {
		t.Fatal(err)
	}
	garage, err := q.ListGarageTanksByProfile(ctx, client.profileID)
	if err != nil || len(garage) < 2 {
		t.Fatalf("expected starter garage to contain >=2 tanks, got %d (err=%v)", len(garage), err)
	}
	var altTank sqlcdb.GarageTank
	for _, g := range garage {
		if g.Uuid != profBefore.SelectedTankUuid && g.ContType == 0 {
			altTank = g
			break
		}
	}
	if altTank.Uuid == "" {
		t.Fatal("failed to find alternate tank in starter garage")
	}

	// 1. In lobby (not in any room): C200 MsgCPrimaryTank must succeed and send S1151 (op=8).
	w200 := protocol.NewWriter(len(altTank.Uuid) + 2)
	w200.WritePString(altTank.Uuid)
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrimaryTank, w200.Bytes())); err != nil {
		t.Fatal(err)
	}
	frames := readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSTankUpdate)
	var sawNewTankUpdate bool
	for _, fr := range frames {
		if fr.MsgID == protocol.MsgSTip {
			t.Fatalf("unexpected tip in lobby for C200: %x", fr.Payload)
		}
		if fr.MsgID == protocol.MsgSTankUpdate {
			sawNewTankUpdate = true
		}
	}
	if !sawNewTankUpdate {
		t.Fatal("expected S1151 MsgSTankUpdate after C200 in lobby")
	}
	profAfter, err := q.GetProfileByID(ctx, client.profileID)
	if err != nil {
		t.Fatal(err)
	}
	if profAfter.SelectedTankUuid != altTank.Uuid {
		t.Fatalf("SelectedTankUuid = %q, want %q", profAfter.SelectedTankUuid, altTank.Uuid)
	}

	// 2. Enter a room and start prebattle selection (PhaseSelecting): C200 must be rejected with tip.
	wCreate := protocol.NewWriter(16)
	wCreate.WriteU8(1)
	wCreate.WriteU8(1)
	wCreate.WriteU32(19)
	wCreate.WriteU32(0)
	wCreate.WritePString("Primary Test Room")
	wCreate.WriteU32(0)
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wCreate.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSEnterRoomOK)

	wStart := protocol.NewWriter(5)
	wStart.WriteU8(24)
	wStart.WriteU32(uint32(client.profileID))
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wStart.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSPrebattlePair)

	w200Pre := protocol.NewWriter(len(profBefore.SelectedTankUuid) + 2)
	w200Pre.WritePString(profBefore.SelectedTankUuid)
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrimaryTank, w200Pre.Bytes())); err != nil {
		t.Fatal(err)
	}
	tipFrames := readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSTip)
	tipPayload := tipFrames[len(tipFrames)-1].Payload
	tr := protocol.NewReader(tipPayload)
	_, _ = tr.ReadU32()
	_, _ = tr.ReadI32()
	_, _ = tr.ReadU16()
	msg, err := tr.ReadPString()
	if err != nil {
		t.Fatalf("decode tip: %v", err)
	}
	if msg != "Hãy chọn xe trong màn chọn trước trận." {
		t.Fatalf("tip message = %q, want %q", msg, "Hãy chọn xe trong màn chọn trước trận.")
	}
}

func TestFreelyRoomMapSelectPasswordCampSwitchAndZeroRewards(t *testing.T) {
	t.Parallel()
	pool, catalog, lobbySvc, _, srv, clk := setupRoomsTestServer(t)
	fakeClk := clk.(*clock.FakeClock)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Verify all 22 supported PvP maps load cleanly against the real catalog.
	for _, info := range rooms.SupportedPvPMaps() {
		if _, err := catalog.TableRow("MapTemplate_table.xml", map[string]string{"nMapId": fmt.Sprintf("%d", info.MapID)}); err != nil {
			t.Fatalf("MapTemplate missing supported PvP map %d (%s): %v", info.MapID, info.ModeKey, err)
		}
	}

	alpha := connectGateAccount(t, ctx, srv.URL, "freely_alpha", "password123")
	defer func() { _ = alpha.ws.CloseNow() }()
	beta := connectGateAccount(t, ctx, srv.URL, "freely_beta", "password123")
	defer func() { _ = beta.ws.CloseNow() }()

	// 1. Alpha creates a ROOM_FREELY (1) room with Random Map (0) and password 4321.
	wCreate := protocol.NewWriter(32)
	wCreate.WriteU8(1)    // ROOM_FREELY
	wCreate.WriteU8(0)    // MODE_RANDOM
	wCreate.WriteU32(0)   // RANDOM_MAP_ID
	wCreate.WriteU32(4321) // password
	wCreate.WritePString("Tu Do Test")
	wCreate.WriteU32(0)
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wCreate.Bytes())); err != nil {
		t.Fatal(err)
	}
	createFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	s1700 := createFrames[len(createFrames)-1].Payload
	if gotMax := s1700[8]; gotMax != 10 {
		t.Fatalf("ROOM_FREELY S1700 MaxNum = %d, want 10", gotMax)
	}
	if gotPass := binary.LittleEndian.Uint32(s1700[11:15]); gotPass != 4321 {
		t.Fatalf("ROOM_FREELY S1700 Password = %d, want 4321", gotPass)
	}
	rd, ok := lobbySvc.RoomHub().RoomFor(alpha.profileID)
	if !ok || rd.View.RoomType != 1 || rd.View.MapID != 0 {
		t.Fatalf("unexpected ROOM_FREELY state: ok=%v view=%+v", ok, rd.View)
	}

	// 2. Beta lists hall with C607 type=2 (Flash unified So Tài hall MUST see ROOM_FREELY room with respType=2), and type=1 ALSO sees it.
	hall2 := protocol.NewWriter(5)
	hall2.WriteU8(2)
	hall2.WriteI32(0)
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCHallDisplay, hall2.Bytes()))
	h2Frames := readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSHallDisplayList)
	if cnt := binary.LittleEndian.Uint16(h2Frames[len(h2Frames)-1].Payload[0:2]); cnt != 1 {
		t.Fatalf("C607(type=2) saw %d rooms, want 1", cnt)
	}

	hall1 := protocol.NewWriter(5)
	hall1.WriteU8(1)
	hall1.WriteI32(0)
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCHallDisplay, hall1.Bytes()))
	h1Frames := readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSHallDisplayList)
	if cnt := binary.LittleEndian.Uint16(h1Frames[len(h1Frames)-1].Payload[0:2]); cnt != 1 {
		t.Fatalf("C607(type=1) saw %d rooms, want 1", cnt)
	}

	// 3. Beta tries joining without password -> S1729 prompt, then joins with password 4321.
	wJoinNoPass := protocol.NewWriter(18)
	wJoinNoPass.WriteU32(rd.View.RoomID)
	wJoinNoPass.WriteU8(1)
	wJoinNoPass.WriteU8(0)
	wJoinNoPass.WriteU32(0)
	wJoinNoPass.WriteU32(0)
	wJoinNoPass.WriteU32(0)
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomJoin, wJoinNoPass.Bytes()))
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSNeedRoomPassword)

	wJoinPass := protocol.NewWriter(18)
	wJoinPass.WriteU32(rd.View.RoomID)
	wJoinPass.WriteU8(1)
	wJoinPass.WriteU8(0)
	wJoinPass.WriteU32(0)
	wJoinPass.WriteU32(4321)
	wJoinPass.WriteU32(0)
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomJoin, wJoinPass.Bytes()))
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSEnterRoomOK)
	alphaJoinFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	var sawRoomAdd bool
	for _, fr := range alphaJoinFrames {
		if fr.MsgID == protocol.MsgSNotifyRoomAdd {
			if len(fr.Payload) < 5 {
				t.Fatalf("S1702 payload too short: %d", len(fr.Payload))
			}
			if gotID := int64(binary.LittleEndian.Uint32(fr.Payload[:4])); gotID != beta.profileID {
				t.Fatalf("S1702 CharBrief acctID = %d, want %d", gotID, beta.profileID)
			}
			if gotObs := fr.Payload[len(fr.Payload)-1]; gotObs != 0 {
				t.Fatalf("S1702 isObserver = %d, want 0", gotObs)
			}
			sawRoomAdd = true
		}
	}
	if !sawRoomAdd {
		t.Fatal("alpha did not receive S1702 MsgSNotifyRoomAdd before S1700 when beta joined")
	}

	// 3b. Flash RoomTool.syncRoomDelay sends C605(sceneID=0, acctID, delay=28, loaded=0) in waiting room:
	// server must broadcast S1710 (MsgSLoadedRate) with delay=28, loaded=0 and NO MsgSTip error.
	wSync := protocol.NewWriter(16)
	wSync.WriteU32(0)
	wSync.WriteU32(uint32(alpha.profileID))
	wSync.WriteU32(28)
	wSync.WriteU32(0)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomLoadProgress, wSync.Bytes()))
	syncFramesA := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSLoadedRate)
	for _, fr := range syncFramesA {
		if fr.MsgID == protocol.MsgSTip {
			t.Fatalf("unexpected MsgSTip on C605 waiting-room ping sync")
		}
	}
	s1710 := syncFramesA[len(syncFramesA)-1].Payload
	if binary.LittleEndian.Uint32(s1710[0:4]) != uint32(alpha.profileID) ||
		binary.LittleEndian.Uint32(s1710[4:8]) != 28 ||
		binary.LittleEndian.Uint32(s1710[8:12]) != 0 {
		t.Fatalf("unexpected S1710 payload for room ping sync: %x", s1710)
	}
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSLoadedRate)

	// 4. Alpha switches camp (C602 op=4) -> bot count stays intact and Alpha moves to Camp 2!
	wCamp := protocol.NewWriter(5)
	wCamp.WriteU8(4)
	wCamp.WriteU32(0xFFFFFFFF)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wCamp.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSEnterRoomOK)

	// 5. Alpha changes map via C603 to map 14 (base_ruins), then back to 0 (Random Map).
	wMap := protocol.NewWriter(4)
	wMap.WriteU32(14)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomMap, wMap.Bytes()))
	mapFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSRoomMap)
	if gotMap := binary.LittleEndian.Uint32(mapFrames[len(mapFrames)-1].Payload[0:4]); gotMap != 14 {
		t.Fatalf("S1704 MapID = %d, want 14", gotMap)
	}
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSRoomMap)

	wMap0 := protocol.NewWriter(4)
	wMap0.WriteU32(0)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomMap, wMap0.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSRoomMap)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSRoomMap)

	// 6. Beta readies, Alpha starts -> random PvP map resolved on S1721, both lock & finish -> S1708 roomType=1 and 0 currency delta!
	q := sqlcdb.New(pool)
	alphaBefore, _ := q.GetProfileByID(ctx, alpha.profileID)
	betaBefore, _ := q.GetProfileByID(ctx, beta.profileID)

	wReady := protocol.NewWriter(5)
	wReady.WriteU8(2)
	wReady.WriteU32(uint32(beta.profileID))
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wReady.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSRoomOp)
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)

	wStart := protocol.NewWriter(5)
	wStart.WriteU8(24)
	wStart.WriteU32(0xFFFFFFFF)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wStart.Bytes()))
	pairA := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSPrebattlePair)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSPrebattlePair)
	pairPayload := pairA[len(pairA)-1].Payload
	if rolledMap := binary.LittleEndian.Uint32(pairPayload[4:8]); rolledMap == 0 {
		t.Fatal("expected random map to be resolved to non-zero PvP map ID on S1721")
	}

	wLock := protocol.NewWriter(4)
	wLock.WriteU32(rd.View.RoomID)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleLock, wLock.Bytes()))
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleLock, wLock.Bytes()))
	startA := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSStartGame)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSStartGame)
	sceneID := binary.LittleEndian.Uint32(startA[len(startA)-1].Payload[0:4])

	w552 := protocol.NewWriter(4)
	w552.WriteU32(sceneID)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSceneReady, w552.Bytes()))
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSceneReady, w552.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSBattleScene)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSBattleScene)

	fakeClk.Advance(16 * time.Minute)
	settleA := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSBattleSettlement)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSBattleSettlement)
	for _, fr := range settleA {
		if fr.MsgID == protocol.MsgSSettleAward {
			t.Fatalf("ROOM_FREELY must not emit S1104 MsgSSettleAward")
		}
	}
	s1708A := settleA[len(settleA)-1].Payload
	if rt := s1708A[12]; rt != 1 {
		t.Fatalf("S1708 roomType = %d, want 1 (ROOM_FREELY)", rt)
	}
	// Verify STAT_EXP (index 10) == 0 and m_expVec/m_tankExpVec lengths == 0 on first row.
	if statExp := binary.LittleEndian.Uint32(s1708A[21+10+10*4 : 21+10+11*4]); statExp != 0 {
		t.Fatalf("ROOM_FREELY STAT_EXP = %d, want 0", statExp)
	}
	if expVecLen := binary.LittleEndian.Uint16(s1708A[21+113 : 21+115]); expVecLen != 0 {
		t.Fatalf("ROOM_FREELY m_expVec len = %d, want 0", expVecLen)
	}

	alphaAfter, _ := q.GetProfileByID(ctx, alpha.profileID)
	betaAfter, _ := q.GetProfileByID(ctx, beta.profileID)
	if alphaAfter.Silver != alphaBefore.Silver || alphaAfter.Gold != alphaBefore.Gold || alphaAfter.Exp != alphaBefore.Exp {
		t.Fatalf("ROOM_FREELY granted reward to alpha: silver %d->%d, gold %d->%d, exp %d->%d", alphaBefore.Silver, alphaAfter.Silver, alphaBefore.Gold, alphaAfter.Gold, alphaBefore.Exp, alphaAfter.Exp)
	}
	if betaAfter.Silver != betaBefore.Silver || betaAfter.Gold != betaBefore.Gold || betaAfter.Exp != betaBefore.Exp {
		t.Fatalf("ROOM_FREELY granted reward to beta: silver %d->%d, gold %d->%d, exp %d->%d", betaBefore.Silver, betaAfter.Silver, betaBefore.Gold, betaAfter.Gold, betaBefore.Exp, betaAfter.Exp)
	}
	alphaItems, _ := q.ListInventoryItemsByProfile(ctx, alpha.profileID)
	for _, it := range alphaItems {
		if it.TemplateID == 8000005 {
			t.Fatalf("ROOM_FREELY must not grant PvP coin item 8000005")
		}
	}

	// 7. C613 BE_T_BACK returns both to the 10-slot waiting room with Random Map (0) restored.
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleExitAfterEnd, []byte{2}))
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleExitAfterEnd, []byte{2}))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSEnterRoomOK)
}

func TestPvPRandomMatchmakingSoloAndPartyRoomWithRewards(t *testing.T) {
	t.Parallel()
	pool, _, lobbySvc, _, srv, clk := setupRoomsTestServer(t)
	fakeClk := clk.(*clock.FakeClock)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	leader := connectGateAccount(t, ctx, srv.URL, "pvp_leader", "password123")
	defer func() { _ = leader.ws.CloseNow() }()
	solo := connectGateAccount(t, ctx, srv.URL, "pvp_solo", "password123")
	defer func() { _ = solo.ws.CloseNow() }()

	// 1. Both set BattleMode filter to MODE_DEAD (bit 4 = 16) via C559 -> S1521.
	wMode := protocol.NewWriter(4)
	wMode.WriteU32(1 << 4)
	_ = leader.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCSetBattleMode, wMode.Bytes()))
	_ = solo.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCSetBattleMode, wMode.Bytes()))
	mL := readFramesUntil(t, ctx, leader.ws, leader.dec, protocol.MsgSSetBattleMode)
	readFramesUntil(t, ctx, solo.ws, solo.dec, protocol.MsgSSetBattleMode)
	if got := binary.LittleEndian.Uint32(mL[len(mL)-1].Payload[0:4]); got != 16 {
		t.Fatalf("S1521 modeMask = %d, want 16", got)
	}

	// 2. Leader creates ROOM_PVP (type=2, reqMode=0) -> inherits saved C559 BattleMode (16), MaxNum=5, 0 bots, C603 map change rejected.
	wCreate := protocol.NewWriter(32)
	wCreate.WriteU8(2)  // ROOM_PVP
	wCreate.WriteU8(0)  // reqMode=0 inherits saved C559 modeMask (16)
	wCreate.WriteU32(0) // random
	wCreate.WriteU32(0)
	wCreate.WritePString("Party 5")
	wCreate.WriteU32(0)
	_ = leader.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wCreate.Bytes()))
	cFrames := readFramesUntil(t, ctx, leader.ws, leader.dec, protocol.MsgSEnterRoomOK)
	if gotMax := cFrames[len(cFrames)-1].Payload[8]; gotMax != 5 {
		t.Fatalf("ROOM_PVP S1700 MaxNum = %d, want 5", gotMax)
	}
	rdParty, ok := lobbySvc.RoomHub().RoomFor(leader.profileID)
	if !ok || rdParty.View.BotCount != 0 || rdParty.View.MaxPlayers != 5 || rdParty.View.Mode != 16 {
		t.Fatalf("unexpected ROOM_PVP party room: ok=%v view=%+v", ok, rdParty.View)
	}

	// Updating C559 inside a PartyRoom emits both S1521 and S1701(op=27 ROPT_BATTLE_MODE).
	_ = leader.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCSetBattleMode, wMode.Bytes()))
	modeFrames := readFramesUntil(t, ctx, leader.ws, leader.dec, protocol.MsgSRoomOp)
	if op := modeFrames[len(modeFrames)-1].Payload[0]; op != 27 {
		t.Fatalf("expected S1701 ROPT_BATTLE_MODE=27 on C559 in PartyRoom, got op=%d", op)
	}

	wBadMap := protocol.NewWriter(4)
	wBadMap.WriteU32(19)
	_ = leader.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomMap, wBadMap.Bytes()))
	readFramesUntil(t, ctx, leader.ws, leader.dec, protocol.MsgSTip)

	// 3. Solo tests C610([2]) -> S1719, then C611 -> S1720.
	_ = solo.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCHallListLegacy, []byte{2}))
	readFramesUntil(t, ctx, solo.ws, solo.dec, protocol.MsgSStartMatch)
	_ = solo.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleCancel, nil))
	readFramesUntil(t, ctx, solo.ws, solo.dec, protocol.MsgSStopMatch)

	// 4. Leader starts party matchmaking (C610([2])) and Solo starts hall matchmaking (C610([2])) -> immediate match on MODE_DEAD map (30 or 40)!
	_ = leader.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCHallListLegacy, []byte{2}))
	readFramesUntil(t, ctx, leader.ws, leader.dec, protocol.MsgSStartMatch)
	_ = solo.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCHallListLegacy, []byte{2}))
	pairLeader := readFramesUntil(t, ctx, leader.ws, leader.dec, protocol.MsgSPrebattlePair)
	pairSolo := readFramesUntil(t, ctx, solo.ws, solo.dec, protocol.MsgSPrebattlePair)
	rolledMap := binary.LittleEndian.Uint32(pairLeader[len(pairLeader)-1].Payload[4:8])
	if rolledMap != 30 && rolledMap != 40 {
		t.Fatalf("expected MODE_DEAD map (30 or 40) from C559 filter, got %d", rolledMap)
	}
	if binary.LittleEndian.Uint32(pairSolo[len(pairSolo)-1].Payload[0:4]) != rdParty.View.RoomID {
		t.Fatal("expected solo player to match into leader's ROOM_PVP session")
	}

	// 5. Both lock, load, and finish match -> S1708 roomType=2 + S1039 currency reward!
	q := sqlcdb.New(pool)
	leaderBefore, _ := q.GetProfileByID(ctx, leader.profileID)
	soloBefore, _ := q.GetProfileByID(ctx, solo.profileID)

	wLock := protocol.NewWriter(4)
	wLock.WriteU32(rdParty.View.RoomID)
	_ = leader.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleLock, wLock.Bytes()))
	_ = solo.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleLock, wLock.Bytes()))
	startL := readFramesUntil(t, ctx, leader.ws, leader.dec, protocol.MsgSStartGame)
	readFramesUntil(t, ctx, solo.ws, solo.dec, protocol.MsgSStartGame)
	sceneID := binary.LittleEndian.Uint32(startL[len(startL)-1].Payload[0:4])

	w552 := protocol.NewWriter(4)
	w552.WriteU32(sceneID)
	_ = leader.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSceneReady, w552.Bytes()))
	_ = solo.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSceneReady, w552.Bytes()))
	readFramesUntil(t, ctx, leader.ws, leader.dec, protocol.MsgSBattleScene)
	readFramesUntil(t, ctx, solo.ws, solo.dec, protocol.MsgSBattleScene)

	fakeClk.Advance(5 * time.Minute)
	settleL := readFramesUntil(t, ctx, leader.ws, leader.dec, protocol.MsgSInventoryList)
	settleS := readFramesUntil(t, ctx, solo.ws, solo.dec, protocol.MsgSInventoryList)
	assertPvPSettleAwards := func(name string, frames []protocol.Frame, acctID uint32) {
		t.Helper()
		var s1104Idx, s1708Idx, s1100Idx = -1, -1, -1
		var s1104Payload, s1708Payload []byte
		for i, fr := range frames {
			if fr.MsgID == protocol.MsgSSettleAward && s1104Idx == -1 {
				s1104Idx = i
				s1104Payload = fr.Payload
			}
			if fr.MsgID == protocol.MsgSBattleSettlement {
				s1708Idx = i
				s1708Payload = fr.Payload
			}
			if fr.MsgID == protocol.MsgSInventoryList {
				s1100Idx = i
			}
		}
		if s1104Idx == -1 || s1708Idx == -1 || s1104Idx > s1708Idx || s1100Idx == -1 {
			t.Fatalf("%s: expected S1104 before S1708 and S1100 sync, got s1104Idx=%d s1708Idx=%d s1100Idx=%d", name, s1104Idx, s1708Idx, s1100Idx)
		}
		if rt := s1708Payload[12]; rt != 2 {
			t.Fatalf("%s: S1708 roomType = %d, want 2 (ROOM_PVP)", name, rt)
		}
		// S1104: opType(4)=7, cash(4), gift(4), golden(4), glory(4), vecLen(2)=1, type(4)=0, entryLen(2)
		if opType := binary.LittleEndian.Uint32(s1104Payload[0:4]); opType != 7 {
			t.Fatalf("%s: S1104 opType = %d, want 7 (ST_PVP_AWARD)", name, opType)
		}
		if vecLen := binary.LittleEndian.Uint16(s1104Payload[20:22]); vecLen != 1 {
			t.Fatalf("%s: S1104 m_settleItemVec len = %d, want 1", name, vecLen)
		}
		entryLen := int(binary.LittleEndian.Uint16(s1104Payload[26:28]))
		if entryLen < 2 {
			t.Fatalf("%s: S1104 entryLen = %d, want >= 2 (8000005 + materials)", name, entryLen)
		}
		gotItems := map[uint32]int32{}
		for i := 0; i < entryLen; i++ {
			off := 28 + i*8
			tid := binary.LittleEndian.Uint32(s1104Payload[off : off+4])
			cnt := int32(binary.LittleEndian.Uint32(s1104Payload[off+4 : off+8]))
			gotItems[tid] = cnt
		}
		if gotItems[3000001] <= 0 || gotItems[3000051] <= 0 {
			t.Fatalf("%s: S1104 missing expected PvP material items: %+v", name, gotItems)
		}
		// S1708: scan rows starting at offset 21 to find acctID and verify STAT_EXP > 0 + m_bAward==1 + m_expVec/m_tankExpVec > 0.
		rowCount := int(binary.LittleEndian.Uint16(s1708Payload[19:21]))
		off := 21
		foundRow := false
		for r := 0; r < rowCount; r++ {
			rowAcct := binary.LittleEndian.Uint32(s1708Payload[off : off+4])
			statExp := int32(binary.LittleEndian.Uint32(s1708Payload[off+10+10*4 : off+10+11*4]))
			bAward := s1708Payload[off+106]
			expLen := int(binary.LittleEndian.Uint16(s1708Payload[off+113 : off+115]))
			coinOff := off + 115 + expLen*8
			coinLen := int(binary.LittleEndian.Uint16(s1708Payload[coinOff : coinOff+2]))
			tankOff := coinOff + 2 + coinLen*8
			tankLen := int(binary.LittleEndian.Uint16(s1708Payload[tankOff : tankOff+2]))
			itemOff := tankOff + 2 + tankLen*8
			itemLen := int(binary.LittleEndian.Uint16(s1708Payload[itemOff : itemOff+2]))
			if rowAcct == acctID {
				foundRow = true
				if statExp <= 0 || bAward != 1 || expLen != 1 {
					t.Fatalf("%s: S1708 row missing EXP awards: statExp=%d bAward=%d expLen=%d tankLen=%d", name, statExp, bAward, expLen, tankLen)
				}
			}
			off = itemOff + 2 + itemLen*8 + 5
		}
		if !foundRow {
			t.Fatalf("%s: S1708 missing row for acct %d", name, acctID)
		}
	}
	assertPvPSettleAwards("leader", settleL, uint32(leader.profileID))
	assertPvPSettleAwards("solo", settleS, uint32(solo.profileID))

	readFramesUntil(t, ctx, leader.ws, leader.dec, protocol.MsgSCurrencyUpdate)
	readFramesUntil(t, ctx, solo.ws, solo.dec, protocol.MsgSCurrencyUpdate)

	leaderAfter, _ := q.GetProfileByID(ctx, leader.profileID)
	soloAfter, _ := q.GetProfileByID(ctx, solo.profileID)
	if leaderAfter.Silver <= leaderBefore.Silver {
		t.Fatalf("expected ROOM_PVP silver reward for leader: %d -> %d", leaderBefore.Silver, leaderAfter.Silver)
	}
	if soloAfter.Silver <= soloBefore.Silver {
		t.Fatalf("expected ROOM_PVP silver reward for solo: %d -> %d", soloBefore.Silver, soloAfter.Silver)
	}
	if leaderAfter.Exp <= leaderBefore.Exp && leaderAfter.Level <= leaderBefore.Level {
		t.Fatalf("expected ROOM_PVP char EXP reward for leader: lvl %d/%d -> %d/%d", leaderBefore.Level, leaderBefore.Exp, leaderAfter.Level, leaderAfter.Exp)
	}
	if soloAfter.Exp <= soloBefore.Exp && soloAfter.Level <= soloBefore.Level {
		t.Fatalf("expected ROOM_PVP char EXP reward for solo: lvl %d/%d -> %d/%d", soloBefore.Level, soloBefore.Exp, soloAfter.Level, soloAfter.Exp)
	}
	leaderItems, _ := q.ListInventoryItemsByProfile(ctx, leader.profileID)
	hasMaterial := false
	for _, it := range leaderItems {
		if (it.TemplateID == 3000001 || it.TemplateID == 3000051) && it.Count > 0 {
			hasMaterial = true
		}
	}
	if !hasMaterial {
		t.Fatalf("expected ROOM_PVP material items persisted for leader, got %+v", leaderItems)
	}

	// 6. C613 BE_T_PAIR (1 = "Đấu tiếp"): leader returns to 5-slot party room AND re-queues, solo returns to lobby AND re-queues -> rematch!
	_ = leader.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleExitAfterEnd, []byte{1}))
	_ = solo.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleExitAfterEnd, []byte{1}))
	lExit := readFramesUntil(t, ctx, leader.ws, leader.dec, protocol.MsgSEnterRoomOK)
	if gotMax := lExit[len(lExit)-1].Payload[8]; gotMax != 5 {
		t.Fatalf("party room post-match S1700 MaxNum = %d, want 5", gotMax)
	}
	readFramesUntil(t, ctx, leader.ws, leader.dec, protocol.MsgSStartMatch)
	readFramesUntil(t, ctx, solo.ws, solo.dec, protocol.MsgSStartMatch)
	readFramesUntil(t, ctx, leader.ws, leader.dec, protocol.MsgSPrebattlePair)
	readFramesUntil(t, ctx, solo.ws, solo.dec, protocol.MsgSPrebattlePair)

	// Cancel selection cleanly via C611 and test Ranked C610([9]) S1719 uses PPP_T_LADDER=4.
	_ = solo.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleCancel, nil))
	readFramesUntil(t, ctx, solo.ws, solo.dec, protocol.MsgSReturnLobby)

	_ = solo.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCHallListLegacy, []byte{9}))
	rankMatchFrames := readFramesUntil(t, ctx, solo.ws, solo.dec, protocol.MsgSStartMatch)
	if poolType := rankMatchFrames[len(rankMatchFrames)-1].Payload[4]; poolType != protocol.PoolTypeLadder {
		t.Fatalf("Ranked C610([9]) S1719 poolType = %d, want %d (PPP_T_LADDER)", poolType, protocol.PoolTypeLadder)
	}
	_ = solo.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleCancel, nil))
	readFramesUntil(t, ctx, solo.ws, solo.dec, protocol.MsgSStopMatch)
}

func jsonNumber(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestHallPlayerListAndRoomInviteViaFlash(t *testing.T) {
	pool, _, lobbySvc, _, srv, _ := setupRoomsTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	alpha := connectGateAccount(t, ctx, srv.URL, "flashinv1", "password123")
	defer func() { _ = alpha.ws.CloseNow() }()
	beta := connectGateAccount(t, ctx, srv.URL, "flashinv2", "password123")
	defer func() { _ = beta.ws.CloseNow() }()
	q := sqlcdb.New(pool)
	alphaProf, _ := q.GetProfileByID(ctx, alpha.profileID)
	betaProf, _ := q.GetProfileByID(ctx, beta.profileID)

	// 1. Alpha creates a custom room via C600.
	wCreate := protocol.NewWriter(32)
	wCreate.WriteU8(1) // ROOM_FREELY
	wCreate.WriteU8(0)
	wCreate.WriteU32(19)
	wCreate.WriteU32(0)
	wCreate.WritePString("Invite Room")
	wCreate.WriteU32(0)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wCreate.Bytes()))
	createFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	roomID := binary.LittleEndian.Uint32(createFrames[len(createFrames)-1].Payload[0:4])

	// 2. Alpha queries C604 (PLT_ROOMINVITE=4, site=0) -> S1703 must list idle Beta.
	wList := protocol.NewWriter(5)
	wList.WriteU8(4)
	wList.WriteI32(0)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPlayerList, wList.Bytes()))
	listFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSNotifyPlayerList)
	s1703 := listFrames[len(listFrames)-1].Payload
	if listType := s1703[0]; listType != 4 {
		t.Fatalf("S1703 listType = %d, want 4", listType)
	}
	if count := binary.LittleEndian.Uint16(s1703[2:4]); count < 1 {
		t.Fatalf("S1703 player count = %d, want >= 1", count)
	}
	if gotAcct := int64(binary.LittleEndian.Uint32(s1703[4:8])); gotAcct != beta.profileID {
		t.Fatalf("S1703 first player acctID = %d, want %d", gotAcct, beta.profileID)
	}

	// 3. Alpha sends C717 invite to beta's name -> Beta receives S1715.
	wInv := protocol.NewWriter(16)
	wInv.WritePString(betaProf.Name)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomInvite, wInv.Bytes()))
	invFrames := readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSNotifyRoomInvite)
	invReader := protocol.NewReader(invFrames[len(invFrames)-1].Payload)
	inviterName, _ := invReader.ReadString(128, false)
	invRoomID, _ := invReader.ReadU32()
	if inviterName != alphaProf.Name || invRoomID != roomID {
		t.Fatalf("S1715 got inviter=%q roomID=%d, want %q / %d", inviterName, invRoomID, alphaProf.Name, roomID)
	}

	// 4. Beta rejects via C609 -> Alpha receives MsgSTip.
	wRej := protocol.NewWriter(4)
	wRej.WriteU32(uint32(alpha.profileID))
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRejectRoomInvite, wRej.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSTip)

	// 5. Beta accepts next invite by joining via C601 -> Alpha receives S1702 + S1700.
	wJoin := protocol.NewWriter(18)
	wJoin.WriteU32(roomID)
	wJoin.WriteU8(1)
	wJoin.WriteU8(0)
	wJoin.WriteU32(0)
	wJoin.WriteU32(0)
	wJoin.WriteU32(0)
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomJoin, wJoin.Bytes()))
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSEnterRoomOK)
	alphaFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	sawAdd := false
	for _, fr := range alphaFrames {
		if fr.MsgID == protocol.MsgSNotifyRoomAdd {
			sawAdd = true
		}
	}
	if !sawAdd {
		t.Fatal("expected S1702 MsgSNotifyRoomAdd on alpha when beta joined")
	}
	_ = lobbySvc
}

func TestRoomObserverSwitchAndSpectate(t *testing.T) {
	pool, _, _, _, srv, _ := setupRoomsTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	alpha := connectGateAccount(t, ctx, srv.URL, "obs_alpha", "password123")
	defer func() { _ = alpha.ws.CloseNow() }()
	beta := connectGateAccount(t, ctx, srv.URL, "obs_beta", "password123")
	defer func() { _ = beta.ws.CloseNow() }()
	gamma := connectGateAccount(t, ctx, srv.URL, "obs_gamma", "password123")
	defer func() { _ = gamma.ws.CloseNow() }()

	// 1. Alpha creates ROOM_FREELY room, Beta joins as player.
	wCreate := protocol.NewWriter(32)
	wCreate.WriteU8(1)
	wCreate.WriteU8(0)
	wCreate.WriteU32(19)
	wCreate.WriteU32(0)
	wCreate.WritePString("Observer Room")
	wCreate.WriteU32(0)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wCreate.Bytes()))
	createFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	roomID := binary.LittleEndian.Uint32(createFrames[len(createFrames)-1].Payload[0:4])
	if obNum := createFrames[len(createFrames)-1].Payload[10]; obNum != 5 {
		t.Fatalf("S1700 ObNum = %d, want 5", obNum)
	}

	wJoin := protocol.NewWriter(18)
	wJoin.WriteU32(roomID)
	wJoin.WriteU8(1)
	wJoin.WriteU8(0)
	wJoin.WriteU32(0)
	wJoin.WriteU32(0)
	wJoin.WriteU32(0)
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomJoin, wJoin.Bytes()))
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSEnterRoomOK)
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)

	// 2. Gamma joins directly as observer via C615 -> Alpha receives S1702 with isObserver=1, Gamma receives S1700.
	wLook := protocol.NewWriter(9)
	wLook.WriteU32(roomID)
	wLook.WriteU8(1)
	wLook.WriteU32(0)
	_ = gamma.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCLookRoom, wLook.Bytes()))
	readFramesUntil(t, ctx, gamma.ws, gamma.dec, protocol.MsgSEnterRoomOK)
	alphaObsFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	sawObsAdd := false
	for _, fr := range alphaObsFrames {
		if fr.MsgID == protocol.MsgSNotifyRoomAdd && len(fr.Payload) > 0 && fr.Payload[len(fr.Payload)-1] == 1 {
			sawObsAdd = true
		}
	}
	if !sawObsAdd {
		t.Fatal("expected alpha to receive S1702 with isObserver=1 when gamma joined as observer")
	}

	// 3. Gamma switches to normal player (C602 op=10) -> Alpha receives S1701 op=10, then Gamma switches back to observer (op=9).
	wToNormal := protocol.NewWriter(5)
	wToNormal.WriteU8(10)
	wToNormal.WriteU32(0xFFFFFFFF)
	_ = gamma.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wToNormal.Bytes()))
	opNormalFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSRoomOp)
	if op := opNormalFrames[len(opNormalFrames)-1].Payload[0]; op != 10 {
		t.Fatalf("expected S1701 op=10, got %d", op)
	}
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)

	wToOb := protocol.NewWriter(5)
	wToOb.WriteU8(9)
	wToOb.WriteU32(0xFFFFFFFF)
	_ = gamma.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wToOb.Bytes()))
	opObFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSRoomOp)
	if op := opObFrames[len(opObFrames)-1].Payload[0]; op != 9 {
		t.Fatalf("expected S1701 op=9, got %d", op)
	}
	_ = pool
}

func seedOpenGuildTeamForTest(t *testing.T, ctx context.Context, pool *pgxpool.Pool, clk clock.Clock, guildName, teamName string, memberIDs []int64, teamLevel int32, open bool) int64 {
	t.Helper()
	q := sqlcdb.New(pool)
	nowSec := clk.Now().Unix()
	day := clk.Now().Format("2006-01-02")
	g, err := q.CreateGuild(ctx, sqlcdb.CreateGuildParams{
		Name:            guildName,
		LeaderProfileID: memberIDs[0],
		ViceProfileID:   0,
		CreatedAtSec:    nowSec,
		Level:           1,
		Coin:            1000,
		Settings:        0,
		MinLevel:        0,
		MinLadder:       0,
		Notice:          "",
		Recruit:         "",
		Channel:         "",
		ResearchJson:    []byte("{}"),
	})
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	team, err := q.CreateGuildTeam(ctx, sqlcdb.CreateGuildTeamParams{
		GuildID:         g.ID,
		Name:            teamName,
		LeaderProfileID: memberIDs[0],
		CreatedAtSec:    nowSec,
		Level:           teamLevel,
		Coin:            10000,
		Glory:           0,
		Merit:           0,
	})
	if err != nil {
		t.Fatalf("CreateGuildTeam: %v", err)
	}
	if open {
		if err := q.UpdateGuildTeamPvEFlag(ctx, sqlcdb.UpdateGuildTeamPvEFlagParams{
			ID:         team.ID,
			Coin:       team.Coin,
			ExtFlag:    1,
			PveFlagDay: day,
		}); err != nil {
			t.Fatalf("UpdateGuildTeamPvEFlag: %v", err)
		}
	}
	for _, pid := range memberIDs {
		if err := q.UpsertGuildMember(ctx, sqlcdb.UpsertGuildMemberParams{
			ProfileID:        pid,
			GuildID:          g.ID,
			TeamID:           team.ID,
			JoinedAtSec:      nowSec,
			TransferredAtSec: 0,
			Merit:            0,
			AllMerit:         0,
		}); err != nil {
			t.Fatalf("UpsertGuildMember(%d): %v", pid, err)
		}
	}
	return team.ID
}

func TestTeamPvERoomCreateJoinAndSharedBattle(t *testing.T) {
	pool, _, _, _, srv, clk := setupRoomsTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	alpha := connectGateAccount(t, ctx, srv.URL, "tpve_alpha", "password123")
	defer func() { _ = alpha.ws.CloseNow() }()
	beta := connectGateAccount(t, ctx, srv.URL, "tpve_beta", "password123")
	defer func() { _ = beta.ws.CloseNow() }()
	gamma := connectGateAccount(t, ctx, srv.URL, "tpve_gamma", "password123")
	defer func() { _ = gamma.ws.CloseNow() }()
	delta := connectGateAccount(t, ctx, srv.URL, "tpve_delta", "password123")
	defer func() { _ = delta.ws.CloseNow() }()
	outsider := connectGateAccount(t, ctx, srv.URL, "tpve_out", "password123")
	defer func() { _ = outsider.ws.CloseNow() }()

	// 0. Player without open team PvE cannot create ROOM_TEAM_PVE.
	wCreateFail := protocol.NewWriter(32)
	wCreateFail.WriteU8(3)
	wCreateFail.WriteU8(1)
	wCreateFail.WriteU32(13101)
	wCreateFail.WriteU32(0)
	wCreateFail.WritePString("Denied")
	wCreateFail.WriteU32(0)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wCreateFail.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSTip)

	// Seed guild + team with ext_flag=1 for alpha..delta, and a separate closed team for outsider.
	seedOpenGuildTeamForTest(t, ctx, pool, clk, "TPveG1", "TPveT1", []int64{alpha.profileID, beta.profileID, gamma.profileID, delta.profileID}, 1, true)
	seedOpenGuildTeamForTest(t, ctx, pool, clk, "TPveG2", "TPveT2", []int64{outsider.profileID}, 1, true)

	// 1. Alpha creates a ROOM_TEAM_PVE (type=3) room on CITY_HERO map 13101 via C600.
	wCreate := protocol.NewWriter(32)
	wCreate.WriteU8(3) // ROOM_TEAM_PVE
	wCreate.WriteU8(1)
	wCreate.WriteU32(13101)
	wCreate.WriteU32(0)
	wCreate.WritePString("Coop PvE")
	wCreate.WriteU32(0)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wCreate.Bytes()))
	createFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	s1700 := createFrames[len(createFrames)-1].Payload
	roomID := binary.LittleEndian.Uint32(s1700[0:4])
	if maxNum := s1700[8]; maxNum != 5 {
		t.Fatalf("ROOM_TEAM_PVE S1700 MaxNum = %d, want 5", maxNum)
	}

	// 2a. Outsider from another team sees 0 rooms in C607(type=3) and cannot join roomID via C601.
	wHallOut := protocol.NewWriter(5)
	wHallOut.WriteU8(3)
	wHallOut.WriteI32(0)
	_ = outsider.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCHallDisplay, wHallOut.Bytes()))
	hallOut := readFramesUntil(t, ctx, outsider.ws, outsider.dec, protocol.MsgSHallDisplayList)
	if cnt := binary.LittleEndian.Uint16(hallOut[len(hallOut)-1].Payload[0:2]); cnt != 0 {
		t.Fatalf("outsider C607(type=3) room count = %d, want 0", cnt)
	}
	wJoinOut := protocol.NewWriter(18)
	wJoinOut.WriteU32(roomID)
	wJoinOut.WriteU8(3)
	wJoinOut.WriteU8(0)
	wJoinOut.WriteU32(0)
	wJoinOut.WriteU32(0)
	wJoinOut.WriteU32(0)
	_ = outsider.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomJoin, wJoinOut.Bytes()))
	readFramesUntil(t, ctx, outsider.ws, outsider.dec, protocol.MsgSTip)

	// 2b. Beta (same team) lists C607(type=3) -> sees Alpha's room, joins via C601.
	wHall := protocol.NewWriter(5)
	wHall.WriteU8(3)
	wHall.WriteI32(0)
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCHallDisplay, wHall.Bytes()))
	hallFrames := readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSHallDisplayList)
	if cnt := binary.LittleEndian.Uint16(hallFrames[len(hallFrames)-1].Payload[0:2]); cnt != 1 {
		t.Fatalf("C607(type=3) room count = %d, want 1", cnt)
	}

	joinMember := func(member wsGateClient) {
		wJoin := protocol.NewWriter(18)
		wJoin.WriteU32(roomID)
		wJoin.WriteU8(3)
		wJoin.WriteU8(0)
		wJoin.WriteU32(0)
		wJoin.WriteU32(0)
		wJoin.WriteU32(0)
		_ = member.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomJoin, wJoin.Bytes()))
		readFramesUntil(t, ctx, member.ws, member.dec, protocol.MsgSEnterRoomOK)
		readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	}
	readyMember := func(member wsGateClient) {
		wReady := protocol.NewWriter(5)
		wReady.WriteU8(2)
		wReady.WriteU32(uint32(member.profileID))
		_ = member.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wReady.Bytes()))
		readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSRoomOp)
		readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	}

	joinMember(beta)
	readyMember(beta)

	// 3a. Starting with only 2 players (< 4) is rejected.
	wStart := protocol.NewWriter(5)
	wStart.WriteU8(24)
	wStart.WriteU32(0xFFFFFFFF)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wStart.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSTip)

	// 3b. Gamma and Delta join, then Beta/Gamma/Delta ready up (joining resets ready flags) -> 4 players start -> all receive S1721.
	joinMember(gamma)
	joinMember(delta)
	readyMember(beta)
	readyMember(gamma)
	readyMember(delta)

	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wStart.Bytes()))
	for _, c := range []wsGateClient{alpha, beta, gamma, delta} {
		readFramesUntil(t, ctx, c.ws, c.dec, protocol.MsgSPrebattlePair)
	}

	// 4. All 4 lock -> S1704 carries canonical map 303 (not 13101) -> C552 -> MsgSBattleEnter!
	wLock := protocol.NewWriter(4)
	wLock.WriteU32(roomID)
	for _, c := range []wsGateClient{alpha, beta, gamma, delta} {
		_ = c.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleLock, wLock.Bytes()))
	}
	startA := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSStartGame)
	for _, c := range []wsGateClient{beta, gamma, delta} {
		readFramesUntil(t, ctx, c.ws, c.dec, protocol.MsgSStartGame)
	}
	s1704 := startA[len(startA)-1].Payload
	sceneID := binary.LittleEndian.Uint32(s1704[0:4])
	startMapID := binary.LittleEndian.Uint32(s1704[4:8])
	if startMapID != 303 {
		t.Fatalf("ROOM_TEAM_PVE S1704 mapID = %d, want canonical 303", startMapID)
	}

	w552 := protocol.NewWriter(4)
	w552.WriteU32(sceneID)
	for _, c := range []wsGateClient{alpha, beta, gamma, delta} {
		_ = c.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSceneReady, w552.Bytes()))
	}
	for _, c := range []wsGateClient{alpha, beta, gamma, delta} {
		readFramesUntil(t, ctx, c.ws, c.dec, protocol.MsgSBattleEnter)
	}
}

func decodeNotifyPlayerListIDs(t *testing.T, payload []byte) (listType, pageNum uint8, acctIDs []uint32) {
	t.Helper()
	r := protocol.NewReader(payload)
	var err error
	listType, err = r.ReadU8()
	if err != nil {
		t.Fatalf("read listType: %v", err)
	}
	pageNum, err = r.ReadU8()
	if err != nil {
		t.Fatalf("read pageNum: %v", err)
	}
	cnt, err := r.ReadU16()
	if err != nil {
		t.Fatalf("read count: %v", err)
	}
	acctIDs = make([]uint32, 0, cnt)
	for i := uint16(0); i < cnt; i++ {
		acctID, err := r.ReadU32()
		if err != nil {
			t.Fatalf("read brief[%d].acctID: %v", i, err)
		}
		if _, err := r.ReadString(256, false); err != nil { // charUUID
			t.Fatalf("read brief[%d].charUUID: %v", i, err)
		}
		if _, err := r.ReadString(256, false); err != nil { // name
			t.Fatalf("read brief[%d].name: %v", i, err)
		}
		for j := 0; j < 33; j++ {
			if _, err := r.ReadU8(); err != nil {
				t.Fatalf("skip brief[%d]: %v", i, err)
			}
		}
		if _, err := r.ReadString(256, true); err != nil { // teamName
			t.Fatalf("read brief[%d].teamName: %v", i, err)
		}
		acctIDs = append(acctIDs, acctID)
	}
	return listType, pageNum, acctIDs
}

func TestLivePlayerListHallRoomFriendAndGuildTabs(t *testing.T) {
	pool, _, lobbySvc, _, srv, _ := setupRoomsTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	alpha := connectGateAccount(t, ctx, srv.URL, "lpl_alpha", "password123")
	defer func() { _ = alpha.ws.CloseNow() }()
	beta := connectGateAccount(t, ctx, srv.URL, "lpl_beta", "password123")
	defer func() { _ = beta.ws.CloseNow() }()
	gamma := connectGateAccount(t, ctx, srv.URL, "lpl_gamma", "password123")
	defer func() { _ = gamma.ws.CloseNow() }()

	q := sqlcdb.New(pool)
	nowSec := time.Now().Unix()
	if err := q.InsertFriendshipPair(ctx, sqlcdb.InsertFriendshipPairParams{
		ProfileID:       alpha.profileID,
		FriendProfileID: beta.profileID,
		CreatedAtSec:    nowSec,
	}); err != nil {
		t.Fatalf("InsertFriendshipPair: %v", err)
	}
	guild, err := q.CreateGuild(ctx, sqlcdb.CreateGuildParams{
		Name:            "LPLGuild",
		Level:           1,
		LeaderProfileID: alpha.profileID,
		CreatedAtSec:    nowSec,
		ResearchJson:    []byte("{}"),
	})
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	team, err := q.CreateGuildTeam(ctx, sqlcdb.CreateGuildTeamParams{
		GuildID:         guild.ID,
		Name:            "Team1",
		LeaderProfileID: alpha.profileID,
		CreatedAtSec:    nowSec,
		Level:           1,
	})
	if err != nil {
		t.Fatalf("CreateGuildTeam: %v", err)
	}
	for _, pid := range []int64{alpha.profileID, beta.profileID} {
		if err := q.UpsertGuildMember(ctx, sqlcdb.UpsertGuildMemberParams{
			ProfileID:   pid,
			GuildID:     guild.ID,
			TeamID:      team.ID,
			JoinedAtSec: nowSec,
		}); err != nil {
			t.Fatalf("UpsertGuildMember(%d): %v", pid, err)
		}
	}

	// 1. Alpha enters Hall (C607) -> receives S1724 AND initial S1703(PLT_HALL=1) with beta & gamma.
	wHall := protocol.NewWriter(5)
	wHall.WriteU8(1)
	wHall.WriteI32(0)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCHallDisplay, wHall.Bytes()))
	hallFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSNotifyPlayerList)
	var s1703Payload []byte
	for _, fr := range hallFrames {
		if fr.MsgID == protocol.MsgSNotifyPlayerList {
			s1703Payload = fr.Payload
		}
	}
	lt, _, ids := decodeNotifyPlayerListIDs(t, s1703Payload)
	if lt != 1 || !slices.Contains(ids, uint32(beta.profileID)) || !slices.Contains(ids, uint32(gamma.profileID)) {
		t.Fatalf("C607 initial S1703 got listType=%d ids=%v, want type=1 with beta(%d) and gamma(%d)", lt, ids, beta.profileID, gamma.profileID)
	}

	// 2. Beta creates a room -> Alpha receives S1713 DelPlayerList for beta.
	wCreate := protocol.NewWriter(32)
	wCreate.WriteU8(1)
	wCreate.WriteU8(0)
	wCreate.WriteU32(19)
	wCreate.WriteU32(0)
	wCreate.WritePString("Beta Room")
	wCreate.WriteU32(0)
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wCreate.Bytes()))
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSEnterRoomOK)
	delFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSDelPlayerList)
	delID := binary.LittleEndian.Uint32(delFrames[len(delFrames)-1].Payload[:4])
	if delID != uint32(beta.profileID) {
		t.Fatalf("S1713 DelPlayerList acctID = %d, want %d", delID, beta.profileID)
	}

	// 3. Alpha queries BẠN tab (C604 type=2) -> sees beta even though beta is in a room!
	wFriend := protocol.NewWriter(5)
	wFriend.WriteU8(2)
	wFriend.WriteI32(0)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPlayerList, wFriend.Bytes()))
	friendFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSNotifyPlayerList)
	lt, _, ids = decodeNotifyPlayerListIDs(t, friendFrames[len(friendFrames)-1].Payload)
	if lt != 2 || len(ids) != 1 || ids[0] != uint32(beta.profileID) {
		t.Fatalf("C604(type=2) got listType=%d ids=%v, want type=2 [%d]", lt, ids, beta.profileID)
	}

	// 4. Alpha queries GUILD tab (C604 type=3) -> self at index 0 + beta (in room) at index 1!
	wGuild := protocol.NewWriter(5)
	wGuild.WriteU8(3)
	wGuild.WriteI32(0)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPlayerList, wGuild.Bytes()))
	guildFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSNotifyPlayerList)
	lt, _, ids = decodeNotifyPlayerListIDs(t, guildFrames[len(guildFrames)-1].Payload)
	if lt != 3 || len(ids) != 2 || ids[0] != uint32(alpha.profileID) || ids[1] != uint32(beta.profileID) {
		t.Fatalf("C604(type=3) got listType=%d ids=%v, want type=3 [%d %d]", lt, ids, alpha.profileID, beta.profileID)
	}

	// 5. Beta leaves room -> Alpha receives S1712 AddPlayerList for beta.
	wLeave := protocol.NewWriter(5)
	wLeave.WriteU8(1)
	wLeave.WriteU32(uint32(beta.profileID))
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wLeave.Bytes()))
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSRoomOp)
	addFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSAddPlayerList)
	addID := binary.LittleEndian.Uint32(addFrames[len(addFrames)-1].Payload[:4])
	if addID != uint32(beta.profileID) {
		t.Fatalf("S1712 AddPlayerList acctID = %d, want %d", addID, beta.profileID)
	}

	// 6. Alpha quits Hall (C608), creates room (C600), and queries C604 with listType=0 (RoomPlayerListProxy)
	// -> receives S1703 with listType=4 (PLT_ROOMINVITE), without re-enabling hallWatchers.
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCOutHall, nil))
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wCreate.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)

	wZero := protocol.NewWriter(5)
	wZero.WriteU8(0)
	wZero.WriteI32(0)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPlayerList, wZero.Bytes()))
	roomInvFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSNotifyPlayerList)
	lt, _, ids = decodeNotifyPlayerListIDs(t, roomInvFrames[len(roomInvFrames)-1].Payload)
	if lt != 4 || !slices.Contains(ids, uint32(beta.profileID)) || !slices.Contains(ids, uint32(gamma.profileID)) {
		t.Fatalf("C604(type=0) got listType=%d ids=%v, want type=4 with beta and gamma", lt, ids)
	}

	// Verify alpha is not a hallWatcher after C604(type=0): when gamma creates a room, alpha gets no S1713 before SPingReply.
	_ = lobbySvc
	_ = gamma.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomCreate, wCreate.Bytes()))
	readFramesUntil(t, ctx, gamma.ws, gamma.dec, protocol.MsgSEnterRoomOK)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPing, nil))
	alphaPingFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSPingReply)
	for _, fr := range alphaPingFrames {
		if fr.MsgID == protocol.MsgSDelPlayerList {
			t.Fatal("expected alpha in room not to receive S1713 hall delta")
		}
	}
}
