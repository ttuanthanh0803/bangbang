package economy_test

import (
	"context"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func buildMailSendPayload(receiver, title, text string, cash int32, equipSlots, grocerySlots []int32, mailTime int32, tankUUID string) []byte {
	w := protocol.NewWriter(64)
	w.WritePString(receiver)
	w.WritePString(title)
	w.WritePString(text)
	w.WriteI32(cash)
	w.WriteU16(uint16(len(equipSlots)))
	for _, s := range equipSlots {
		w.WriteI32(s)
	}
	w.WriteU16(uint16(len(grocerySlots)))
	for _, s := range grocerySlots {
		w.WriteI32(s)
	}
	w.WriteI32(mailTime)
	w.WritePString(tankUUID)
	return w.Bytes()
}

func buildMailOperatePayload(uuid string, opType int32) []byte {
	w := protocol.NewWriter(32)
	w.WritePString(uuid)
	w.WriteI32(opType)
	return w.Bytes()
}

func buildMailPickUpPayload(mailUUID, itemUUID string) []byte {
	w := protocol.NewWriter(32)
	w.WritePString(mailUUID)
	w.WritePString(itemUUID)
	return w.Bytes()
}

func assertHasMsgID(t *testing.T, frames [][]byte, want uint16) protocol.Frame {
	t.Helper()
	var decoder protocol.StreamDecoder
	for _, raw := range frames {
		dec, err := decoder.Feed(raw)
		if err != nil {
			t.Fatalf("StreamDecoder.Feed failed: %v", err)
		}
		for _, f := range dec {
			if f.MsgID == want {
				return f
			}
		}
	}
	t.Fatalf("missing expected MsgID %d in %d frames", want, len(frames))
	return protocol.Frame{}
}

func TestFlashMailPlayerToPlayerAndAdmin(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	fakeClk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	sender := seedProfileForEconomy(t, ctx, pool, "flash_sender", 1000, 0, 0)
	receiver := seedProfileForEconomy(t, ctx, pool, "flash_receiver", 100, 0, 0)
	q := sqlcdb.New(pool)

	// Seed sendable tank card 2000039 (Thach Sanh, iCanSent=1) at slot 0, and non-sendable 2000040 at slot 1.
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  sender.ProfileID,
		Container:  2,
		Uuid:       "card-sendable-1",
		TemplateID: 2000039,
		ExtFlag:    1,
		Count:      1,
		Level:      1,
		CreateTime: 1700000000,
		SlotNo:     0,
	}); err != nil {
		t.Fatalf("InsertInventoryItem 2000039: %v", err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  sender.ProfileID,
		Container:  2,
		Uuid:       "card-locked-2",
		TemplateID: 2000040,
		ExtFlag:    1,
		Count:      1,
		Level:      1,
		CreateTime: 1700000000,
		SlotNo:     1,
	}); err != nil {
		t.Fatalf("InsertInventoryItem 2000040: %v", err)
	}

	// 1. Attempting to send non-sendable item (slot 1) must fail.
	failRes := economy.HandleFlashMailSend(
		ctx, pool, cat, fakeClk, sender.ProfileID,
		buildMailSendPayload(receiver.Name, "Test", "Body", 0, nil, []int32{1}, 0, ""),
		false,
	)
	assertHasMsgID(t, failRes.Frames, protocol.MsgSTip)

	// 2. Send 2000039 (slot 0) + 200 cash to receiver.
	sendRes := economy.HandleFlashMailSend(
		ctx, pool, cat, fakeClk, sender.ProfileID,
		buildMailSendPayload(receiver.Name, "Tang Tank", "Tang ban Thach Sanh", 200, nil, []int32{0}, 0, ""),
		false,
	)
	opFrame := assertHasMsgID(t, sendRes.Frames, protocol.MsgSMailOperateResult)
	r := protocol.NewReader(opFrame.Payload)
	resCode, _ := r.ReadI32()
	opType, _ := r.ReadI32()
	mailUUID, _ := r.ReadPString()
	if resCode != protocol.MailResultSucceed || opType != protocol.MailOpSend || mailUUID == "" {
		t.Fatalf("unexpected send result: code=%d op=%d uuid=%q", resCode, opType, mailUUID)
	}
	if sendRes.NotifyProfileID != receiver.ProfileID || len(sendRes.NotifyFrames) != 2 {
		t.Fatalf("expected realtime push to receiver, got id=%d frames=%d", sendRes.NotifyProfileID, len(sendRes.NotifyFrames))
	}

	// Verify sender cash deducted and slot 0 removed.
	senderAfter, _ := q.GetProfileByID(ctx, sender.ProfileID)
	if senderAfter.Gold != 800 {
		t.Fatalf("sender cash = %d, want 800", senderAfter.Gold)
	}
	senderItems, _ := q.ListInventoryItemsByProfile(ctx, sender.ProfileID)
	if len(senderItems) != 1 || senderItems[0].TemplateID != 2000040 {
		t.Fatalf("unexpected sender items: %+v", senderItems)
	}

	// 3. Receiver opens mailbox (C271 MAIL_OP_OPEN_BOX) & reads mail (MAIL_OP_READ).
	openRes := economy.HandleFlashMailOperate(
		ctx, pool, cat, fakeClk, receiver.ProfileID,
		buildMailOperatePayload("", protocol.MailOpOpenBox), false,
	)
	assertHasMsgID(t, openRes.Frames, protocol.MsgSMailList)

	readRes := economy.HandleFlashMailOperate(
		ctx, pool, cat, fakeClk, receiver.ProfileID,
		buildMailOperatePayload(mailUUID, protocol.MailOpRead), false,
	)
	assertHasMsgID(t, readRes.Frames, protocol.MsgSMailInsideInfo)

	// 4. Receiver picks up item (C272) and cash (C271 MAIL_OP_PICKUP_CASH).
	pickItemRes := economy.HandleFlashMailPickUpItem(
		ctx, pool, cat, fakeClk, receiver.ProfileID,
		buildMailPickUpPayload(mailUUID, "card-sendable-1"), false,
	)
	assertHasMsgID(t, pickItemRes.Frames, protocol.MsgSInventoryList)
	assertHasMsgID(t, pickItemRes.Frames, protocol.MsgSMailOperateResult)

	// Delete before picking up cash must fail.
	delFailRes := economy.HandleFlashMailOperate(
		ctx, pool, cat, fakeClk, receiver.ProfileID,
		buildMailOperatePayload(mailUUID, protocol.MailOpDelete), false,
	)
	assertHasMsgID(t, delFailRes.Frames, protocol.MsgSTip)

	pickCashRes := economy.HandleFlashMailOperate(
		ctx, pool, cat, fakeClk, receiver.ProfileID,
		buildMailOperatePayload(mailUUID, protocol.MailOpPickUpCash), false,
	)
	assertHasMsgID(t, pickCashRes.Frames, protocol.MsgSCurrencyUpdate)

	recvAfter, _ := q.GetProfileByID(ctx, receiver.ProfileID)
	if recvAfter.Gold != 300 {
		t.Fatalf("receiver cash = %d, want 300", recvAfter.Gold)
	}
	recvItems, _ := q.ListInventoryItemsByProfile(ctx, receiver.ProfileID)
	if len(recvItems) != 1 || recvItems[0].TemplateID != 2000039 {
		t.Fatalf("receiver items = %+v, want 2000039", recvItems)
	}

	// 5. Delete claimed mail succeeds.
	delRes := economy.HandleFlashMailOperate(
		ctx, pool, cat, fakeClk, receiver.ProfileID,
		buildMailOperatePayload(mailUUID, protocol.MailOpDelete), false,
	)
	assertHasMsgID(t, delRes.Frames, protocol.MsgSMailOperateResult)

	// 6. Test return mail (MAIL_OP_BACK): receiver returns mail with 50 cash back to sender.
	sendBackTest := economy.HandleFlashMailSend(
		ctx, pool, cat, fakeClk, sender.ProfileID,
		buildMailSendPayload(receiver.Name, "Tra lai", "Thu de tra", 50, nil, nil, 0, ""),
		false,
	)
	opBackSend := assertHasMsgID(t, sendBackTest.Frames, protocol.MsgSMailOperateResult)
	rb := protocol.NewReader(opBackSend.Payload)
	_, _ = rb.ReadI32()
	_, _ = rb.ReadI32()
	backMailUUID, _ := rb.ReadPString()

	backRes := economy.HandleFlashMailOperate(
		ctx, pool, cat, fakeClk, receiver.ProfileID,
		buildMailOperatePayload(backMailUUID, protocol.MailOpBack), false,
	)
	assertHasMsgID(t, backRes.Frames, protocol.MsgSMailOperateResult)
	if backRes.NotifyProfileID != sender.ProfileID {
		t.Fatalf("expected return notification to sender %d, got %d", sender.ProfileID, backRes.NotifyProfileID)
	}

	// 7. Test Admin Offline Mail read + claim via Flash mail packets.
	adminRes, err := economy.SendOfflineMail(ctx, pool, cat, fakeClk, economy.MailSendRequest{
		RequestID: "req-flash-admin-001",
		Recipient: economy.MailRecipient{ID: receiver.ProfileID, Name: receiver.Name},
		Subject:   "Qua Admin",
		Body:      "Admin tang",
		Rewards:   []economy.MailReward{{Kind: "currency", ID: "cash", Quantity: 75}},
	})
	if err != nil {
		t.Fatalf("SendOfflineMail: %v", err)
	}
	adminRead := economy.HandleFlashMailOperate(
		ctx, pool, cat, fakeClk, receiver.ProfileID,
		buildMailOperatePayload(adminRes.MailID, protocol.MailOpRead), false,
	)
	assertHasMsgID(t, adminRead.Frames, protocol.MsgSMailInsideInfo)

	adminClaim := economy.HandleFlashMailOperate(
		ctx, pool, cat, fakeClk, receiver.ProfileID,
		buildMailOperatePayload(adminRes.MailID, protocol.MailOpPickUpCash), false,
	)
	assertHasMsgID(t, adminClaim.Frames, protocol.MsgSCurrencyUpdate)
	recvFinal, _ := q.GetProfileByID(ctx, receiver.ProfileID)
	if recvFinal.Gold != 375 {
		t.Fatalf("receiver final cash = %d, want 375", recvFinal.Gold)
	}
}
