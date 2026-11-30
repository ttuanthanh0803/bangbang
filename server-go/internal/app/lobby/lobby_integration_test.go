package lobby_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/app/lobby"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
	"github.com/bangbang/server-go/internal/transport/httpserver"
	"github.com/bangbang/server-go/internal/transport/wsbridge"
)

func loadRealCatalog(t *testing.T) *gamedata.Catalog {
	t.Helper()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load failed: %v", err)
	}
	return cat
}

func dialWS(t *testing.T, ctx context.Context, srvURL, role string, cookies []*http.Cookie) *websocket.Conn {
	t.Helper()
	host := strings.TrimPrefix(srvURL, "http://")
	hdr := http.Header{"Origin": []string{"http://" + host}}
	for _, c := range cookies {
		hdr.Add("Cookie", c.Name+"="+c.Value)
	}
	conn, _, err := websocket.Dial(ctx, "ws://"+host+"/html5/ws?role="+role, &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		t.Fatalf("dialWS(%s) failed: %v", role, err)
	}
	conn.SetReadLimit(protocol.MaxStreamBuffer)
	// Expect initial 0x0000 Sixcube handshake.
	typ, hs, err := conn.Read(ctx)
	if err != nil || typ != websocket.MessageBinary || !bytes.Equal(hs, protocol.HandshakeBytes) {
		t.Fatalf("expected 0x0000 handshake on %s, got (%v, %x, %v)", role, typ, hs, err)
	}
	return conn
}

func readFramesUntil(t *testing.T, ctx context.Context, conn *websocket.Conn, dec *protocol.StreamDecoder, wantMsgID uint16) []protocol.Frame {
	t.Helper()
	var collected []protocol.Frame
	for {
		_, chunk, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read while waiting for msg %d: %v (collected=%d)", wantMsgID, err, len(collected))
		}
		frames, err := dec.Feed(chunk)
		if err != nil {
			t.Fatalf("decode stream while waiting for msg %d: %v", wantMsgID, err)
		}
		collected = append(collected, frames...)
		for _, f := range frames {
			if f.MsgID == wantMsgID {
				return collected
			}
		}
	}
}

func encodeC52(versionStr string) []byte {
	w := protocol.NewWriter(32)
	w.WriteU32(0)
	w.WriteU32(0)
	w.WriteU32(0)
	w.WritePString(versionStr)
	return protocol.EncodeFrame(protocol.MsgCVersionCheck, w.Bytes())
}

func encodeC51(username, token string) []byte {
	w := protocol.NewWriter(64)
	w.WriteU8(0)
	w.WritePString(username)
	w.WritePString(token)
	for i := 0; i < 6; i++ {
		w.WritePString("")
	}
	w.WriteU32(1)
	return protocol.EncodeFrame(protocol.MsgCLogin, w.Bytes())
}

func encodeC54(gameToken uint32, profileID int64) []byte {
	w := protocol.NewWriter(8)
	w.WriteU32(gameToken)
	w.WriteU32(uint32(profileID))
	return protocol.EncodeFrame(protocol.MsgCBind, w.Bytes())
}

func encodeC56(charUUID string, profileID int64) []byte {
	w := protocol.NewWriter(64)
	w.WritePString(charUUID)
	w.WritePString("")
	w.WriteU32(uint32(profileID))
	w.WritePString("")
	w.WriteI16(1)
	return protocol.EncodeFrame(protocol.MsgCEnterWorld, w.Bytes())
}

