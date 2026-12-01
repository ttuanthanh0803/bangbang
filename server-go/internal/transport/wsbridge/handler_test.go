package wsbridge_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/transport/wsbridge"
)

type stubAuthResolver struct {
	cache *session.Cache
	now   time.Time
}

func (s *stubAuthResolver) ResolveCookie(_ context.Context, cookie string) (session.SessionEntry, bool, error) {
	e, ok := s.cache.GetByCookie(cookie, s.now)
	return e, ok, nil
}

type stubLookup struct {
	tokens   map[string]string
	profiles map[int64]string
}

func (s *stubLookup) TokenOwner(_ context.Context, token string) (string, error) {
	return s.tokens[token], nil
}

func (s *stubLookup) ProfileOwner(_ context.Context, profileID int64) (string, error) {
	return s.profiles[profileID], nil
}

type wsValidationGolden struct {
	HandshakeRejections []struct {
		Case       string `json:"case"`
		HTTPStatus int    `json:"http_status"`
	} `json:"handshake_rejections"`
	InbandRejections []struct {
		Case        string `json:"case"`
		WSCloseCode int    `json:"ws_close_code"`
	} `json:"inband_rejections"`
}

func loadWSGolden(t *testing.T) wsValidationGolden {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "protocol", "ws_validation.json"))
	if err != nil {
		t.Fatalf("read ws_validation.json: %v", err)
	}
	var g wsValidationGolden
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatalf("parse ws_validation.json: %v", err)
	}
	return g
}

func TestWSValidationGoldenCases(t *testing.T) {
	golden := loadWSGolden(t)
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	cache := session.NewCache()
	cache.PutSession(session.SessionEntry{
		Token:     "native-tok",
		Username:  "alice",
		Cookie:    "valid-cookie",
		ExpiresAt: now.Add(time.Hour),
	})
	lookup := &stubLookup{
		tokens:   map[string]string{"native-tok": "alice"},
		profiles: map[int64]string{30000800: "alice"},
	}

	h := wsbridge.NewHandler(
		wsbridge.DefaultConfig(),
		&stubAuthResolver{cache: cache, now: now},
		cache,
		lookup,
		nil,
		clock.NewFake(now),
		nil,
	)
	srv := httptest.NewServer(h)
	defer func() {
		h.CloseAll()
		srv.Close()
	}()

	host := strings.TrimPrefix(srv.URL, "http://")

	for _, tc := range golden.HandshakeRejections {
		t.Run("handshake/"+tc.Case, func(t *testing.T) {
			reqPath := "/html5/ws?role=AUTH"
			origin := "http://" + host
			cookie := "valid-cookie"
			switch tc.Case {
			case "unauthenticated":
				cookie = ""
			case "bad_origin":
				origin = "http://evil.example.com"
			case "invalid_role":
				reqPath = "/html5/ws?role=UNKNOWN"
			}
			req, err := http.NewRequest(http.MethodGet, srv.URL+reqPath, nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("Origin", origin)
			if cookie != "" {
				req.AddCookie(&http.Cookie{Name: "bb_web_session", Value: cookie})
			}
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatalf("http do: %v", err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != tc.HTTPStatus {
				t.Fatalf("case %s status = %d, want %d", tc.Case, resp.StatusCode, tc.HTTPStatus)
			}
		})
	}

	for _, tc := range golden.InbandRejections {
		t.Run("inband/"+tc.Case, func(t *testing.T) {
			role := "AUTH"
			if tc.Case == "unbound_or_bad_m3_on_gate_c605" {
				role = "GATE"
			}
			wsURL := "ws://" + host + "/html5/ws?role=" + role
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
				HTTPHeader: http.Header{
					"Origin": []string{"http://" + host},
					"Cookie": []string{"bb_web_session=valid-cookie"},
				},
			})
			if err != nil {
				t.Fatalf("websocket dial failed: %v", err)
			}
			defer func() { _ = conn.CloseNow() }()

			// First binary frame must be 0x0000 Flash CNetConnection handshake.
			typ, hs, err := conn.Read(ctx)
			if err != nil || typ != websocket.MessageBinary || len(hs) != 2 || hs[0] != 0 || hs[1] != 0 {
				t.Fatalf("expected 0x0000 handshake, got (%v, %x, %v)", typ, hs, err)
			}

			var badFrame []byte
			switch tc.Case {
			case "disallowed_msg_id_on_auth_c61":
				badFrame = protocol.EncodeFrame(protocol.MsgCPing, nil)
			case "unbound_or_bad_m3_on_gate_c605":
				badFrame = protocol.EncodeFrame(605, make([]byte, 16))
			}
			if err := conn.Write(ctx, websocket.MessageBinary, badFrame); err != nil {
				t.Fatalf("write bad frame: %v", err)
			}

			_, _, readErr := conn.Read(ctx)
			if status := websocket.CloseStatus(readErr); int(status) != tc.WSCloseCode {
				t.Fatalf("case %s close code = %d (err=%v), want %d", tc.Case, status, readErr, tc.WSCloseCode)
			}
		})
	}
}

