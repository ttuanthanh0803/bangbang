package economy_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func TestMailV1LifecycleFullParityPostgres(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	fakeClk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	p := seedProfileForEconomy(t, ctx, pool, "mail_parity_user", 100, 100, 0)

	// 1. Initial mail unread count should be 0.
	if unread := economy.MailUnreadCount(ctx, pool, p.ProfileID); unread != 0 {
		t.Fatalf("initial unread = %d, want 0", unread)
	}

	// 2. Send an offline mail with multiple rewards: currency, tank, items.
	sendReq := economy.MailSendRequest{
		RequestID: "req-mail-lifecycle-001",
		Recipient: economy.MailRecipient{ID: p.ProfileID, Name: p.Name},
		Subject:   "Quà tân thủ",
		Body:      "Chào mừng gia nhập BangBang!",
		Rewards: []economy.MailReward{
			{Kind: "currency", ID: "cash", Quantity: 200},
			{Kind: "currency", ID: "gift", Quantity: 50},
			{Kind: "tank", ID: 10000052, Quantity: 1},
			{Kind: "item", ID: 2600002, Quantity: 10},
		},
	}
	sendRes, err := economy.SendOfflineMail(ctx, pool, cat, fakeClk, sendReq)
	if err != nil {
		t.Fatalf("SendOfflineMail: %v", err)
	}
	if sendRes.Duplicate || sendRes.MailID == "" {
		t.Fatalf("unexpected send result: %+v", sendRes)
	}

	// 3. Unread count should now be 1.
	if unread := economy.MailUnreadCount(ctx, pool, p.ProfileID); unread != 1 {
		t.Fatalf("unread count after send = %d, want 1", unread)
	}

	// 4. List mails (filter="unread" and filter="all").
	listPayload := wrapMailV1Payload(t, map[string]any{
		"v":          1,
		"request_id": "req-list-1",
		"action":     "list",
		"limit":      5,
		"offset":     0,
		"filter":     "unread",
	})
	listRes := economy.HandleMailV1(ctx, pool, cat, fakeClk, p.ProfileID, listPayload, false)
	if listRes.ErrorMsg != "" {
		t.Fatalf("list unread error: %s", listRes.ErrorMsg)
	}
	listReply := decodeMailReply(t, listRes.Frames)
	if listReply["total"].(float64) != 1 || listReply["unread"].(float64) != 1 {
		t.Fatalf("list unread reply unexpected: %+v", listReply)
	}

	// 5. Read mail: verify HTML5 client contract (name and category on all rewards).
	readPayload := wrapMailV1Payload(t, map[string]any{
		"v":          1,
		"request_id": "req-read-1",
		"action":     "read",
		"mail_id":    sendRes.MailID,
	})
	readRes := economy.HandleMailV1(ctx, pool, cat, fakeClk, p.ProfileID, readPayload, false)
	if readRes.ErrorMsg != "" {
		t.Fatalf("read mail error: %s", readRes.ErrorMsg)
	}
	readReply := decodeMailReply(t, readRes.Frames)
	mailObj, ok := readReply["mail"].(map[string]any)
	if !ok {
		t.Fatalf("mail object missing in read reply: %+v", readReply)
	}
	if readVal, _ := mailObj["read"].(bool); !readVal {
		t.Fatalf("mail should be marked read")
	}
	rewardsArr, ok := mailObj["rewards"].([]any)
	if !ok || len(rewardsArr) != 4 {
		t.Fatalf("expected 4 rewards in mailObj, got %+v", mailObj["rewards"])
	}
	for i, rRaw := range rewardsArr {
		r := rRaw.(map[string]any)
		name, _ := r["name"].(string)
		category, _ := r["category"].(string)
		if name == "" {
			t.Errorf("reward %d missing name: %+v", i, r)
		}
		if category == "" {
			t.Errorf("reward %d missing category: %+v", i, r)
		}
	}

	// Unread count should now be 0.
	if unread := economy.MailUnreadCount(ctx, pool, p.ProfileID); unread != 0 {
		t.Fatalf("unread after read = %d, want 0", unread)
	}

	// 6. Attempt to delete unclaimed mail -> MUST fail with mail_unclaimed.
	delPayload := wrapMailV1Payload(t, map[string]any{
		"v":          1,
		"request_id": "req-del-unclaimed",
		"action":     "delete",
		"mail_id":    sendRes.MailID,
	})
	delRes := economy.HandleMailV1(ctx, pool, cat, fakeClk, p.ProfileID, delPayload, false)
	delReply := decodeMailReply(t, delRes.Frames)
	if ok, _ := delReply["ok"].(bool); ok {
		t.Fatalf("expected delete unclaimed mail to fail")
	}
	errObj, _ := delReply["error"].(map[string]any)
	if errCode, _ := errObj["code"].(string); errCode != "mail_unclaimed" {
		t.Fatalf("expected code mail_unclaimed, got %s", errCode)
	}

	// 7. Claim the mail.
	claimPayload := wrapMailV1Payload(t, map[string]any{
		"v":          1,
		"request_id": "req-claim-1",
		"action":     "claim",
		"mail_id":    sendRes.MailID,
	})
	claimRes := economy.HandleMailV1(ctx, pool, cat, fakeClk, p.ProfileID, claimPayload, false)
	if claimRes.ErrorMsg != "" {
		t.Fatalf("claim error: %s", claimRes.ErrorMsg)
	}
	claimReply := decodeMailReply(t, claimRes.Frames)
	if ac, _ := claimReply["already_claimed"].(bool); ac {
		t.Fatalf("expected already_claimed=false on first claim")
	}

	// Check DB mutations: gold increased by 200, voucher increased by 50.
	q := sqlcdb.New(pool)
	profAfter, err := q.GetProfileByID(ctx, p.ProfileID)
	if err != nil {
		t.Fatalf("GetProfileByID: %v", err)
	}
	if profAfter.Gold != 300 || profAfter.Voucher != 50 {
		t.Fatalf("currencies after claim: gold=%d voucher=%d, want 300 and 50", profAfter.Gold, profAfter.Voucher)
	}

	// Check garage: tank 10000052 present.
	garage, err := q.ListGarageTanksByProfile(ctx, p.ProfileID)
	if err != nil || len(garage) != 1 || garage[0].TankID != 10000052 {
		t.Fatalf("garage tanks: %+v", garage)
	}

	// Check inventory: item 2600002 count 10.
	items, err := q.ListInventoryItemsByProfile(ctx, p.ProfileID)
	if err != nil || len(items) != 1 || items[0].TemplateID != 2600002 || items[0].Count != 10 {
		t.Fatalf("inventory items: %+v", items)
	}

	// 8. Delete the claimed mail -> MUST succeed.
	delClaimedRes := economy.HandleMailV1(ctx, pool, cat, fakeClk, p.ProfileID, delPayload, false)
	if delClaimedRes.ErrorMsg != "" {
		t.Fatalf("delete claimed mail error: %s", delClaimedRes.ErrorMsg)
	}
	delClaimedReply := decodeMailReply(t, delClaimedRes.Frames)
	if ok, _ := delClaimedReply["ok"].(bool); !ok {
		t.Fatalf("delete claimed mail ok is false: %+v", delClaimedReply)
	}
	if rem, _ := delClaimedReply["removed"].(bool); !rem {
		t.Fatalf("delete claimed mail removed should be true")
	}

	// 9. Send another mail, claim it, test delete_read.
	sendReq2 := economy.MailSendRequest{
		RequestID: "req-mail-delread-002",
		Recipient: economy.MailRecipient{ID: p.ProfileID, Name: p.Name},
		Subject:   "Mail delete_read test",
		Body:      "Test delete_read",
		Rewards: []economy.MailReward{
			{Kind: "currency", ID: "cash", Quantity: 10},
		},
	}
	sendRes2, err := economy.SendOfflineMail(ctx, pool, cat, fakeClk, sendReq2)
	if err != nil {
		t.Fatalf("SendOfflineMail 2: %v", err)
	}
	claimRes2 := economy.HandleMailV1(ctx, pool, cat, fakeClk, p.ProfileID, wrapMailV1Payload(t, map[string]any{
		"v":          1,
		"request_id": "claim-2",
		"action":     "claim",
		"mail_id":    sendRes2.MailID,
	}), false)
	if claimRes2.ErrorMsg != "" {
		t.Fatalf("claim 2 error: %s", claimRes2.ErrorMsg)
	}

	delReadPayload := wrapMailV1Payload(t, map[string]any{
		"v":          1,
		"request_id": "req-delread-1",
		"action":     "delete_read",
	})
	delReadRes := economy.HandleMailV1(ctx, pool, cat, fakeClk, p.ProfileID, delReadPayload, false)
	if delReadRes.ErrorMsg != "" {
		t.Fatalf("delete_read error: %s", delReadRes.ErrorMsg)
	}
	delReadReply := decodeMailReply(t, delReadRes.Frames)
	delList, ok := delReadReply["deleted"].([]any)
	if !ok || len(delList) != 1 || delList[0].(string) != sendRes2.MailID {
		t.Fatalf("expected %s deleted, got %+v", sendRes2.MailID, delReadReply["deleted"])
	}

	// 10. Test SweepExpiredMails:
	// Send mail 3, claim it.
	sendReq3 := economy.MailSendRequest{
		RequestID: "req-mail-sweep-003",
		Recipient: economy.MailRecipient{ID: p.ProfileID, Name: p.Name},
		Subject:   "Mail sweep test",
		Body:      "Test sweep",
		Rewards: []economy.MailReward{
			{Kind: "currency", ID: "cash", Quantity: 5},
		},
	}
	sendRes3, err := economy.SendOfflineMail(ctx, pool, cat, fakeClk, sendReq3)
	if err != nil {
		t.Fatalf("SendOfflineMail 3: %v", err)
	}
	_ = economy.HandleMailV1(ctx, pool, cat, fakeClk, p.ProfileID, wrapMailV1Payload(t, map[string]any{
		"v":          1,
		"request_id": "claim-3",
		"action":     "claim",
		"mail_id":    sendRes3.MailID,
	}), false)

	// Sweep before retention (12h) -> should not delete anything.
	swept, err := economy.SweepExpiredMails(ctx, pool, fakeClk)
	if err != nil {
		t.Fatalf("SweepExpiredMails: %v", err)
	}
	if len(swept) != 0 {
		t.Fatalf("expected 0 profiles swept before retention, got %d", len(swept))
	}

	// Advance clock by 13 hours.
	fakeClk.Advance(13 * time.Hour)
	swept, err = economy.SweepExpiredMails(ctx, pool, fakeClk)
	if err != nil {
		t.Fatalf("SweepExpiredMails after 13h: %v", err)
	}
	if len(swept) != 1 || swept[0] != p.ProfileID {
		t.Fatalf("expected profile %d swept, got %+v", p.ProfileID, swept)
	}

	// Verify mailbox is empty now.
	cnt, err := q.CountMailsByProfile(ctx, p.ProfileID)
	if err != nil || cnt.Total != 0 {
		t.Fatalf("expected total mails = 0 after sweep, got %+v", cnt)
	}

	// 11. Test EncodeMailChangedFrames.
	changedFrames := economy.EncodeMailChangedFrames(2, 3, true)
	if len(changedFrames) != 2 {
		t.Fatalf("expected 2 changed frames (S1230 + S60001), got %d", len(changedFrames))
	}
	f0 := decodeSingleFrame(t, changedFrames[0])
	if f0.MsgID != protocol.MsgSMailUnreadCount {
		t.Fatalf("f0 msgID = %d, want %d", f0.MsgID, protocol.MsgSMailUnreadCount)
	}
	f1 := decodeSingleFrame(t, changedFrames[1])
	if f1.MsgID != protocol.MsgSMailV1Reply {
		t.Fatalf("f1 msgID = %d, want %d", f1.MsgID, protocol.MsgSMailV1Reply)
	}
}

func decodeMailReply(t *testing.T, frames [][]byte) map[string]any {
	t.Helper()
	if len(frames) == 0 {
		t.Fatalf("no frames returned")
	}
	last := frames[len(frames)-1]
	f := decodeSingleFrame(t, last)
	if f.MsgID != protocol.MsgSMailV1Reply {
		t.Fatalf("expected MsgSMailV1Reply (%d), got %d", protocol.MsgSMailV1Reply, f.MsgID)
	}
	var res map[string]any
	if err := json.Unmarshal(f.Payload[2:], &res); err != nil {
		t.Fatalf("unmarshal reply: %v", err)
	}
	return res
}