func TestFullLobbyE2ERegisterLoginAuthGateChatAdminBuffAndLogoutPush(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	catalog := loadRealCatalog(t)
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFake(now)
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

	testAdminKey := strings.Repeat("a", 64)
	mux := httpserver.NewMux(httpserver.Options{
		Pool:            pool,
		Catalog:         catalog,
		AuthSvc:         authSvc,
		WSHandler:       wsHandler,
		Clock:           clk,
		WWWDir:          filepath.Join("..", "..", "..", "..", "www"),
		LaunchID:        "e2e-test",
		EnableAdminBuff: true,
		AdminKey:        testAdminKey,
	})
	srv := httptest.NewServer(mux)
	defer func() {
		wsHandler.CloseAll()
		srv.Close()
	}()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}

	// 1. Register new public account -> starter profile + ledger created atomically.
	regBody, _ := json.Marshal(map[string]string{"username": "new_hero", "password": "password123"})
	regResp, err := client.Post(srv.URL+"/api/register", "application/json", bytes.NewReader(regBody))
	if err != nil {
		t.Fatalf("POST /api/register failed: %v", err)
	}
	var regOut auth.ResponseBody
	if err := json.NewDecoder(regResp.Body).Decode(&regOut); err != nil {
		t.Fatal(err)
	}
	_ = regResp.Body.Close()
	if !regOut.Success || regOut.Username != "new_hero" {
		t.Fatalf("unexpected register response: %+v", regOut)
	}

	// 2. Refresh /api/session to obtain 5-min loginToken.
	sessResp, err := client.Post(srv.URL+"/api/session", "application/json", bytes.NewReader([]byte("{}")))
	if err != nil {
		t.Fatalf("POST /api/session failed: %v", err)
	}
	var sessOut auth.ResponseBody
	if err := json.NewDecoder(sessResp.Body).Decode(&sessOut); err != nil {
		t.Fatal(err)
	}
	_ = sessResp.Body.Close()
	if !sessOut.Success || sessOut.LoginToken == "" {
		t.Fatalf("unexpected session response: %+v", sessOut)
	}

	parsedURL, _ := url.Parse(srv.URL)
	cookies := jar.Cookies(parsedURL)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 3. AUTH WS: C52 -> S903 -> C51 -> S903 + S901 + S906.
	authWS := dialWS(t, ctx, srv.URL, "AUTH", cookies)
	var authDec protocol.StreamDecoder
	if err := authWS.Write(ctx, websocket.MessageBinary, encodeC52("curVersion=1.0.1.8480")); err != nil {
		t.Fatal(err)
	}
	frames := readFramesUntil(t, ctx, authWS, &authDec, protocol.MsgSVersionOK)
	if len(frames) == 0 {
		t.Fatal("missing S903 after AUTH C52")
	}

	if err := authWS.Write(ctx, websocket.MessageBinary, encodeC51("new_hero", sessOut.LoginToken)); err != nil {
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
			flag, _ := r.ReadU32()
			pid32, _ := r.ReadU32()
			profileID = int64(pid32)
			if flag != 1 {
				t.Fatalf("S901 flag = %d, want 1", flag)
			}
		}
	}
	if gameToken == 0 || profileID < 30000800 {
		t.Fatalf("invalid S901 values: gameToken=%d profileID=%d", gameToken, profileID)
	}
	_ = authWS.Close(websocket.StatusNormalClosure, "done")

	// 4. GATE WS: C52 -> S903 -> C54 -> S1008 -> C56 -> C72 -> C165 -> C61 -> C79/C88.
	gateWS := dialWS(t, ctx, srv.URL, "GATE", cookies)
	var gateDec protocol.StreamDecoder
	if err := gateWS.Write(ctx, websocket.MessageBinary, encodeC52("1.0.1.8480")); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, &gateDec, protocol.MsgSVersionOK)

	if err := gateWS.Write(ctx, websocket.MessageBinary, encodeC54(gameToken, profileID)); err != nil {
		t.Fatal(err)
	}
	pickFrames := readFramesUntil(t, ctx, gateWS, &gateDec, protocol.MsgSCharPickApproved)
	rUUID := protocol.NewReader(pickFrames[len(pickFrames)-1].Payload)
	charUUID, err := rUUID.ReadPString()
	if err != nil || charUUID != fmt.Sprintf("multiplayer-char-%d", profileID) {
		t.Fatalf("S1008 charUUID = %q (err=%v)", charUUID, err)
	}

	if err := gateWS.Write(ctx, websocket.MessageBinary, encodeC56(charUUID, profileID)); err != nil {
		t.Fatal(err)
	}
	c56Frames := readFramesUntil(t, ctx, gateWS, &gateDec, protocol.MsgSSettingFlags)
	var saw1005, saw1016, saw1047 bool
	for _, f := range c56Frames {
		if f.MsgID == protocol.MsgSPingReply || f.MsgID == protocol.MsgSLegacyProgress {
			t.Fatalf("C56 batch must skip 1003 and 1303, saw %d", f.MsgID)
		}
		switch f.MsgID {
		case protocol.MsgSEnterToken:
			saw1005 = true
			if gotPID := binary.LittleEndian.Uint32(f.Payload[0:4]); int64(gotPID) != profileID {
				t.Fatalf("S1005 profileID = %d, want %d", gotPID, profileID)
			}
			if gotTok := binary.LittleEndian.Uint32(f.Payload[4:8]); gotTok != gameToken {
				t.Fatalf("S1005 gameToken = %d, want %d", gotTok, gameToken)
			}
		case protocol.MsgSCharacterData:
			saw1016 = true
			if gotLevel := f.Payload[5]; gotLevel != 1 {
				t.Fatalf("S1016 level = %d, want 1", gotLevel)
			}
			if gotAvatar := binary.LittleEndian.Uint32(f.Payload[52:56]); gotAvatar != 2801001 {
				t.Fatalf("S1016 avatar = %d, want 2801001", gotAvatar)
			}
			rd := protocol.NewReader(f.Payload[126:])
			pName, _ := rd.ReadPString()
			pUUID, _ := rd.ReadPString()
			gold, _ := rd.ReadI32()
			silver, _ := rd.ReadI32()
			if pName != "new_hero" || pUUID != charUUID || gold != 1000 || silver != 5000 {
				t.Fatalf("S1016 patched values mismatch: name=%q uuid=%q gold=%d silver=%d", pName, pUUID, gold, silver)
			}
		case protocol.MsgSCharOptions:
			saw1047 = true
			rd := protocol.NewReader(f.Payload)
			optsJSON, _ := rd.ReadPString()
			if !strings.Contains(optsJSON, `[10,1,2,4]`) {
				t.Fatalf("S1047 default quick-cast mismatch: %q", optsJSON)
			}
		}
	}
	if !saw1005 || !saw1016 || !saw1047 {
		t.Fatalf("missing C56 frames: 1005=%v 1016=%v 1047=%v", saw1005, saw1016, saw1047)
	}

	// C72 -> verify 1023, 1100 (incl. container 4 & 7), and 1150 (3 starter tanks with selected flag).
	if err := gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCClientReady, nil)); err != nil {
		t.Fatal(err)
	}
	c72Frames := readFramesUntil(t, ctx, gateWS, &gateDec, protocol.MsgSGarageList)
	var saw1023, sawCont4Ash, sawCont7, saw1150 bool
	for _, f := range c72Frames {
		switch f.MsgID {
		case protocol.MsgSAvatarUpdate:
			saw1023 = binary.LittleEndian.Uint32(f.Payload) == 2801001
		case protocol.MsgSInventoryList:
			cont, items, _, err := protocol.ParseInventoryList(f.Payload)
			if err != nil {
				t.Fatalf("ParseInventoryList failed: %v", err)
			}
			if cont == 4 && len(items) == 1 && items[0].TemplateID == 2801001 {
				sawCont4Ash = true
			}
			if cont == 7 {
				sawCont7 = true
			}
		case protocol.MsgSGarageList:
			saw1150 = true
			tanks, _, err := protocol.ParseGaragePayload(f.Payload)
			if err != nil {
				t.Fatalf("ParseGaragePayload failed: %v", err)
			}
			if len(tanks) != 4 {
				t.Fatalf("starter tank count = %d, want 4", len(tanks))
			}
			selectedCount := 0
			for _, tk := range tanks {
				if tk.ExtFlag&2 != 0 {
					selectedCount++
					if tk.TankID != 10000001 {
						t.Fatalf("unexpected selected tank %d", tk.TankID)
					}
				}
			}
			if selectedCount != 1 {
				t.Fatalf("selectedCount = %d, want 1", selectedCount)
			}
		}
	}
	if !saw1023 || !sawCont4Ash || !sawCont7 || !saw1150 {
		t.Fatalf("missing C72 assertions: 1023=%v cont4=%v cont7=%v 1150=%v", saw1023, sawCont4Ash, sawCont7, saw1150)
	}

	// C165 -> final lobby sync confirm.
	if err := gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCFinalSync, nil)); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, &gateDec, protocol.MsgSInventoryList)

	// C61 -> S1003 clock ping.
	if err := gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPing, nil)); err != nil {
		t.Fatal(err)
	}
	pingFrames := readFramesUntil(t, ctx, gateWS, &gateDec, protocol.MsgSPingReply)
	pingMS := binary.LittleEndian.Uint64(pingFrames[len(pingFrames)-1].Payload[0:8])
	if int64(pingMS) != now.UnixMilli() {
		t.Fatalf("S1003 utc_ms = %d, want %d", pingMS, now.UnixMilli())
	}

	// Save C79 & C88 player settings and verify DB persistence.
	w79 := protocol.NewWriter(4)
	w79.WriteU32(42)
	if err := gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCSaveSettingFlags, w79.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, &gateDec, protocol.MsgSSettingFlags)

	w88 := protocol.NewWriter(64)
	w88.WritePString(`{"skillSlot":[1,2,10,4],"keyBoardSet":[65,68]}`)
	if err := gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCSaveCharOptions, w88.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, &gateDec, protocol.MsgSCharOptions)

	// Reconnect GATE with a new session token and verify saved C79/C88 settings come back in C56 batch.
	_ = gateWS.Close(websocket.StatusNormalClosure, "reconnect")
	gateWS = dialWS(t, ctx, srv.URL, "GATE", cookies)
	gateDec = protocol.StreamDecoder{}
	if err := gateWS.Write(ctx, websocket.MessageBinary, encodeC52("1.0.1.8480")); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, &gateDec, protocol.MsgSVersionOK)
	if err := gateWS.Write(ctx, websocket.MessageBinary, encodeC54(gameToken, profileID)); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, &gateDec, protocol.MsgSCharPickApproved)
	if err := gateWS.Write(ctx, websocket.MessageBinary, encodeC56(charUUID, profileID)); err != nil {
		t.Fatal(err)
	}
	reFrames := readFramesUntil(t, ctx, gateWS, &gateDec, protocol.MsgSSettingFlags)
	var re1036, re1047 bool
	for _, f := range reFrames {
		if f.MsgID == protocol.MsgSSettingFlags && len(f.Payload) == 4 && binary.LittleEndian.Uint32(f.Payload) == 42 {
			re1036 = true
		}
		if f.MsgID == protocol.MsgSCharOptions {
			rd := protocol.NewReader(f.Payload)
			if s, err := rd.ReadPString(); err == nil && s == `{"skillSlot":[1,2,10,4],"keyBoardSet":[65,68]}` {
				re1047 = true
			}
		}
	}
	if !re1036 || !re1047 {
		t.Fatalf("settings did not persist across reconnect: 1036=%v 1047=%v", re1036, re1047)
	}

	// 5. CHAT WS: C54 -> S3500 -> C60.
	chatWS := dialWS(t, ctx, srv.URL, "CHAT", cookies)
	var chatDec protocol.StreamDecoder
	if err := chatWS.Write(ctx, websocket.MessageBinary, encodeC54(gameToken, profileID)); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, chatWS, &chatDec, protocol.MsgSChatConnected)
	if err := chatWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCChatHeartbeat, make([]byte, 8))); err != nil {
		t.Fatal(err)
	}

	// 6. Verify HTTP routes: /observechar.php, /capi/onGameStart.php, /goodsshopquery.php, loopback /api/admin/buff-91.
	obsResp, err := client.Get(srv.URL + "/observechar.php?charoid=" + strconv.FormatInt(profileID, 10))
	if err != nil {
		t.Fatal(err)
	}
	var obsBody struct {
		State     int    `json:"state"`
		CharName  string `json:"char_name"`
		CharLevel int    `json:"char_level"`
		CharTank  []any  `json:"char_tank"`
	}
	if err := json.NewDecoder(obsResp.Body).Decode(&obsBody); err != nil {
		t.Fatal(err)
	}
	_ = obsResp.Body.Close()
	if obsBody.State != 1 || obsBody.CharName != "new_hero" || obsBody.CharLevel != 1 || len(obsBody.CharTank) != 4 {
		t.Fatalf("unexpected observechar payload: %+v", obsBody)
	}

	gsResp, err := client.Get(srv.URL + "/capi/onGameStart.php")
	if err != nil || gsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /capi/onGameStart.php failed: %v", err)
	}
	_ = gsResp.Body.Close()

	buffBody, _ := json.Marshal(map[string]any{"profile_id": profileID})
	buffReq, err := http.NewRequest(http.MethodPost, srv.URL+"/api/admin/buff-91", bytes.NewReader(buffBody))
	if err != nil {
		t.Fatal(err)
	}
	buffReq.Header.Set("Content-Type", "application/json")
	buffReq.Header.Set("X-Admin-Key", testAdminKey)
	buffResp, err := client.Do(buffReq)
	if err != nil {
		t.Fatal(err)
	}
	var buffOut struct {
		Success bool `json:"success"`
		Tanks   int  `json:"tanks"`
	}
	if err := json.NewDecoder(buffResp.Body).Decode(&buffOut); err != nil {
		t.Fatal(err)
	}
	_ = buffResp.Body.Close()
	if !buffOut.Success || buffOut.Tanks < 80 {
		t.Fatalf("unexpected buff-91 output: %+v", buffOut)
	}

	// 7. POST /api/logout immediately push-disconnects both active GATE and CHAT WebSockets.
	outResp, err := client.Post(srv.URL+"/api/logout", "application/json", bytes.NewReader([]byte("{}")))
	if err != nil {
		t.Fatal(err)
	}
	_ = outResp.Body.Close()

	if _, _, err := gateWS.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("expected GATE immediate close 1008 on logout, got %v (status=%d)", err, websocket.CloseStatus(err))
	}
	for {
		if _, _, err = chatWS.Read(ctx); err != nil {
			break
		}
	}
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("expected CHAT immediate close 1008 on logout, got %v (status=%d)", err, websocket.CloseStatus(err))
	}
}

