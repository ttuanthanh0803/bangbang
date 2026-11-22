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
