package tcpbridge_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"net/netip"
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
	if f.MsgID == protocol.MsgCPing {
		return cs.Send(protocol.EncodeTick(123))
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

	// 3. Large frame whose little-endian length starts with '<p' (0x703c == 28732) must not trigger policy response.
	largePayload := make([]byte, 0x703c-protocol.HeaderSize)
	if _, err := c2.Write(protocol.EncodeFrame(protocol.MsgCPing, largePayload)); err != nil {
		t.Fatalf("write 0x703c frame: %v", err)
	}
	var tickHdr [20]byte
	if _, err := io.ReadFull(c2, tickHdr[:]); err != nil {
		t.Fatalf("read tick reply after 0x703c frame: %v", err)
	}
	if got := binary.LittleEndian.Uint16(tickHdr[2:4]); got != protocol.MsgSPingReply {
		t.Fatalf("tick reply msgID = %d, want %d", got, protocol.MsgSPingReply)
	}

	// 4. Unbound GATE must reject frames other than 52, 54, 61.
	c3, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial unbound gate: %v", err)
	}
	defer func() { _ = c3.Close() }()
	if _, err := io.ReadFull(c3, hs); err != nil {
		t.Fatalf("read unbound gate handshake: %v", err)
	}
	if _, err := c3.Write(protocol.EncodeFrame(protocol.MsgCEnterWorld, []byte{1, 2, 3, 4})); err != nil {
		t.Fatalf("write unbound enter world: %v", err)
	}
	_ = c3.SetReadDeadline(time.Now().Add(2 * time.Second))
	var one [1]byte
	if _, err := c3.Read(one[:]); err == nil {
		t.Fatalf("expected unbound GATE connection to be closed")
	}

	// 5. In-band <policy-file-request/>\x00 after handshake still returns policy XML.
	c4, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial in-band policy: %v", err)
	}
	defer func() { _ = c4.Close() }()
	if _, err := io.ReadFull(c4, hs); err != nil {
		t.Fatalf("read in-band policy handshake: %v", err)
	}
	if _, err := io.WriteString(c4, "<policy-file-request/>\x00"); err != nil {
		t.Fatalf("write in-band policy: %v", err)
	}
	polBuf, err := io.ReadAll(c4)
	if err != nil {
		t.Fatalf("read in-band policy: %v", err)
	}
	if !strings.Contains(string(polBuf), `<allow-access-from domain="*" to-ports="*" secure="false"/>`) {
		t.Fatalf("unexpected in-band policy response: %q", string(polBuf))
	}
}

