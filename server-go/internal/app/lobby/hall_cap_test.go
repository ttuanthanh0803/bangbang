package lobby

import (
	"context"
	"encoding/binary"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bangbang/server-go/internal/app/rooms"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
)

type captureWSConn struct {
	mu     sync.Mutex
	sent   [][]byte
	readCh chan struct{}
	closed bool
}

func newCaptureWSConn() *captureWSConn {
	return &captureWSConn{readCh: make(chan struct{})}
}

func (c *captureWSConn) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	select {
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	case <-c.readCh:
		return 0, nil, context.Canceled
	}
}

func (c *captureWSConn) Write(_ context.Context, _ websocket.MessageType, p []byte) error {
	cp := append([]byte(nil), p...)
	c.mu.Lock()
	c.sent = append(c.sent, cp)
	c.mu.Unlock()
	return nil
}

func (c *captureWSConn) Close(_ websocket.StatusCode, _ string) error {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.readCh)
	}
	c.mu.Unlock()
	return nil
}

func (c *captureWSConn) drainFrames(t *testing.T) []protocol.Frame {
	t.Helper()
	// Wait briefly for writeLoop to flush queued sends.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		n := len(c.sent)
		c.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	c.mu.Lock()
	raw := c.sent
	c.sent = nil
	c.mu.Unlock()

	var dec protocol.StreamDecoder
	var out []protocol.Frame
	for _, chunk := range raw {
		frames, err := dec.Feed(chunk)
		if err != nil {
			t.Fatalf("StreamDecoder.Feed: %v", err)
		}
		out = append(out, frames...)
	}
	return out
}

func TestHandleHallDisplayCapsAt300RoomsAndPrioritizesOpenUnlocked(t *testing.T) {
	clk := clock.NewFake(time.Unix(1794000000, 0))
	svc := NewService(nil, nil, nil, session.NewCache(), session.NewOnlineRegistry(), clk, nil, "127.0.0.1", 49119)

	// Create 1,500 rooms: first 1,200 are full (MaxPlayers: 1) or password-locked;
	// last 300 are open and unlocked so prioritization must bring those 300 to the front.
	for i := 1; i <= 1500; i++ {
		pid := int64(10000 + i)
		gen, err := svc.roomHub.Register(rooms.PeerProfile{ProfileID: pid, Name: fmt.Sprintf("P%d", i)})
		if err != nil {
			t.Fatalf("Register(%d): %v", i, err)
		}
		cfg := rooms.RoomConfig{
			Name:       fmt.Sprintf("Room-%04d", i),
			MapID:      101,
			Mode:       1,
			ModeKey:    "pk_robo",
			RoomType:   1,
			MaxPlayers: 10,
			MinPlayers: 1,
		}
		if i <= 600 {
			cfg.MaxPlayers = 1 // full immediately upon creator join
		} else if i <= 1200 {
			cfg.Password = 1234 // password-locked
		}
		if _, err := svc.roomHub.Create(pid, gen, cfg, nil); err != nil {
			t.Fatalf("Create(%d): %v", i, err)
		}
	}

	conn := newCaptureWSConn()
	cs := session.NewClientSession(context.Background(), conn, session.ClientOptions{})
	defer func() {
		cs.Close(websocket.StatusNormalClosure, "")
		cs.Wait()
	}()

	payload := []byte{1, 0, 0, 0, 0} // reqType=1, site=0
	if err := svc.handleHallDisplay(cs, payload); err != nil {
		t.Fatalf("handleHallDisplay: %v", err)
	}
	frames := conn.drainFrames(t)
	if len(frames) != 1 || frames[0].MsgID != protocol.MsgSHallDisplayList {
		t.Fatalf("got %d frames, want 1 S1724", len(frames))
	}
	wireSize := protocol.HeaderSize + len(frames[0].Payload)
	if wireSize > protocol.MaxFrameSize {
		t.Fatalf("S1724 wire size %d > MaxFrameSize", wireSize)
	}
	roomCount := int(binary.LittleEndian.Uint16(frames[0].Payload[:2]))
	if roomCount != 300 {
		t.Fatalf("roomCount = %d, want 300", roomCount)
	}

	// Verify first decoded room is open & unlocked (MaxNum == 10, IsValidate == 0).
	r := protocol.NewReader(frames[0].Payload[2:])
	_, _ = r.ReadU32() // roomID
	num, _ := r.ReadU32()
	maxNum, _ := r.ReadU32()
	_, _ = r.ReadU32() // mapID
	_, _ = r.ReadU32() // mode
	_, _ = r.ReadU8()  // state
	isValidate, _ := r.ReadU8()
	if num >= maxNum || isValidate != 0 {
		t.Fatalf("expected prioritized open unlocked room first, got num=%d max=%d isValidate=%d", num, maxNum, isValidate)
	}
}

