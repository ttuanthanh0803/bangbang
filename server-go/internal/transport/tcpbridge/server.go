// Package tcpbridge serves the native Flash Sixcube TCP protocol and Flash socket policy server.
package tcpbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"runtime/debug"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/netutil"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/transport/wsbridge"
)

const (
	flashPolicyResponse = "<?xml version=\"1.0\"?><cross-domain-policy><allow-access-from domain=\"*\" to-ports=\"*\" secure=\"false\"/></cross-domain-policy>\x00"
	policyRequestPrefix = "<policy-file-request"
)

// Config configures PROXY protocol parsing and per-IP connection/rate limits for tcpbridge.
type Config struct {
	TrustedProxies    []netip.Prefix
	ProxyProtocol     bool
	MaxConnsPerIP     int
	ConnectRatePerMin int
}

// DefaultConfig returns production defaults for tcpbridge.
func DefaultConfig() Config {
	return Config{
		MaxConnsPerIP:     30,
		ConnectRatePerMin: 60,
	}
}

type ipGuard struct {
	mu                sync.Mutex
	maxConnsPerIP     int
	connectRatePerMin int
	activeByIP        map[string]int
	connectHist       map[string][]time.Time
	lastHistSweep     time.Time
}

func newIPGuard(cfg Config) *ipGuard {
	return &ipGuard{
		maxConnsPerIP:     cfg.MaxConnsPerIP,
		connectRatePerMin: cfg.ConnectRatePerMin,
		activeByIP:        make(map[string]int),
		connectHist:       make(map[string][]time.Time),
	}
}

func (g *ipGuard) acquire(ip string, now time.Time) bool {
	if g == nil || (g.maxConnsPerIP <= 0 && g.connectRatePerMin <= 0) {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.lastHistSweep.IsZero() || now.Sub(g.lastHistSweep) >= time.Minute {
		staleCutoff := now.Add(-2 * time.Minute)
		for k, times := range g.connectHist {
			if len(times) == 0 || times[len(times)-1].Before(staleCutoff) {
				delete(g.connectHist, k)
			}
		}
		g.lastHistSweep = now
	}

	if g.connectRatePerMin > 0 {
		cutoff := now.Add(-time.Minute)
		hist := g.connectHist[ip]
		idx := 0
		for idx < len(hist) && hist[idx].Before(cutoff) {
			idx++
		}
		hist = append([]time.Time(nil), hist[idx:]...)
		if len(hist) >= g.connectRatePerMin {
			g.connectHist[ip] = hist
			return false
		}
		g.connectHist[ip] = append(hist, now)
	}

	if g.maxConnsPerIP > 0 && g.activeByIP[ip] >= g.maxConnsPerIP {
		return false
	}
	g.activeByIP[ip]++
	return true
}

func (g *ipGuard) release(ip string) {
	if g == nil || (g.maxConnsPerIP <= 0 && g.connectRatePerMin <= 0) {
		return
	}
	g.mu.Lock()
	if cur := g.activeByIP[ip]; cur <= 1 {
		delete(g.activeByIP, ip)
	} else {
		g.activeByIP[ip] = cur - 1
	}
	g.mu.Unlock()
}

func resolveTCPClientIP(rawConn net.Conn, cfg Config, logger *slog.Logger) (string, []byte, bool) {
	remoteAddr, parsedOK := netutil.ParseRemoteAddrIP(rawConn.RemoteAddr().String())
	clientIP := rawConn.RemoteAddr().String()
	if parsedOK {
		clientIP = remoteAddr.String()
	}
	if !cfg.ProxyProtocol || !parsedOK || !netutil.IsTrustedAddr(remoteAddr, cfg.TrustedProxies) {
		return clientIP, nil, true
	}

	_ = rawConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	pIP, leftover, err := netutil.ReadProxyHeader(rawConn)
	_ = rawConn.SetReadDeadline(time.Time{})
	if err != nil {
		if logger != nil {
			logger.Warn("invalid PROXY protocol header", slog.String("remote", clientIP), slog.Any("err", err))
		}
		return "", nil, false
	}
	if pIP != "" {
		clientIP = pIP
	}
	return clientIP, leftover, true
}

// ServePolicy listens on ln and answers Flash <policy-file-request/> queries until ctx is canceled.
func ServePolicy(ctx context.Context, ln net.Listener, logger *slog.Logger) {
	ServePolicyWithConfig(ctx, ln, DefaultConfig(), clock.NewReal(), logger)
}

// ServePolicyWithConfig listens on ln with optional PROXY protocol parsing and per-IP guards.
func ServePolicyWithConfig(ctx context.Context, ln net.Listener, cfg Config, clk clock.Clock, logger *slog.Logger) {
	if clk == nil {
		clk = clock.NewReal()
	}
	if logger == nil {
		logger = slog.Default()
	}
	guard := newIPGuard(cfg)
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			logger.Warn("policy accept error", slog.Any("err", err))
			continue
		}
		go handlePolicyConn(conn, cfg, guard, clk, logger)
	}
}