func TestPerIPConnectionLimit(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	cache := session.NewCache()
	cache.PutSession(session.SessionEntry{
		Token:     "t",
		Username:  "alice",
		Cookie:    "c",
		ExpiresAt: now.Add(time.Hour),
	})
	cfg := wsbridge.DefaultConfig()
	cfg.MaxConnsPerIP = 2

	h := wsbridge.NewHandler(cfg, &stubAuthResolver{cache: cache, now: now}, cache, nil, nil, clock.NewFake(now), nil)
	srv := httptest.NewServer(h)
	defer func() {
		h.CloseAll()
		srv.Close()
	}()
	host := strings.TrimPrefix(srv.URL, "http://")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	opts := &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Origin": []string{"http://" + host},
			"Cookie": []string{"bb_web_session=c"},
		},
	}

	c1, _, err := websocket.Dial(ctx, "ws://"+host+"/html5/ws?role=AUTH", opts)
	if err != nil {
		t.Fatalf("dial 1 failed: %v", err)
	}
	defer func() { _ = c1.CloseNow() }()

	c2, _, err := websocket.Dial(ctx, "ws://"+host+"/html5/ws?role=GATE", opts)
	if err != nil {
		t.Fatalf("dial 2 failed: %v", err)
	}
	defer func() { _ = c2.CloseNow() }()

	c3, resp, err := websocket.Dial(ctx, "ws://"+host+"/html5/ws?role=CHAT", opts)
	if err == nil {
		_ = c3.CloseNow()
		t.Fatal("expected 3rd connection to fail per-IP cap")
	}
	if resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 3rd connection, got resp=%v err=%v", resp, err)
	}
}

func TestGuardC60006RoomsV1Framing(t *testing.T) {
	ctx := context.Background()
	lookup := &stubLookup{
		tokens:   map[string]string{"tok": "alice"},
		profiles: map[int64]string{30000800: "alice"},
	}

	makeSyncedGuard := func(t *testing.T) *wsbridge.NativeGuard {
		t.Helper()
		g := wsbridge.NewNativeGuard(protocol.RoleGATE, "alice", lookup)
		w52 := protocol.NewWriter(32)
		w52.WriteU32(0)
		w52.WriteU32(0)
		w52.WriteU32(0)
		w52.WritePString("1.0")
		w54 := protocol.NewWriter(8)
		w54.WriteU32(1)
		w54.WriteU32(30000800)
		frames := [][]byte{
			protocol.EncodeFrame(protocol.MsgCVersionCheck, w52.Bytes()),
			protocol.EncodeFrame(protocol.MsgCBind, w54.Bytes()),
			protocol.EncodeFrame(protocol.MsgCEnterWorld, []byte{0, 0}),
			protocol.EncodeFrame(protocol.MsgCClientReady, nil),
			protocol.EncodeFrame(protocol.MsgCFinalSync, nil),
		}
		for _, f := range frames {
			if _, err := g.Feed(ctx, f); err != nil {
				t.Fatalf("setup guard feed: %v", err)
			}
		}
		return g
	}

	g := makeSyncedGuard(t)
	validFrame, err := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "status", "request_id": "r1",
	})
	if err != nil {
		t.Fatalf("EncodeRoomsV1Frame: %v", err)
	}
	if _, err := g.Feed(ctx, validFrame); err != nil {
		t.Fatalf("valid C60006 rejected: %v", err)
	}

	// Raw JSON without <H length prefix MUST fail NativeGuard with 1008.
	gBad := makeSyncedGuard(t)
	_, err = gBad.Feed(ctx, protocol.EncodeFrame(protocol.MsgCRoomsV1Request, []byte(`{"v":1,"action":"status","request_id":"r1"}`)))
	if err == nil {
		t.Fatal("expected raw JSON without <H prefix on C60006 to fail")
	}
}

