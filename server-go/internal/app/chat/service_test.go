package chat_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/app/chat"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

type fakeWSConn struct {
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	sent   [][]byte
}

func newFakeWSConn() *fakeWSConn {
	ctx, cancel := context.WithCancel(context.Background())
	return &fakeWSConn{ctx: ctx, cancel: cancel}
}

func (c *fakeWSConn) Read(_ context.Context) (websocket.MessageType, []byte, error) {
	<-c.ctx.Done()
	return 0, nil, io.EOF
}

func (c *fakeWSConn) Write(_ context.Context, _ websocket.MessageType, p []byte) error {
	cp := append([]byte(nil), p...)
	c.mu.Lock()
	c.sent = append(c.sent, cp)
	c.mu.Unlock()
	return nil
}

func (c *fakeWSConn) Close(_ websocket.StatusCode, _ string) error {
	c.cancel()
	return nil
}

func (c *fakeWSConn) drainFrames(t *testing.T) []protocol.Frame {
	t.Helper()
	// Allow ClientSession writePump goroutine a brief moment to flush buffered writes.
	deadline := time.Now().Add(250 * time.Millisecond)
	var dec protocol.StreamDecoder
	var out []protocol.Frame
	for {
		c.mu.Lock()
		chunks := c.sent
		c.sent = nil
		c.mu.Unlock()
		for _, ch := range chunks {
			frames, err := dec.Feed(ch)
			if err != nil {
				t.Fatalf("decode sent chunk: %v", err)
			}
			out = append(out, frames...)
		}
		if len(out) > 0 || time.Now().After(deadline) {
			return out
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (c *fakeWSConn) expectNoFrames(t *testing.T, wait time.Duration) {
	t.Helper()
	time.Sleep(wait)
	c.mu.Lock()
	n := len(c.sent)
	c.mu.Unlock()
	if n > 0 {
		t.Fatalf("expected 0 frames, got %d chunks", n)
	}
}

type fakeRooms struct {
	byProfile map[int64][]int64
	byCamp    map[int64][]int64
}

func (f *fakeRooms) ChatRecipients(profileID int64, sameCampOnly bool) ([]int64, bool) {
	if sameCampOnly {
		ids, ok := f.byCamp[profileID]
		return ids, ok
	}
	ids, ok := f.byProfile[profileID]
	return ids, ok
}

type fakeBattles struct {
	byProfile map[int64][]int64
	byCamp    map[int64][]int64
}

func (f *fakeBattles) ChatRecipients(profileID int64, sameCampOnly bool) ([]int64, bool) {
	if sameCampOnly {
		ids, ok := f.byCamp[profileID]
		return ids, ok
	}
	ids, ok := f.byProfile[profileID]
	return ids, ok
}

type fakeBlocks struct {
	blocked map[[2]int64]bool
}

func (f *fakeBlocks) IsBlocked(_ context.Context, senderID, receiverID int64) bool {
	return f.blocked[[2]int64{senderID, receiverID}]
}

func seedProfile(t *testing.T, pool *pgxpool.Pool, username, name string, vip int16) sqlcdb.Profile {
	t.Helper()
	ctx := context.Background()
	q := sqlcdb.New(pool)
	if _, err := pool.Exec(ctx, `INSERT INTO users (username, password_hash) VALUES ($1, 'hash') ON CONFLICT DO NOTHING`, username); err != nil {
		t.Fatalf("insert user %s: %v", username, err)
	}
	pid, err := q.NextProfileID(ctx)
	if err != nil {
		t.Fatalf("NextProfileID: %v", err)
	}
	prof, err := q.CreateProfile(ctx, sqlcdb.CreateProfileParams{
		ProfileID:        pid,
		Username:         username,
		CharUuid:         fmt.Sprintf("char-%d", pid),
		Name:             name,
		Level:            15,
		Sex:              1,
		VipLevel:         vip,
		Avatar:           2801001,
		InventorySlots:   90,
		SelectedTankUuid: fmt.Sprintf("tank-%d", pid),
		TankID:           10000001,
		TankLevel:        1,
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	return prof
}

func attachChatSession(t *testing.T, svc *chat.Service, profileID int64) (*session.ClientSession, *fakeWSConn) {
	t.Helper()
	conn := newFakeWSConn()
	cs := session.NewClientSession(context.Background(), conn, session.ClientOptions{})
	svc.RegisterSession(profileID, cs)
	t.Cleanup(func() {
		cs.Close(websocket.StatusNormalClosure, "test end")
		cs.Wait()
	})
	return cs, conn
}

func encodeC450Payload(ch int32, senderOid uint32, sender, receiver, content string) []byte {
	f := protocol.EncodeChatMessage(protocol.ChatMessage{
		Contents: protocol.ChatContents{
			Channel:      ch,
			SenderVipLvl: 99, // spoofed to test server overwrite
			SenderGmLv:   99, // spoofed to test server overwrite
			SenderOid:    senderOid,
			SenderUUID:   "spoof-uuid",
			Sender:       sender,
			SenderGid:    999999,
			Receiver:     receiver,
			Content:      content,
			ParamVec:     `{"subLineName":"[K1]"}`,
		},
		RecvClientTime: 123456,
	})
	return f[protocol.HeaderSize:]
}

func TestChatChannelsAndModeration(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 27, 16, 0, 0, 0, time.UTC))

	p1 := seedProfile(t, pool, "u1", "AlphaOne", 2)
	p2 := seedProfile(t, pool, "u2", "BetaTwo", 4)
	p3 := seedProfile(t, pool, "u3", "GammaThree", 0)

	rooms := &fakeRooms{
		byProfile: map[int64][]int64{p1.ProfileID: {p1.ProfileID, p2.ProfileID}},
		byCamp:    map[int64][]int64{p1.ProfileID: {p1.ProfileID}},
	}
	battles := &fakeBattles{
		byProfile: map[int64][]int64{p2.ProfileID: {p2.ProfileID, p3.ProfileID}},
		byCamp:    map[int64][]int64{p2.ProfileID: {p2.ProfileID}},
	}
	blocks := &fakeBlocks{
		blocked: map[[2]int64]bool{
			{p3.ProfileID, p1.ProfileID}: true,
		},
	}

	var gateMu sync.Mutex
	gateDelivered := make(map[int64][][]byte)
	var bugleUsed []int32

	svc := chat.NewService(chat.Config{
		Pool:    pool,
		Clock:   clk,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		Rooms:   rooms,
		Battles: battles,
		Blocks:  blocks,
		SendGateFrames: func(profileID int64, frames [][]byte) {
			gateMu.Lock()
			gateDelivered[profileID] = append(gateDelivered[profileID], frames...)
			gateMu.Unlock()
		},
		OnBugleUsed: func(_ context.Context, _ int64, ch int32) {
			bugleUsed = append(bugleUsed, ch)
		},
	})

	_, c1 := attachChatSession(t, svc, p1.ProfileID)
	_, c2 := attachChatSession(t, svc, p2.ProfileID)
	_, c3 := attachChatSession(t, svc, p3.ProfileID)

	// 1. CHANNEL_NORMAL + anti-spoofing + HTML escape + 30s cooldown (persists across reconnect).
	if err := svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelNormal, 999, "SpoofName", "", "Xin chào <font size='72'>mọi người</font>")); err != nil {
		t.Fatalf("HandleMessage normal: %v", err)
	}
	for idx, conn := range []*fakeWSConn{c1, c2, c3} {
		frames := conn.drainFrames(t)
		if len(frames) != 1 || frames[0].MsgID != protocol.MsgSChatMessage {
			t.Fatalf("client %d expected 1 S450, got %+v", idx+1, frames)
		}
		got, err := protocol.DecodeChatMessage(frames[0].Payload)
		if err != nil {
			t.Fatalf("DecodeChatMessage: %v", err)
		}
		if got.Contents.Sender != p1.Name || got.Contents.SenderOid != uint32(p1.ProfileID) || got.Contents.SenderGmLv != 0 || got.Contents.SenderVipLvl != 2 {
			t.Fatalf("anti-spoof failed: %+v", got.Contents)
		}
		if got.Contents.Content != "Xin chào &lt;font size='72'>mọi người&lt;/font>" {
			t.Fatalf("HTML escape failed: %q", got.Contents.Content)
		}
	}

	// Reconnecting CHAT socket must NOT bypass the 30s normal channel cooldown.
	_, c1 = attachChatSession(t, svc, p1.ProfileID)
	if err := svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelNormal, 0, "", "", "Spam")); err != nil {
		t.Fatalf("HandleMessage normal spam: %v", err)
	}
	errFrames := c1.drainFrames(t)
	if len(errFrames) != 1 || errFrames[0].MsgID != protocol.MsgSChatErrorInfo {
		t.Fatalf("expected S3500 rate limit, got %+v", errFrames)
	}
	errInfo, _ := protocol.DecodeChatErrorInfo(errFrames[0].Payload)
	if errInfo.ErrNo != protocol.ChatErrNormalChannelLimit {
		t.Fatalf("ErrNo = %d, want %d", errInfo.ErrNo, protocol.ChatErrNormalChannelLimit)
	}
	c2.expectNoFrames(t, 20*time.Millisecond)

	// 2. CHANNEL_PRIVATE: case-insensitive, delivered to sender + target only.
	clk.Advance(3 * time.Second)
	if err := svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelPrivate, 0, "", "betatwo", "Mật nè")); err != nil {
		t.Fatalf("HandleMessage private: %v", err)
	}
	f1 := c1.drainFrames(t)
	f2 := c2.drainFrames(t)
	if len(f1) != 1 || len(f2) != 1 {
		t.Fatalf("expected 1 private frame each for p1 and p2, got %d and %d", len(f1), len(f2))
	}
	privMsg, _ := protocol.DecodeChatMessage(f2[0].Payload)
	if privMsg.Contents.Receiver != "BetaTwo" || privMsg.Contents.ReceiverOid != uint32(p2.ProfileID) || privMsg.Contents.ReceiverVipLvl != 4 {
		t.Fatalf("unexpected receiver fields: %+v", privMsg.Contents)
	}
	c3.expectNoFrames(t, 20*time.Millisecond)

	// Private to offline/nonexistent -> ECE_PRIVATE_NO_PLAYER (4).
	clk.Advance(3 * time.Second)
	_ = svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelPrivate, 0, "", "NoSuchUser", "Alo"))
	eNoPlayer, _ := protocol.DecodeChatErrorInfo(c1.drainFrames(t)[0].Payload)
	if eNoPlayer.ErrNo != protocol.ChatErrPrivateNoPlayer {
		t.Fatalf("ErrNo = %d, want %d", eNoPlayer.ErrNo, protocol.ChatErrPrivateNoPlayer)
	}

	// Private when blocked -> ECE_BEEN_BLOCKED (5).
	_ = svc.HandleMessage(ctx, p3.ProfileID, encodeC450Payload(protocol.ChatChannelPrivate, 0, "", "AlphaOne", "Hi"))
	eBlocked, _ := protocol.DecodeChatErrorInfo(c3.drainFrames(t)[0].Payload)
	if eBlocked.ErrNo != protocol.ChatErrBeenBlocked {
		t.Fatalf("ErrNo = %d, want %d", eBlocked.ErrNo, protocol.ChatErrBeenBlocked)
	}

	// 3. CHANNEL_ROOM & CHANNEL_ROOM_CAMP.
	clk.Advance(3 * time.Second)
	_ = svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelRoom, 0, "", "", "Phòng ơi"))
	if len(c1.drainFrames(t)) != 1 || len(c2.drainFrames(t)) != 1 {
		t.Fatal("room message not delivered to p1 and p2")
	}
	c3.expectNoFrames(t, 20*time.Millisecond)

	clk.Advance(3 * time.Second)
	_ = svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelRoomCamp, 0, "", "", "Phe ta"))
	if len(c1.drainFrames(t)) != 1 {
		t.Fatal("room camp message not delivered to p1")
	}
	c2.expectNoFrames(t, 20*time.Millisecond)

	// 4. CHANNEL_SCENE & CHANNEL_SCENE_CAMP (battle + prebattle room fallback).
	clk.Advance(3 * time.Second)
	_ = svc.HandleMessage(ctx, p2.ProfileID, encodeC450Payload(protocol.ChatChannelScene, 0, "", "", "All battle"))
	if len(c2.drainFrames(t)) != 1 || len(c3.drainFrames(t)) != 1 {
		t.Fatal("scene message not delivered to p2 and p3")
	}
	c1.expectNoFrames(t, 20*time.Millisecond)

	// p1 is not in battles, so CHANNEL_SCENE_CAMP falls back to rooms.byCamp[p1].
	clk.Advance(3 * time.Second)
	_ = svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelSceneCamp, 0, "", "", "Prebattle camp"))
	if len(c1.drainFrames(t)) != 1 {
		t.Fatal("prebattle fallback failed for p1")
	}
	c2.expectNoFrames(t, 20*time.Millisecond)

	// 5. CHANNEL_GUILD & CHANNEL_TEAM.
	q := sqlcdb.New(pool)
	g1, err := q.CreateGuild(ctx, sqlcdb.CreateGuildParams{Name: "GuildChat1", Level: 1, Coin: 1000, LeaderProfileID: p1.ProfileID, CreatedAtSec: clk.Now().Unix(), ResearchJson: []byte("{}")})
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	t1, _ := q.CreateGuildTeam(ctx, sqlcdb.CreateGuildTeamParams{GuildID: g1.ID, Name: "TeamA", LeaderProfileID: p1.ProfileID, CreatedAtSec: clk.Now().Unix(), Level: 1, Coin: 1000})
	t2, _ := q.CreateGuildTeam(ctx, sqlcdb.CreateGuildTeamParams{GuildID: g1.ID, Name: "TeamB", LeaderProfileID: p2.ProfileID, CreatedAtSec: clk.Now().Unix(), Level: 1, Coin: 1000})
	_ = q.UpsertGuildMember(ctx, sqlcdb.UpsertGuildMemberParams{ProfileID: p1.ProfileID, GuildID: g1.ID, TeamID: t1.ID, JoinedAtSec: clk.Now().Unix()})
	_ = q.UpsertGuildMember(ctx, sqlcdb.UpsertGuildMemberParams{ProfileID: p2.ProfileID, GuildID: g1.ID, TeamID: t2.ID, JoinedAtSec: clk.Now().Unix()})

	clk.Advance(3 * time.Second)
	_ = svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelGuild, 0, "", "", "Anh em quân đoàn"))
	if len(c1.drainFrames(t)) != 1 || len(c2.drainFrames(t)) != 1 {
		t.Fatal("guild message not delivered to p1 and p2")
	}
	c3.expectNoFrames(t, 20*time.Millisecond)

	clk.Advance(3 * time.Second)
	_ = svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelTeam, 0, "", "", "Chiến đội A"))
	if len(c1.drainFrames(t)) != 1 {
		t.Fatal("team message not delivered to p1")
	}
	c2.expectNoFrames(t, 20*time.Millisecond)

	// 6. Bugles: CHANNEL_WORLD (2100001) & CHANNEL_BUGLE (2100002).
	// Without item -> tip on GATE, no broadcast.
	_ = svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelWorld, 0, "", "", "Không có loa"))
	c1.expectNoFrames(t, 20*time.Millisecond)
	gateMu.Lock()
	if len(gateDelivered[p1.ProfileID]) != 1 || protocol.FrameMsgID(gateDelivered[p1.ProfileID][0]) != protocol.MsgSTip {
		t.Fatalf("expected S1501 tip on GATE when out of bugles, got %d frames", len(gateDelivered[p1.ProfileID]))
	}
	gateDelivered[p1.ProfileID] = nil
	gateMu.Unlock()

	// Grant 2 small bugles (2100001) and send twice -> 2->1->deleted.
	_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: p1.ProfileID, Container: 2, Uuid: "bugle-small-1", TemplateID: chat.ItemSmallBugle, Count: 2, SlotNo: 0,
	})
	_ = svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelWorld, 0, "", "", "Loa nhỏ 1"))
	if len(c1.drainFrames(t)) != 1 || len(c2.drainFrames(t)) != 1 || len(c3.drainFrames(t)) != 1 {
		t.Fatal("bugle world message not broadcast to all")
	}
	gateMu.Lock()
	if len(gateDelivered[p1.ProfileID]) != 2 ||
		protocol.FrameMsgID(gateDelivered[p1.ProfileID][0]) != protocol.MsgSInventoryList ||
		protocol.FrameMsgID(gateDelivered[p1.ProfileID][1]) != protocol.MsgSInventoryList {
		t.Fatalf("expected [S1100(delta), S1100(snap)] on GATE after bugle, got %v", len(gateDelivered[p1.ProfileID]))
	}
	_, itemsDelta, notifyDelta, err := protocol.ParseInventoryList(gateDelivered[p1.ProfileID][0][protocol.HeaderSize:])
	if err != nil || notifyDelta != 2 || len(itemsDelta) != 1 || itemsDelta[0].Count != 1 {
		t.Fatalf("expected delta notifyType=2 count=1, got notify=%d items=%+v (err=%v)", notifyDelta, itemsDelta, err)
	}
	_, itemsAfter1, notifySnap, err := protocol.ParseInventoryList(gateDelivered[p1.ProfileID][1][protocol.HeaderSize:])
	if err != nil || notifySnap != 1 || len(itemsAfter1) != 1 || itemsAfter1[0].Count != 1 {
		t.Fatalf("expected snap notifyType=1 count=1 after first use, got notify=%d items=%+v (err=%v)", notifySnap, itemsAfter1, err)
	}
	gateDelivered[p1.ProfileID] = nil
	gateMu.Unlock()

	clk.Advance(1 * time.Second)
	_ = svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelWorld, 0, "", "", "Loa nhỏ 2"))
	_ = c1.drainFrames(t)
	_ = c2.drainFrames(t)
	_ = c3.drainFrames(t)
	gateMu.Lock()
	if len(gateDelivered[p1.ProfileID]) != 2 ||
		protocol.FrameMsgID(gateDelivered[p1.ProfileID][0]) != protocol.MsgSInventoryDelete ||
		protocol.FrameMsgID(gateDelivered[p1.ProfileID][1]) != protocol.MsgSInventoryList {
		t.Fatalf("expected [S1103, S1100(snap)] on GATE when last bugle deleted, got %d frames", len(gateDelivered[p1.ProfileID]))
	}
	_, itemsAfter2, _, _ := protocol.ParseInventoryList(gateDelivered[p1.ProfileID][1][protocol.HeaderSize:])
	if len(itemsAfter2) != 0 {
		t.Fatalf("expected bugle deleted when count reaches 0, got %+v", itemsAfter2)
	}
	gateMu.Unlock()
	if len(bugleUsed) != 2 || bugleUsed[0] != protocol.ChatChannelWorld {
		t.Fatalf("expected OnBugleUsed callbacks, got %+v", bugleUsed)
	}

	// 7. Mute / Unmute.
	muteUntil := clk.Now().Unix() + 600
	if err := svc.MuteProfile(ctx, p2.ProfileID, muteUntil, "spam", "admin"); err != nil {
		t.Fatalf("MuteProfile: %v", err)
	}
	clk.Advance(3 * time.Second)
	_ = svc.HandleMessage(ctx, p2.ProfileID, encodeC450Payload(protocol.ChatChannelNormal, 0, "", "", "Bị cấm"))
	muteFrames := c2.drainFrames(t)
	if len(muteFrames) != 1 || muteFrames[0].MsgID != protocol.MsgSChatErrorInfo {
		t.Fatalf("expected S3500 ban error, got %+v", muteFrames)
	}
	muteErr, _ := protocol.DecodeChatErrorInfo(muteFrames[0].Payload)
	if muteErr.ErrNo != protocol.ChatErrBanChat || muteErr.ErrDesc != fmt.Sprintf("%d", muteUntil) {
		t.Fatalf("unexpected ban error: %+v", muteErr)
	}

	if err := svc.UnmuteProfile(ctx, p2.ProfileID); err != nil {
		t.Fatalf("UnmuteProfile: %v", err)
	}
	clk.Advance(3 * time.Second)
	_ = svc.HandleMessage(ctx, p2.ProfileID, encodeC450Payload(protocol.ChatChannelNormal, 0, "", "", "Đã gỡ cấm"))
	if len(c1.drainFrames(t)) != 1 || len(c2.drainFrames(t)) != 1 || len(c3.drainFrames(t)) != 1 {
		t.Fatal("expected unmuted message to broadcast")
	}

	// 8. Bulletins S3502 & S3505.
	svc.BroadcastBulletin(protocol.BulletinPosChat|protocol.BulletinPosRoll, "#FF0000", "Thông báo bảo trì", 0)
	bFrames := c1.drainFrames(t)
	if len(bFrames) != 1 || bFrames[0].MsgID != protocol.MsgSSystemBulletin {
		t.Fatalf("expected S3502 bulletin, got %+v", bFrames)
	}
	_ = c2.drainFrames(t)
	_ = c3.drainFrames(t)

	svc.BroadcastTemplateBulletin(55, []string{"A", "B"}, 2100002)
	tbFrames := c1.drainFrames(t)
	if len(tbFrames) != 1 || tbFrames[0].MsgID != protocol.MsgSSystemTemplateBlt {
		t.Fatalf("expected S3505 template bulletin, got %+v", tbFrames)
	}
}

