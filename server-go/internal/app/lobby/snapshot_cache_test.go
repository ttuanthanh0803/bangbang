package lobby

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func loadCatalogForInternalLobby(t *testing.T) *gamedata.Catalog {
	t.Helper()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	return cat
}

func encodeC56Payload(charUUID string, profileID int64) []byte {
	w := protocol.NewWriter(64)
	w.WritePString(charUUID)
	w.WritePString("enter")
	w.WriteU32(uint32(profileID))
	w.WritePString("")
	w.WriteI16(0)
	return w.Bytes()
}

func TestHandshakeSnapshotReuseAndExpiredSkinCleanup(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	cat := loadCatalogForInternalLobby(t)
	clk := clock.NewFake(time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC))

	q := sqlcdb.New(pool)
	if _, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{
		Username:     "snap_u1",
		PasswordHash: "hash",
	}); err != nil {
		t.Fatalf("CreateUser #1: %v", err)
	}
	prof1, err := EnsureProfile(ctx, pool, cat, clk, "snap_u1")
	if err != nil {
		t.Fatalf("EnsureProfile #1: %v", err)
	}

	svc := NewService(pool, cat, nil, session.NewCache(), session.NewOnlineRegistry(), clk, nil, "127.0.0.1", 49119)
	conn1 := newCaptureWSConn()
	cs1 := session.NewClientSession(context.Background(), conn1, session.ClientOptions{})
	defer func() {
		cs1.Close(websocket.StatusNormalClosure, "done")
		cs1.Wait()
	}()

	// 1. C56 populates loginSnaps; mutating name directly in DB before C72 should still reuse cached snapshot.
	if err := svc.handleGATE(ctx, cs1, "snap_u1", prof1.ProfileID, true, protocol.Frame{
		MsgID:   protocol.MsgCEnterWorld,
		Payload: encodeC56Payload(prof1.CharUuid, prof1.ProfileID),
	}); err != nil {
		t.Fatalf("C56 failed: %v", err)
	}
	_ = conn1.drainFrames(t)
	if _, ok := svc.getLoginSnapshot(cs1, prof1.ProfileID); !ok {
		t.Fatal("expected loginSnaps to be populated after C56")
	}

	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  prof1.ProfileID,
		Container:  2,
		Uuid:       "db-only-item",
		TemplateID: 2100001,
		Count:      5,
		CreateTime: int32(clk.Now().Unix()),
		SlotNo:     0,
	}); err != nil {
		t.Fatalf("InsertInventoryItem: %v", err)
	}

	if err := svc.handleGATE(ctx, cs1, "snap_u1", prof1.ProfileID, true, protocol.Frame{
		MsgID: protocol.MsgCClientReady,
	}); err != nil {
		t.Fatalf("C72 failed: %v", err)
	}
	framesC72 := conn1.drainFrames(t)
	var cont2Count int
	foundCont2 := false
	for _, fr := range framesC72 {
		if fr.MsgID == protocol.MsgSInventoryList {
			cont, items, _, err := protocol.ParseInventoryList(fr.Payload)
			if err == nil && cont == 2 {
				foundCont2 = true
				cont2Count = len(items)
			}
		}
	}
	if !foundCont2 || cont2Count != 0 {
		t.Fatalf("expected C72 to reuse cached C56 snapshot (cont2Count=0), got found=%v count=%d", foundCont2, cont2Count)
	}

	if err := svc.handleGATE(ctx, cs1, "snap_u1", prof1.ProfileID, true, protocol.Frame{
		MsgID: protocol.MsgCFinalSync,
	}); err != nil {
		t.Fatalf("C165 failed: %v", err)
	}
	_ = conn1.drainFrames(t)
	if _, ok := svc.getLoginSnapshot(cs1, prof1.ProfileID); ok {
		t.Fatal("expected loginSnaps to be consumed and evicted after C165")
	}

	// 2. When container 6 has an expired skin item, C72 must run CleanupExpiredSkins and reload fresh snapshot.
	if _, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{
		Username:     "snap_u2",
		PasswordHash: "hash",
	}); err != nil {
		t.Fatalf("CreateUser #2: %v", err)
	}
	prof2, err := EnsureProfile(ctx, pool, cat, clk, "snap_u2")
	if err != nil {
		t.Fatalf("EnsureProfile #2: %v", err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  prof2.ProfileID,
		Container:  6,
		Uuid:       "expired-skin-1",
		TemplateID: 2600001,
		LifeTime:   int32(clk.Now().Unix() - 10),
		Count:      1,
		CreateTime: int32(clk.Now().Unix() - 100),
		SlotNo:     0,
	}); err != nil {
		t.Fatalf("Insert expired skin: %v", err)
	}

	conn2 := newCaptureWSConn()
	cs2 := session.NewClientSession(context.Background(), conn2, session.ClientOptions{})
	defer func() {
		cs2.Close(websocket.StatusNormalClosure, "done")
		cs2.Wait()
	}()

	if err := svc.handleGATE(ctx, cs2, "snap_u2", prof2.ProfileID, true, protocol.Frame{
		MsgID:   protocol.MsgCEnterWorld,
		Payload: encodeC56Payload(prof2.CharUuid, prof2.ProfileID),
	}); err != nil {
		t.Fatalf("C56 #2 failed: %v", err)
	}
	_ = conn2.drainFrames(t)

	if err := svc.handleGATE(ctx, cs2, "snap_u2", prof2.ProfileID, true, protocol.Frame{
		MsgID: protocol.MsgCClientReady,
	}); err != nil {
		t.Fatalf("C72 #2 failed: %v", err)
	}
	framesC72_2 := conn2.drainFrames(t)
	var cont6Count int
	foundCont6 := false
	for _, fr := range framesC72_2 {
		if fr.MsgID == protocol.MsgSInventoryList {
			cont, items, _, err := protocol.ParseInventoryList(fr.Payload)
			if err == nil && cont == 6 {
				foundCont6 = true
				cont6Count = len(items)
			}
		}
	}
	if !foundCont6 || cont6Count != 0 {
		t.Fatalf("expected C72 to clean expired container-6 skin and reload (cont6Count=0), got found=%v count=%d", foundCont6, cont6Count)
	}
}