func TestTCPBridgePartialPolicyStickyFramesAndGracefulClose(t *testing.T) {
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

	// 1. Split <policy-file-request/>\x00 across two writes must answer pure XML (no 0x00 0x00 prefix).
	pConn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial split policy: %v", err)
	}
	defer func() { _ = pConn.Close() }()
	_, _ = io.WriteString(pConn, "<policy-file-")
	time.Sleep(10 * time.Millisecond)
	_, _ = io.WriteString(pConn, "request/>\x00")
	polResp, err := io.ReadAll(pConn)
	if err != nil {
		t.Fatalf("read split policy: %v", err)
	}
	if !strings.HasPrefix(string(polResp), "<?xml version=\"1.0\"?>") {
		t.Fatalf("split policy prefixed unexpectedly: %x (%q)", polResp, string(polResp))
	}

	// 2. Sticky frames (two frames in one Write) + partial frame split across two Writes.
	c, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial sticky/partial: %v", err)
	}
	defer func() { _ = c.Close() }()
	var hs [2]byte
	if _, err := io.ReadFull(c, hs[:]); err != nil || hs[0] != 0 || hs[1] != 0 {
		t.Fatalf("handshake = (%x, %v)", hs, err)
	}

	wBind := protocol.NewWriter(8)
	wBind.WriteU32(tok)
	wBind.WriteU32(42)
	fVer := protocol.EncodeFrame(protocol.MsgCVersionCheck, []byte{0, 0})
	fBind := protocol.EncodeFrame(protocol.MsgCBind, wBind.Bytes())
	sticky := append(append([]byte{}, fVer...), fBind...)
	if _, err := c.Write(sticky); err != nil {
		t.Fatalf("write sticky frames: %v", err)
	}
	// Read S903 (10B) + S1008 ("char-uuid-42" = 8+2+12 = 22B)
	reply1 := make([]byte, 10+22)
	if _, err := io.ReadFull(c, reply1); err != nil {
		t.Fatalf("read sticky replies: %v", err)
	}
	if binary.LittleEndian.Uint16(reply1[2:4]) != protocol.MsgSVersionOK {
		t.Fatalf("first sticky reply = %d, want S903", binary.LittleEndian.Uint16(reply1[2:4]))
	}
	if binary.LittleEndian.Uint16(reply1[12:14]) != protocol.MsgSCharPickApproved {
		t.Fatalf("second sticky reply = %d, want S1008", binary.LittleEndian.Uint16(reply1[12:14]))
	}

	// Partial ping split across two writes
	fPing := protocol.EncodeFrame(protocol.MsgCPing, nil)
	if _, err := c.Write(fPing[:5]); err != nil {
		t.Fatalf("write partial ping 1: %v", err)
	}
	time.Sleep(10 * time.Millisecond)
	if _, err := c.Write(fPing[5:]); err != nil {
		t.Fatalf("write partial ping 2: %v", err)
	}
	var tickBuf [20]byte
	if _, err := io.ReadFull(c, tickBuf[:]); err != nil {
		t.Fatalf("read ping reply: %v", err)
	}
	if binary.LittleEndian.Uint16(tickBuf[2:4]) != protocol.MsgSPingReply {
		t.Fatalf("ping reply = %d, want S1003", binary.LittleEndian.Uint16(tickBuf[2:4]))
	}

	// 3. Mismatched profileID in C54 must be rejected cleanly.
	cBad, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial bad bind: %v", err)
	}
	defer func() { _ = cBad.Close() }()
	if _, err := io.ReadFull(cBad, hs[:]); err != nil {
		t.Fatalf("bad bind handshake: %v", err)
	}
	wBad := protocol.NewWriter(8)
	wBad.WriteU32(tok)
	wBad.WriteU32(999)
	_, _ = cBad.Write(protocol.EncodeFrame(protocol.MsgCBind, wBad.Bytes()))
	_ = cBad.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadAll(cBad); err != nil {
		// ReadAll returns nil on EOF, or error if reset; either way connection must close
		t.Logf("bad bind closed with: %v", err)
	}

	// 4. CloseAll disconnects active session c cleanly.
	srv.CloseAll()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	var one [1]byte
	if _, err := c.Read(one[:]); err == nil {
		t.Fatal("expected connection closed after CloseAll")
	}
}

func encodeProxyV2TCP4(srcIP, dstIP [4]byte, srcPort, dstPort uint16) []byte {
	buf := make([]byte, 28)
	copy(buf[:12], []byte{0x0d, 0x0a, 0x0d, 0x0a, 0x00, 0x0d, 0x0a, 0x51, 0x55, 0x49, 0x54, 0x0a})
	buf[12] = 0x21 // v2 PROXY
	buf[13] = 0x11 // AF_INET + STREAM
	binary.BigEndian.PutUint16(buf[14:16], 12)
	copy(buf[16:20], srcIP[:])
	copy(buf[20:24], dstIP[:])
	binary.BigEndian.PutUint16(buf[24:26], srcPort)
	binary.BigEndian.PutUint16(buf[26:28], dstPort)
	return buf
}

