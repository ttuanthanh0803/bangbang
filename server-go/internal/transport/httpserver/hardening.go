package httpserver

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/netutil"
)

const (
	defaultRateLimitRPS   = 20.0
	defaultRateLimitBurst = 40
	bucketIdleTTL         = 5 * time.Minute
	bucketCleanupEvery    = 256
	readyCheckTimeout     = 2 * time.Second
)

// HardeningConfig configures HTTP hardening middleware, health/readiness probes,
// and Prometheus metrics exposition.
type HardeningConfig struct {
	RateLimitRPS      float64
	RateLimitBurst    int
	DisableRateLimit  bool
	TrustProxyHeaders bool
	TrustedProxies    []netip.Prefix
	Clock             clock.Clock
	Pool              *pgxpool.Pool
	ReadyCheck        func(ctx context.Context) error
	Metrics           *HardeningMetrics
}

// HardeningMetrics tracks atomic counters and gauges exposed on /metrics.
type HardeningMetrics struct {
	HTTPRequestsTotal    atomic.Int64
	HTTPRateLimitedTotal atomic.Int64
	HTTP5xxTotal         atomic.Int64
	WSConnectionsActive  atomic.Int64
	WSConnectionsTotal   atomic.Int64
	ActiveMatches        atomic.Int64
}

// NewHardeningMetrics allocates a zero-initialized HardeningMetrics registry.
func NewHardeningMetrics() *HardeningMetrics {
	return &HardeningMetrics{}
}

// IncWSConnected records a newly established WebSocket session.
func (m *HardeningMetrics) IncWSConnected() {
	if m == nil {
		return
	}
	m.WSConnectionsTotal.Add(1)
	m.WSConnectionsActive.Add(1)
}

// DecWSDisconnected records a closed WebSocket session.
func (m *HardeningMetrics) DecWSDisconnected() {
	if m == nil {
		return
	}
	m.WSConnectionsActive.Add(-1)
}

// SetActiveMatches updates the active match gauge.
func (m *HardeningMetrics) SetActiveMatches(n int64) {
	if m == nil {
		return
	}
	m.ActiveMatches.Store(n)
}

type tokenBucket struct {
	tokens     float64
	lastRefill time.Time
	lastSeen   time.Time
}

type ipRateLimiter struct {
	mu       sync.Mutex
	rps      float64
	burst    float64
	clk      clock.Clock
	buckets  map[string]*tokenBucket
	requests uint64
}

func newIPRateLimiter(rps float64, burst int, clk clock.Clock) *ipRateLimiter {
	if rps <= 0 {
		rps = defaultRateLimitRPS
	}
	if burst <= 0 {
		burst = defaultRateLimitBurst
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	return &ipRateLimiter{
		rps:     rps,
		burst:   float64(burst),
		clk:     clk,
		buckets: make(map[string]*tokenBucket),
	}
}

func (l *ipRateLimiter) allow(ip string) bool {
	now := l.clk.Now()

	l.mu.Lock()
	defer l.mu.Unlock()

	l.requests++
	if l.requests%bucketCleanupEvery == 0 {
		for k, b := range l.buckets {
			if now.Sub(b.lastSeen) > bucketIdleTTL {
				delete(l.buckets, k)
			}
		}
	}

	b, ok := l.buckets[ip]
	if !ok {
		b = &tokenBucket{
			tokens:     l.burst,
			lastRefill: now,
			lastSeen:   now,
		}
		l.buckets[ip] = b
	}

	elapsed := now.Sub(b.lastRefill).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * l.rps
		if b.tokens > l.burst {
			b.tokens = l.burst
		}
		b.lastRefill = now
	}
	b.lastSeen = now

	if b.tokens < 1.0 {
		return false
	}
	b.tokens -= 1.0
	return true
}

// ClientIPWithProxy extracts the client IP from RemoteAddr, or from the leftmost
// valid IP in X-Forwarded-For when trustProxy is true.
func ClientIPWithProxy(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			for _, part := range strings.Split(xff, ",") {
				candidate := strings.TrimSpace(part)
				if ip := net.ParseIP(candidate); ip != nil {
					return ip.String()
				}
			}
		}
	}
	return ClientIP(r)
}

type statusCapturingWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusCapturingWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusCapturingWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *statusCapturingWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("underlying ResponseWriter does not support Hijack")
	}
	return hijacker.Hijack()
}