func TestHallWatchersAutoUnwatchOnRoomTransition(t *testing.T) {
	clk := clock.NewFake(time.Unix(1794000000, 0))
	svc := NewService(nil, nil, nil, session.NewCache(), session.NewOnlineRegistry(), clk, nil, "127.0.0.1", 49119)

	pid := int64(50001)
	gen, err := svc.roomHub.Register(rooms.PeerProfile{ProfileID: pid, Name: "WatcherOne"})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	conn := newCaptureWSConn()
	cs := session.NewClientSession(context.Background(), conn, session.ClientOptions{})
	defer func() {
		cs.Close(websocket.StatusNormalClosure, "")
		cs.Wait()
	}()
	svc.connMu.Lock()
	svc.peerSessions[pid] = cs
	svc.peerGens[pid] = gen
	svc.connMu.Unlock()

	// Client opens Hall player list (MsgCPlayerList type=1).
	w := protocol.NewWriter(5)
	w.WriteU8(1)
	w.WriteI32(0)
	if err := svc.handleRoomFrame(context.Background(), cs, pid, protocol.Frame{MsgID: protocol.MsgCPlayerList, Payload: w.Bytes()}); err != nil {
		t.Fatalf("MsgCPlayerList: %v", err)
	}
	svc.connMu.Lock()
	watchingBefore := svc.hallWatchers[pid]
	svc.connMu.Unlock()
	if !watchingBefore {
		t.Fatal("expected hallWatchers[pid] == true after C604 type=1")
	}

	// Client creates a Team PvE room via MsgCRoomCreate (C600) without sending MsgCOutHall.
	wc := protocol.NewWriter(32)
	wc.WriteU8(3) // ROOM_TEAM_PVE
	wc.WriteU8(0)
	wc.WriteU32(201)
	wc.WriteU32(0)
	wc.WritePString("PvE")
	if err := svc.handleRoomFrame(context.Background(), cs, pid, protocol.Frame{MsgID: protocol.MsgCRoomCreate, Payload: wc.Bytes()}); err != nil {
		t.Fatalf("MsgCRoomCreate: %v", err)
	}
	svc.connMu.Lock()
	watchingAfter := svc.hallWatchers[pid]
	svc.connMu.Unlock()
	if watchingAfter {
		t.Fatal("expected hallWatchers[pid] == false after entering room")
	}
}

func TestFlashTCPSessionDoesNotReceiveS60007(t *testing.T) {
	clk := clock.NewFake(time.Unix(1794000000, 0))
	svc := NewService(nil, nil, nil, session.NewCache(), session.NewOnlineRegistry(), clk, nil, "127.0.0.1", 49119)

	pid := int64(60001)
	gen, err := svc.roomHub.Register(rooms.PeerProfile{ProfileID: pid, Name: "FlashTCPUser"})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	conn := newCaptureWSConn()
	cs := session.NewClientSession(context.Background(), conn, session.ClientOptions{})
	defer func() {
		cs.Close(websocket.StatusNormalClosure, "")
		cs.Wait()
	}()
	svc.connMu.Lock()
	svc.peerSessions[pid] = cs
	svc.peerGens[pid] = gen
	svc.connMu.Unlock()

	// Create room via Flash binary C600 without ever sending C60006.
	wc := protocol.NewWriter(32)
	wc.WriteU8(1)
	wc.WriteU8(0)
	wc.WriteU32(19)
	wc.WriteU32(0)
	wc.WritePString("FlashOnly")
	if err := svc.handleRoomFrame(context.Background(), cs, pid, protocol.Frame{MsgID: protocol.MsgCRoomCreate, Payload: wc.Bytes()}); err != nil {
		t.Fatalf("MsgCRoomCreate: %v", err)
	}
	frames := conn.drainFrames(t)
	if len(frames) == 0 {
		t.Fatal("expected Flash room frames (S1700), got 0")
	}
	for _, fr := range frames {
		if fr.MsgID == protocol.MsgSRoomsV1Reply {
			t.Fatalf("Flash TCP session without C60006 unexpectedly received S60007")
		}
	}
}