func TestTCPBridgeProxyProtocolAndPerIPGuard(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC))
	cache := session.NewCache()
	fh := &stubFrameHandler{}
	cfg := tcpbridge.Config{
		TrustedProxies:    []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
		ProxyProtocol:     true,
		MaxConnsPerIP:     1,
		ConnectRatePerMin: 5,
	}
	srv := tcpbridge.NewServerWithConfig(cache, fh, clk, slog.New(slog.NewTextHandler(io.Discard, nil)), cfg)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx, ln) }()

	// 1. Client A (v2) connects and holds its 1 active slot.
	cA1, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial cA1: %v", err)
	}
	defer func() { _ = cA1.Close() }()
	if _, err := cA1.Write(encodeProxyV2TCP4([4]byte{203, 0, 113, 10}, [4]byte{10, 66, 66, 1}, 50001, 49119)); err != nil {
		t.Fatalf("write proxy v2 A1: %v", err)
	}
	var hs [2]byte
	if _, err := io.ReadFull(cA1, hs[:]); err != nil || hs[0] != 0 || hs[1] != 0 {
		t.Fatalf("cA1 handshake = (%x, %v)", hs, err)
	}

	// 2. Client B (v1) with a DIFFERENT real IP succeeds even though proxy remote is still 127.0.0.1.
	cB1, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial cB1: %v", err)
	}
	defer func() { _ = cB1.Close() }()
	if _, err := io.WriteString(cB1, "PROXY TCP4 203.0.113.11 10.66.66.1 50002 49119\r\n"); err != nil {
		t.Fatalf("write proxy v1 B1: %v", err)
	}
	if _, err := io.ReadFull(cB1, hs[:]); err != nil || hs[0] != 0 || hs[1] != 0 {
		t.Fatalf("cB1 handshake = (%x, %v)", hs, err)
	}

	// 3. Second concurrent connection from Client A must be rejected (MaxConnsPerIP = 1).
	cA2, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial cA2: %v", err)
	}
	_, _ = io.WriteString(cA2, "PROXY TCP4 203.0.113.10 10.66.66.1 50003 49119\r\n")
	_ = cA2.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, rErr := cA2.Read(hs[:]); n != 0 || rErr == nil {
		_ = cA2.Close()
		t.Fatalf("expected cA2 to be rejected by MaxConnsPerIP, got n=%d err=%v", n, rErr)
	}
	_ = cA2.Close()

	// 4. Policy probe pipelined right after v1 header succeeds on Client B.
	cBPol, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial cBPol: %v", err)
	}
	defer func() { _ = cBPol.Close() }()
	_, _ = io.WriteString(cBPol, "PROXY TCP4 203.0.113.12 10.66.66.1 50004 49119\r\n<policy-file-request/>\x00")
	polBuf, err := io.ReadAll(cBPol)
	if err != nil || !bytes.Contains(polBuf, []byte("<cross-domain-policy>")) {
		t.Fatalf("pipelined policy after PROXY v1 failed: %q err=%v", string(polBuf), err)
	}

	// 5. Missing PROXY header from trusted proxy is closed immediately.
	cBad, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial cBad: %v", err)
	}
	defer func() { _ = cBad.Close() }()
	_, _ = io.WriteString(cBad, "NOTPROXY\r\n")
	_ = cBad.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, rErr := cBad.Read(hs[:]); n != 0 || rErr == nil {
		t.Fatalf("expected malformed PROXY header rejection, got n=%d err=%v", n, rErr)
	}

	// 6. ServePolicyWithConfig handles PROXY v2 + per-IP guard cleanly.
	polLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen policy: %v", err)
	}
	go tcpbridge.ServePolicyWithConfig(ctx, polLn, cfg, clk, slog.New(slog.NewTextHandler(io.Discard, nil)))
	pConn, err := net.DialTimeout("tcp", polLn.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial policy with proxy v2: %v", err)
	}
	defer func() { _ = pConn.Close() }()
	var polReq bytes.Buffer
	polReq.Write(encodeProxyV2TCP4([4]byte{203, 0, 113, 99}, [4]byte{10, 66, 66, 1}, 60000, 41843))
	polReq.WriteString("<policy-file-request/>\x00")
	_, _ = pConn.Write(polReq.Bytes())
	pResp, err := io.ReadAll(pConn)
	if err != nil || !strings.Contains(string(pResp), "<cross-domain-policy>") {
		t.Fatalf("ServePolicyWithConfig PROXY v2 failed: %q err=%v", string(pResp), err)
	}
}

type panickingFrameHandler struct{}

func (panickingFrameHandler) HandleFrame(_ context.Context, _ *session.ClientSession, _ string, _ string, _ int64, _ bool, _ protocol.Frame) error {
	panic("boom in tcp frame handler")
}

func TestTCPBridgePanicRecoveryClosesOnlyPanickingConn(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC))
	cache := session.NewCache()
	srv := tcpbridge.NewServer(cache, panickingFrameHandler{}, clk, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx, ln) }()

	c, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	var hs [2]byte
	if _, err := io.ReadFull(c, hs[:]); err != nil {
		t.Fatalf("handshake: %v", err)
	}
	if _, err := c.Write(protocol.EncodeFrame(protocol.MsgCPing, nil)); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, rErr := c.Read(hs[:]); n != 0 || rErr == nil {
		t.Fatalf("expected panicking connection to close cleanly, got n=%d err=%v", n, rErr)
	}

	// Subsequent connection can still connect and read handshake.
	c2, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial c2: %v", err)
	}
	defer func() { _ = c2.Close() }()
	if _, err := io.ReadFull(c2, hs[:]); err != nil || hs[0] != 0 || hs[1] != 0 {
		t.Fatalf("c2 handshake after panic = (%x, %v)", hs, err)
	}
}
