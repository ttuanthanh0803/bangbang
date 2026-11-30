package wsbridge

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/netutil"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
)

// AuthResolver resolves a browser session cookie from cache or persistent storage.
type AuthResolver interface {
	ResolveCookie(ctx context.Context, cookie string) (session.SessionEntry, bool, error)
}

// FrameHandler handles validated Sixcube frames for a single WebSocket client session.
type FrameHandler interface {
	HandleFrame(ctx context.Context, cs *session.ClientSession, role, username string, boundProfile int64, bound bool, f protocol.Frame) error
}

// Config configures WebSocket connection bounds and rate limits.
type Config struct {
	MaxConnsPerIP     int
	ConnectRatePerMin int
	MaxSendBytes      int64
	IdleTimeout       time.Duration
	CookieName        string
	TrustedProxies    []netip.Prefix
}

// DefaultConfig returns production WebSocket transport defaults.
func DefaultConfig() Config {
	return Config{
		MaxConnsPerIP:     30,
		ConnectRatePerMin: 60,
		MaxSendBytes:      session.DefaultMaxSendBytes,
		IdleTimeout:       session.DefaultIdleTimeout,
		CookieName:        "bb_web_session",
	}
}

// Handler upgrades /html5/ws?role=AUTH|GATE|CHAT connections into Sixcube Go sessions.
type Handler struct {
	cfg          Config
	auth         AuthResolver
	cache        *session.Cache
	lookup       SessionLookup
	frameHandler FrameHandler
	clk          clock.Clock
	logger       *slog.Logger

	mu            sync.Mutex
	closed        bool
	activeByIP    map[string]int
	connectHist   map[string][]time.Time
	lastHistSweep time.Time
	sessions      map[*session.ClientSession]struct{}
	cleanupCbs    map[*session.ClientSession][]func()
}

// NewHandler constructs a wsbridge HTTP handler.
func NewHandler(
	cfg Config,
	auth AuthResolver,
	cache *session.Cache,
	lookup SessionLookup,
	frameHandler FrameHandler,
	clk clock.Clock,
	logger *slog.Logger,
) *Handler {
	if cfg.CookieName == "" {
		cfg.CookieName = "bb_web_session"
	}
	if cfg.MaxSendBytes <= 0 {
		cfg.MaxSendBytes = session.DefaultMaxSendBytes
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = session.DefaultIdleTimeout
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{
		cfg:          cfg,
		auth:         auth,
		cache:        cache,
		lookup:       lookup,
		frameHandler: frameHandler,
		clk:          clk,
		logger:       logger,
		activeByIP:   make(map[string]int),
		connectHist:  make(map[string][]time.Time),
		sessions:     make(map[*session.ClientSession]struct{}),
		cleanupCbs:   make(map[*session.ClientSession][]func()),
	}
}

// RegisterCleanup binds a cleanup hook invoked once cs finishes.
func (h *Handler) RegisterCleanup(cs *session.ClientSession, fn func()) {
	if fn == nil {
		return
	}
	h.mu.Lock()
	if _, ok := h.sessions[cs]; !ok {
		h.mu.Unlock()
		fn()
		return
	}
	h.cleanupCbs[cs] = append(h.cleanupCbs[cs], fn)
	h.mu.Unlock()
}

// CloseAll disconnects all active WebSocket client sessions and waits for their goroutines to exit.
func (h *Handler) CloseAll() {
	h.mu.Lock()
	h.closed = true
	list := make([]*session.ClientSession, 0, len(h.sessions))
	for cs := range h.sessions {
		list = append(list, cs)
	}
	h.mu.Unlock()

	for _, cs := range list {
		cs.Close(websocket.StatusGoingAway, "Server shutting down")
	}
	for _, cs := range list {
		cs.Wait()
	}
}

// ServeHTTP authenticates, checks origin/role/limits, upgrades WS, sends 0x0000 handshake, and loops.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	cookieVal := ""
	if c, err := r.Cookie(h.cfg.CookieName); err == nil {
		cookieVal = strings.TrimSpace(c.Value)
	}
	if cookieVal == "" || h.auth == nil {
		http.Error(w, "Login required", http.StatusUnauthorized)
		return
	}

	if !h.sameOrigin(r) {
		http.Error(w, "Same-origin page required", http.StatusForbidden)
		return
	}

	role, ok := parseRole(r)
	if !ok {
		http.Error(w, "A single AUTH, GATE or CHAT role is required", http.StatusBadRequest)
		return
	}

	entry, active, err := h.auth.ResolveCookie(r.Context(), cookieVal)
	if err != nil {
		http.Error(w, "Session service unavailable", http.StatusServiceUnavailable)
		return
	}
	if !active || entry.Username == "" {
		http.Error(w, "Login required", http.StatusUnauthorized)
		return
	}

	ip := netutil.ExtractHTTPClientIP(r, h.cfg.TrustedProxies)
	if !h.acquireIPSlot(ip) {
		http.Error(w, "Too many connections", http.StatusTooManyRequests)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// Same-origin is already strictly validated above.
		InsecureSkipVerify: true,
	})
	if err != nil {
		h.releaseIPSlot(ip)
		return
	}
	conn.SetReadLimit(protocol.MaxStreamBuffer)

	cs := session.NewClientSession(context.Background(), conn, session.ClientOptions{
		MaxSendBytes: h.cfg.MaxSendBytes,
		IdleTimeout:  h.cfg.IdleTimeout,
		Cookie:       cookieVal,
		Username:     entry.Username,
		Cache:        h.cache,
	})
	if !h.trackSession(cs) {
		cs.Close(websocket.StatusGoingAway, "Server shutting down")
		cs.Wait()
		h.releaseIPSlot(ip)
		return
	}

	// Send the Flash CNetConnection 0x0000 header expected by www/html5/sixcube.js on connect.
	if err := cs.Send(protocol.HandshakeBytes); err != nil {
		cs.Close(websocket.StatusInternalError, "Handshake send failed")
		cs.Wait()
		h.untrackSession(cs, ip)
		return
	}

	guard := NewNativeGuard(role, entry.Username, h.lookup)
	cs.StartRead(func(payload []byte) (websocket.StatusCode, string, error) {
		if _, stillActive, resolveErr := h.auth.ResolveCookie(cs.Context(), cookieVal); resolveErr != nil {
			return websocket.StatusInternalError, "Session service unavailable", resolveErr
		} else if !stillActive {
			return websocket.StatusPolicyViolation, "Web session expired", context.Canceled
		}
		frames, feedErr := guard.Feed(cs.Context(), payload)
		if feedErr != nil {
			if ge, ok := feedErr.(*GuardError); ok {
				return ge.Code, ge.Message, feedErr
			}
			return websocket.StatusPolicyViolation, feedErr.Error(), feedErr
		}
		if h.frameHandler != nil {
			profileID, bound := guard.BoundProfile()
			for _, f := range frames {
				if err := h.frameHandler.HandleFrame(cs.Context(), cs, role, entry.Username, profileID, bound, f); err != nil {
					if ge, ok := err.(*GuardError); ok {
						return ge.Code, ge.Message, err
					}
					return websocket.StatusPolicyViolation, err.Error(), err
				}
			}
		}
		return 0, "", nil
	})

	cs.Wait()
	h.untrackSession(cs, ip)
}