func handlePolicyConn(conn net.Conn, cfg Config, guard *ipGuard, clk clock.Clock, logger *slog.Logger) {
	defer func() {
		if rec := recover(); rec != nil {
			if logger != nil {
				logger.Error("policy conn panic recovered", slog.Any("err", rec), slog.String("stack", string(debug.Stack())))
			}
		}
		_ = conn.Close()
	}()
	clientIP, leftover, ok := resolveTCPClientIP(conn, cfg, logger)
	if !ok {
		return
	}
	if !guard.acquire(clientIP, clk.Now()) {
		return
	}
	defer guard.release(clientIP)

	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if len(leftover) == 0 {
		buf := make([]byte, 64)
		_, _ = conn.Read(buf)
	}
	_, _ = io.WriteString(conn, flashPolicyResponse)
}

// Server accepts native Flash Sixcube TCP connections and dispatches frames to lobby.Service.
type Server struct {
	cache        *session.Cache
	frameHandler wsbridge.FrameHandler
	clk          clock.Clock
	logger       *slog.Logger
	cfg          Config
	guard        *ipGuard

	mu         sync.Mutex
	closed     bool
	sessions   map[*session.ClientSession]struct{}
	cleanupCbs map[*session.ClientSession][]func()
}

// NewServer constructs a Sixcube TCP Server.
func NewServer(cache *session.Cache, frameHandler wsbridge.FrameHandler, clk clock.Clock, logger *slog.Logger) *Server {
	cfg := DefaultConfig()
	return NewServerWithConfig(cache, frameHandler, clk, logger, cfg)
}

// NewServerWithConfig constructs a Sixcube TCP Server with explicit transport guard settings.
func NewServerWithConfig(cache *session.Cache, frameHandler wsbridge.FrameHandler, clk clock.Clock, logger *slog.Logger, cfg Config) *Server {
	if clk == nil {
		clk = clock.NewReal()
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		cache:        cache,
		frameHandler: frameHandler,
		clk:          clk,
		logger:       logger,
		cfg:          cfg,
		guard:        newIPGuard(cfg),
		sessions:     make(map[*session.ClientSession]struct{}),
		cleanupCbs:   make(map[*session.ClientSession][]func()),
	}
}

// SetConfig updates PROXY protocol and per-IP guard configuration prior to Serve.
func (s *Server) SetConfig(cfg Config) {
	s.mu.Lock()
	s.cfg = cfg
	s.guard = newIPGuard(cfg)
	s.mu.Unlock()
}

// HasSession reports whether cs is currently managed by this TCP server.
func (s *Server) HasSession(cs *session.ClientSession) bool {
	s.mu.Lock()
	_, ok := s.sessions[cs]
	s.mu.Unlock()
	return ok
}

// RegisterCleanup binds a cleanup hook invoked once cs finishes.
func (s *Server) RegisterCleanup(cs *session.ClientSession, fn func()) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	if _, ok := s.sessions[cs]; !ok {
		s.mu.Unlock()
		fn()
		return
	}
	s.cleanupCbs[cs] = append(s.cleanupCbs[cs], fn)
	s.mu.Unlock()
}

// Serve accepts connections on ln until ctx is canceled.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			s.logger.Warn("sixcube tcp accept error", slog.Any("err", err))
			continue
		}
		go s.handleConn(ctx, conn)
	}
}

// CloseAll disconnects all active TCP sessions and waits for them to finish.
func (s *Server) CloseAll() {
	s.mu.Lock()
	s.closed = true
	list := make([]*session.ClientSession, 0, len(s.sessions))
	for cs := range s.sessions {
		list = append(list, cs)
	}
	s.mu.Unlock()
	for _, cs := range list {
		cs.Close(websocket.StatusGoingAway, "server shutdown")
	}
	for _, cs := range list {
		cs.Wait()
	}
}

