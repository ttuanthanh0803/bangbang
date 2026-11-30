package lobby

import (
	"context"
	"encoding/binary"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bangbang/server-go/internal/app/rooms"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
)

type scaleLoadMetrics struct {
	decodeErrors     atomic.Int64
	s1724Count       atomic.Int64
	maxS1724Wire     atomic.Int64
	maxS1724Rooms    atomic.Int64
	s60007Count      atomic.Int64
	maxS60007Payload atomic.Int64
	flashS60007Count atomic.Int64
}

func updateMaxAtomic(target *atomic.Int64, val int64) {
	for {
		cur := target.Load()
		if val <= cur || target.CompareAndSwap(cur, val) {
			return
		}
	}
}

type loadSinkConn struct {
	isRoomsV1Sub bool
	metrics      *scaleLoadMetrics
	dec          protocol.StreamDecoder
	readCh       chan struct{}
	closeOnce    sync.Once
}

func newLoadSinkConn(isRoomsV1Sub bool, m *scaleLoadMetrics) *loadSinkConn {
	return &loadSinkConn{
		isRoomsV1Sub: isRoomsV1Sub,
		metrics:      m,
		readCh:       make(chan struct{}),
	}
}

func (c *loadSinkConn) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	select {
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	case <-c.readCh:
		return 0, nil, context.Canceled
	}
}

func (c *loadSinkConn) Write(_ context.Context, _ websocket.MessageType, p []byte) error {
	frames, err := c.dec.Feed(p)
	if err != nil {
		c.metrics.decodeErrors.Add(1)
		return err
	}
	for _, fr := range frames {
		switch fr.MsgID {
		case protocol.MsgSHallDisplayList:
			c.metrics.s1724Count.Add(1)
			wireBytes := int64(protocol.HeaderSize + len(fr.Payload))
			updateMaxAtomic(&c.metrics.maxS1724Wire, wireBytes)
			if len(fr.Payload) >= 2 {
				roomsCnt := int64(binary.LittleEndian.Uint16(fr.Payload[:2]))
				updateMaxAtomic(&c.metrics.maxS1724Rooms, roomsCnt)
			}
		case protocol.MsgSRoomsV1Reply:
			c.metrics.s60007Count.Add(1)
			updateMaxAtomic(&c.metrics.maxS60007Payload, int64(len(fr.Payload)))
			if !c.isRoomsV1Sub {
				c.metrics.flashS60007Count.Add(1)
			}
		}
	}
	return nil
}

func (c *loadSinkConn) Close(_ websocket.StatusCode, _ string) error {
	c.closeOnce.Do(func() {
		close(c.readCh)
	})
	return nil
}

