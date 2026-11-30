package session

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	// DefaultMaxSendBytes caps buffered outbound WebSocket bytes per client at 4 MiB.
	DefaultMaxSendBytes = 4 * 1024 * 1024
	// DefaultIdleTimeout closes silent client connections after 90 seconds, matching html5_bridge.py.
	DefaultIdleTimeout = 90 * time.Second
	// DefaultWriteTimeout bounds a single socket write syscall before declaring the client stalled.
	DefaultWriteTimeout = 10 * time.Second
)

var (
	// ErrSessionClosed is returned when sending on an already-closed ClientSession.
	ErrSessionClosed = errors.New("client session closed")
	// ErrSessionCongested is returned when a slow client exceeds MaxSendBytes.
	ErrSessionCongested = errors.New("client send buffer exceeded limit")
)

// WSConn abstracts a WebSocket connection for production (*websocket.Conn) and tests.
type WSConn interface {
	Read(ctx context.Context) (websocket.MessageType, []byte, error)
	Write(ctx context.Context, typ websocket.MessageType, p []byte) error
	Close(code websocket.StatusCode, reason string) error
}

// ClientOptions configures bounds and callbacks for a ClientSession.
type ClientOptions struct {
	MaxSendBytes int64
	IdleTimeout  time.Duration
	WriteTimeout time.Duration
	Cookie       string
	Username     string
	Cache        *Cache
}

// ClientSession owns one WebSocket connection with exactly 1 read goroutine,
// 1 write goroutine, byte-bounded outbound buffering, and instant cache revocation.
type ClientSession struct {
	conn         WSConn
	maxSendBytes int64
	idleTimeout  time.Duration
	writeTimeout time.Duration

	ctx    context.Context
	cancel context.CancelFunc

	mu          sync.Mutex
	queue       [][]byte
	queuedBytes int64
	closed      bool
	closeCode   websocket.StatusCode
	closeReason string

	notifyCh chan struct{}
	closeCh  chan struct{}

	closeOnce sync.Once
	wg        sync.WaitGroup
	unsub     func()
}

// NewClientSession wraps conn and starts its write loop; call StartRead to run the read loop.
func NewClientSession(parentCtx context.Context, conn WSConn, opts ClientOptions) *ClientSession {
	if opts.MaxSendBytes <= 0 {
		opts.MaxSendBytes = DefaultMaxSendBytes
	}
	if opts.IdleTimeout <= 0 {
		opts.IdleTimeout = DefaultIdleTimeout
	}
	if opts.WriteTimeout <= 0 {
		opts.WriteTimeout = DefaultWriteTimeout
	}

	ctx, cancel := context.WithCancel(parentCtx)
	s := &ClientSession{
		conn:         conn,
		maxSendBytes: opts.MaxSendBytes,
		idleTimeout:  opts.IdleTimeout,
		writeTimeout: opts.WriteTimeout,
		ctx:          ctx,
		cancel:       cancel,
		closeCode:    websocket.StatusNormalClosure,
		notifyCh:     make(chan struct{}, 1),
		closeCh:      make(chan struct{}),
	}

	if opts.Cache != nil && (opts.Cookie != "" || opts.Username != "") {
		s.unsub = opts.Cache.Subscribe(opts.Cookie, opts.Username, func(reason string) {
			if reason == "" {
				reason = "Web session expired"
			}
			s.Close(websocket.StatusPolicyViolation, reason)
		})
	}

	s.wg.Add(1)
	go s.writeLoop()
	return s
}

// StartRead launches the single read goroutine feeding binary payloads to onBinary.
func (s *ClientSession) StartRead(onBinary func(payload []byte) (websocket.StatusCode, string, error)) {
	s.wg.Add(1)
	go s.readLoop(onBinary)
}

// Context returns the session lifecycle context, canceled on Close.
func (s *ClientSession) Context() context.Context {
	return s.ctx
}

