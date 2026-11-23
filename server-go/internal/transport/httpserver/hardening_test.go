package httpserver_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/transport/httpserver"
)

func TestHardeningSecurityHeaders(t *testing.T) {
	h := httpserver.WrapWithHardening(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), httpserver.HardeningConfig{DisableRateLimit: true})

	req := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Fatalf("X-Frame-Options = %q, want SAMEORIGIN", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "same-origin" {
		t.Fatalf("Referrer-Policy = %q, want same-origin", got)
	}
}

func TestHardeningRateLimitDeterministicClock(t *testing.T) {
	fc := clock.NewFake(time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC))
	metrics := httpserver.NewHardeningMetrics()

	h := httpserver.WrapWithHardening(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), httpserver.HardeningConfig{
		RateLimitRPS:   2,
		RateLimitBurst: 3,
		Clock:          fc,
		Metrics:        metrics,
	})

	doReq := func(ip string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/test", nil)
		req.RemoteAddr = ip + ":12345"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	// Burst of 3 succeeds.
	for i := 0; i < 3; i++ {
		if code := doReq("203.0.113.10"); code != http.StatusOK {
			t.Fatalf("burst request %d = %d, want 200", i, code)
		}
	}
	// 4th request at same timestamp is rate-limited.
	if code := doReq("203.0.113.10"); code != http.StatusTooManyRequests {
		t.Fatalf("4th request = %d, want 429", code)
	}
	if got := metrics.HTTPRateLimitedTotal.Load(); got != 1 {
		t.Fatalf("HTTPRateLimitedTotal = %d, want 1", got)
	}

	// Different IP has its own independent bucket.
	if code := doReq("203.0.113.11"); code != http.StatusOK {
		t.Fatalf("other IP = %d, want 200", code)
	}

	// Advance fake clock by 500ms -> 2 RPS * 0.5s = 1 token refilled.
	fc.Advance(500 * time.Millisecond)
	if code := doReq("203.0.113.10"); code != http.StatusOK {
		t.Fatalf("refilled request = %d, want 200", code)
	}
	if code := doReq("203.0.113.10"); code != http.StatusTooManyRequests {
		t.Fatalf("exhausted again = %d, want 429", code)
	}
}

func TestHardeningXForwardedForParsing(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.5:4321"
	req.Header.Set("X-Forwarded-For", "198.51.100.42, 10.0.0.5")

	if got := httpserver.ClientIPWithProxy(req, false); got != "10.0.0.5" {
		t.Fatalf("ClientIPWithProxy(false) = %q, want 10.0.0.5", got)
	}
	if got := httpserver.ClientIPWithProxy(req, true); got != "198.51.100.42" {
		t.Fatalf("ClientIPWithProxy(true) = %q, want 198.51.100.42", got)
	}

	req.Header.Set("X-Forwarded-For", "not-an-ip, 198.51.100.77")
	if got := httpserver.ClientIPWithProxy(req, true); got != "198.51.100.77" {
		t.Fatalf("ClientIPWithProxy(true, malformed prefix) = %q, want 198.51.100.77", got)
	}
}

func TestHardeningHealthzAndReadyz(t *testing.T) {
	ready := true
	h := httpserver.WrapWithHardening(nil, httpserver.HardeningConfig{
		DisableRateLimit: true,
		ReadyCheck: func(ctx context.Context) error {
			if !ready {
				return errors.New("postgres down")
			}
			return nil
		},
	})

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"alive"`) {
		t.Fatalf("/healthz = %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ready"`) {
		t.Fatalf("/readyz (ready) = %d %s", rec.Code, rec.Body.String())
	}

	ready = false
	req = httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"not_ready"`) {
		t.Fatalf("/readyz (down) = %d %s", rec.Code, rec.Body.String())
	}
}

func TestHardeningMetricsPrometheusFormat(t *testing.T) {
	metrics := httpserver.NewHardeningMetrics()
	metrics.IncWSConnected()
	metrics.SetActiveMatches(12)

	h := httpserver.WrapWithHardening(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}), httpserver.HardeningConfig{
		DisableRateLimit: true,
		Metrics:          metrics,
	})

	// Trigger one 5xx response.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}

	// Scrape /metrics.
	mrec := httptest.NewRecorder()
	h.ServeHTTP(mrec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if mrec.Code != http.StatusOK {
		t.Fatalf("/metrics status = %d, want 200", mrec.Code)
	}
	if ct := mrec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain; version=0.0.4") {
		t.Fatalf("Content-Type = %q", ct)
	}
	body := mrec.Body.String()
	for _, expected := range []string{
		"bangbang_http_requests_total 2",
		"bangbang_http_5xx_total 1",
		"bangbang_ws_connections_active 1",
		"bangbang_ws_connections_total 1",
		"bangbang_active_matches 12",
		"go_goroutines ",
		"go_memstats_alloc_bytes ",
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("/metrics missing %q in:\n%s", expected, body)
		}
	}
}

func TestHardeningConcurrentRace(t *testing.T) {
	metrics := httpserver.NewHardeningMetrics()
	h := httpserver.WrapWithHardening(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), httpserver.HardeningConfig{
		RateLimitRPS:   100,
		RateLimitBurst: 50,
		Metrics:        metrics,
	})

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				path := "/api/ping"
				switch i % 4 {
				case 1:
					path = "/healthz"
				case 2:
					path = "/readyz"
				case 3:
					path = "/metrics"
				}
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.RemoteAddr = "192.0.2.1:9000"
				if id%2 == 0 {
					req.RemoteAddr = "192.0.2.2:9000"
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
			}
		}(g)
	}
	wg.Wait()
}