func TestGuardM8GuildMailShopAndExactLengths(t *testing.T) {
	ctx := context.Background()
	lookup := &stubLookup{
		tokens:   map[string]string{"tok": "alice"},
		profiles: map[int64]string{30000800: "alice"},
	}

	makeSyncedGATE := func(t *testing.T) *wsbridge.NativeGuard {
		t.Helper()
		g := wsbridge.NewNativeGuard(protocol.RoleGATE, "alice", lookup)
		w52 := protocol.NewWriter(32)
		w52.WriteU32(0)
		w52.WriteU32(0)
		w52.WriteU32(0)
		w52.WritePString("1.0")
		w54 := protocol.NewWriter(8)
		w54.WriteU32(1)
		w54.WriteU32(30000800)
		for _, f := range [][]byte{
			protocol.EncodeFrame(protocol.MsgCVersionCheck, w52.Bytes()),
			protocol.EncodeFrame(protocol.MsgCBind, w54.Bytes()),
			protocol.EncodeFrame(protocol.MsgCEnterWorld, []byte{0, 0}),
			protocol.EncodeFrame(protocol.MsgCClientReady, nil),
			protocol.EncodeFrame(protocol.MsgCFinalSync, nil),
		} {
			if _, err := g.Feed(ctx, f); err != nil {
				t.Fatalf("setup GATE guard: %v", err)
			}
		}
		return g
	}

	// 1. C661 (SetChannel), C664 (ViewTeam), C667 (View) allowed and validated properly.
	g := makeSyncedGATE(t)
	w661 := protocol.NewWriter(16)
	w661.WritePString("Kênh 1")
	w664 := protocol.NewWriter(4)
	w664.WriteU32(9)
	batch := append(protocol.EncodeFrame(protocol.MsgCGuildSetChannel, w661.Bytes()),
		protocol.EncodeFrame(protocol.MsgCGuildViewTeam, w664.Bytes())...)
	batch = append(batch, protocol.EncodeFrame(protocol.MsgCGuildView, nil)...)
	// Feed split across two chunks to test partial/coalesced WS framing.
	frames1, err := g.Feed(ctx, batch[:10])
	if err != nil || len(frames1) != 0 {
		t.Fatalf("partial feed = (%v, %v)", frames1, err)
	}
	frames2, err := g.Feed(ctx, batch[10:])
	if err != nil || len(frames2) != 3 {
		t.Fatalf("rest feed = (%d, %v), want 3 frames", len(frames2), err)
	}

	// C664 with teamID=0 or trailing bytes must fail.
	w664Zero := protocol.NewWriter(4)
	w664Zero.WriteU32(0)
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCGuildViewTeam, w664Zero.Bytes())); err == nil {
		t.Fatal("expected C664 teamID=0 to fail")
	}
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCGuildView, []byte{1})); err == nil {
		t.Fatal("expected C667 non-empty body to fail")
	}

	// 2. C60000 (MailV1) and C60008 (ShopV1) require <H length prefix + JSON.
	mailBody := []byte(`{"v":1,"action":"list","request_id":"m1"}`)
	wm := protocol.NewWriter(2 + len(mailBody))
	wm.WritePString(string(mailBody))
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCMailV1Request, wm.Bytes())); err != nil {
		t.Fatalf("valid C60000 rejected: %v", err)
	}
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCMailV1Request, mailBody)); err == nil {
		t.Fatal("expected raw JSON without <H prefix on C60000 to fail")
	}
	shopBody := []byte(`{"v":1,"action":"buy","request_id":"s1"}`)
	ws := protocol.NewWriter(2 + len(shopBody))
	ws.WritePString(string(shopBody))
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCShopV1Request, ws.Bytes())); err != nil {
		t.Fatalf("valid C60008 rejected: %v", err)
	}
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCShopV1Request, shopBody)); err == nil {
		t.Fatal("expected raw JSON without <H prefix on C60008 to fail")
	}

	// 3. Trailing non-zero byte rejection on M3/M4/CHAT.
	w501 := protocol.NewWriter(10)
	w501.WriteU16(100)
	w501.WriteU16(200)
	w501.WriteU8(1)
	w501.WriteU32(1001)
	w501.WriteU8(0xAA) // corrupt non-zero extra byte -> must reject!
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCBattleMove, w501.Bytes())); err == nil {
		t.Fatal("expected C501 with corrupt non-zero trailing byte to fail")
	}
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCBattleExitAfterEnd, []byte{1, 1})); err == nil {
		t.Fatal("expected C613 with non-zero trailing byte to fail")
	}

	gChat := wsbridge.NewNativeGuard(protocol.RoleCHAT, "alice", lookup)
	w54 := protocol.NewWriter(8)
	w54.WriteU32(1)
	w54.WriteU32(30000800)
	if _, err := gChat.Feed(ctx, protocol.EncodeFrame(protocol.MsgCBind, w54.Bytes())); err != nil {
		t.Fatalf("CHAT bind failed: %v", err)
	}
	corruptC60 := make([]byte, 10)
	corruptC60[9] = 1
	if _, err := gChat.Feed(ctx, protocol.EncodeFrame(protocol.MsgCChatHeartbeat, corruptC60)); err == nil {
		t.Fatal("expected C60 with non-zero trailing byte to fail")
	}
}