func encodeEconomyV1Frame(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	body := make([]byte, 2+len(raw))
	binary.LittleEndian.PutUint16(body[:2], uint16(len(raw)))
	copy(body[2:], raw)
	return protocol.EncodeFrame(economy.MsgCEconomyV1Request, body)
}

func decodeEconomyV1Reply(t *testing.T, frames []protocol.Frame) map[string]any {
	t.Helper()
	for i := len(frames) - 1; i >= 0; i-- {
		if frames[i].MsgID == economy.MsgSEconomyV1Reply {
			body := frames[i].Payload
			if len(body) < 2 {
				t.Fatalf("truncated S60005")
			}
			var out map[string]any
			if err := json.Unmarshal(body[2:], &out); err != nil {
				t.Fatalf("unmarshal S60005: %v", err)
			}
			return out
		}
	}
	t.Fatalf("missing S60005 in %d frames", len(frames))
	return nil
}

func TestEconomyV1C60004AndLobbyGuardsE2EOverWebSocket(t *testing.T) {
	t.Parallel()
	pool, _, lobbySvc, _, srv, _ := setupRoomsTestServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	alpha := connectGateAccount(t, ctx, srv.URL, "econ_ws_alpha", "password123")
	defer func() { _ = alpha.ws.CloseNow() }()

	q := sqlcdb.New(pool)
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: alpha.profileID, Container: 3, Uuid: "ws-mat-1", TemplateID: 4050041, Count: 4, SlotNo: 0,
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: alpha.profileID, Container: 3, Uuid: "ws-chip-1", TemplateID: 3700002, Count: 2, SlotNo: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: alpha.profileID, Container: 5, Uuid: "ws-pet-1", TemplateID: 4100000, Count: 1, Level: 1, Exp: 0, SlotNo: 0,
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertBoosterProfile(ctx, sqlcdb.UpsertBoosterProfileParams{
		ProfileID: alpha.profileID, StarterReceived: true, ActiveUuid: "ws-pet-1",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. C60004 preview + apply sell over live WebSocket.
	sellIntent := map[string]any{
		"kind": "sell",
		"items": []map[string]any{{
			"container": 3, "uuid": "ws-mat-1", "template_id": 4050041, "count": 4, "slot_no": 0, "quantity": 4,
		}},
	}
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, encodeEconomyV1Frame(t, map[string]any{
		"v": 1, "request_id": "ws-p1", "operation_id": "ws-sell-1", "action": "preview", "intent": sellIntent,
	})); err != nil {
		t.Fatal(err)
	}
	prevFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, economy.MsgSEconomyV1Reply)
	prevRep := decodeEconomyV1Reply(t, prevFrames)
	if prevRep["ok"] != true {
		t.Fatalf("WS C60004 preview failed: %+v", prevRep)
	}

	if err := alpha.ws.Write(ctx, websocket.MessageBinary, encodeEconomyV1Frame(t, map[string]any{
		"v": 1, "request_id": "ws-a1", "operation_id": "ws-sell-1", "action": "apply", "intent": sellIntent, "proof": prevRep["proof"],
	})); err != nil {
		t.Fatal(err)
	}
	appFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, economy.MsgSEconomyV1Reply)
	appRep := decodeEconomyV1Reply(t, appFrames)
	if appRep["ok"] != true || appRep["status"] != "committed" {
		t.Fatalf("WS C60004 apply failed: %+v", appRep)
	}

	// 2. C558 solo PvE record query returns exact Python S1516 bytes.
	w558 := protocol.NewWriter(4)
	w558.WriteU32(304)
	if err := alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(558, w558.Bytes())); err != nil {
		t.Fatal(err)
	}
	recFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, 1516)
	const wantS1516Hex = "300100000000000000000000000001"
	if got := hex.EncodeToString(recFrames[len(recFrames)-1].Payload); got != wantS1516Hex {
		t.Fatalf("S1516 hex mismatch: got %s, want %s", got, wantS1516Hex)
	}

	// 3. Create waiting room -> C60004 feed IS allowed in waiting room (matching economy_actions.py) and updates room BoosterAttack.
	createFrame, _ := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "create", "request_id": "ew-c1",
	})
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, createFrame)
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSEnterRoomOK)

	feedIntent := map[string]any{
		"kind": "feed",
		"helper": map[string]any{
			"container": 5, "uuid": "ws-pet-1", "template_id": 4100000, "count": 1, "slot_no": 0,
		},
		"chips": []map[string]any{{
			"container": 3, "uuid": "ws-chip-1", "template_id": 3700002, "count": 2, "slot_no": 1,
		}},
		"level": 1,
		"exp":   0,
	}
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, encodeEconomyV1Frame(t, map[string]any{
		"v": 1, "request_id": "ws-fp1", "operation_id": "ws-feed-1", "action": "preview", "intent": feedIntent,
	}))
	feedPrev := decodeEconomyV1Reply(t, readFramesUntil(t, ctx, alpha.ws, alpha.dec, economy.MsgSEconomyV1Reply))
	if feedPrev["ok"] != true {
		t.Fatalf("waiting-room C60004 feed preview failed: %+v", feedPrev)
	}
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, encodeEconomyV1Frame(t, map[string]any{
		"v": 1, "request_id": "ws-fa1", "operation_id": "ws-feed-1", "action": "apply", "intent": feedIntent, "proof": feedPrev["proof"],
	}))
	feedApp := decodeEconomyV1Reply(t, readFramesUntil(t, ctx, alpha.ws, alpha.dec, economy.MsgSEconomyV1Reply))
	if feedApp["ok"] != true || feedApp["status"] != "committed" {
		t.Fatalf("waiting-room C60004 feed apply failed: %+v", feedApp)
	}
	rd, _ := lobbySvc.RoomHub().RoomFor(alpha.profileID)
	if len(rd.Members) == 0 || rd.Members[0].Profile.BoosterAttack <= 0 {
		t.Fatalf("expected waiting-room BoosterAttack updated after feed, got %+v", rd.Members)
	}

	// 4. Begin selection -> C60004 must be rejected with economy_phase, and C207 blocked once locked (C614).
	wStart := protocol.NewWriter(5)
	wStart.WriteU8(24)
	wStart.WriteU32(uint32(alpha.profileID))
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRoomOp, wStart.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSPrebattlePair)

	_ = alpha.ws.Write(ctx, websocket.MessageBinary, encodeEconomyV1Frame(t, map[string]any{
		"v": 1, "request_id": "ws-ph1", "operation_id": "ws-phase-1", "action": "preview", "intent": sellIntent,
	}))
	phaseRep := decodeEconomyV1Reply(t, readFramesUntil(t, ctx, alpha.ws, alpha.dec, economy.MsgSEconomyV1Reply))
	if phaseRep["ok"] != false || phaseRep["error"].(map[string]any)["code"] != "economy_phase" {
		t.Fatalf("expected economy_phase during PhaseSelecting, got %+v", phaseRep)
	}

	wLock := protocol.NewWriter(4)
	wLock.WriteU32(rd.View.RoomID)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPrebattleLock, wLock.Bytes()))
	readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSStartGame)

	// Send C207 after locked/loading -> must receive S1501 tip rejecting tank swap.
	w207 := protocol.NewWriter(32)
	w207.WritePString(fmt.Sprintf("char-%d-tank-10000001", alpha.profileID))
	w207.WritePString("")
	w207.WriteU8(0)
	_ = alpha.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCTankSkin, w207.Bytes()))
	tipFrames := readFramesUntil(t, ctx, alpha.ws, alpha.dec, protocol.MsgSTip)
	if len(tipFrames) == 0 {
		t.Fatal("expected S1501 tip rejecting C207 after selection lock")
	}
}