// Send enqueues data for asynchronous writing. It never blocks senders; if queued bytes
// would exceed MaxSendBytes, the slow client is closed immediately and ErrSessionCongested is returned.
func (s *ClientSession) Send(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	msg := make([]byte, len(data))
	copy(msg, data)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrSessionClosed
	}
	if s.queuedBytes+int64(len(msg)) > s.maxSendBytes {
		s.mu.Unlock()
		s.Close(websocket.StatusPolicyViolation, "Slow client buffer overflow")
		return ErrSessionCongested
	}
	s.queue = append(s.queue, msg)
	s.queuedBytes += int64(len(msg))
	s.mu.Unlock()

	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
	return nil
}

// Close initiates clean WebSocket shutdown with code and reason (safe to call concurrently).
func (s *ClientSession) Close(code websocket.StatusCode, reason string) {
	s.closeOnce.Do(func() {
		if len(reason) > 100 {
			reason = reason[:100]
		}
		s.mu.Lock()
		s.closed = true
		s.closeCode = code
		s.closeReason = reason
		s.queue = nil
		s.queuedBytes = 0
		s.mu.Unlock()

		if s.unsub != nil {
			s.unsub()
		}
		close(s.closeCh)
	})
}

// Wait blocks until both the read and write goroutines have exited.
func (s *ClientSession) Wait() {
	s.wg.Wait()
}

func (s *ClientSession) popNext() ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || len(s.queue) == 0 {
		return nil, false
	}
	msg := s.queue[0]
	s.queue[0] = nil
	s.queue = s.queue[1:]
	if len(s.queue) == 0 {
		s.queue = nil
	}
	s.queuedBytes -= int64(len(msg))
	return msg, true
}

func (s *ClientSession) writeLoop() {
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("client session writeLoop panic recovered", slog.Any("err", rec), slog.String("stack", string(debug.Stack())))
			s.Close(websocket.StatusInternalError, "internal error")
			_ = s.conn.Close(websocket.StatusInternalError, "internal error")
			s.cancel()
		}
		s.wg.Done()
	}()
	for {
		for {
			msg, ok := s.popNext()
			if !ok {
				break
			}
			writeCtx, cancel := context.WithTimeout(s.ctx, s.writeTimeout)
			err := s.conn.Write(writeCtx, websocket.MessageBinary, msg)
			cancel()
			if err != nil {
				s.Close(websocket.StatusInternalError, "Write failed")
				_ = s.conn.Close(websocket.StatusInternalError, "Write failed")
				s.cancel()
				return
			}
		}

		select {
		case <-s.notifyCh:
		case <-s.closeCh:
			s.mu.Lock()
			code := s.closeCode
			reason := s.closeReason
			s.mu.Unlock()
			_ = s.conn.Close(code, reason)
			s.cancel()
			return
		}
	}
}

func (s *ClientSession) readLoop(onBinary func(payload []byte) (websocket.StatusCode, string, error)) {
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("client session readLoop panic recovered", slog.Any("err", rec), slog.String("stack", string(debug.Stack())))
			s.Close(websocket.StatusInternalError, "internal error")
		}
		s.wg.Done()
	}()
	for {
		readCtx, cancel := context.WithTimeout(s.ctx, s.idleTimeout)
		typ, payload, err := s.conn.Read(readCtx)
		cancel()
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) && s.ctx.Err() == nil {
				s.Close(websocket.StatusGoingAway, "Connection idle timeout")
			} else {
				s.Close(websocket.StatusNormalClosure, "")
			}
			return
		}
		if typ != websocket.MessageBinary {
			s.Close(websocket.StatusUnsupportedData, "Binary messages required")
			return
		}
		if onBinary != nil {
			code, reason, handleErr := onBinary(payload)
			if handleErr != nil {
				if code == 0 {
					code = websocket.StatusPolicyViolation
				}
				if reason == "" {
					reason = handleErr.Error()
				}
				s.Close(code, reason)
				return
			}
		}
	}
}