func TestSessionExpiryMidConnectionClosesWS(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFake(now)
	cache := session.NewCache()
	cache.PutSession(session.SessionEntry{
		Token:     "tok",
		Username:  "alice",
		Cookie:    "expiring-cookie",
		ExpiresAt: now.Add(30 * time.Second),
	})
	authStub := &dynamicAuthResolver{cache: cache, clk: clk}
	h := wsbridge.NewHandler(wsbridge.DefaultConfig(), authStub, cache, nil, nil, clk, nil)
	srv := httptest.NewServer(h)
	defer func() {
		h.CloseAll()
		srv.Close()
	}()
	host := strings.TrimPrefix(srv.URL, "http://")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws://"+host+"/html5/ws?role=GATE", &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Origin": []string{"http://" + host},
			"Cookie": []string{"bb_web_session=expiring-cookie"},
		},
	})
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer func() { _ = conn.CloseNow() }()

	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatalf("handshake read failed: %v", err)
	}

	// Advance clock past session expiry without logging out explicitly.
	clk.Advance(60 * time.Second)
	if err := conn.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPing, nil)); err != nil {
		t.Fatalf("write C61: %v", err)
	}
	_, _, readErr := conn.Read(ctx)
	if status := websocket.CloseStatus(readErr); status != websocket.StatusPolicyViolation {
		t.Fatalf("expired session close status = %d (err=%v), want 1008", status, readErr)
	}
}

type dynamicAuthResolver struct {
	cache *session.Cache
	clk   *clock.FakeClock
}

func (d *dynamicAuthResolver) ResolveCookie(_ context.Context, cookie string) (session.SessionEntry, bool, error) {
	e, ok := d.cache.GetByCookie(cookie, d.clk.Now())
	return e, ok, nil
}

func newSyncedGATEGuard(t *testing.T, ctx context.Context) *wsbridge.NativeGuard {
	t.Helper()
	lookup := &stubLookup{
		tokens:   map[string]string{"tok": "alice"},
		profiles: map[int64]string{30000800: "alice"},
	}
	g := wsbridge.NewNativeGuard(protocol.RoleGATE, "alice", lookup)
	w52 := protocol.NewWriter(32)
	w52.WriteU32(0)
	w52.WriteU32(0)
	w52.WriteU32(0)
	w52.WritePString("1.0")
	w54 := protocol.NewWriter(8)
	w54.WriteU32(1)
	w54.WriteU32(30000800)
	for _, f := range [][]byte{
		protocol.EncodeFrame(protocol.MsgCVersionCheck, w52.Bytes()),
		protocol.EncodeFrame(protocol.MsgCBind, w54.Bytes()),
		protocol.EncodeFrame(protocol.MsgCEnterWorld, []byte{0, 0}),
		protocol.EncodeFrame(protocol.MsgCClientReady, nil),
		protocol.EncodeFrame(protocol.MsgCFinalSync, nil),
	} {
		if _, err := g.Feed(ctx, f); err != nil {
			t.Fatalf("setup GATE guard: %v", err)
		}
	}
	return g
}