func (h *Handler) acquireIPSlot(ip string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.clk.Now()
	if h.lastHistSweep.IsZero() || now.Sub(h.lastHistSweep) >= time.Minute {
		staleCutoff := now.Add(-2 * time.Minute)
		for k, times := range h.connectHist {
			if len(times) == 0 || times[len(times)-1].Before(staleCutoff) {
				delete(h.connectHist, k)
			}
		}
		h.lastHistSweep = now
	}

	if h.cfg.ConnectRatePerMin > 0 {
		cutoff := now.Add(-time.Minute)
		hist := h.connectHist[ip]
		idx := 0
		for idx < len(hist) && hist[idx].Before(cutoff) {
			idx++
		}
		hist = append([]time.Time(nil), hist[idx:]...)
		if len(hist) >= h.cfg.ConnectRatePerMin {
			h.connectHist[ip] = hist
			return false
		}
		h.connectHist[ip] = append(hist, now)
	}

	if h.cfg.MaxConnsPerIP > 0 && h.activeByIP[ip] >= h.cfg.MaxConnsPerIP {
		return false
	}
	h.activeByIP[ip]++
	return true
}

func (h *Handler) releaseIPSlot(ip string) {
	h.mu.Lock()
	if cur := h.activeByIP[ip]; cur <= 1 {
		delete(h.activeByIP, ip)
	} else {
		h.activeByIP[ip] = cur - 1
	}
	h.mu.Unlock()
}

func (h *Handler) trackSession(cs *session.ClientSession) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	h.sessions[cs] = struct{}{}
	return true
}

func (h *Handler) untrackSession(cs *session.ClientSession, ip string) {
	h.mu.Lock()
	delete(h.sessions, cs)
	cbs := h.cleanupCbs[cs]
	delete(h.cleanupCbs, cs)
	if cur := h.activeByIP[ip]; cur <= 1 {
		delete(h.activeByIP, ip)
	} else {
		h.activeByIP[ip] = cur - 1
	}
	h.mu.Unlock()

	for _, fn := range cbs {
		fn()
	}
}

func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (h *Handler) sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	host := r.Host
	if origin == "" || host == "" {
		return false
	}
	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}
	scheme := "http"
	remoteAddr, remoteOK := netutil.ParseRemoteAddrIP(r.RemoteAddr)
	if r.TLS != nil {
		scheme = "https"
	} else if isLoopbackRemote(r.RemoteAddr) || (remoteOK && netutil.IsTrustedAddr(remoteAddr, h.cfg.TrustedProxies)) {
		xfp := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]))
		if xfp == "http" || xfp == "https" {
			scheme = xfp
		}
	}
	return parsed.Scheme == scheme &&
		strings.EqualFold(parsed.Host, host) &&
		parsed.User == nil &&
		strings.TrimRight(parsed.Path, "/") == "" &&
		parsed.RawQuery == "" &&
		parsed.Fragment == ""
}

func parseRole(r *http.Request) (string, bool) {
	if r.URL.Path != "/html5/ws" {
		return "", false
	}
	q := r.URL.Query()
	if len(q) != 1 {
		return "", false
	}
	vals, ok := q["role"]
	if !ok || len(vals) != 1 {
		return "", false
	}
	if !protocol.IsValidRole(vals[0]) {
		return "", false
	}
	return vals[0], true
}

func remoteIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(remoteAddr)
}
