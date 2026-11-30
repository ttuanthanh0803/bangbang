package lobby_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/app/lobby"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
	"github.com/bangbang/server-go/internal/transport/tcpbridge"
)

func sendGatePayload(t *testing.T, c *tcpFlashClient, msgID uint16, payload []byte) {
	t.Helper()
	if _, err := c.gateConn.Write(protocol.EncodeFrame(msgID, payload)); err != nil {
		t.Fatalf("sendGate(%s, %d): %v", c.name, msgID, err)
	}
}

func decodeBuddyBriefList(t *testing.T, payload []byte) []protocol.GuildBuddyWire {
	t.Helper()
	r := protocol.NewReader(payload)
	cnt, err := r.ReadU16()
	if err != nil {
		t.Fatalf("read buddy count: %v", err)
	}
	out := make([]protocol.GuildBuddyWire, 0, cnt)
	for i := 0; i < int(cnt); i++ {
		pid, err := r.ReadU32()
		if err != nil {
			t.Fatalf("buddy[%d] pid: %v", i, err)
		}
		uuid, _ := r.ReadPString()
		name, _ := r.ReadPString()
		_, _ = r.ReadPString() // usedName
		lvl, _ := r.ReadU8()
		sex, _ := r.ReadU8()
		conn, _ := r.ReadU8()
		state, _ := r.ReadU8()
		roomType, _ := r.ReadU8()
		vipLvl, _ := r.ReadU8()
		_, _ = r.ReadU8() // gmLevel
		eloSec, _ := r.ReadU8()
		elo, _ := r.ReadI16()
		_, _ = r.ReadU32() // sessionTime
		lastSeen, _ := r.ReadU32()
		avatar, _ := r.ReadU32()
		decID, _ := r.ReadU32()
		honorID, _ := r.ReadU32()
		boosterAtk, err := r.ReadU32()
		if err != nil {
			t.Fatalf("buddy[%d] tail: %v", i, err)
		}
		out = append(out, protocol.GuildBuddyWire{
			ProfileID:     pid,
			CharUUID:      uuid,
			Name:          name,
			Level:         lvl,
			Sex:           sex,
			Connected:     conn != 0,
			State:         state,
			RoomType:      roomType,
			VIPLevel:      vipLvl,
			ELOSectionID:  eloSec,
			ELO:           elo,
			LastSeen:      lastSeen,
			Avatar:        avatar,
			DecorateID:    decID,
			HonorID:       honorID,
			BoosterAttack: boosterAtk,
		})
	}
	return out
}

func connectWSGateAndChat(t *testing.T, ctx context.Context, srvURL, username, password string) (wsGateClient, *websocket.Conn, *protocol.StreamDecoder) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}

	regBody, _ := json.Marshal(map[string]string{"username": username, "password": password})
	resp, err := client.Post(srvURL+"/api/register", "application/json", bytesReader(regBody))
	if err != nil {
		t.Fatalf("POST /api/register (%s): %v", username, err)
	}
	_ = resp.Body.Close()

	sessResp, err := client.Post(srvURL+"/api/session", "application/json", bytesReader([]byte("{}")))
	if err != nil {
		t.Fatalf("POST /api/session (%s): %v", username, err)
	}
	var sessOut auth.ResponseBody
	if err := json.NewDecoder(sessResp.Body).Decode(&sessOut); err != nil {
		t.Fatal(err)
	}
	_ = sessResp.Body.Close()

	parsedURL, _ := url.Parse(srvURL)
	cookies := jar.Cookies(parsedURL)

	authWS := dialWS(t, ctx, srvURL, "AUTH", cookies)
	var authDec protocol.StreamDecoder
	if err := authWS.Write(ctx, websocket.MessageBinary, encodeC52("curVersion=1.0.1.8480")); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, authWS, &authDec, protocol.MsgSVersionOK)
	if err := authWS.Write(ctx, websocket.MessageBinary, encodeC51(username, sessOut.LoginToken)); err != nil {
		t.Fatal(err)
	}
	authReplies := readFramesUntil(t, ctx, authWS, &authDec, protocol.MsgSServerList)
	var gameToken uint32
	var profileID int64
	for _, f := range authReplies {
		if f.MsgID == protocol.MsgSAuthOK {
			r := protocol.NewReader(f.Payload)
			gameToken, _ = r.ReadU32()
			_, _ = r.ReadU32()
			_, _ = r.ReadU32()
			pid32, _ := r.ReadU32()
			profileID = int64(pid32)
		}
	}
	_ = authWS.Close(websocket.StatusNormalClosure, "done")

	gateWS := dialWS(t, ctx, srvURL, "GATE", cookies)
	gateDec := &protocol.StreamDecoder{}
	if err := gateWS.Write(ctx, websocket.MessageBinary, encodeC52("1.0.1.8480")); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSVersionOK)
	if err := gateWS.Write(ctx, websocket.MessageBinary, encodeC54(gameToken, profileID)); err != nil {
		t.Fatal(err)
	}
	pickFrames := readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSCharPickApproved)
	charUUID, _ := protocol.NewReader(pickFrames[len(pickFrames)-1].Payload).ReadPString()

	if err := gateWS.Write(ctx, websocket.MessageBinary, encodeC56(charUUID, profileID)); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSSettingFlags)

	if err := gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCClientReady, nil)); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSGarageList)

	chatWS := dialWS(t, ctx, srvURL, "CHAT", cookies)
	chatDec := &protocol.StreamDecoder{}
	if err := chatWS.Write(ctx, websocket.MessageBinary, encodeC54(gameToken, profileID)); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, chatWS, chatDec, protocol.MsgSNotifyFriendApplyCount)

	if err := gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCFinalSync, nil)); err != nil {
		t.Fatal(err)
	}
	if err := gateWS.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCPing, nil)); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, gateWS, gateDec, protocol.MsgSPingReply)

	return wsGateClient{profileID: profileID, charUUID: charUUID, ws: gateWS, dec: gateDec}, chatWS, chatDec
}

