package lobby_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/app/battle"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/protocol"
)

func reconnectExistingGate(t *testing.T, ctx context.Context, srvURL, username, password string, expectedPID int64, charUUID string) wsGateClient {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	resp, err := client.Post(srvURL+"/api/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /api/login (%s): %v", username, err)
	}
	var out auth.ResponseBody
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	parsedURL, _ := url.Parse(srvURL)
	cookies := jar.Cookies(parsedURL)

	authWS := dialWS(t, ctx, srvURL, "AUTH", cookies)
	var authDec protocol.StreamDecoder
	_ = authWS.Write(ctx, websocket.MessageBinary, encodeC52("curVersion=1.0.1.8480"))
	readFramesUntil(t, ctx, authWS, &authDec, protocol.MsgSVersionOK)
	_ = authWS.Write(ctx, websocket.MessageBinary, encodeC51(username, out.LoginToken))
	authReplies := readFramesUntil(t, ctx, authWS, &authDec, protocol.MsgSServerList)
	var tok uint32
	for _, f := range authReplies {
		if f.MsgID == protocol.MsgSAuthOK {
			tok, _ = protocol.NewReader(f.Payload).ReadU32()
		}
	}
	_ = authWS.Close(websocket.StatusNormalClosure, "done")

	gateWS := dialWS(t, ctx, srvURL, "GATE", cookies)
	dec := &protocol.StreamDecoder{}
	_ = gateWS.Write(ctx, websocket.MessageBinary, encodeC52("1.0.1.8480"))
	readFramesUntil(t, ctx, gateWS, dec, protocol.MsgSVersionOK)
	_ = gateWS.Write(ctx, websocket.MessageBinary, encodeC54(tok, expectedPID))
	readFramesUntil(t, ctx, gateWS, dec, protocol.MsgSCharPickApproved)
	_ = gateWS.Write(ctx, websocket.MessageBinary, encodeC56(charUUID, expectedPID))
	readFramesUntil(t, ctx, gateWS, dec, protocol.MsgSSettingFlags)
	_ = gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCClientReady, nil))
	readFramesUntil(t, ctx, gateWS, dec, protocol.MsgSGarageList)
	_ = gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCFinalSync, nil))

	return wsGateClient{profileID: expectedPID, charUUID: charUUID, ws: gateWS, dec: dec}
}

func TestTwoAccountsWSReconnectUnder120s(t *testing.T) {
	t.Parallel()
	_, _, lobbySvc, _, srv, clk := setupRoomsTestServer(t)
	fakeClk := clk.(*clock.FakeClock)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	alpha := connectGateAccount(t, ctx, srv.URL, "rec_alpha", "password123")
	defer func() { _ = alpha.ws.CloseNow() }()
	beta := connectGateAccount(t, ctx, srv.URL, "rec_beta", "password123")

	// Start a shared casual room -> prebattle -> lock -> loading barrier -> live shared Arena.
	createFrame, _ := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "create", "request_id": "rec-c1",
	})
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, createFrame)
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)
	rd, _ := lobbySvc.RoomHub().RoomFor(alpha.profileID)
	roomID := rd.View.RoomID

	joinFrame, _ := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "join", "request_id": "rec-j1", "code": rd.View.Code, "camp": 2,
	})
	_ = beta.ws.Write(ctx, websocket.MessageBinary, joinFrame)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSEnterRoomOK)
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)

	wReady := protocol.NewWriter(5)
	wReady.WriteU8(2)
	wReady.WriteU32(uint32(beta.profileID))
	_ = beta.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wReady.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)

	wStart := protocol.NewWriter(5)
	wStart.WriteU8(24)
	wStart.WriteU32(uint32(alpha.profileID))
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wStart.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSPrebattlePair)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSPrebattlePair)

	wLock := protocol.NewWriter(4)
	wLock.WriteU32(roomID)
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

	// Beta disconnects mid-battle -> wait for server cleanup -> advance 60s (< 120s).
	_ = beta.ws.Close(websocket.StatusNormalClosure, "drop")
	deadline := time.Now().Add(2 * time.Second)
	for {
		if rdNow, ok := lobbySvc.RoomHub().RoomFor(beta.profileID); ok {
			stillConn := false
			for _, m := range rdNow.Members {
				if m.ProfileID == beta.profileID {
					stillConn = m.Connected
				}
			}
			if !stillConn {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for Beta WS cleanup/disconnect")
		}
		time.Sleep(10 * time.Millisecond)
	}
	fakeClk.Advance(60 * time.Second)

	// Beta reconnects cleanly on a brand new WS -> receives S1705 (enterType=1) + S1586 + S1550 + S1551 + S1561!
	beta2 := reconnectExistingGate(t, ctx, srv.URL, "rec_beta", "password123", beta.profileID, beta.charUUID)
	defer func() { _ = beta2.ws.CloseNow() }()
	frames := readFramesUntil(t, ctx, beta2.ws, beta2.dec, protocol.MsgSBattleScoreboard)
	var sawStart1, saw1586, saw1550, saw1551 bool
	for _, fr := range frames {
		switch fr.MsgID {
		case protocol.MsgSStartGame:
			gotScene := binary.LittleEndian.Uint32(fr.Payload[0:4])
			enterType := fr.Payload[len(fr.Payload)-1]
			if gotScene == sceneID && enterType == 1 {
				sawStart1 = true
			}
		case protocol.MsgSBattleEnter:
			saw1586 = true
		case protocol.MsgSBattleSelfData:
			saw1550 = true
		case protocol.MsgSBattleOtherList:
			saw1551 = true
		}
	}
	if !sawStart1 || !saw1586 || !saw1550 || !saw1551 {
		t.Fatalf("incomplete reconnect snapshot: start(enter=1)=%v 1586=%v 1550=%v 1551=%v",
			sawStart1, saw1586, saw1550, saw1551)
	}

	// Verify Beta can submit live battle movement input on the resumed Arena!
	moveFrame := protocol.EncodeFrame(protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
		X: 250, Y: 250, Direction: 1, SceneID: sceneID,
	}))
	if err := beta2.ws.Write(ctx, websocket.MessageBinary, moveFrame); err != nil {
		t.Fatalf("send C501 after reconnect: %v", err)
	}
}

