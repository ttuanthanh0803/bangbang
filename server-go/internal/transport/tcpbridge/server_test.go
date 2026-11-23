package tcpbridge_test

import (
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/transport/tcpbridge"
)

type stubFrameHandler struct {
	mu     sync.Mutex
	events []string
}

func (s *stubFrameHandler) HandleFrame(
	_ context.Context,
	cs *session.ClientSession,
	role string,
	username string,
	boundProfile int64,
	bound bool,
	f protocol.Frame,
) error {
	s.mu.Lock()
	s.events = append(s.events, role+":"+username)
	s.mu.Unlock()
	if f.MsgID == protocol.MsgCVersionCheck {
		return cs.Send(protocol.EncodeVersionOK())
	}
	if f.MsgID == protocol.MsgCBind && bound && boundProfile == 42 {
		if role == protocol.RoleCHAT {
			return cs.Send(protocol.EncodeChatConnected())
		}
		return cs.Send(protocol.EncodeCharPickApproved("char-uuid-42"))
	}
	return nil
}

func TestServePolicy(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go tcpbridge.ServePolicy(ctx, ln, slog.New(slog.NewTextHandler(io.Discard, nil)))

	conn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial policy: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = io.WriteString(conn, "<policy-file-request/>\x00")
	buf, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read policy: %v", err)
	}
	if !strings.Contains(string(buf), `<allow-access-from domain="*" to-ports="*" secure="false"/>`) {
		t.Fatalf("unexpected policy response: %q", string(buf))
	}
}

func TestTCPBridgeRolesAndBind(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC))
	cache := session.NewCache()
	tok, err := cache.MintGameToken(42, "thanhssj", "cookie-1", clk.Now().Add(time.Hour), clk.Now())
	if err != nil {
		t.Fatalf("MintGameToken: %v", err)
	}

	fh := &stubFrameHandler{}
	srv := tcpbridge.NewServer(cache, fh, clk, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx, ln) }()

	// 1. AUTH role: read 2-byte handshake (0x00 0x00), then send MsgCVersionCheck with curVersion
	c1, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial auth: %v", err)
	}
	defer func() { _ = c1.Close() }()
	hs := make([]byte, 2)
	if _, err := io.ReadFull(c1, hs); err != nil || hs[0] != 0 || hs[1] != 0 {
		t.Fatalf("auth handshake = (%x, %v), want 0000", hs, err)
	}
	if _, err := c1.Write(protocol.EncodeFrame(protocol.MsgCVersionCheck, []byte("curVersion=1.0"))); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	hdr := make([]byte, 10)
	if _, err := io.ReadFull(c1, hdr); err != nil {
		t.Fatalf("read auth reply: %v", err)
	}
	if got := binary.LittleEndian.Uint16(hdr[2:4]); got != protocol.MsgSVersionOK {
		t.Fatalf("auth reply msgID = %d, want %d", got, protocol.MsgSVersionOK)
	}

	// 2. GATE role: read 2-byte handshake, send MsgCVersionCheck (no curVersion) -> MsgCBind
	c2, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial gate: %v", err)
	}
	defer func() { _ = c2.Close() }()
	if _, err := io.ReadFull(c2, hs); err != nil || hs[0] != 0 || hs[1] != 0 {
		t.Fatalf("gate handshake = (%x, %v), want 0000", hs, err)
	}
	if _, err := c2.Write(protocol.EncodeFrame(protocol.MsgCVersionCheck, []byte{0, 0})); err != nil {
		t.Fatalf("write gate ver: %v", err)
	}
	if _, err := io.ReadFull(c2, hdr); err != nil {
		t.Fatalf("read gate ver reply: %v", err)
	}
	w := protocol.NewWriter(8)
	w.WriteU32(tok)
	w.WriteU32(42)
	if _, err := c2.Write(protocol.EncodeFrame(protocol.MsgCBind, w.Bytes())); err != nil {
		t.Fatalf("write gate bind: %v", err)
	}
	var lbuf [2]byte
	if _, err := io.ReadFull(c2, lbuf[:]); err != nil {
		t.Fatalf("read gate bind len: %v", err)
	}
	n := int(lbuf[0]) | int(lbuf[1])<<8
	rest := make([]byte, n)
	copy(rest[:2], lbuf[:])
	if _, err := io.ReadFull(c2, rest[2:]); err != nil {
		t.Fatalf("read gate bind body: %v", err)
	}
	if got := binary.LittleEndian.Uint16(rest[2:4]); got != protocol.MsgSCharPickApproved {
		t.Fatalf("gate bind reply msgID = %d, want %d", got, protocol.MsgSCharPickApproved)
	}
}