func bytesReader(b []byte) io.Reader {
	return &sliceReader{b: b}
}

type sliceReader struct {
	b []byte
	i int
}

func (s *sliceReader) Read(p []byte) (int, error) {
	if s.i >= len(s.b) {
		return 0, io.EOF
	}
	n := copy(p, s.b[s.i:])
	s.i += n
	return n, nil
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

func TestWSFriendsCharStatePresenceAndQuickAdd(t *testing.T) {
	t.Parallel()
	pool, _, _, _, srv, _ := setupRoomsTestServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	alice, aliceChat, aliceChatDec := connectWSGateAndChat(t, ctx, srv.URL, "ws_friend_alice", "password123")
	defer func() { _ = alice.ws.CloseNow(); _ = aliceChat.CloseNow() }()
	bob, bobChat, bobChatDec := connectWSGateAndChat(t, ctx, srv.URL, "ws_friend_bob", "password123")
	defer func() { _ = bob.ws.CloseNow(); _ = bobChat.CloseNow() }()
	charlie, charlieChat, _ := connectWSGateAndChat(t, ctx, srv.URL, "ws_friend_charlie", "password123")
	defer func() { _ = charlie.ws.CloseNow(); _ = charlieChat.CloseNow() }()

	q := sqlcdb.New(pool)
	bobProf, err := q.GetProfileByID(ctx, bob.profileID)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Alice adds Bob via WS GATE C750 (must pass NativeGuard without disconnect).
	w := protocol.NewWriter(32)
	w.WritePString(bobProf.Name)
	w.WriteU8(1)
	if err := alice.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRequestAddFriend, w.Bytes())); err != nil {
		t.Fatal(err)
	}
	aliceChatFrames := readFramesUntil(t, ctx, aliceChat, aliceChatDec, protocol.MsgSNotifyApplyFriendResult)
	var applyRes uint8
	for _, f := range aliceChatFrames {
		if f.MsgID == protocol.MsgSNotifyApplyFriendResult {
			applyRes = f.Payload[0]
		}
	}
	if applyRes != protocol.ApplyFriendOK {
		t.Fatalf("WS C750 ApplyFriendResult = %d, want %d", applyRes, protocol.ApplyFriendOK)
	}
	readFramesUntil(t, ctx, bobChat, bobChatDec, protocol.MsgSNotifyFriendApplyCount)

	// 2. Bob approves Alice via WS GATE C751.
	w = protocol.NewWriter(32)
	w.WritePString(alice.charUUID)
	if err := bob.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCApproveFriendApply, w.Bytes())); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, bobChat, bobChatDec, protocol.MsgSNotifyFriendApplyCount)
	readFramesUntil(t, ctx, aliceChat, aliceChatDec, protocol.MsgSNotifyAddFriend)

	// 3. Alice creates a room -> Bob must receive realtime S10006 with State=2 (PS_ROOM) and non-zero RoomType.
	createFrame, err := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "create", "request_id": "ws-friend-room",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.ws.Write(ctx, websocket.MessageBinary, createFrame); err != nil {
		t.Fatal(err)
	}
	readFramesUntil(t, ctx, alice.ws, alice.dec, protocol.MsgSEnterRoomOK)

	bobRefreshFrames := readFramesUntil(t, ctx, bobChat, bobChatDec, protocol.MsgSNotifyRefreshFriendData)
	var sawInRoom bool
	for _, f := range bobRefreshFrames {
		if f.MsgID == protocol.MsgSNotifyRefreshFriendData {
			for _, b := range decodeBuddyBriefList(t, f.Payload) {
				if b.CharUUID == alice.charUUID && b.Connected && b.State == 2 && b.RoomType != 0 {
					sawInRoom = true
				}
			}
		}
	}
	if !sawInRoom {
		t.Fatal("expected Bob to receive realtime S10006 with Alice State=2 (PS_ROOM) and RoomType!=0")
	}

	// 4. Bob queries Alice's state via C606 -> S1716 NotifyCharState reports State=2, RoomID!=0, RoomType!=0.
	w = protocol.NewWriter(32)
	w.WritePString(alice.charUUID)
	if err := bob.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRequestCharState, w.Bytes())); err != nil {
		t.Fatal(err)
	}
	charStateFrames := readFramesUntil(t, ctx, bob.ws, bob.dec, protocol.MsgSNotifyCharState)
	var st protocol.CharStateWire
	for _, f := range charStateFrames {
		if f.MsgID == protocol.MsgSNotifyCharState {
			r := protocol.NewReader(f.Payload)
			st.TargetUUID, _ = r.ReadPString()
			st.State, _ = r.ReadU8()
			st.RoomID, _ = r.ReadU32()
			st.RoomType, _ = r.ReadU8()
			st.SceneID, _ = r.ReadU32()
		}
	}
	if st.TargetUUID != alice.charUUID || st.State != 2 || st.RoomID == 0 || st.RoomType == 0 {
		t.Fatalf("unexpected S1716 NotifyCharState: %+v", st)
	}

	// 5. Charlie requests QuickAddFriend (C707) -> S1703 listType=11 includes Alice/Bob.
	w = protocol.NewWriter(4)
	w.WriteU32(4)
	if err := charlie.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.MsgCRequestQuickAddFriend, w.Bytes())); err != nil {
		t.Fatal(err)
	}
	quickFrames := readFramesUntil(t, ctx, charlie.ws, charlie.dec, protocol.MsgSNotifyPlayerList)
	var quickCount uint16
	var quickListType uint8
	for _, f := range quickFrames {
		if f.MsgID == protocol.MsgSNotifyPlayerList {
			r := protocol.NewReader(f.Payload)
			quickListType, _ = r.ReadU8()
			_, _ = r.ReadU8() // pageNumber
			quickCount, _ = r.ReadU16()
		}
	}
	if quickListType != protocol.PlayerListTypeQuickFriendAdd || quickCount < 2 {
		t.Fatalf("QuickAdd S1703 got listType=%d count=%d, want listType=%d count>=2", quickListType, quickCount, protocol.PlayerListTypeQuickFriendAdd)
	}
}