func TestCharactersAndSettingsOracleParity(t *testing.T) {
	t.Parallel()
	pool, _, _, _, srv, _ := setupRoomsTestServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client := connectGateAccount(t, ctx, srv.URL, "char_settings_u1", "password123")
	defer func() { _ = client.ws.CloseNow() }()

	// Verify starter Ash 2801001 in closet (container 4) + starter tanks.
	closetItems, err := sqlcdb.New(pool).ListInventoryItemsByProfileAndContainer(ctx, sqlcdb.ListInventoryItemsByProfileAndContainerParams{
		ProfileID: client.profileID,
		Container: 4,
	})
	if err != nil || len(closetItems) == 0 || closetItems[0].TemplateID != 2801001 || closetItems[0].ExtFlag != 32 {
		t.Fatalf("expected starter Ash 2801001 equipped in closet, got %+v err=%v", closetItems, err)
	}

	// 1. C79 -> S1036 exact Python struct.pack('<I', 0x105) = 05010000
	c79Hex, _ := hex.DecodeString("05010000")
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCSaveSettingFlags, c79Hex)); err != nil {
		t.Fatalf("send C79: %v", err)
	}
	s1036 := readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSSettingFlags)
	if !bytes.Equal(s1036[len(s1036)-1].Payload, c79Hex) {
		t.Fatalf("S1036 payload mismatch: got %x want %x", s1036[len(s1036)-1].Payload, c79Hex)
	}

	// 2. C88 -> S1047 exact Python bytes & validation (accept default, reject null skillSlot).
	wantC88Bytes, _ := hex.DecodeString("29007b22736b696c6c536c6f74223a5b31302c312c322c345d2c226b6579426f617264536574223a5b5d7d")
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCSaveCharOptions, wantC88Bytes)); err != nil {
		t.Fatalf("send C88: %v", err)
	}
	s1047 := readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSCharOptions)
	if !bytes.Equal(s1047[len(s1047)-1].Payload, wantC88Bytes) {
		t.Fatalf("S1047 payload mismatch: got %x want %x", s1047[len(s1047)-1].Payload, wantC88Bytes)
	}

	// 3. C75 Rename with NFD "A\u0301nh" -> NFC "Ánh", consuming 1 rename card (2600002), idempotent retry consumes 0.
	if err := sqlcdb.New(pool).InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  client.profileID,
		Container:  2,
		Uuid:       "rename-card-1",
		TemplateID: 2600002,
		Count:      2,
		SlotNo:     0,
		CreateTime: int32(time.Now().Unix()),
	}); err != nil {
		t.Fatalf("insert rename card: %v", err)
	}
	c75Bytes, _ := hex.DecodeString("050041cc816e6800000000")
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRenameCharacter, c75Bytes)); err != nil {
		t.Fatalf("send C75: %v", err)
	}
	_ = readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSCharacterData)

	prof, err := sqlcdb.New(pool).GetProfileByID(ctx, client.profileID)
	if err != nil || prof.Name != "Ánh" {
		t.Fatalf("expected NFC name Ánh, got %q err=%v", prof.Name, err)
	}
	// Idempotent retry with same name must not consume second card.
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRenameCharacter, c75Bytes)); err != nil {
		t.Fatalf("send C75 retry: %v", err)
	}
	_ = readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSCharacterData)
	bag2, err := sqlcdb.New(pool).ListInventoryItemsByProfileAndContainer(ctx, sqlcdb.ListInventoryItemsByProfileAndContainerParams{
		ProfileID: client.profileID,
		Container: 2,
	})
	if err != nil || len(bag2) != 1 || bag2[0].Count != 1 {
		t.Fatalf("expected 1 rename card remaining after idempotent retry, got %+v err=%v", bag2, err)
	}

	// 4. Invalid C88 (null skillSlot) is rejected without mutating saved setting.
	badC88 := protocol.NewWriter(32)
	badC88.WritePString(`{"skillSlot":null,"keyBoardSet":[]}`)
	_ = client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCSaveCharOptions, badC88.Bytes()))
	_, _, readErr := client.ws.Read(ctx)
	if readErr == nil {
		t.Fatal("expected wsbridge guard to reject null skillSlot in C88")
	}
}