// WrapWithHardening wraps next with security headers, per-IP token-bucket rate
// limiting, /healthz + /readyz probes, and Prometheus /metrics exposition.
func WrapWithHardening(next http.Handler, cfg HardeningConfig) http.Handler {
	if cfg.Clock == nil {
		cfg.Clock = clock.NewReal()
	}
	if cfg.Metrics == nil {
		cfg.Metrics = NewHardeningMetrics()
	}
	var limiter *ipRateLimiter
	if !cfg.DisableRateLimit {
		limiter = newIPRateLimiter(cfg.RateLimitRPS, cfg.RateLimitBurst, cfg.Clock)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w)
		cfg.Metrics.HTTPRequestsTotal.Add(1)

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/healthz":
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":     true,
				"status": "alive",
			})
			return

		case r.Method == http.MethodGet && r.URL.Path == "/readyz":
			handleReadyz(w, r, cfg)
			return

		case r.Method == http.MethodGet && r.URL.Path == "/metrics":
			handleMetrics(w, cfg)
			return
		}

		if limiter != nil {
			ip := ClientIPWithProxy(r, cfg.TrustProxyHeaders)
			if len(cfg.TrustedProxies) > 0 {
				ip = netutil.ExtractHTTPClientIP(r, cfg.TrustedProxies)
			}
			if !limiter.allow(ip) {
				cfg.Metrics.HTTPRateLimitedTotal.Add(1)
				w.Header().Set("Retry-After", "1")
				writeJSON(w, http.StatusTooManyRequests, map[string]any{
					"ok":    false,
					"error": "rate limit exceeded",
				})
				return
			}
		}

		if next == nil {
			http.NotFound(w, r)
			return
		}

		sw := &statusCapturingWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		if sw.status >= http.StatusInternalServerError {
			cfg.Metrics.HTTP5xxTotal.Add(1)
		}
	})
}

func setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	w.Header().Set("Referrer-Policy", "same-origin")
}

func handleReadyz(w http.ResponseWriter, r *http.Request, cfg HardeningConfig) {
	ctx, cancel := context.WithTimeout(r.Context(), readyCheckTimeout)
	defer cancel()

	var err error
	switch {
	case cfg.ReadyCheck != nil:
		err = cfg.ReadyCheck(ctx)
	case cfg.Pool != nil:
		err = cfg.Pool.Ping(ctx)
	}

	if err != nil {
		cfg.Metrics.HTTP5xxTotal.Add(1)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok":     false,
			"status": "not_ready",
			"error":  err.Error(),
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"status": "ready",
	})
}

func handleMetrics(w http.ResponseWriter, cfg HardeningConfig) {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	var b strings.Builder
	writePromMetric(&b, "bangbang_http_requests_total", "counter", "Total HTTP requests processed.", cfg.Metrics.HTTPRequestsTotal.Load())
	writePromMetric(&b, "bangbang_http_rate_limited_total", "counter", "Total HTTP requests rejected with 429.", cfg.Metrics.HTTPRateLimitedTotal.Load())
	writePromMetric(&b, "bangbang_http_5xx_total", "counter", "Total HTTP 5xx responses.", cfg.Metrics.HTTP5xxTotal.Load())
	writePromMetric(&b, "bangbang_ws_connections_active", "gauge", "Current active WebSocket connections.", cfg.Metrics.WSConnectionsActive.Load())
	writePromMetric(&b, "bangbang_ws_connections_total", "counter", "Total WebSocket connections accepted.", cfg.Metrics.WSConnectionsTotal.Load())
	writePromMetric(&b, "bangbang_active_matches", "gauge", "Current active arena matches.", cfg.Metrics.ActiveMatches.Load())
	writePromMetric(&b, "go_goroutines", "gauge", "Number of goroutines that currently exist.", int64(runtime.NumGoroutine()))
	writePromMetric(&b, "go_memstats_alloc_bytes", "gauge", "Number of bytes allocated and still in use.", int64(mem.Alloc))
	writePromMetric(&b, "go_memstats_heap_inuse_bytes", "gauge", "Number of heap bytes that are in use.", int64(mem.HeapInuse))
	writePromMetric(&b, "go_memstats_sys_bytes", "gauge", "Number of bytes obtained from system.", int64(mem.Sys))

	if cfg.Pool != nil {
		st := cfg.Pool.Stat()
		writePromMetric(&b, "bangbang_db_pool_total_conns", "gauge", "Total connections in Postgres pool.", int64(st.TotalConns()))
		writePromMetric(&b, "bangbang_db_pool_acquired_conns", "gauge", "Acquired connections in Postgres pool.", int64(st.AcquiredConns()))
		writePromMetric(&b, "bangbang_db_pool_idle_conns", "gauge", "Idle connections in Postgres pool.", int64(st.IdleConns()))
	}

	_, _ = w.Write([]byte(b.String()))
}

func writePromMetric(b *strings.Builder, name, kind, help string, val int64) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s %s\n%s %d\n", name, help, name, kind, name, val)
}