func TestFriendsEdgeCasesBlockingRenameAndFallback(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	catalog := loadRealCatalog(t)
	clk := clock.NewFake(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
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

	alice := connectTCPFlashClient(t, ctx, ln.Addr().String(), authSvc, "edge_alice")
	bob := connectTCPFlashClient(t, ctx, ln.Addr().String(), authSvc, "edge_bob")
	charlie := connectTCPFlashClient(t, ctx, ln.Addr().String(), authSvc, "edge_charlie")
	q := sqlcdb.New(pool)

	// 1. Blacklist clears pending apply and updates apply count; duplicate blacklist returns tip.
	w := protocol.NewWriter(32)
	w.WritePString(alice.name)
	w.WriteU8(1)
	sendGatePayload(t, charlie, protocol.MsgCRequestAddFriend, w.Bytes())
	readTCPFramesUntil(t, charlie.chatConn, &charlie.chatDec, protocol.MsgSNotifyApplyFriendResult)
	readTCPFramesUntil(t, alice.chatConn, &alice.chatDec, protocol.MsgSNotifyFriendApplyCount)

	w = protocol.NewWriter(32)
	w.WritePString(charlie.name)
	w.WriteI32(protocol.RelationTypeBlack)
	sendGatePayload(t, alice, protocol.MsgCRelationAdd, w.Bytes())
	readTCPFramesUntil(t, alice.gateConn, &alice.gateDec, protocol.MsgSRelationAdd)
	aliceApplyAfterBlack := readTCPFramesUntil(t, alice.chatConn, &alice.chatDec, protocol.MsgSNotifyFriendApplyCount)
	var cntAfterBlack uint8 = 255
	for _, f := range aliceApplyAfterBlack {
		if f.MsgID == protocol.MsgSNotifyFriendApplyCount {
			cntAfterBlack = f.Payload[0]
		}
	}
	if cntAfterBlack != 0 {
		t.Fatalf("apply count after blacklisting applicant = %d, want 0", cntAfterBlack)
	}

	// Duplicate blacklist returns GATE tip instead of duplicating S1903.
	sendGatePayload(t, alice, protocol.MsgCRelationAdd, w.Bytes())
	readTCPFramesUntil(t, alice.gateConn, &alice.gateDec, protocol.MsgSTip)

	// Remove blacklist so Charlie can test stranger rejection.
	w = protocol.NewWriter(32)
	w.WritePString(charlie.charUUID)
	w.WriteI32(protocol.RelationTypeBlack)
	sendGatePayload(t, alice, protocol.MsgCRelationDelete, w.Bytes())
	readTCPFramesUntil(t, alice.gateConn, &alice.gateDec, protocol.MsgSRelationDelete)

	// 2. CSFB_REJECT_STRANGER blocks both whisper (C450) and room invite (C717) from non-friends.
	w = protocol.NewWriter(4)
	w.WriteU32(protocol.SettingFlagRejectStranger)
	sendGatePayload(t, bob, protocol.MsgCSaveSettingFlags, w.Bytes())
	readTCPFramesUntil(t, bob.gateConn, &bob.gateDec, protocol.MsgSSettingFlags)

	charlie.sendChat(protocol.ChatChannelPrivate, bob.name, "stranger whisper")
	readTCPFramesUntil(t, charlie.chatConn, &charlie.chatDec, protocol.MsgSChatErrorInfo)

	// Charlie creates a room and tries C717 invite to Bob -> blocked with Tip.
	wCreate := protocol.NewWriter(32)
	wCreate.WriteU8(1)
	wCreate.WriteU8(0)
	wCreate.WriteU32(19)
	wCreate.WriteU32(0)
	wCreate.WritePString("Stranger Room")
	wCreate.WriteU32(0)
	sendGatePayload(t, charlie, protocol.MsgCRoomCreate, wCreate.Bytes())
	readTCPFramesUntil(t, charlie.gateConn, &charlie.gateDec, protocol.MsgSEnterRoomOK)

	wInv := protocol.NewWriter(32)
	wInv.WritePString(bob.name)
	sendGatePayload(t, charlie, protocol.MsgCRoomInvite, wInv.Bytes())
	readTCPFramesUntil(t, charlie.gateConn, &charlie.gateDec, protocol.MsgSTip)

	// Once Bob and Charlie are friends, C717 invite succeeds with S1715.
	w = protocol.NewWriter(32)
	w.WritePString(bob.name)
	w.WriteU8(1)
	sendGatePayload(t, charlie, protocol.MsgCRequestAddFriend, w.Bytes())
	readTCPFramesUntil(t, charlie.chatConn, &charlie.chatDec, protocol.MsgSNotifyApplyFriendResult)
	readTCPFramesUntil(t, bob.chatConn, &bob.chatDec, protocol.MsgSNotifyFriendApplyCount)

	w = protocol.NewWriter(32)
	w.WritePString(charlie.charUUID)
	sendGatePayload(t, bob, protocol.MsgCApproveFriendApply, w.Bytes())
	readTCPFramesUntil(t, bob.chatConn, &bob.chatDec, protocol.MsgSNotifyFriendApplyCount)
	readTCPFramesUntil(t, charlie.chatConn, &charlie.chatDec, protocol.MsgSNotifyAddFriend)

	sendGatePayload(t, charlie, protocol.MsgCRoomInvite, wInv.Bytes())
	readTCPFramesUntil(t, bob.gateConn, &bob.gateDec, protocol.MsgSNotifyRoomInvite)

	// Leave room so Charlie is idle in lobby for rename.
	wLeave := protocol.NewWriter(5)
	wLeave.WriteU8(1)
	wLeave.WriteU32(uint32(charlie.profileID))
	sendGatePayload(t, charlie, protocol.MsgCRoomOp, wLeave.Bytes())
	readTCPFramesUntil(t, charlie.gateConn, &charlie.gateDec, protocol.MsgSRoomOp)

	// 3. Character rename broadcasts S10006 with new name to online friends.
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  charlie.profileID,
		Container:  2,
		Uuid:       "rename-card-test-1",
		TemplateID: 2600002,
		Count:      1,
	}); err != nil {
		t.Fatal(err)
	}
	wRename := protocol.NewWriter(32)
	wRename.WritePString("NewCharlie")
	wRename.WriteI32(0)
	sendGatePayload(t, charlie, protocol.MsgCRenameCharacter, wRename.Bytes())
	readTCPFramesUntil(t, charlie.gateConn, &charlie.gateDec, protocol.MsgSCharacterData)

	bobRenameFrames := readTCPFramesUntil(t, bob.chatConn, &bob.chatDec, protocol.MsgSNotifyRefreshFriendData)
	var sawNewName bool
	for _, f := range bobRenameFrames {
		if f.MsgID == protocol.MsgSNotifyRefreshFriendData {
			for _, b := range decodeBuddyBriefList(t, f.Payload) {
				if b.CharUUID == charlie.charUUID && b.Name == "NewCharlie" {
					sawNewName = true
				}
			}
		}
	}
	if !sawNewName {
		t.Fatal("expected Bob to receive S10006 with updated name NewCharlie after rename")
	}

	// 4. Mutual apply when target friend list is full does not insert a duplicate apply.
	w = protocol.NewWriter(32)
	w.WritePString(alice.name)
	w.WriteU8(1)
	sendGatePayload(t, bob, protocol.MsgCRequestAddFriend, w.Bytes())
	readTCPFramesUntil(t, bob.chatConn, &bob.chatDec, protocol.MsgSNotifyApplyFriendResult)
	readTCPFramesUntil(t, alice.chatConn, &alice.chatDec, protocol.MsgSNotifyFriendApplyCount)

	// Fill Bob's friend list up to MaxFriends (100) using synthetic profiles.
	for i := 0; i < economy.MaxFriends-1; i++ {
		u := fmt.Sprintf("filler_u_%d", i)
		_, _ = pool.Exec(ctx, `INSERT INTO users (username, password_hash) VALUES ($1, 'x') ON CONFLICT DO NOTHING`, u)
		var pid int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO profiles (username, char_uuid, name) VALUES ($1, $2, $3) RETURNING profile_id`,
			u, fmt.Sprintf("filler-cu-%d", i), fmt.Sprintf("Filler%d", i),
		).Scan(&pid); err != nil {
			t.Fatal(err)
		}
		if err := q.InsertFriendshipPair(ctx, sqlcdb.InsertFriendshipPairParams{
			ProfileID: bob.profileID, FriendProfileID: pid, CreatedAtSec: clk.Now().Unix(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	w = protocol.NewWriter(32)
	w.WritePString(bob.name)
	w.WriteU8(1)
	sendGatePayload(t, alice, protocol.MsgCRequestAddFriend, w.Bytes())
	readTCPFramesUntil(t, alice.gateConn, &alice.gateDec, protocol.MsgSTip)

	reverseExists, err := q.HasFriendApply(ctx, sqlcdb.HasFriendApplyParams{
		TargetProfileID: bob.profileID, ApplicantProfileID: alice.profileID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reverseExists {
		t.Fatal("expected no duplicate reverse apply when mutual target friend list is full")
	}

	// 5. Fallback GATE tip when caller's CHAT socket is closed.
	_ = alice.chatConn.Close()
	// Give cleanup goroutine a moment to unregister Alice's chat session.
	deadline := time.Now().Add(2 * time.Second)
	for lobbySvc.ChatService().HasSession(alice.profileID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	w = protocol.NewWriter(32)
	w.WritePString(alice.name)
	w.WriteU8(1)
	sendGatePayload(t, alice, protocol.MsgCRequestAddFriend, w.Bytes())
	readTCPFramesUntil(t, alice.gateConn, &alice.gateDec, protocol.MsgSTip)

	// 6. Disconnecting Charlie updates profiles.last_seen_sec and sends offline S10006 with LastSeen > 0.
	clk.Advance(2 * time.Minute)
	_ = charlie.gateConn.Close()
	bobOfflineFrames := readTCPFramesUntil(t, bob.chatConn, &bob.chatDec, protocol.MsgSNotifyRefreshFriendData)
	var sawOffline bool
	for _, f := range bobOfflineFrames {
		if f.MsgID == protocol.MsgSNotifyRefreshFriendData {
			for _, b := range decodeBuddyBriefList(t, f.Payload) {
				if b.CharUUID == charlie.charUUID && !b.Connected && b.LastSeen > 0 {
					sawOffline = true
				}
			}
		}
	}
	if !sawOffline {
		t.Fatal("expected Bob to receive offline S10006 with LastSeen > 0 when Charlie disconnects")
	}
}