func TestDeferredGuildOpcodesE2E(t *testing.T) {
	t.Parallel()
	_, _, _, _, srv, _ := setupRoomsTestServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client := connectGateAccount(t, ctx, srv.URL, "guild_deferred_u1", "password123")
	defer func() { _ = client.ws.CloseNow() }()

	const wantTipMsg = "Nhánh này chưa được mở trong bản Guild hiện tại."
	deferredOps := []uint16{70, 71, 671, 673, 674, 675, 676}

	for _, mid := range deferredOps {
		if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(mid, nil)); err != nil {
			t.Fatalf("write C%d: %v", mid, err)
		}
		frames := readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSTip)
		tipFrame := frames[len(frames)-1]

		r := protocol.NewReader(tipFrame.Payload)
		reqID, err := r.ReadU32()
		if err != nil {
			t.Fatalf("C%d tip ReadU32 reqID: %v", mid, err)
		}
		code, err := r.ReadI32()
		if err != nil {
			t.Fatalf("C%d tip ReadI32 code: %v", mid, err)
		}
		count, err := r.ReadU16()
		if err != nil {
			t.Fatalf("C%d tip ReadU16 count: %v", mid, err)
		}
		msg, err := r.ReadString(512, false)
		if err != nil {
			t.Fatalf("C%d tip ReadString msg: %v", mid, err)
		}
		if r.Remaining() != 0 {
			t.Fatalf("C%d tip trailing bytes: %d", mid, r.Remaining())
		}
		if reqID != uint32(mid) || code != 3997 || count != 1 || msg != wantTipMsg {
			t.Fatalf("C%d tip = (reqID=%d, code=%d, count=%d, msg=%q), want (%d, 3997, 1, %q)",
				mid, reqID, code, count, msg, mid, wantTipMsg)
		}
	}

	// Verify connection remains healthy (no 1008 disconnect) by sending C61 ping -> S1003.
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPing, nil)); err != nil {
		t.Fatalf("write C61 after deferred guild ops: %v", err)
	}
	_ = readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSPingReply)
}

