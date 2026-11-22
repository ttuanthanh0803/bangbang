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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bangbang/server-go/internal/app/auth"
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

	mux := httpserver.NewMux(httpserver.Options{
		Pool:            pool,
		Catalog:         catalog,
		AuthSvc:         authSvc,
		WSHandler:       wsHandler,
		Clock:           clk,
		WWWDir:          filepath.Join("..", "..", "..", "..", "www"),
		LaunchID:        "e2e-test",
		EnableAdminBuff: true,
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
			if len(tanks) != 3 {
				t.Fatalf("starter tank count = %d, want 3", len(tanks))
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
	if obsBody.State != 1 || obsBody.CharName != "new_hero" || obsBody.CharLevel != 1 || len(obsBody.CharTank) != 3 {
		t.Fatalf("unexpected observechar payload: %+v", obsBody)
	}

	gsResp, err := client.Get(srv.URL + "/capi/onGameStart.php")
	if err != nil || gsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /capi/onGameStart.php failed: %v", err)
	}
	_ = gsResp.Body.Close()

	buffBody, _ := json.Marshal(map[string]any{"profile_id": profileID})
	buffResp, err := client.Post(srv.URL+"/api/admin/buff-91", "application/json", bytes.NewReader(buffBody))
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
	if _, _, err := chatWS.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("expected CHAT immediate close 1008 on logout, got %v (status=%d)", err, websocket.CloseStatus(err))
	}
}
