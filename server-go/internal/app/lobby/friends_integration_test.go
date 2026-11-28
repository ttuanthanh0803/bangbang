package lobby_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/app/lobby"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/transport/tcpbridge"
)

func sendGatePayload(t *testing.T, c *tcpFlashClient, msgID uint16, payload []byte) {
	t.Helper()
	if _, err := c.gateConn.Write(protocol.EncodeFrame(msgID, payload)); err != nil {
		t.Fatalf("sendGate(%s, %d): %v", c.name, msgID, err)
	}
}

func TestTCPFriendsAndBlacklistEndToEnd(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	catalog := loadRealCatalog(t)
	clk := clock.NewFake(time.Date(2026, 11, 27, 16, 30, 0, 0, time.UTC))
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

	alice := connectTCPFlashClient(t, ctx, ln.Addr().String(), authSvc, "friend_alice")
	bob := connectTCPFlashClient(t, ctx, ln.Addr().String(), authSvc, "friend_bob")

	// 1. Alice sends C750 RequestAddFriend to Bob.
	w := protocol.NewWriter(32)
	w.WritePString(bob.name)
	w.WriteU8(1)
	sendGatePayload(t, alice, protocol.MsgCRequestAddFriend, w.Bytes())

	aliceChat := readTCPFramesUntil(t, alice.chatConn, &alice.chatDec, protocol.MsgSNotifyApplyFriendResult)
	var applyRes uint8
	for _, f := range aliceChat {
		if f.MsgID == protocol.MsgSNotifyApplyFriendResult {
			applyRes = f.Payload[0]
		}
	}
	if applyRes != protocol.ApplyFriendOK {
		t.Fatalf("ApplyFriendResult = %d, want %d", applyRes, protocol.ApplyFriendOK)
	}

	bobChat := readTCPFramesUntil(t, bob.chatConn, &bob.chatDec, protocol.MsgSNotifyFriendApplyCount)
	var gotCount uint8
	for _, f := range bobChat {
		if f.MsgID == protocol.MsgSNotifyFriendApplyCount {
			gotCount = f.Payload[0]
		}
	}
	if gotCount != 1 {
		t.Fatalf("Bob apply count = %d, want 1", gotCount)
	}

	// 2. Bob approves Alice's friend request via C751.
	w = protocol.NewWriter(32)
	w.WritePString(alice.charUUID)
	sendGatePayload(t, bob, protocol.MsgCApproveFriendApply, w.Bytes())

	readTCPFramesUntil(t, bob.chatConn, &bob.chatDec, protocol.MsgSNotifyFriendApplyCount)
	readTCPFramesUntil(t, alice.chatConn, &alice.chatDec, protocol.MsgSNotifyAddFriend)

	// 3. Alice refreshes friend data via C756.
	sendGatePayload(t, alice, protocol.MsgCRequestRefreshFriendData, nil)
	readTCPFramesUntil(t, alice.chatConn, &alice.chatDec, protocol.MsgSNotifyRefreshFriendData)

	// 4. Alice deletes Bob via C712 (CSOT_FRIEND = 3).
	w = protocol.NewWriter(32)
	w.WriteU32(protocol.SocialRelTypeFriend)
	w.WritePString(bob.charUUID)
	sendGatePayload(t, alice, protocol.MsgCDeleteSocialRelation, w.Bytes())

	readTCPFramesUntil(t, alice.gateConn, &alice.gateDec, protocol.MsgSRemoveSocialRelation)
	readTCPFramesUntil(t, bob.gateConn, &bob.gateDec, protocol.MsgSRemoveSocialRelation)

	// 5. Bob blacklists Alice via C701 (RELATION_TYPE_BLACK = 2).
	w = protocol.NewWriter(32)
	w.WritePString(alice.name)
	w.WriteI32(protocol.RelationTypeBlack)
	sendGatePayload(t, bob, protocol.MsgCRelationAdd, w.Bytes())
	readTCPFramesUntil(t, bob.gateConn, &bob.gateDec, protocol.MsgSRelationAdd)

	// 6. Alice tries to whisper Bob; BlockChecker must block it.
	alice.sendChat(protocol.ChatChannelPrivate, bob.name, "should be blocked")
	readTCPFramesUntil(t, alice.chatConn, &alice.chatDec, protocol.MsgSChatErrorInfo)

	// 7. Bob removes Alice from blacklist via C702.
	w = protocol.NewWriter(32)
	w.WritePString(alice.charUUID)
	w.WriteI32(protocol.RelationTypeBlack)
	sendGatePayload(t, bob, protocol.MsgCRelationDelete, w.Bytes())
	readTCPFramesUntil(t, bob.gateConn, &bob.gateDec, protocol.MsgSRelationDelete)
}