func TestLobbyWorldBossAndBuyThewEndToEnd(t *testing.T) {
	t.Parallel()
	_, _, _, _, srv, _ := setupRoomsTestServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client := connectGateAccount(t, ctx, srv.URL, "wb_e2e_player", "password123")
	defer func() { _ = client.ws.CloseNow() }()

	// 1. C78 Buy PvE Stamina -> S1039 + S1027 (100 -> 200 thew, thewBuy=1).
	buyPayload := make([]byte, 10)
	binary.LittleEndian.PutUint16(buyPayload[0:2], 1)
	binary.LittleEndian.PutUint32(buyPayload[2:6], 1)
	binary.LittleEndian.PutUint32(buyPayload[6:10], 1)
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(78, buyPayload)); err != nil {
		t.Fatalf("write C78: %v", err)
	}
	frames78 := readFramesUntil(t, ctx, client.ws, client.dec, 1027)
	var saw1039, saw1027 bool
	for _, fr := range frames78 {
		if fr.MsgID == protocol.MsgSCurrencyUpdate {
			saw1039 = true
		}
		if fr.MsgID == 1027 {
			saw1027 = true
			if len(fr.Payload) != 12 || binary.LittleEndian.Uint32(fr.Payload[0:4]) != 200 || binary.LittleEndian.Uint32(fr.Payload[4:8]) != 1 {
				t.Fatalf("unexpected S1027 payload: %x", fr.Payload)
			}
		}
	}
	if !saw1039 || !saw1027 {
		t.Fatalf("missing S1039/S1027 after C78: 1039=%v 1027=%v", saw1039, saw1027)
	}

	// 2. C60002 World Boss metadata -> S1951 + S1952 + S60003.
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(60002, []byte{1})); err != nil {
		t.Fatalf("write C60002: %v", err)
	}
	framesMeta := readFramesUntil(t, ctx, client.ws, client.dec, 60003)
	if framesMeta[len(framesMeta)-1].MsgID != 60003 {
		t.Fatalf("expected S60003 frame")
	}

	// 3. C556 World Boss UI open -> S1951 + S1952, then C557 close.
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(556, nil)); err != nil {
		t.Fatalf("write C556: %v", err)
	}
	_ = readFramesUntil(t, ctx, client.ws, client.dec, 1952)
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(557, nil)); err != nil {
		t.Fatalf("write C557: %v", err)
	}

	// 4. C350 Enter World Boss -> S1705 (mapID=40002, roomType=7).
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(350, nil)); err != nil {
		t.Fatalf("write C350: %v", err)
	}
	frames350 := readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSStartGame)
	startFrame := frames350[len(frames350)-1]
	mapID := binary.LittleEndian.Uint32(startFrame.Payload[4:8])
	roomType := startFrame.Payload[8]
	if mapID != 40002 || roomType != 7 {
		t.Fatalf("expected S1705 mapID=40002 roomType=7, got mapID=%d roomType=%d", mapID, roomType)
	}
}