func TestChatConcurrentRace(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 27, 16, 0, 0, 0, time.UTC))
	svc := chat.NewService(chat.Config{
		Pool:           pool,
		Clock:          clk,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		NormalCooldown: time.Millisecond,
		OtherCooldown:  time.Millisecond,
	})
	p1 := seedProfile(t, pool, "r1", "RaceOne", 0)
	p2 := seedProfile(t, pool, "r2", "RaceTwo", 0)
	attachChatSession(t, svc, p1.ProfileID)
	attachChatSession(t, svc, p2.ProfileID)

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			pid := p1.ProfileID
			if idx%2 == 1 {
				pid = p2.ProfileID
			}
			_ = svc.HandleMessage(ctx, pid, encodeC450Payload(protocol.ChatChannelNormal, 0, "", "", fmt.Sprintf("msg-%d", idx)))
		}(i)
	}
	wg.Wait()
}

func TestChatSenderCacheHitAndInvalidation(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC))
	svc := chat.NewService(chat.Config{
		Pool:           pool,
		Clock:          clk,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		NormalCooldown: time.Second,
		OtherCooldown:  time.Second,
	})
	p1 := seedProfile(t, pool, "cache_u1", "OldNick", 0)
	_, c1 := attachChatSession(t, svc, p1.ProfileID)
	_ = c1.drainFrames(t)

	// 1. Prime senderCache and rename directly in DB without invalidating: cache hit within 30s keeps OldNick.
	if err := svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelNormal, 0, "", "", "first")); err != nil {
		t.Fatalf("HandleMessage #1: %v", err)
	}
	f1 := c1.drainFrames(t)
	if len(f1) != 1 || f1[0].MsgID != protocol.MsgSChatMessage {
		t.Fatalf("expected S450 #1, got %+v", f1)
	}
	m1, err := protocol.DecodeChatMessage(f1[0].Payload)
	if err != nil || m1.Contents.Sender != "OldNick" {
		t.Fatalf("expected sender OldNick, got %+v err=%v", m1.Contents, err)
	}

	q := sqlcdb.New(pool)
	if err := q.UpdateProfileName(ctx, sqlcdb.UpdateProfileNameParams{
		ProfileID: p1.ProfileID,
		Name:      "NewNick",
	}); err != nil {
		t.Fatalf("UpdateProfileName: %v", err)
	}
	clk.Advance(2 * time.Second)
	if err := svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelNormal, 0, "", "", "cached")); err != nil {
		t.Fatalf("HandleMessage #2: %v", err)
	}
	f2 := c1.drainFrames(t)
	if len(f2) != 1 {
		t.Fatalf("expected 1 cached frame, got %d", len(f2))
	}
	m2, _ := protocol.DecodeChatMessage(f2[0].Payload)
	if m2.Contents.Sender != "OldNick" {
		t.Fatalf("expected cached sender OldNick within TTL, got %q", m2.Contents.Sender)
	}

	// 2. MuteProfile immediately invalidates senderCache within TTL.
	if err := svc.MuteProfile(ctx, p1.ProfileID, clk.Now().Unix()+300, "abuse", "admin"); err != nil {
		t.Fatalf("MuteProfile: %v", err)
	}
	clk.Advance(2 * time.Second)
	if err := svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelNormal, 0, "", "", "muted")); err != nil {
		t.Fatalf("HandleMessage muted: %v", err)
	}
	fMute := c1.drainFrames(t)
	if len(fMute) != 1 || fMute[0].MsgID != protocol.MsgSChatErrorInfo {
		t.Fatalf("expected immediate mute S3500 inside cache TTL, got %+v", fMute)
	}

	// 3. UnmuteProfile immediately invalidates cache and picks up NewNick.
	if err := svc.UnmuteProfile(ctx, p1.ProfileID); err != nil {
		t.Fatalf("UnmuteProfile: %v", err)
	}
	clk.Advance(2 * time.Second)
	if err := svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelNormal, 0, "", "", "unmuted")); err != nil {
		t.Fatalf("HandleMessage unmuted: %v", err)
	}
	f3 := c1.drainFrames(t)
	if len(f3) != 1 || f3[0].MsgID != protocol.MsgSChatMessage {
		t.Fatalf("expected immediate unmute S450 inside cache TTL, got %+v", f3)
	}
	m3, _ := protocol.DecodeChatMessage(f3[0].Payload)
	if m3.Contents.Sender != "NewNick" {
		t.Fatalf("expected updated sender NewNick after cache invalidation, got %q", m3.Contents.Sender)
	}

	// 4. Explicit InvalidateProfile updates renamed nick before TTL expires.
	if err := q.UpdateProfileName(ctx, sqlcdb.UpdateProfileNameParams{
		ProfileID: p1.ProfileID,
		Name:      "RenamedNick",
	}); err != nil {
		t.Fatalf("UpdateProfileName #2: %v", err)
	}
	svc.InvalidateProfile(p1.ProfileID)
	clk.Advance(2 * time.Second)
	_ = svc.HandleMessage(ctx, p1.ProfileID, encodeC450Payload(protocol.ChatChannelNormal, 0, "", "", "after-inv"))
	f4 := c1.drainFrames(t)
	if len(f4) != 1 || f4[0].MsgID != protocol.MsgSChatMessage {
		t.Fatalf("expected S450 after InvalidateProfile, got %+v", f4)
	}
	m4, _ := protocol.DecodeChatMessage(f4[0].Payload)
	if m4.Contents.Sender != "RenamedNick" {
		t.Fatalf("expected RenamedNick after InvalidateProfile, got %q", m4.Contents.Sender)
	}
}
