package session_test

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bangbang/server-go/internal/session"
)

type mockWSConn struct {
	readCh    chan struct{}
	writeGate chan struct{}
	closeMu   sync.Mutex
	closed    bool
	closeCode websocket.StatusCode
	closeMsg  string
}

func newMockWSConn(blockWrites bool) *mockWSConn {
	var gate chan struct{}
	if blockWrites {
		gate = make(chan struct{})
	}
	return &mockWSConn{
		readCh:    make(chan struct{}),
		writeGate: gate,
	}
}

func (m *mockWSConn) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	select {
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	case <-m.readCh:
		return 0, nil, context.Canceled
	}
}

func (m *mockWSConn) Write(ctx context.Context, _ websocket.MessageType, _ []byte) error {
	if m.writeGate != nil {
		select {
		case <-m.writeGate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (m *mockWSConn) Close(code websocket.StatusCode, reason string) error {
	m.closeMu.Lock()
	defer m.closeMu.Unlock()
	if !m.closed {
		m.closed = true
		m.closeCode = code
		m.closeMsg = reason
		close(m.readCh)
	}
	return nil
}

func (m *mockWSConn) status() (bool, websocket.StatusCode, string) {
	m.closeMu.Lock()
	defer m.closeMu.Unlock()
	return m.closed, m.closeCode, m.closeMsg
}

func TestSlowClientDoesNotBlockSenderAndDisconnects(t *testing.T) {
	conn := newMockWSConn(true)
	cs := session.NewClientSession(context.Background(), conn, session.ClientOptions{
		MaxSendBytes: 1024,
		WriteTimeout: 5 * time.Second,
	})
	cs.StartRead(nil)

	chunk := make([]byte, 512)
	// First two sends fit in <= 1024 bytes; write loop pops one (512) leaving 512 queued,
	// or stalls after first pop. Send until ErrSessionCongested with strict 100ms deadline.
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 10; i++ {
			if err := cs.Send(chunk); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()

	select {
	case err := <-done:
		if !errors.Is(err, session.ErrSessionCongested) {
			t.Fatalf("expected ErrSessionCongested, got %v", err)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("Send() blocked on slow client")
	}

	close(conn.writeGate)
	cs.Wait()
	closed, code, _ := conn.status()
	if !closed || code != websocket.StatusPolicyViolation {
		t.Fatalf("expected closed with 1008, got closed=%v code=%d", closed, code)
	}
}

func TestNoGoroutineLeaksAndPushDisconnect(t *testing.T) {
	runtime.GC()
	baseline := runtime.NumGoroutine()

	cache := session.NewCache()
	now := time.Now()
	cache.PutSession(session.SessionEntry{
		Token:     "t1",
		Username:  "bob",
		Cookie:    "c1",
		ExpiresAt: now.Add(time.Hour),
	})

	sessions := make([]*session.ClientSession, 0, 20)
	conns := make([]*mockWSConn, 0, 20)
	for i := 0; i < 20; i++ {
		conn := newMockWSConn(false)
		cs := session.NewClientSession(context.Background(), conn, session.ClientOptions{
			Cookie:   "c1",
			Username: "bob",
			Cache:    cache,
		})
		cs.StartRead(nil)
		sessions = append(sessions, cs)
		conns = append(conns, conn)
	}

	// Single push invalidation closes all 20 sessions immediately.
	cache.RevokeCookie("c1", "logged out")
	for _, cs := range sessions {
		cs.Wait()
	}
	for i, c := range conns {
		closed, code, reason := c.status()
		if !closed || code != websocket.StatusPolicyViolation || reason != "logged out" {
			t.Fatalf("conn[%d] status = (%v, %d, %q)", i, closed, code, reason)
		}
	}

	runtime.GC()
	after := runtime.NumGoroutine()
	if after > baseline+2 {
		t.Fatalf("possible goroutine leak: baseline=%d after=%d", baseline, after)
	}
}

type panicReaderConn struct {
	*mockWSConn
	sentOne bool
}

func (p *panicReaderConn) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	if !p.sentOne {
		p.sentOne = true
		return websocket.MessageBinary, []byte{1, 2, 3, 4}, nil
	}
	return p.mockWSConn.Read(ctx)
}

func TestClientSessionPanicRecoveryDoesNotCrashProcess(t *testing.T) {
	conn := &panicReaderConn{mockWSConn: newMockWSConn(false)}
	cs := session.NewClientSession(context.Background(), conn, session.ClientOptions{
		MaxSendBytes: 1024,
	})
	cs.StartRead(func(_ []byte) (websocket.StatusCode, string, error) {
		panic("boom in frame handler")
	})

	done := make(chan struct{})
	go func() {
		cs.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ClientSession did not recover and exit cleanly after panic")
	}
	closed, code, _ := conn.status()
	if !closed || code != websocket.StatusInternalError {
		t.Fatalf("expected closed with StatusInternalError, got closed=%v code=%d", closed, code)
	}
}