func TestLobbySoloPvEC304EndToEnd(t *testing.T) {
	t.Parallel()
	_, _, _, _, srv, _ := setupRoomsTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client := connectGateAccount(t, ctx, srv.URL, "pve_c304_player", "password123")
	defer func() { _ = client.ws.CloseNow() }()

	// 1. Locked map 204 -> S1004 Tip.
	lockedBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(lockedBuf, 204)
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(304, lockedBuf)); err != nil {
		t.Fatalf("write C304 locked: %v", err)
	}
	_ = readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSTip)

	// 2. Unlocked map 201 -> S1700 (roomType=4) + S1705 (mapID=201, roomType=4).
	okBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(okBuf, 201)
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(304, okBuf)); err != nil {
		t.Fatalf("write C304 201: %v", err)
	}
	frames304 := readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSStartGame)
	var saw1700 bool
	for _, fr := range frames304 {
		if fr.MsgID == protocol.MsgSEnterRoomOK {
			saw1700 = true
		}
	}
	if !saw1700 {
		t.Fatalf("missing S1700 before S1705 on C304")
	}
	startFrame := frames304[len(frames304)-1]
	sceneID := binary.LittleEndian.Uint32(startFrame.Payload[0:4])
	mapID := binary.LittleEndian.Uint32(startFrame.Payload[4:8])
	roomType := startFrame.Payload[8]
	if mapID != 201 || roomType != 4 {
		t.Fatalf("expected S1705 mapID=201 roomType=4, got mapID=%d roomType=%d", mapID, roomType)
	}
	charCount := binary.LittleEndian.Uint16(startFrame.Payload[9:11])
	if charCount != 1 || len(startFrame.Payload) < 15 {
		t.Fatalf("expected 1 char brief in S1705, got count=%d len=%d", charCount, len(startFrame.Payload))
	}
	charAcctID := binary.LittleEndian.Uint32(startFrame.Payload[11:15])
	if charAcctID != uint32(client.profileID) {
		t.Fatalf("S1705 CharBrief AcctID = %d, want %d", charAcctID, client.profileID)
	}

	// 3. C552 SceneReady -> S1564 battle scene.
	w552 := protocol.NewWriter(4)
	w552.WriteU32(sceneID)
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleSceneReady, w552.Bytes())); err != nil {
		t.Fatalf("write C552: %v", err)
	}
	_ = readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSBattleScene)

	// 4. C215 LeaveBattle -> S1707 ReturnLobby.
	if err := client.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCBattleLeave, w552.Bytes())); err != nil {
		t.Fatalf("write C215: %v", err)
	}
	_ = readFramesUntil(t, ctx, client.ws, client.dec, protocol.MsgSReturnLobby)
}