func TestDeferredGuildOpcodesAllowedByGuard(t *testing.T) {
	ctx := context.Background()
	deferredGuildOps := []uint16{70, 71, 671, 673, 674, 675, 676}

	for _, mid := range deferredGuildOps {
		if !protocol.IsM8Message(mid) {
			t.Fatalf("protocol.IsM8Message(%d) = false, want true", mid)
		}
		if !protocol.IsAllowedMessage(protocol.RoleGATE, mid) {
			t.Fatalf("protocol.IsAllowedMessage(GATE, %d) = false, want true", mid)
		}
		if protocol.IsAllowedMessage(protocol.RoleAUTH, mid) {
			t.Fatalf("protocol.IsAllowedMessage(AUTH, %d) = true, want false", mid)
		}
		if protocol.IsAllowedMessage(protocol.RoleCHAT, mid) {
			t.Fatalf("protocol.IsAllowedMessage(CHAT, %d) = true, want false", mid)
		}

		g := newSyncedGATEGuard(t, ctx)
		frames, err := g.Feed(ctx, protocol.EncodeFrame(mid, nil))
		if err != nil {
			t.Fatalf("NativeGuard.Feed(C%d, empty) failed: %v", mid, err)
		}
		if len(frames) != 1 || frames[0].MsgID != mid {
			t.Fatalf("NativeGuard.Feed(C%d, empty) got %+v, want 1 frame with MsgID=%d", mid, frames, mid)
		}

		frames2, err := g.Feed(ctx, protocol.EncodeFrame(mid, []byte{1, 0, 0, 0}))
		if err != nil {
			t.Fatalf("NativeGuard.Feed(C%d, non-empty) failed: %v", mid, err)
		}
		if len(frames2) != 1 || frames2[0].MsgID != mid {
			t.Fatalf("NativeGuard.Feed(C%d, non-empty) got %+v, want 1 frame with MsgID=%d", mid, frames2, mid)
		}
	}
}

func TestGuardC602RoomOpTargets(t *testing.T) {
	ctx := context.Background()
	lookup := &stubLookup{
		tokens:   map[string]string{"tok": "alice"},
		profiles: map[int64]string{30000800: "alice"},
	}

	makeSyncedGATE := func(t *testing.T) *wsbridge.NativeGuard {
		t.Helper()
		g := wsbridge.NewNativeGuard(protocol.RoleGATE, "alice", lookup)
		w52 := protocol.NewWriter(32)
		w52.WriteU32(0)
		w52.WriteU32(0)
		w52.WriteU32(0)
		w52.WritePString("1.0")
		w54 := protocol.NewWriter(8)
		w54.WriteU32(1)
		w54.WriteU32(30000800)
		for _, f := range [][]byte{
			protocol.EncodeFrame(protocol.MsgCVersionCheck, w52.Bytes()),
			protocol.EncodeFrame(protocol.MsgCBind, w54.Bytes()),
			protocol.EncodeFrame(protocol.MsgCEnterWorld, []byte{0, 0}),
			protocol.EncodeFrame(protocol.MsgCClientReady, nil),
			protocol.EncodeFrame(protocol.MsgCFinalSync, nil),
		} {
			if _, err := g.Feed(ctx, f); err != nil {
				t.Fatalf("setup GATE guard: %v", err)
			}
		}
		return g
	}

	// 1. C602 op=1 (leave) with target = 0xFFFFFFFF (Flash client close button "x") -> must be accepted!
	wLeaveX := protocol.NewWriter(5)
	wLeaveX.WriteU8(1)
	wLeaveX.WriteU32(0xFFFFFFFF)
	frames, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCRoomOp, wLeaveX.Bytes()))
	if err != nil {
		t.Fatalf("expected C602 op=1 target=0xFFFFFFFF to be accepted, got: %v", err)
	}
	if len(frames) != 1 || frames[0].MsgID != protocol.MsgCRoomOp {
		t.Fatalf("expected 1 C602 frame, got %+v", frames)
	}

	// 2. C602 op=1 with target = 0 -> must be accepted!
	wLeave0 := protocol.NewWriter(5)
	wLeave0.WriteU8(1)
	wLeave0.WriteU32(0)
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCRoomOp, wLeave0.Bytes())); err != nil {
		t.Fatalf("expected C602 op=1 target=0 to be accepted, got: %v", err)
	}

	// 3. C602 op=1 with target = boundProfile -> must be accepted!
	wLeaveSelf := protocol.NewWriter(5)
	wLeaveSelf.WriteU8(1)
	wLeaveSelf.WriteU32(30000800)
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCRoomOp, wLeaveSelf.Bytes())); err != nil {
		t.Fatalf("expected C602 op=1 target=self to be accepted, got: %v", err)
	}

	// 4. C602 op=2 (ready) with target = 0xFFFFFFFF -> must be accepted!
	wReadyX := protocol.NewWriter(5)
	wReadyX.WriteU8(2)
	wReadyX.WriteU32(0xFFFFFFFF)
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCRoomOp, wReadyX.Bytes())); err != nil {
		t.Fatalf("expected C602 op=2 target=0xFFFFFFFF to be accepted, got: %v", err)
	}

	// 5. C602 op=20 (kick) with target = another profile -> must be accepted!
	wKick := protocol.NewWriter(5)
	wKick.WriteU8(20)
	wKick.WriteU32(30000801)
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCRoomOp, wKick.Bytes())); err != nil {
		t.Fatalf("expected C602 op=20 target=30000801 to be accepted, got: %v", err)
	}

	// 6. C602 op=1 with target = spoofed other profile -> must fail!
	wSpoof := protocol.NewWriter(5)
	wSpoof.WriteU8(1)
	wSpoof.WriteU32(30000801)
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCRoomOp, wSpoof.Bytes())); err == nil {
		t.Fatal("expected C602 op=1 with target=30000801 (other profile) to fail")
	}

	// 7. C602 op=99 (unsupported op) -> must fail!
	wBadOp := protocol.NewWriter(5)
	wBadOp.WriteU8(99)
	wBadOp.WriteU32(0)
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCRoomOp, wBadOp.Bytes())); err == nil {
		t.Fatal("expected C602 with unsupported op=99 to fail")
	}

	// 8. C602 with TCP Blowfish padding (10 bytes: op=1, target=0xFFFFFFFF, 5 zero bytes) -> must be accepted!
	wPadded := protocol.NewWriter(10)
	wPadded.WriteU8(1)
	wPadded.WriteU32(0xFFFFFFFF)
	wPadded.WriteBytes([]byte{0, 0, 0, 0, 0})
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCRoomOp, wPadded.Bytes())); err != nil {
		t.Fatalf("expected padded C602 (10 bytes) to be accepted, got: %v", err)
	}

	// 9. C602 with 1 byte (op=1, no target) -> must be accepted!
	w1Byte := protocol.NewWriter(1)
	w1Byte.WriteU8(1)
	if _, err := makeSyncedGATE(t).Feed(ctx, protocol.EncodeFrame(protocol.MsgCRoomOp, w1Byte.Bytes())); err != nil {
		t.Fatalf("expected 1-byte C602 to be accepted, got: %v", err)
	}
}

