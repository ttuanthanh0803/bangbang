package lobby_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/app/chat"
	"github.com/bangbang/server-go/internal/app/lobby"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
	"github.com/bangbang/server-go/internal/transport/tcpbridge"
)

type tcpFlashClient struct {
	t         *testing.T
	profileID int64
	charUUID  string
	name      string
	gateConn  net.Conn
	gateDec   protocol.StreamDecoder
	chatConn  net.Conn
	chatDec   protocol.StreamDecoder
}

func dialTCPConn(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	hs := make([]byte, len(protocol.HandshakeBytes))
	if _, err := io.ReadFull(conn, hs); err != nil || !bytes.Equal(hs, protocol.HandshakeBytes) {
		t.Fatalf("expected 0x0000 handshake, got (%x, %v)", hs, err)
	}
	return conn
}

func readTCPFramesUntil(t *testing.T, conn net.Conn, dec *protocol.StreamDecoder, wantMsgID uint16) []protocol.Frame {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	defer func() { _ = conn.SetReadDeadline(time.Time{}) }()
	var collected []protocol.Frame
	buf := make([]byte, 4096)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			var ids []uint16
			for _, f := range collected {
				ids = append(ids, f.MsgID)
			}
			t.Fatalf("read TCP waiting for msg %d: %v (collected=%v)", wantMsgID, err, ids)
		}
		frames, err := dec.Feed(buf[:n])
		if err != nil {
			t.Fatalf("decode TCP stream: %v", err)
		}
		collected = append(collected, frames...)
		for _, f := range frames {
			if f.MsgID == protocol.MsgSAuthError {
				t.Logf("received S902 payload=%x text=%q", f.Payload, string(f.Payload))
			}
			if f.MsgID == wantMsgID {
				return collected
			}
		}
	}
}

func connectTCPFlashClient(
	t *testing.T,
	ctx context.Context,
	addr string,
	authSvc *auth.Service,
	username string,
) *tcpFlashClient {
	t.Helper()
	if _, err := authSvc.Register(ctx, "127.0.0.1", username, "Pass123!"); err != nil {
		t.Fatalf("Register(%s): %v", username, err)
	}
	loginRes, err := authSvc.Login(ctx, "127.0.0.1", username, "Pass123!")
	if err != nil {
		t.Fatalf("Login(%s): %v", username, err)
	}
	if !loginRes.Body.Success || loginRes.Body.LoginToken == "" {
		t.Fatalf("Login(%s) failed: %+v", username, loginRes.Body)
	}
	if ent, ok, rErr := authSvc.ResolveToken(ctx, loginRes.Body.LoginToken); !ok || rErr != nil {
		t.Fatalf("ResolveToken immediately after Login failed: ok=%v err=%v ent=%+v", ok, rErr, ent)
	}

	// 1. AUTH socket.
	authConn := dialTCPConn(t, addr)
	var authDec protocol.StreamDecoder
	if _, err := authConn.Write(encodeC52("curVersion=1.0.1.8480")); err != nil {
		t.Fatal(err)
	}
	readTCPFramesUntil(t, authConn, &authDec, protocol.MsgSVersionOK)
	if _, err := authConn.Write(encodeC51(username, loginRes.Body.LoginToken)); err != nil {
		t.Fatal(err)
	}
	authFrames := readTCPFramesUntil(t, authConn, &authDec, protocol.MsgSServerList)
	var gameToken uint32
	var profileID int64
	for _, f := range authFrames {
		if f.MsgID == protocol.MsgSAuthOK {
			r := protocol.NewReader(f.Payload)
			gameToken, _ = r.ReadU32()
			_, _ = r.ReadU32()
			_, _ = r.ReadU32()
			pid32, _ := r.ReadU32()
			profileID = int64(pid32)
		}
	}
	if gameToken == 0 || profileID == 0 {
		t.Fatalf("failed to obtain gameToken/profileID for %s", username)
	}
	_ = authConn.Close()

	// 2. GATE socket.
	gateConn := dialTCPConn(t, addr)
	var gateDec protocol.StreamDecoder
	if _, err := gateConn.Write(encodeC52("1.0.1.8480")); err != nil {
		t.Fatal(err)
	}
	readTCPFramesUntil(t, gateConn, &gateDec, protocol.MsgSVersionOK)
	if _, err := gateConn.Write(encodeC54(gameToken, profileID)); err != nil {
		t.Fatal(err)
	}
	f1008 := readTCPFramesUntil(t, gateConn, &gateDec, protocol.MsgSCharPickApproved)
	rd1008 := protocol.NewReader(f1008[len(f1008)-1].Payload)
	charUUID, _ := rd1008.ReadPString()

	if _, err := gateConn.Write(encodeC56(charUUID, profileID)); err != nil {
		t.Fatal(err)
	}
	readTCPFramesUntil(t, gateConn, &gateDec, protocol.MsgSCharacterData)
	if _, err := gateConn.Write(protocol.EncodeFrame(protocol.MsgCClientReady, nil)); err != nil {
		t.Fatal(err)
	}
	readTCPFramesUntil(t, gateConn, &gateDec, protocol.MsgSInventoryList)
	if _, err := gateConn.Write(protocol.EncodeFrame(protocol.MsgCFinalSync, nil)); err != nil {
		t.Fatal(err)
	}
	readTCPFramesUntil(t, gateConn, &gateDec, protocol.MsgSNotifyQuestList)

	// 3. CHAT socket.
	chatConn := dialTCPConn(t, addr)
	var chatDec protocol.StreamDecoder
	if _, err := chatConn.Write(encodeC54(gameToken, profileID)); err != nil {
		t.Fatal(err)
	}
	readTCPFramesUntil(t, chatConn, &chatDec, protocol.MsgSChatConnected)

	return &tcpFlashClient{
		t:         t,
		profileID: profileID,
		charUUID:  charUUID,
		name:      username,
		gateConn:  gateConn,
		gateDec:   gateDec,
		chatConn:  chatConn,
		chatDec:   chatDec,
	}
}