func TestRoomsHub2000CCUNoBroadcastStorm(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 2000 CCU rooms.Hub load test in -short mode")
	}
	clk := clock.NewFake(time.Unix(1794000000, 0))
	svc := NewService(nil, nil, nil, session.NewCache(), session.NewOnlineRegistry(), clk, nil, "127.0.0.1", 49119)
	metrics := &scaleLoadMetrics{}

	const (
		totalPeers   = 2000
		roomsV1Subs  = 400
		hallWatchers = 200
		totalRooms   = 350
		basePID      = int64(100001)
	)

	type peerHandle struct {
		pid  int64
		gen  string
		cs   *session.ClientSession
		conn *loadSinkConn
	}
	peers := make([]peerHandle, totalPeers)
	for i := 0; i < totalPeers; i++ {
		pid := basePID + int64(i)
		subV1 := i < roomsV1Subs
		conn := newLoadSinkConn(subV1, metrics)
		cs := session.NewClientSession(context.Background(), conn, session.ClientOptions{})
		gen, err := svc.roomHub.Register(rooms.PeerProfile{
			ProfileID: pid,
			CharUUID:  fmt.Sprintf("char-%d", pid),
			Name:      fmt.Sprintf("P%04d", i),
			Level:     15,
			TankID:    10000001,
			TankLevel: 5,
			Status:    "lobby",
		})
		if err != nil {
			t.Fatalf("Register(%d): %v", i, err)
		}
		svc.connMu.Lock()
		svc.peerSessions[pid] = cs
		svc.peerGens[pid] = gen
		svc.connMu.Unlock()
		if subV1 {
			svc.markRoomsV1Subscribed(cs)
		}
		if i < hallWatchers {
			svc.setHallWatcher(pid, true)
		}
		peers[i] = peerHandle{pid: pid, gen: gen, cs: cs, conn: conn}
	}

	// Drain initial PeerCount check.
	if got := svc.roomHub.PeerCount(); got != totalPeers {
		t.Fatalf("initial PeerCount = %d, want %d", got, totalPeers)
	}

	// Create 350 waiting rooms using peers[0..349] (keeping open/locked/full variety).
	roomCodes := make([]string, 0, totalRooms)
	for i := 0; i < totalRooms; i++ {
		cfg := rooms.RoomConfig{
			Name:       fmt.Sprintf("ScaleRoom-%03d", i),
			MapID:      19,
			Mode:       1,
			ModeKey:    "pk_robo",
			RoomType:   1,
			MaxPlayers: 10,
			MinPlayers: 1,
		}
		if i%5 == 0 {
			cfg.Password = 1234
		} else if i%7 == 0 {
			cfg.MaxPlayers = 1
		}
		view, err := svc.roomHub.Create(peers[i].pid, peers[i].gen, cfg, nil)
		if err != nil {
			t.Fatalf("Create room %d: %v", i, err)
		}
		if cfg.Password == 0 && cfg.MaxPlayers > 1 {
			roomCodes = append(roomCodes, view.Code)
		}
	}

	// Run parallel join/ready/leave operations + flushRoomEvents + S1724 hall queries.
	var opWg sync.WaitGroup
	var flushSamples []time.Duration
	var flushMu sync.Mutex

	// Workers joining/toggling ready/leaving using peers[350..949].
	const workerGroups = 20
	for g := 0; g < workerGroups; g++ {
		gIdx := g
		opWg.Add(1)
		go func() {
			defer opWg.Done()
			start := totalRooms + gIdx*30
			for step := 0; step < 30; step++ {
				ph := peers[start+step]
				code := roomCodes[(gIdx*30+step)%len(roomCodes)]
				if _, err := svc.roomHub.Join(ph.pid, ph.gen, code, nil); err == nil {
					_, _ = svc.roomHub.Command(ph.pid, ph.gen, rooms.RoomsV1Request{
						RequestID: fmt.Sprintf("r-%d-%d", ph.pid, step),
						Action:    "ready",
					}, nil, nil, nil)
					_ = svc.roomHub.Leave(ph.pid, ph.gen)
				}
			}
		}()
	}

	// Hall display S1724 requests + periodic flushRoomEvents on lobby peers[1000..1999].
	opWg.Add(1)
	go func() {
		defer opWg.Done()
		payload := []byte{1, 0, 0, 0, 0}
		for i := 0; i < 60; i++ {
			ph := peers[1000+(i*7)%1000]
			if err := svc.handleHallDisplay(ph.cs, payload); err != nil {
				t.Errorf("handleHallDisplay(%d): %v", i, err)
			}
			t0 := time.Now()
			svc.flushRoomEvents(0)
			d := time.Since(t0)
			flushMu.Lock()
			flushSamples = append(flushSamples, d)
			flushMu.Unlock()
		}
	}()

	opWg.Wait()
	svc.flushRoomEvents(0)
	time.Sleep(50 * time.Millisecond)

	// Disconnect all 2,000 peers and assert GC drops h.peers to 0.
	for _, ph := range peers {
		svc.unregisterPeerSession(ph.pid, ph.cs)
		ph.cs.Close(websocket.StatusNormalClosure, "load test done")
	}
	for _, ph := range peers {
		ph.cs.Wait()
	}
	svc.flushRoomEvents(0)

	sort.Slice(flushSamples, func(i, j int) bool { return flushSamples[i] < flushSamples[j] })
	p50Flush := flushSamples[len(flushSamples)/2]
	p99Flush := flushSamples[len(flushSamples)*99/100]

	t.Logf("2000 CCU rooms.Hub: S1724=%d maxWire=%dB maxRooms=%d S60007=%d maxV1Payload=%dB flashS60007=%d flushP50=%s flushP99=%s finalPeers=%d",
		metrics.s1724Count.Load(),
		metrics.maxS1724Wire.Load(),
		metrics.maxS1724Rooms.Load(),
		metrics.s60007Count.Load(),
		metrics.maxS60007Payload.Load(),
		metrics.flashS60007Count.Load(),
		p50Flush,
		p99Flush,
		svc.roomHub.PeerCount(),
	)

	if metrics.decodeErrors.Load() != 0 {
		t.Fatalf("unexpected frame decode errors: %d", metrics.decodeErrors.Load())
	}
	if metrics.s1724Count.Load() < 50 {
		t.Fatalf("expected >=50 S1724 responses, got %d", metrics.s1724Count.Load())
	}
	if metrics.maxS1724Wire.Load() > protocol.MaxFrameSize {
		t.Fatalf("S1724 wire size %d exceeded MaxFrameSize %d", metrics.maxS1724Wire.Load(), protocol.MaxFrameSize)
	}
	if metrics.maxS1724Rooms.Load() > 300 {
		t.Fatalf("S1724 room count %d exceeded cap 300", metrics.maxS1724Rooms.Load())
	}
	if metrics.maxS60007Payload.Load() >= rooms.MaxReplyBytes {
		t.Fatalf("S60007 payload %d >= RoomsV1MaxReplyBytes %d", metrics.maxS60007Payload.Load(), rooms.MaxReplyBytes)
	}
	if metrics.flashS60007Count.Load() != 0 {
		t.Fatalf("expected 0 S60007 packets sent to non-subscribed Flash peers, got %d", metrics.flashS60007Count.Load())
	}
	if got := svc.roomHub.PeerCount(); got != 0 {
		t.Fatalf("expected rooms.Hub PeerCount() == 0 after 2000 disconnects, got %d", got)
	}
}