func (s *Server) handleConn(ctx context.Context, rawConn net.Conn) {
	defer func() {
		if rec := recover(); rec != nil {
			s.logger.Error("sixcube tcp conn panic recovered", slog.Any("err", rec), slog.String("stack", string(debug.Stack())))
			_ = rawConn.Close()
		}
	}()
	if tc, ok := rawConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	s.mu.Lock()
	cfg := s.cfg
	guard := s.guard
	s.mu.Unlock()

	clientIP, prebuf, ok := resolveTCPClientIP(rawConn, cfg, s.logger)
	if !ok {
		_ = rawConn.Close()
		return
	}
	if !guard.acquire(clientIP, s.clk.Now()) {
		s.logger.Warn("sixcube tcp connection rate/conn limit exceeded", slog.String("client_ip", clientIP))
		_ = rawConn.Close()
		return
	}
	defer guard.release(clientIP)

	// Peek up to 60ms for an immediate Flash <policy-file-request/> probe before
	// sending the 2-byte CNetConnection encryption handshake (0x00 0x00).
	probe := make([]byte, 256)
	deadline := time.Now().Add(60 * time.Millisecond)
	if len(prebuf) == 0 {
		_ = rawConn.SetReadDeadline(deadline)
		n, err := rawConn.Read(probe)
		if n > 0 {
			prebuf = append(prebuf, probe[:n]...)
		} else {
			_ = rawConn.SetReadDeadline(time.Time{})
			if err != nil {
				if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
					_ = rawConn.Close()
					return
				}
			}
		}
	}
	if len(prebuf) > 0 {
		for prebuf[0] == '<' && !bytes.Contains(prebuf, []byte{0}) && len(prebuf) < 64 && time.Now().Before(deadline) {
			_ = rawConn.SetReadDeadline(deadline)
			more, rErr := rawConn.Read(probe)
			if more > 0 {
				prebuf = append(prebuf, probe[:more]...)
			}
			if rErr != nil {
				break
			}
		}
		_ = rawConn.SetReadDeadline(time.Time{})
		if bytes.Contains(prebuf, []byte(policyRequestPrefix)) {
			_ = rawConn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			_, _ = io.WriteString(rawConn, flashPolicyResponse)
			_ = rawConn.Close()
			return
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = rawConn.Close()
		return
	}
	s.mu.Unlock()

	_ = rawConn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if _, err := rawConn.Write(protocol.HandshakeBytes); err != nil {
		_ = rawConn.Close()
		return
	}
	_ = rawConn.SetWriteDeadline(time.Time{})

	wrapped := &tcpWSConn{
		conn:         rawConn,
		reader:       io.MultiReader(bytes.NewReader(prebuf), rawConn),
		idleTimeout:  session.DefaultIdleTimeout,
		writeTimeout: session.DefaultWriteTimeout,
	}
	cs := session.NewClientSession(ctx, wrapped, session.ClientOptions{
		MaxSendBytes: session.DefaultMaxSendBytes,
		IdleTimeout:  session.DefaultIdleTimeout,
		WriteTimeout: session.DefaultWriteTimeout,
	})

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cs.Close(websocket.StatusGoingAway, "server shutdown")
		cs.Wait()
		return
	}
	s.sessions[cs] = struct{}{}
	s.mu.Unlock()

	defer func() {
		cs.Close(websocket.StatusNormalClosure, "")
		cs.Wait()
		s.mu.Lock()
		delete(s.sessions, cs)
		cbs := s.cleanupCbs[cs]
		delete(s.cleanupCbs, cs)
		s.mu.Unlock()
		for _, fn := range cbs {
			fn()
		}
	}()

	var role string
	var username string
	var boundProfile int64
	var bound bool

	cs.StartRead(func(payload []byte) (websocket.StatusCode, string, error) {
		if len(payload) < protocol.HeaderSize {
			return websocket.StatusUnsupportedData, "Invalid Sixcube frame", protocol.ErrInvalidFrameLen
		}
		f := protocol.Frame{
			MsgID:   binary.LittleEndian.Uint16(payload[2:4]),
			Payload: payload[protocol.HeaderSize:],
		}

		if role == "" {
			switch {
			case f.MsgID == protocol.MsgCBind:
				role = protocol.RoleCHAT
			case f.MsgID == protocol.MsgCVersionCheck && bytes.Contains(f.Payload, []byte("curVersion")):
				role = protocol.RoleAUTH
			case f.MsgID == protocol.MsgCLogin:
				role = protocol.RoleAUTH
			case f.MsgID == protocol.MsgCVersionCheck || f.MsgID == protocol.MsgCPing:
				role = protocol.RoleGATE
			default:
				role = protocol.RoleGATE
			}
			s.logger.Info("flash tcp socket role",
				slog.String("remote", rawConn.RemoteAddr().String()),
				slog.String("client_ip", clientIP),
				slog.String("role", role),
				slog.Int("first_mid", int(f.MsgID)),
			)
		}

		if (role == protocol.RoleGATE || role == protocol.RoleCHAT) && f.MsgID == protocol.MsgCBind && !bound {
			r := protocol.NewReader(f.Payload)
			gameToken, err := r.ReadU32()
			if err != nil {
				return websocket.StatusPolicyViolation, "Invalid bind payload", err
			}
			ident32, err := r.ReadU32()
			if err != nil {
				return websocket.StatusPolicyViolation, "Invalid bind payload", err
			}
			gt, ok := s.cache.GetGameToken(gameToken, s.clk.Now())
			if !ok || gt.ProfileID != int64(ident32) {
				var errFrame []byte
				if role == protocol.RoleCHAT {
					errFrame = protocol.EncodeChatErrorInfo(protocol.ChatErrAuthInvalidKey, "")
				} else {
					errFrame = protocol.EncodeAuthError(1, "Phiên game không hợp lệ. Hãy đăng nhập lại.")
				}
				_ = rawConn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
				_, _ = rawConn.Write(errFrame)
				return websocket.StatusPolicyViolation, "Invalid game token", errors.New("invalid game token")
			}
			username = gt.Username
			boundProfile = gt.ProfileID
			bound = true
		}

		if role == protocol.RoleCHAT && !bound && f.MsgID != protocol.MsgCBind {
			return websocket.StatusPolicyViolation, "CHAT must bind a valid account session first", errors.New("unbound CHAT frame")
		}

		if role == protocol.RoleGATE && !bound &&
			f.MsgID != protocol.MsgCVersionCheck &&
			f.MsgID != protocol.MsgCBind &&
			f.MsgID != protocol.MsgCPing {
			return websocket.StatusPolicyViolation, "GATE must bind a valid account session first", errors.New("unbound GATE frame")
		}

		if err := s.frameHandler.HandleFrame(cs.Context(), cs, role, username, boundProfile, bound, f); err != nil {
			var ge *wsbridge.GuardError
			if errors.As(err, &ge) {
				return ge.Code, ge.Message, err
			}
			s.logger.Warn("flash tcp frame error",
				slog.String("role", role),
				slog.Int("mid", int(f.MsgID)),
				slog.Any("err", err),
			)
			return websocket.StatusInternalError, "Frame error", err
		}
		return websocket.StatusNormalClosure, "", nil
	})
	cs.Wait()
}