func (c *tcpFlashClient) sendChat(ch int32, receiver, content string) {
	c.t.Helper()
	frame := protocol.EncodeChatMessage(protocol.ChatMessage{
		Contents: protocol.ChatContents{
			Channel:  ch,
			Receiver: receiver,
			Content:  content,
		},
		RecvClientTime: 1000,
	})
	if _, err := c.chatConn.Write(frame); err != nil {
		c.t.Fatalf("sendChat(%s): %v", c.name, err)
	}
}

func TestTCPChatEndToEnd(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	catalog := loadRealCatalog(t)
	clk := clock.NewFake(time.Date(2026, 11, 27, 16, 0, 0, 0, time.UTC))
	cache := session.NewCache()
	reg := session.NewOnlineRegistry()
	authSvc := auth.NewService(pool, cache, clk, auth.DefaultConfig())
	lobbySvc := lobby.NewService(pool, catalog, authSvc, cache, reg, clk, slog.New(slog.NewTextHandler(io.Discard, nil)), "127.0.0.1", 19083)
	t.Cleanup(lobbySvc.Close)

	tcpSrv := tcpbridge.NewServer(cache, lobbySvc, clk, slog.New(slog.NewTextHandler(io.Discard, nil)))
	lobbySvc.SetSessionCleanupRegistrar(tcpSrv.RegisterCleanup)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = tcpSrv.Serve(ctx, ln) }()

	// Unbound C450 must be rejected/closed.
	unboundConn := dialTCPConn(t, ln.Addr().String())
	if _, err := unboundConn.Write(protocol.EncodeChatMessage(protocol.ChatMessage{
		Contents: protocol.ChatContents{Channel: protocol.ChatChannelNormal, Content: "hi"},
	})); err != nil {
		t.Fatal(err)
	}
	_ = unboundConn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	tmp := make([]byte, 64)
	if _, err := unboundConn.Read(tmp); err == nil {
		t.Fatal("expected unbound C450 connection to be closed")
	}

	// Invalid CHAT bind (bad token) must flush S3500(ECE_AUTH_INVALID_KEY) and close.
	badChatConn := dialTCPConn(t, ln.Addr().String())
	var badChatDec protocol.StreamDecoder
	if _, err := badChatConn.Write(encodeC54(99999999, 30000800)); err != nil {
		t.Fatal(err)
	}
	badFrames := readTCPFramesUntil(t, badChatConn, &badChatDec, protocol.MsgSChatErrorInfo)
	badErr, err := protocol.DecodeChatErrorInfo(badFrames[len(badFrames)-1].Payload)
	if err != nil || badErr.ErrNo != protocol.ChatErrAuthInvalidKey {
		t.Fatalf("expected ChatErrAuthInvalidKey, got %+v (err=%v)", badErr, err)
	}

	c1 := connectTCPFlashClient(t, ctx, ln.Addr().String(), authSvc, "chat_p1")
	c2 := connectTCPFlashClient(t, ctx, ln.Addr().String(), authSvc, "chat_p2")

	// 1. CHANNEL_NORMAL over real TCP sockets.
	c1.sendChat(protocol.ChatChannelNormal, "", "Chào thế giới Flash!")
	f1 := readTCPFramesUntil(t, c1.chatConn, &c1.chatDec, protocol.MsgSChatMessage)
	f2 := readTCPFramesUntil(t, c2.chatConn, &c2.chatDec, protocol.MsgSChatMessage)
	m1, _ := protocol.DecodeChatMessage(f1[len(f1)-1].Payload)
	m2, _ := protocol.DecodeChatMessage(f2[len(f2)-1].Payload)
	if m1.Contents.Content != "Chào thế giới Flash!" || m2.Contents.Sender != "chat_p1" {
		t.Fatalf("unexpected TCP normal chat: m1=%+v m2=%+v", m1, m2)
	}

	// 2. CHANNEL_PRIVATE over real TCP sockets.
	clk.Advance(3 * time.Second)
	c1.sendChat(protocol.ChatChannelPrivate, "chat_p2", "Tin mật TCP")
	pf1 := readTCPFramesUntil(t, c1.chatConn, &c1.chatDec, protocol.MsgSChatMessage)
	pf2 := readTCPFramesUntil(t, c2.chatConn, &c2.chatDec, protocol.MsgSChatMessage)
	pm1, _ := protocol.DecodeChatMessage(pf1[len(pf1)-1].Payload)
	pm2, _ := protocol.DecodeChatMessage(pf2[len(pf2)-1].Payload)
	if pm1.Contents.ReceiverOid != uint32(c2.profileID) || pm2.Contents.Content != "Tin mật TCP" {
		t.Fatalf("unexpected TCP private chat: pm1=%+v pm2=%+v", pm1, pm2)
	}

	// 3. CHANNEL_ROOM & CHANNEL_SCENE_CAMP (prebattle) via real RoomHub.
	hub := lobbySvc.RoomHub()
	w600 := protocol.NewWriter(32)
	w600.WriteU8(1) // ROOM_FREELY
	w600.WriteU8(0) // MODE_RANDOM
	w600.WriteU32(0)
	w600.WriteU32(0)
	w600.WritePString("Chat Room")
	w600.WriteU32(0)
	if _, err := c1.gateConn.Write(protocol.EncodeFrame(protocol.MsgCRoomCreate, w600.Bytes())); err != nil {
		t.Fatal(err)
	}
	readTCPFramesUntil(t, c1.gateConn, &c1.gateDec, protocol.MsgSEnterRoomOK)
	rd, ok := hub.RoomFor(c1.profileID)
	if !ok {
		t.Fatal("expected c1 in room")
	}
	w601 := protocol.NewWriter(18)
	w601.WriteU32(rd.View.RoomID)
	w601.WriteU8(1)
	w601.WriteU8(0)
	w601.WriteU32(0)
	w601.WriteU32(0)
	w601.WriteU32(0)
	if _, err := c2.gateConn.Write(protocol.EncodeFrame(protocol.MsgCRoomJoin, w601.Bytes())); err != nil {
		t.Fatal(err)
	}
	readTCPFramesUntil(t, c2.gateConn, &c2.gateDec, protocol.MsgSEnterRoomOK)

	clk.Advance(3 * time.Second)
	c1.sendChat(protocol.ChatChannelRoom, "", "Chào phòng chờ!")
	readTCPFramesUntil(t, c1.chatConn, &c1.chatDec, protocol.MsgSChatMessage)
	readTCPFramesUntil(t, c2.chatConn, &c2.chatDec, protocol.MsgSChatMessage)

	// Prebattle CHANNEL_SCENE_CAMP (64) fallback to room camp.
	clk.Advance(3 * time.Second)
	c1.sendChat(protocol.ChatChannelSceneCamp, "", "Chọn tank nhanh!")
	readTCPFramesUntil(t, c1.chatConn, &c1.chatDec, protocol.MsgSChatMessage)

	// 4. Bugle (CHANNEL_BUGLE = 256, item 2100002): consume from DB, sync S1100(delta+snap) over GATE, broadcast S450 over CHAT.
	q := sqlcdb.New(pool)
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: c1.profileID, Container: 2, Uuid: "tcp-large-bugle", TemplateID: chat.ItemLargeBugle, Count: 2, SlotNo: 1,
	}); err != nil {
		t.Fatalf("InsertInventoryItem: %v", err)
	}
	c1.sendChat(protocol.ChatChannelBugle, "", "Loa lớn toàn server!")
	gateInvFrames := readTCPFramesUntil(t, c1.gateConn, &c1.gateDec, protocol.MsgSInventoryList)
	var sawDelta, sawSnap bool
	for _, gf := range gateInvFrames {
		if gf.MsgID == protocol.MsgSInventoryList {
			cont, items, ntype, err := protocol.ParseInventoryList(gf.Payload)
			if err == nil && cont == 2 {
				for _, it := range items {
					if it.TemplateID == uint32(chat.ItemLargeBugle) && it.Count == 1 {
						if ntype == 2 {
							sawDelta = true
						} else if ntype == 1 {
							sawSnap = true
						}
					}
				}
			}
		}
	}
	if !sawDelta && !sawSnap {
		t.Fatalf("expected large bugle count=1 on GATE S1100, got frames=%d", len(gateInvFrames))
	}
	readTCPFramesUntil(t, c1.chatConn, &c1.chatDec, protocol.MsgSChatMessage)
	readTCPFramesUntil(t, c2.chatConn, &c2.chatDec, protocol.MsgSChatMessage)
}