func TestGuardBlowfishZeroPaddingToleration(t *testing.T) {
	ctx := context.Background()
	gate := func() *wsbridge.NativeGuard {
		g := wsbridge.NewNativeGuard(protocol.RoleGATE, "player1", nil)
		w52 := protocol.NewWriter(32)
		w52.WriteU32(0)
		w52.WriteU32(0)
		w52.WriteU32(0)
		w52.WritePString("1.0")
		w54 := protocol.NewWriter(8)
		w54.WriteU32(1)
		w54.WriteU32(30000800)
		for _, f := range [][]byte{
			protocol.EncodeFrame(protocol.MsgCVersionCheck, w52.Bytes()),
			protocol.EncodeFrame(protocol.MsgCBind, w54.Bytes()),
			protocol.EncodeFrame(protocol.MsgCEnterWorld, []byte{0, 0}),
			protocol.EncodeFrame(protocol.MsgCClientReady, nil),
			protocol.EncodeFrame(protocol.MsgCFinalSync, nil),
		} {
			if _, err := g.Feed(ctx, f); err != nil {
				t.Fatalf("setup GATE guard: %v", err)
			}
		}
		return g
	}

	// 1. M4 (C501) with 9 bytes + 7 zero padding bytes
	w501 := protocol.NewWriter(16)
	w501.WriteU16(100)
	w501.WriteU16(200)
	w501.WriteU8(1)                   // dir
	w501.WriteU32(19)                 // scene
	w501.WriteBytes(make([]byte, 7))  // 7 trailing zero bytes
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(501, w501.Bytes())); err != nil {
		t.Fatalf("expected C501 with zero padding to be accepted, got: %v", err)
	}
	// Non-zero padding must fail
	w501Bad := append([]byte(nil), w501.Bytes()...)
	w501Bad[len(w501Bad)-1] = 1
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(501, w501Bad)); err == nil {
		t.Fatal("expected C501 with non-zero padding to fail")
	}

	// 2. M3 (C603 room map) with 4 bytes + 4 zero padding bytes
	w603 := protocol.NewWriter(8)
	w603.WriteU32(101)
	w603.WriteBytes([]byte{0, 0, 0, 0})
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(603, w603.Bytes())); err != nil {
		t.Fatalf("expected C603 with zero padding to be accepted, got: %v", err)
	}
	w603Bad := append([]byte(nil), w603.Bytes()...)
	w603Bad[len(w603Bad)-1] = 1
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(603, w603Bad)); err == nil {
		t.Fatal("expected C603 with non-zero padding to fail")
	}

	// 3. M8 (C350, C556, C557) with zero padding
	zeroPad := make([]byte, 8)
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(350, zeroPad)); err != nil {
		t.Fatalf("expected C350 with zero padding to be accepted, got: %v", err)
	}
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(556, zeroPad)); err != nil {
		t.Fatalf("expected C556 with zero padding to be accepted, got: %v", err)
	}
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(557, zeroPad)); err != nil {
		t.Fatalf("expected C557 with zero padding to be accepted, got: %v", err)
	}
	nonZeroPad := []byte{0, 0, 0, 0, 0, 0, 0, 1}
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(350, nonZeroPad)); err == nil {
		t.Fatal("expected C350 with non-zero bytes to fail")
	}

	// 4. M8 (C60002 world boss meta) with 1 byte (value 1) + zero padding
	w60002 := []byte{1, 0, 0, 0, 0, 0, 0, 0}
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(60002, w60002)); err != nil {
		t.Fatalf("expected C60002 with zero padding to be accepted, got: %v", err)
	}
	w60002Bad := []byte{1, 0, 0, 0, 0, 0, 0, 1}
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(60002, w60002Bad)); err == nil {
		t.Fatal("expected C60002 with non-zero bytes to fail")
	}

	// 5. C60 (CHAT heartbeat) with 8 bytes + 8 zero padding bytes
	chatGuard := wsbridge.NewNativeGuard(protocol.RoleCHAT, "player1", nil)
	wBindChat := protocol.NewWriter(8)
	wBindChat.WriteU32(12345)
	wBindChat.WriteU32(30000800)
	if _, err := chatGuard.Feed(ctx, protocol.EncodeFrame(protocol.MsgCBind, wBindChat.Bytes())); err != nil {
		t.Fatalf("chat bind failed: %v", err)
	}
	w60 := protocol.NewWriter(16)
	w60.WriteU64(1234567890)
	w60.WriteBytes(make([]byte, 8))
	if _, err := chatGuard.Feed(ctx, protocol.EncodeFrame(protocol.MsgCChatHeartbeat, w60.Bytes())); err != nil {
		t.Fatalf("expected C60 with zero padding to be accepted, got: %v", err)
	}
	w60Bad := append([]byte(nil), w60.Bytes()...)
	w60Bad[len(w60Bad)-1] = 1
	if _, err := chatGuard.Feed(ctx, protocol.EncodeFrame(protocol.MsgCChatHeartbeat, w60Bad)); err == nil {
		t.Fatal("expected C60 with non-zero bytes to fail")
	}

	// 6. VIP & Cashback opcodes (C74, C80, C89, C90, C164, C167, C362, C250 kind=6/11) on synced GATE
	for _, mid := range []uint16{80, 89, 90, 167, 362} {
		if _, err := gate().Feed(ctx, protocol.EncodeFrame(mid, zeroPad)); err != nil {
			t.Fatalf("expected C%d with zero padding to be accepted, got: %v", mid, err)
		}
	}
	w74 := protocol.NewWriter(5)
	w74.WriteU32(600)
	w74.WriteU8(1)
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(74, w74.Bytes())); err != nil {
		t.Fatalf("expected C74 to be accepted, got: %v", err)
	}
	w164 := protocol.NewWriter(5)
	w164.WriteU8(20)
	w164.WriteU32(1)
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(164, w164.Bytes())); err != nil {
		t.Fatalf("expected C164 to be accepted, got: %v", err)
	}
	w250Vip := protocol.NewWriter(40)
	w250Vip.WriteI32(6)          // GBT_OPEN_VIP
	w250Vip.WriteU32(998006001)  // goods_id
	w250Vip.WriteU32(1)          // COIN_CASH
	w250Vip.WriteI32(100)        // price
	w250Vip.WriteI32(1)          // count
	w250Vip.WriteU16(1)          // 1 coin entry
	w250Vip.WriteU32(1)          // COIN_CASH
	w250Vip.WriteI32(100)        // value
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(250, w250Vip.Bytes())); err != nil {
		t.Fatalf("expected C250 GBT_OPEN_VIP to be accepted, got: %v", err)
	}
	w250CB := protocol.NewWriter(40)
	w250CB.WriteI32(11)        // GBT_CASH_BACK
	w250CB.WriteU32(402600008) // goods_id
	w250CB.WriteU32(1)         // COIN_CASH
	w250CB.WriteI32(200)       // price
	w250CB.WriteI32(1)         // count
	w250CB.WriteU16(1)         // 1 coin entry
	w250CB.WriteU32(1)         // COIN_CASH
	w250CB.WriteI32(200)       // value
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(250, w250CB.Bytes())); err != nil {
		t.Fatalf("expected C250 GBT_CASH_BACK to be accepted, got: %v", err)
	}

	// 7. Friend, relation, char-state, and quick-add opcodes (C606, C701, C702, C707, C712, C750..C756)
	wStr := func(s string) []byte {
		w := protocol.NewWriter(32)
		w.WritePString(s)
		return w.Bytes()
	}
	w606 := wStr("cu-target")
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(protocol.MsgCRequestCharState, w606)); err != nil {
		t.Fatalf("expected C606 to be accepted, got: %v", err)
	}
	w701 := protocol.NewWriter(32)
	w701.WritePString("Bob")
	w701.WriteI32(protocol.RelationTypeBlack)
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(protocol.MsgCRelationAdd, w701.Bytes())); err != nil {
		t.Fatalf("expected C701 to be accepted, got: %v", err)
	}
	w701Bad := protocol.NewWriter(32)
	w701Bad.WritePString("Bob")
	w701Bad.WriteI32(99)
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(protocol.MsgCRelationAdd, w701Bad.Bytes())); err == nil {
		t.Fatal("expected C701 with invalid relType to fail")
	}
	w702 := protocol.NewWriter(32)
	w702.WritePString("cu-bob")
	w702.WriteI32(protocol.RelationTypeBlack)
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(protocol.MsgCRelationDelete, w702.Bytes())); err != nil {
		t.Fatalf("expected C702 to be accepted, got: %v", err)
	}
	w707 := protocol.NewWriter(4)
	w707.WriteU32(4)
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(protocol.MsgCRequestQuickAddFriend, w707.Bytes())); err != nil {
		t.Fatalf("expected C707 to be accepted, got: %v", err)
	}
	w712 := protocol.NewWriter(32)
	w712.WriteU32(protocol.SocialRelTypeFriend)
	w712.WritePString("cu-bob")
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(protocol.MsgCDeleteSocialRelation, w712.Bytes())); err != nil {
		t.Fatalf("expected C712 to be accepted, got: %v", err)
	}
	w750 := protocol.NewWriter(32)
	w750.WritePString("Bob")
	w750.WriteU8(1)
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(protocol.MsgCRequestAddFriend, w750.Bytes())); err != nil {
		t.Fatalf("expected C750 to be accepted, got: %v", err)
	}
	for _, mid := range []uint16{protocol.MsgCApproveFriendApply, protocol.MsgCIgnoreFriendApply} {
		if _, err := gate().Feed(ctx, protocol.EncodeFrame(mid, wStr("cu-alice"))); err != nil {
			t.Fatalf("expected C%d to be accepted, got: %v", mid, err)
		}
	}
	for _, mid := range []uint16{
		protocol.MsgCApproveAllFriendApply,
		protocol.MsgCIgnoreAllFriendApply,
		protocol.MsgCRequestFriendApplyList,
		protocol.MsgCRequestRefreshFriendData,
	} {
		if _, err := gate().Feed(ctx, protocol.EncodeFrame(mid, nil)); err != nil {
			t.Fatalf("expected empty C%d to be accepted, got: %v", mid, err)
		}
		if _, err := gate().Feed(ctx, protocol.EncodeFrame(mid, []byte{1})); err == nil {
			t.Fatalf("expected C%d with non-zero trailing byte to fail", mid)
		}
	}

	// Roulette M8 messages: C161, C354, C355, C554.
	w161 := protocol.NewWriter(5)
	w161.WriteU32(14)
	w161.WriteU8(1)
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(protocol.MsgCRequestRoulette, w161.Bytes())); err != nil {
		t.Fatalf("expected C161 to be accepted, got: %v", err)
	}
	w161Bad := protocol.NewWriter(5)
	w161Bad.WriteU32(99)
	w161Bad.WriteU8(0)
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(protocol.MsgCRequestRoulette, w161Bad.Bytes())); err == nil {
		t.Fatal("expected C161 with invalid rollType to fail")
	}
	wU32 := protocol.NewWriter(4)
	wU32.WriteU32(2)
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(protocol.MsgCOpenFuncNotifyUI, wU32.Bytes())); err != nil {
		t.Fatalf("expected C354 to be accepted, got: %v", err)
	}
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(protocol.MsgCCloseFuncNotifyUI, wU32.Bytes())); err != nil {
		t.Fatalf("expected C355 to be accepted, got: %v", err)
	}
	w554 := protocol.NewWriter(4)
	w554.WriteU32(13)
	if _, err := gate().Feed(ctx, protocol.EncodeFrame(protocol.MsgCRequestRouletteAwardList, w554.Bytes())); err != nil {
		t.Fatalf("expected C554 to be accepted, got: %v", err)
	}
}