type tcpWSConn struct {
	conn         net.Conn
	reader       io.Reader
	idleTimeout  time.Duration
	writeTimeout time.Duration
}

func (c *tcpWSConn) Read(_ context.Context) (websocket.MessageType, []byte, error) {
	if c.idleTimeout > 0 {
		_ = c.conn.SetReadDeadline(time.Now().Add(c.idleTimeout))
	}
	var hdr [2]byte
	if _, err := io.ReadFull(c.reader, hdr[:]); err != nil {
		return 0, nil, err
	}
	totalLen := int(binary.LittleEndian.Uint16(hdr[:]))
	if hdr[0] == '<' && hdr[1] == 'p' {
		var prefix [len(policyRequestPrefix)]byte
		copy(prefix[:2], hdr[:])
		if _, err := io.ReadFull(c.reader, prefix[2:]); err != nil {
			return 0, nil, err
		}
		if bytes.Equal(prefix[:], []byte(policyRequestPrefix)) {
			_ = c.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			var b [1]byte
			for i := 0; i < 64; i++ {
				if _, err := c.reader.Read(b[:]); err != nil || b[0] == 0 {
					break
				}
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			_, _ = io.WriteString(c.conn, flashPolicyResponse)
			return 0, nil, io.EOF
		}
		frame := make([]byte, totalLen)
		copy(frame[:len(prefix)], prefix[:])
		if _, err := io.ReadFull(c.reader, frame[len(prefix):]); err != nil {
			return 0, nil, err
		}
		return websocket.MessageBinary, frame, nil
	}
	if totalLen < protocol.HeaderSize || totalLen > protocol.MaxFrameSize {
		return 0, nil, errors.New("invalid sixcube frame length")
	}
	frame := make([]byte, totalLen)
	copy(frame[:2], hdr[:])
	if _, err := io.ReadFull(c.reader, frame[2:]); err != nil {
		return 0, nil, err
	}
	return websocket.MessageBinary, frame, nil
}

func (c *tcpWSConn) Write(_ context.Context, _ websocket.MessageType, p []byte) error {
	if c.writeTimeout > 0 {
		_ = c.conn.SetWriteDeadline(time.Now().Add(c.writeTimeout))
	}
	_, err := c.conn.Write(p)
	return err
}

func (c *tcpWSConn) Close(_ websocket.StatusCode, _ string) error {
	return c.conn.Close()
}