func TestTwoAccountsWSRankedDisconnectOver120sForfeitsAndSettles(t *testing.T) {
	t.Parallel()
	pool, _, lobbySvc, _, srv, clk := setupRoomsTestServer(t)
	fakeClk := clk.(*clock.FakeClock)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	alpha := connectGateAccount(t, ctx, srv.URL, "rk_forfeit_alpha", "password123")
	defer func() { _ = alpha.ws.CloseNow() }()
	beta := connectGateAccount(t, ctx, srv.URL, "rk_forfeit_beta", "password123")

	q1, _ := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "rank_queue", "request_id": "rfq-1",
	})
	q2, _ := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "rank_queue", "request_id": "rfq-2",
	})
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, q1)
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSRoomsV1Reply)
	_ = beta.ws.Write(ctx, websocket.MessageBinary, q2)

	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSPrebattlePair)
	readFramesUntil(t, ctx, beta.ws, beta.dec, protocol.MsgSPrebattlePair)

	rd, ok := lobbySvc.RoomHub().RoomFor(alpha.profileID)
	if !ok {
		t.Fatal("missing ranked room")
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

	// Beta drops -> wait for server unregister cleanup -> advance >120s -> sweep forfeits Beta!
	_ = beta.ws.Close(websocket.StatusNormalClosure, "drop")
	deadline := time.Now().Add(2 * time.Second)
	for {
		if rdNow, ok := lobbySvc.RoomHub().RoomFor(beta.profileID); ok {
			stillConn := false
			for _, m := range rdNow.Members {
				if m.ProfileID == beta.profileID {
					stillConn = m.Connected
				}
			}
			if !stillConn {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for Beta WS disconnect cleanup")
		}
		time.Sleep(10 * time.Millisecond)
	}

	fakeClk.Advance(121 * time.Second)
	lobbySvc.SweepRooms(ctx)

	// Alpha MUST receive S1708 settlement + S85 rank update on their live WS, and Postgres updated atomically!
	settleFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSRankAttrUpdate)
	var saw1708 bool
	for _, fr := range settleFrames {
		if fr.MsgID == protocol.MsgSBattleSettlement {
			saw1708 = true
		}
	}
	if !saw1708 {
		t.Fatal("Alpha did not receive S1708 settlement after Beta >120s ranked forfeit")
	}
	briefA, err := battle.GetRankBrief(ctx, pool, alpha.profileID, clk.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	briefB, err := battle.GetRankBrief(ctx, pool, beta.profileID, clk.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	if briefA.Rating != 1150 || briefA.Wins != 1 || briefB.Rating != 1000 || briefB.Losses != 1 {
		t.Fatalf("unexpected Postgres ratings after >120s forfeit: A=%+v B=%+v", briefA, briefB)
	}
}
