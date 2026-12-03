package httpserver_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/transport/httpserver"
)

func TestTrustedProxiesLoginRateLimitAndSpoofProtection(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	clk := clock.NewFake(time.Unix(1794000000, 0))
	cache := session.NewCache()
	authCfg := auth.DefaultConfig()
	authCfg.Hasher = auth.PasswordHasher{Time: 1, Memory: 8 * 1024, Threads: 1, KeyLen: 32, SaltLen: 16}
	authSvc := auth.NewService(pool, cache, clk, authCfg)

	trusted := []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	mux := httpserver.NewMux(httpserver.Options{
		Pool:           pool,
		AuthSvc:        authSvc,
		Clock:          clk,
		TrustedProxies: trusted,
	})

	// 1. 25 login attempts via trusted proxy (127.0.0.1) with distinct CF-Connecting-IP values
	// and distinct usernames must NOT hit the 10-per-min per-IP login limit.
	for i := 1; i <= 25; i++ {
		body, _ := json.Marshal(map[string]string{"username": fmt.Sprintf("missing_user_%d", i), "password": "wrong_password"})
		req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:45000"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("CF-Connecting-IP", fmt.Sprintf("203.0.113.%d", i))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("trusted proxy distinct client IP #%d was rate-limited (429)", i)
		}
	}

	// 2. Untrusted remote IP spoofing distinct CF-Connecting-IPs MUST still be rate-limited after 10 attempts.
	for i := 1; i <= 12; i++ {
		body, _ := json.Marshal(map[string]string{"username": fmt.Sprintf("spoof_user_%d", i), "password": "wrong_password"})
		req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
		req.RemoteAddr = "198.51.100.20:45000"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("CF-Connecting-IP", fmt.Sprintf("203.0.114.%d", i))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if i <= 10 && rec.Code == http.StatusTooManyRequests {
			t.Fatalf("untrusted attempt %d unexpectedly rate-limited", i)
		}
		if i > 10 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("untrusted spoof attempt %d status = %d, want 429", i, rec.Code)
		}
	}
}

func TestAdminRoutesRejectTunnelProxyHeadersAndRequireAdminKey(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	clk := clock.NewFake(time.Unix(1794000000, 0))
	adminKey := strings.Repeat("b", 64)

	mux := httpserver.NewMux(httpserver.Options{
		Pool:            pool,
		Clock:           clk,
		EnableAdminBuff: true,
		AdminKey:        adminKey,
	})

	// Requests from 127.0.0.1 carrying proxy headers must be rejected with 403.
	proxyHeaders := [][2]string{
		{"CF-Connecting-IP", "203.0.113.5"},
		{"Cf-Ray", "89abc-SIN"},
		{"X-Forwarded-For", "203.0.113.5"},
		{"X-Real-IP", "203.0.113.5"},
		{"Forwarded", "for=203.0.113.5"},
	}
	for _, hdr := range proxyHeaders {
		for _, tc := range []struct {
			method string
			path   string
		}{
			{http.MethodGet, "/admin/buff"},
			{http.MethodGet, "/api/admin/session"},
			{http.MethodPost, "/api/admin/buff-91"},
		} {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"profile_id":1}`))
			req.RemoteAddr = "127.0.0.1:50000"
			req.Host = "127.0.0.1:19083"
			req.Header.Set(hdr[0], hdr[1])
			if tc.path == "/api/admin/buff-91" {
				req.Header.Set("X-Admin-Key", adminKey)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s with %s=%s status = %d, want 403", tc.method, tc.path, hdr[0], hdr[1], rec.Code)
			}
		}
	}

	// Direct loopback POST /api/admin/buff-91 without X-Admin-Key or with wrong X-Admin-Key must return 403.
	for _, key := range []string{"", strings.Repeat("0", 64)} {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/buff-91", strings.NewReader(`{"profile_id":1}`))
		req.RemoteAddr = "127.0.0.1:50000"
		if key != "" {
			req.Header.Set("X-Admin-Key", key)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST /api/admin/buff-91 key=%q status = %d, want 403", key, rec.Code)
		}
	}
}
