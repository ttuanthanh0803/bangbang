package economy_test

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

type socialAdminGoldenVectors struct {
	S1508BodyHex string `json:"s1508_body_hex"`
	S1800BodyHex string `json:"s1800_body_hex"`
	S1831BodyHex string `json:"s1831_body_hex"`
	S1832BodyHex string `json:"s1832_body_hex"`
	S1350BodyHex string `json:"s1350_body_hex"`
	S1045BodyHex string `json:"s1045_body_hex"`
	S1801BodyHex string `json:"s1801_body_hex"`
	S1804BodyHex string `json:"s1804_body_hex"`
	S1830BodyHex string `json:"s1830_body_hex"`
	S1230BodyHex string `json:"s1230_body_hex"`
}

func decodeSingleFrame(t *testing.T, frame []byte) protocol.Frame {
	t.Helper()
	if len(frame) < protocol.HeaderSize {
		t.Fatalf("frame too short: %d", len(frame))
	}
	totalLen := int(binary.LittleEndian.Uint16(frame[0:2]))
	msgID := binary.LittleEndian.Uint16(frame[2:4])
	if totalLen != len(frame) {
		t.Fatalf("frame length mismatch: header=%d actual=%d", totalLen, len(frame))
	}
	return protocol.Frame{MsgID: msgID, Payload: frame[protocol.HeaderSize:]}
}

func framePayloadHex(t *testing.T, frame []byte, wantMsgID uint16) string {
	t.Helper()
	f := decodeSingleFrame(t, frame)
	if f.MsgID != wantMsgID {
		t.Fatalf("MsgID = %d, want %d", f.MsgID, wantMsgID)
	}
	return hex.EncodeToString(f.Payload)
}

func TestSocialAdminGoldenVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "social_admin_vectors.json"))
	if err != nil {
		t.Fatalf("read social_admin_vectors.json: %v", err)
	}
	var vec socialAdminGoldenVectors
	if err := json.Unmarshal(raw, &vec); err != nil {
		t.Fatalf("unmarshal golden vectors: %v", err)
	}

	s1508 := protocol.EncodeGuildBuddyList([]protocol.GuildBuddyWire{{
		ProfileID:  30000801,
		CharUUID:   "char-uuid-1",
		Name:       "Alice",
		Level:      36,
		Sex:        1,
		Connected:  true,
		VIPLevel:   3,
		LastSeen:   1700000100,
		Avatar:     2801001,
		DecorateID: 0,
	}})
	if got := framePayloadHex(t, s1508, protocol.MsgSGuildBuddyList); got != vec.S1508BodyHex {
		t.Fatalf("S1508 mismatch:\n got: %s\nwant: %s", got, vec.S1508BodyHex)
	}

	s1800 := protocol.EncodeGuildInfo(
		protocol.GuildInfoWire{
			ID:         10,
			Name:       "AlphaGuild",
			Level:      2,
			LeaderUUID: "char-uuid-1",
			ViceUUID:   "",
			Notice:     "Welcome",
			Coin:       5000,
			Created:    1700000000,
			Settings:   1,
			MinLevel:   5,
			MinLadder:  0,
			Recruit:    "Recruit",
		},
		[]protocol.GuildTeamWire{{
			ID:         20,
			GuildID:    10,
			Name:       "TeamOne",
			LeaderUUID: "char-uuid-1",
			Created:    1700000000,
			Level:      1,
			Coin:       1000,
			Glory:      0,
			Merit:      2000,
		}},
		20,
	)
	if got := framePayloadHex(t, s1800, protocol.MsgSGuildInfo); got != vec.S1800BodyHex {
		t.Fatalf("S1800 mismatch:\n got: %s\nwant: %s", got, vec.S1800BodyHex)
	}

	s1831 := protocol.EncodeGuildTeamMembers(10, 20, []protocol.GuildMemberWire{{
		TeamID:    20,
		CharUUID:  "char-uuid-1",
		ProfileID: 30000801,
		Joined:    1700000000,
		Merit:     1500,
		AllMerit:  2000,
	}})
	if got := framePayloadHex(t, s1831, protocol.MsgSGuildTeamMembers); got != vec.S1831BodyHex {
		t.Fatalf("S1831 mismatch:\n got: %s\nwant: %s", got, vec.S1831BodyHex)
	}

	s1832 := protocol.EncodeGuildSkillList(protocol.MsgSGuildResearchList, map[string]int32{"1": 2, "2": 1}, true)
	if got := framePayloadHex(t, s1832, protocol.MsgSGuildResearchList); got != vec.S1832BodyHex {
		t.Fatalf("S1832 mismatch:\n got: %s\nwant: %s", got, vec.S1832BodyHex)
	}

	s1350 := protocol.EncodeGuildSkillSlots(map[string][2]int32{"1": {1, 2}, "5": {2, 1}}, 34)
	if got := framePayloadHex(t, s1350, protocol.MsgSGuildSkillSlots); got != vec.S1350BodyHex {
		t.Fatalf("S1350 mismatch:\n got: %s\nwant: %s", got, vec.S1350BodyHex)
	}

	s1045 := protocol.EncodeGuildDailyCounters(true, 500, 100)
	if got := framePayloadHex(t, s1045, protocol.MsgSCrystalLimit); got != vec.S1045BodyHex {
		t.Fatalf("S1045 mismatch:\n got: %s\nwant: %s", got, vec.S1045BodyHex)
	}

	s1801 := protocol.EncodeGuildMemberRemoved(protocol.MsgSGuildMemberLeft, "char-uuid-1")
	if got := framePayloadHex(t, s1801, protocol.MsgSGuildMemberLeft); got != vec.S1801BodyHex {
		t.Fatalf("S1801 mismatch:\n got: %s\nwant: %s", got, vec.S1801BodyHex)
	}

	s1804 := protocol.EncodeGuildInviteNotify("Alice", 10, "AlphaGuild", 20, "TeamOne")
	if got := framePayloadHex(t, s1804, protocol.MsgSGuildInviteNotify); got != vec.S1804BodyHex {
		t.Fatalf("S1804 mismatch:\n got: %s\nwant: %s", got, vec.S1804BodyHex)
	}

	s1830 := protocol.EncodeGuildTeamInviteNotify("char-uuid-1", "char-uuid-2", 20, "TeamOne")
	if got := framePayloadHex(t, s1830, protocol.MsgSGuildTeamInviteNotify); got != vec.S1830BodyHex {
		t.Fatalf("S1830 mismatch:\n got: %s\nwant: %s", got, vec.S1830BodyHex)
	}

	s1230 := protocol.EncodeMailUnreadCount(3)
	if got := framePayloadHex(t, s1230, protocol.MsgSMailUnreadCount); got != vec.S1230BodyHex {
		t.Fatalf("S1230 mismatch:\n got: %s\nwant: %s", got, vec.S1230BodyHex)
	}
}

func encodeGuildBuyPayload(kind int32, goodsID uint32, coin uint32, price, count int32) []byte {
	w := protocol.NewWriter(32)
	w.WriteI32(kind)
	w.WriteU32(goodsID)
	w.WriteU32(coin)
	w.WriteI32(price)
	w.WriteI32(count)
	w.WriteU16(1)
	w.WriteU32(coin)
	w.WriteI32(price * count)
	return w.Bytes()
}

func TestGuildLifecycleAndRealtimeBroadcastPostgres(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	p1 := seedProfileForEconomy(t, ctx, pool, "guild_leader", 1000, 100000, 0)
	p2 := seedProfileForEconomy(t, ctx, pool, "guild_member", 1000, 100000, 0)
	online := map[int64]bool{p1.ProfileID: true, p2.ProfileID: true}

	// 1. Leader buys guild create card via C250.
	buyPayload := encodeGuildBuyPayload(1, economy.GuildGoodsBase+economy.GuildCardCreateID, 2, economy.GuildCardPrice, 1)
	if !economy.IsGuildPurchase(buyPayload) {
		t.Fatal("expected IsGuildPurchase to be true")
	}
	res := economy.ApplyGuildOp(ctx, pool, cat, clk, p1.ProfileID, protocol.MsgCBuyCosmetic, buyPayload, false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("buy guild card failed: %s", res.ErrorMsg)
	}

	// 2. Leader creates guild + team via C69.
	w := protocol.NewWriter(32)
	w.WritePString("Alpha")
	w.WritePString("Squad1")
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, p1.ProfileID, protocol.MsgCGuildCreate, w.Bytes(), false, online)
	if res.ErrorMsg != "" || res.GuildID == 0 {
		t.Fatalf("create guild failed: %s (gid=%d)", res.ErrorMsg, res.GuildID)
	}
	gid := res.GuildID

	// 3. Player 2 applies via C656, leader accepts via C658 -> player 2 receives realtime broadcast events.
	wApply := protocol.NewWriter(16)
	wApply.WriteU32(uint32(gid))
	wApply.WritePString("")
	wApply.WriteU8(0)
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, p2.ProfileID, protocol.MsgCGuildApply, wApply.Bytes(), false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("apply guild failed: %s", res.ErrorMsg)
	}

	teams, err := sqlcdb.New(pool).ListGuildTeamsByGuild(ctx, gid)
	if err != nil || len(teams) != 1 {
		t.Fatalf("ListGuildTeamsByGuild: %v len=%d", err, len(teams))
	}
	wAccept := protocol.NewWriter(24)
	wAccept.WritePString(p2.Name)
	wAccept.WriteU32(uint32(teams[0].ID))
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, p1.ProfileID, protocol.MsgCGuildAcceptApply, wAccept.Bytes(), false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("accept apply failed: %s", res.ErrorMsg)
	}
	if len(res.Events[p2.ProfileID]) == 0 {
		t.Fatal("expected realtime broadcast events for accepted member p2")
	}

	// 4. Player 2 donates silver via C250 -> leader receives updated snapshot broadcast.
	donatePayload := encodeGuildBuyPayload(8, economy.GuildGoodsBase+economy.GuildDonationItem, 2, 100, 10)
	res = economy.ApplyGuildOp(ctx, pool, cat, clk, p2.ProfileID, protocol.MsgCBuyCosmetic, donatePayload, false, online)
	if res.ErrorMsg != "" {
		t.Fatalf("donate failed: %s", res.ErrorMsg)
	}
	if len(res.Events[p1.ProfileID]) == 0 {
		t.Fatal("expected realtime broadcast events for leader p1 after p2 donation")
	}
}

func wrapMailV1Payload(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	out := make([]byte, 2+len(raw))
	out[0] = byte(len(raw))
	out[1] = byte(len(raw) >> 8)
	copy(out[2:], raw)
	return out
}

func TestOfflineMailIdempotencyConcurrencyAndRollbackPostgres(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	p := seedProfileForEconomy(t, ctx, pool, "mail_user", 100, 100, 0)

	// 1. SendOfflineMail idempotency.
	req := economy.MailSendRequest{
		RequestID: "req-mail-001",
		Recipient: economy.MailRecipient{ID: p.ProfileID, Name: p.Name},
		Subject:   "Test Gift",
		Body:      "Enjoy!",
		Rewards: []economy.MailReward{
			{Kind: "currency", ID: "cash", Quantity: 500},
			{Kind: "item", ID: 2600002, Quantity: 5},
			{Kind: "tank", ID: 10000052, Quantity: 1},
		},
	}
	res1, err := economy.SendOfflineMail(ctx, pool, cat, clk, req)
	if err != nil {
		t.Fatalf("SendOfflineMail: %v", err)
	}
	if res1.Duplicate {
		t.Fatal("expected first send Duplicate=false")
	}
	res2, err := economy.SendOfflineMail(ctx, pool, cat, clk, req)
	if err != nil {
		t.Fatalf("SendOfflineMail retry: %v", err)
	}
	if !res2.Duplicate || res2.MailID != res1.MailID {
		t.Fatalf("expected idempotent duplicate, got %+v", res2)
	}
	conflictReq := req
	conflictReq.Subject = "Different Subject"
	if _, err := economy.SendOfflineMail(ctx, pool, cat, clk, conflictReq); err == nil {
		t.Fatal("expected idempotency conflict error")
	}

	// 2. Concurrent claim test: 8 goroutines claim the same mail_id simultaneously.
	const workers = 8
	var wg sync.WaitGroup
	wg.Add(workers)
	claimedCount := 0
	alreadyCount := 0
	var mu sync.Mutex
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			cPayload := wrapMailV1Payload(t, map[string]any{
				"v":          1,
				"request_id": fmt.Sprintf("claim-req-%d", idx),
				"action":     "claim",
				"mail_id":    res1.MailID,
			})
			cRes := economy.HandleMailV1(ctx, pool, cat, clk, p.ProfileID, cPayload, false)
			if cRes.ErrorMsg != "" {
				t.Errorf("worker %d claim error: %s", idx, cRes.ErrorMsg)
				return
			}
			lastFrame := cRes.Frames[len(cRes.Frames)-1]
			f := decodeSingleFrame(t, lastFrame)
			if f.MsgID != protocol.MsgSMailV1Reply {
				t.Errorf("worker %d bad reply msgID: %d", idx, f.MsgID)
				return
			}
			var reply map[string]any
			if err := json.Unmarshal(f.Payload[2:], &reply); err != nil {
				t.Errorf("worker %d unmarshal reply: %v", idx, err)
				return
			}
			mu.Lock()
			if ac, _ := reply["already_claimed"].(bool); ac {
				alreadyCount++
			} else {
				claimedCount++
			}
			mu.Unlock()
		}(i)
	}
	wg.Wait()

	if claimedCount != 1 || alreadyCount != workers-1 {
		t.Fatalf("concurrent claim counts: claimed=%d already=%d, want 1 and %d", claimedCount, alreadyCount, workers-1)
	}

	q := sqlcdb.New(pool)
	after, err := q.GetProfileByID(ctx, p.ProfileID)
	if err != nil {
		t.Fatalf("GetProfileByID: %v", err)
	}
	if after.Gold != 600 {
		t.Fatalf("Gold after concurrent claim = %d, want 600 (no dupe!)", after.Gold)
	}
	garage, _ := q.ListGarageTanksByProfile(ctx, p.ProfileID)
	if len(garage) != 1 || garage[0].TankID != 10000052 {
		t.Fatalf("expected 1 tank 10000052, got %+v", garage)
	}

	// 3. Full bag all-or-nothing rollback test.
	// Fill all 45 slots of container 2.
	for s := 0; s < int(p.InventorySlots); s++ {
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       fmt.Sprintf("fill-%d", s),
			TemplateID: 999000 + int32(s),
			Count:      1,
			SlotNo:     int16(s),
		})
	}
	fullRes, err := economy.SendOfflineMail(ctx, pool, cat, clk, economy.MailSendRequest{
		RequestID: "req-mail-fullbag",
		Recipient: economy.MailRecipient{ID: p.ProfileID, Name: p.Name},
		Subject:   "Full Bag Test",
		Body:      "Rollback",
		Rewards: []economy.MailReward{
			{Kind: "currency", ID: "cash", Quantity: 1000},
			{Kind: "item", ID: 2600003, Quantity: 1},
		},
	})
	if err != nil {
		t.Fatalf("SendOfflineMail fullbag: %v", err)
	}
	claimFull := wrapMailV1Payload(t, map[string]any{
		"v":          1,
		"request_id": "claim-fullbag",
		"action":     "claim",
		"mail_id":    fullRes.MailID,
	})
	cRes := economy.HandleMailV1(ctx, pool, cat, clk, p.ProfileID, claimFull, false)
	if cRes.ErrorMsg == "" {
		t.Fatal("expected bag_full error on full bag claim")
	}
	afterRollback, _ := q.GetProfileByID(ctx, p.ProfileID)
	if afterRollback.Gold != 600 {
		t.Fatalf("Gold mutated on rolled-back claim: got %d, want 600", afterRollback.Gold)
	}
}

func TestAdminBuff91TanksAndAccountLifecyclePostgres(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	p := seedProfileForEconomy(t, ctx, pool, "buff_target", 0, 0, 0)

	// AdminBuff grants all 91 playable tanks + materials + currencies + ledger entries.
	res, err := economy.AdminBuff(ctx, pool, cat, clk, p.ProfileID, "op-1")
	if err != nil {
		t.Fatalf("AdminBuff: %v", err)
	}
	if res.TanksGranted != len(tanks.PlayableTanks) || res.TotalGarageSize != 91 {
		t.Fatalf("AdminBuff tanks = %+v, want 91", res)
	}
	if res.LedgerEntries < 5 {
		t.Fatalf("expected >= 5 ledger entries, got %d", res.LedgerEntries)
	}
	q := sqlcdb.New(pool)
	garage, _ := q.ListGarageTanksByProfile(ctx, p.ProfileID)
	if len(garage) != 91 {
		t.Fatalf("garage len = %d, want 91", len(garage))
	}
	ledgerRows, _ := q.ListLedgerByProfile(ctx, sqlcdb.ListLedgerByProfileParams{
		ProfileID: p.ProfileID,
		Limit:     10,
	})
	if len(ledgerRows) == 0 || ledgerRows[0].Reason != "admin_buff_91" {
		t.Fatalf("expected admin_buff_91 ledger entries, got %+v", ledgerRows)
	}

	// Account lifecycle: disable, enable, reset password, key file verification.
	if err := economy.AdminDisableAccount(ctx, pool, p.Username); err != nil {
		t.Fatalf("AdminDisableAccount: %v", err)
	}
	u, _ := q.GetUserByUsername(ctx, p.Username)
	if !u.Disabled {
		t.Fatal("expected user disabled=true")
	}
	if err := economy.AdminEnableAccount(ctx, pool, p.Username); err != nil {
		t.Fatalf("AdminEnableAccount: %v", err)
	}
	u, _ = q.GetUserByUsername(ctx, p.Username)
	if u.Disabled {
		t.Fatal("expected user disabled=false")
	}
	if err := economy.AdminResetPassword(ctx, pool, p.Username, "newsecret123"); err != nil {
		t.Fatalf("AdminResetPassword: %v", err)
	}
	u, _ = q.GetUserByUsername(ctx, p.Username)
	if !auth.VerifyPassword("newsecret123", u.PasswordHash) {
		t.Fatalf("AdminResetPassword hash not verifiable by auth.VerifyPassword: %q", u.PasswordHash)
	}

	keyPath := filepath.Join(t.TempDir(), "admin_buff.key")
	key, err := economy.LoadOrCreateAdminKey(keyPath)
	if err != nil {
		t.Fatalf("LoadOrCreateAdminKey: %v", err)
	}
	if !economy.VerifyAdminKey(key, key) {
		t.Fatal("VerifyAdminKey failed for valid key")
	}
	if economy.VerifyAdminKey(key, "wrong-key") {
		t.Fatal("VerifyAdminKey succeeded for wrong key")
	}
}

func TestAdminKeyWWWContainmentAndM813EntitlementsPostgres(t *testing.T) {
	tmp := t.TempDir()
	wwwDir := filepath.Join(tmp, "www")
	if err := os.MkdirAll(wwwDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if _, err := economy.LoadOrCreateAdminKeyInDir(filepath.Join(wwwDir, "admin_buff.key"), wwwDir); err == nil {
		t.Fatal("expected error for admin key inside wwwDir")
	}
	safeKeyPath := filepath.Join(tmp, "data", "admin_buff.key")
	key, err := economy.LoadOrCreateAdminKeyInDir(safeKeyPath, wwwDir)
	if err != nil {
		t.Fatalf("LoadOrCreateAdminKeyInDir outside www: %v", err)
	}
	if len(key) != 64 {
		t.Fatalf("key len = %d, want 64", len(key))
	}

	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	// Rejects non-"1" username and missing character "1".
	if _, err := economy.GrantM813Entitlements(ctx, pool, cat, clk, "other"); err == nil {
		t.Fatal("expected error for non-1 username")
	}
	if _, err := economy.GrantM813Entitlements(ctx, pool, cat, clk, "1"); err == nil {
		t.Fatal("expected error when character 1 does not exist")
	}

	// Seed user "1" with pre-existing 100 rename cards (2600002) and 1 halo (5500002).
	p1 := seedProfileForEconomy(t, ctx, pool, "1", 0, 0, 0)
	q := sqlcdb.New(pool)
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  p1.ProfileID,
		Container:  2,
		Uuid:       "pre-card-1",
		TemplateID: 2600002,
		Count:      100,
		SlotNo:     0,
	}); err != nil {
		t.Fatalf("InsertInventoryItem card: %v", err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  p1.ProfileID,
		Container:  9,
		Uuid:       "pre-halo-1",
		TemplateID: 5500002,
		Count:      1,
		SlotNo:     0,
	}); err != nil {
		t.Fatalf("InsertInventoryItem halo: %v", err)
	}

	res1, err := economy.GrantM813Entitlements(ctx, pool, cat, clk, "1")
	if err != nil {
		t.Fatalf("GrantM813Entitlements: %v", err)
	}
	if res1.AlreadyApplied || res1.RenameCardsAdded != 9999 {
		t.Fatalf("unexpected M813 result: %+v", res1)
	}
	if len(res1.HalosAdded) != 4 {
		t.Fatalf("expected 4 new halos (excluding owned 5500002), got %v", res1.HalosAdded)
	}

	items, _ := q.ListInventoryItemsByProfile(ctx, p1.ProfileID)
	var cardTotal int32
	haloCount := 0
	for _, it := range items {
		if it.Container == 2 && it.TemplateID == 2600002 {
			cardTotal += it.Count
		}
		if it.Container == 9 && it.Count > 0 {
			haloCount++
		}
	}
	if cardTotal != 10099 {
		t.Fatalf("total 2600002 count = %d, want 10099", cardTotal)
	}
	if haloCount != 5 {
		t.Fatalf("total halos in container 9 = %d, want 5", haloCount)
	}

	// Second call must be idempotent.
	res2, err := economy.GrantM813Entitlements(ctx, pool, cat, clk, "1")
	if err != nil {
		t.Fatalf("GrantM813Entitlements second call: %v", err)
	}
	if !res2.AlreadyApplied {
		t.Fatalf("expected AlreadyApplied=true on second call, got %+v", res2)
	}
}

func TestAdminAccountCreateDeleteRestorePreviewAndLoggingPostgres(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	// 1. AdminCreateAccount, AdminDeleteAccount, AdminRestoreAccount.
	if _, err := economy.AdminCreateAccount(ctx, pool, "bad user", "secret123"); err == nil {
		t.Fatal("expected error for whitespace username")
	}
	created, err := economy.AdminCreateAccount(ctx, pool, "new_adm_user", "secret123")
	if err != nil {
		t.Fatalf("AdminCreateAccount: %v", err)
	}
	if created.Username != "new_adm_user" || created.Disabled {
		t.Fatalf("unexpected created summary: %+v", created)
	}
	if _, err := economy.AdminCreateAccount(ctx, pool, "new_adm_user", "secret123"); err == nil {
		t.Fatal("expected duplicate error")
	}

	// Delete requires exact "XOA <username>" confirmation.
	if err := economy.AdminDeleteAccount(ctx, pool, "new_adm_user", "wrong"); err == nil {
		t.Fatal("expected confirmation error")
	}
	if err := economy.AdminDeleteAccount(ctx, pool, "new_adm_user", "XOA new_adm_user"); err != nil {
		t.Fatalf("AdminDeleteAccount: %v", err)
	}
	q := sqlcdb.New(pool)
	u, _ := q.GetUserByUsername(ctx, "new_adm_user")
	if !u.Disabled {
		t.Fatal("expected user disabled after soft delete")
	}
	if err := economy.AdminRestoreAccount(ctx, pool, "new_adm_user"); err != nil {
		t.Fatalf("AdminRestoreAccount: %v", err)
	}
	u, _ = q.GetUserByUsername(ctx, "new_adm_user")
	if u.Disabled {
		t.Fatal("expected user enabled after restore")
	}

	// Legacy protected account "danchoi36" cannot be soft-deleted.
	_ = seedProfileForEconomy(t, ctx, pool, "danchoi36", 0, 0, 0)
	if err := economy.AdminDeleteAccount(ctx, pool, "danchoi36", "XOA danchoi36"); err == nil {
		t.Fatal("expected legacy protection error for danchoi36")
	} else {
		var aErr *economy.AdminError
		if !errors.As(err, &aErr) || aErr.Code != "account_legacy_protected" {
			t.Fatalf("expected account_legacy_protected, got %v", err)
		}
	}

	// 2. Two-step Preview -> Execute with 300s preview proof expiry.
	keyPath := filepath.Join(t.TempDir(), "admin_buff.key")
	key, err := economy.LoadOrCreateAdminKey(keyPath)
	if err != nil {
		t.Fatalf("LoadOrCreateAdminKey: %v", err)
	}
	access, err := economy.NewAdminAccess(key, clk)
	if err != nil {
		t.Fatalf("NewAdminAccess: %v", err)
	}
	_, sess, err := access.Unlock(key)
	if err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	mgr := economy.NewAdminAccountOpManager(access.SecretKey())

	intent := economy.AdminAccountOpRequest{
		Action:    "create",
		RequestID: "op-create-1",
		Username:  "two_step_user",
		Password:  "pass1234",
	}
	rec, fp, err := mgr.Preview(ctx, pool, intent)
	if err != nil || rec.Status != "prepared" || fp == "" {
		t.Fatalf("Preview failed: rec=%+v fp=%q err=%v", rec, fp, err)
	}
	proofTok, _ := access.Prove(sess, fp)

	// Advance clock by 301s -> proof expires.
	clk.Advance(301 * time.Second)
	if _, err := mgr.Execute(ctx, pool, economy.AdminAccountExecuteRequest{
		Intent:       intent,
		PreviewToken: proofTok,
	}, func(tok, h string) bool {
		return access.CheckProof(sess, tok, h)
	}); err == nil {
		t.Fatal("expected account_preview_required after 300s expiry")
	}

	// Re-unlock, issue fresh proof, and execute within 300s.
	_, sess2, err := access.Unlock(key)
	if err != nil {
		t.Fatalf("Unlock 2: %v", err)
	}
	proofTok2, _ := access.Prove(sess2, fp)
	execRec, err := mgr.Execute(ctx, pool, economy.AdminAccountExecuteRequest{
		Intent:       intent,
		PreviewToken: proofTok2,
	}, func(tok, h string) bool {
		return access.CheckProof(sess2, tok, h)
	})
	if err != nil || execRec.Status != "completed" || execRec.Duplicate {
		t.Fatalf("Execute failed: rec=%+v err=%v", execRec, err)
	}
	// Duplicate execute returns Duplicate=true.
	dupRec, err := mgr.Execute(ctx, pool, economy.AdminAccountExecuteRequest{
		Intent:       intent,
		PreviewToken: proofTok2,
	}, func(tok, h string) bool {
		return access.CheckProof(sess2, tok, h)
	})
	if err != nil || !dupRec.Duplicate {
		t.Fatalf("expected Duplicate=true, got rec=%+v err=%v", dupRec, err)
	}

	// 3. DiagnosticLogger toggle + rotation.
	logDir := filepath.Join(t.TempDir(), "packet_log")
	logger := economy.NewDiagnosticLogger(logDir, clk)
	if st := logger.Status(); st.Enabled || st.Level != "INFO" || st.MaxBytes != 5*1024*1024 || st.Backups != 2 {
		t.Fatalf("unexpected initial logger status: %+v", st)
	}
	st, err := logger.SetEnabled(true)
	if err != nil || !st.Enabled {
		t.Fatalf("SetEnabled(true) failed: st=%+v err=%v", st, err)
	}
	if err := logger.LogInfo("test diagnostic line"); err != nil {
		t.Fatalf("LogInfo: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(logDir, "diagnostic.log"))
	if err != nil || !strings.Contains(string(raw), "Diagnostic file logging enabled") || !strings.Contains(string(raw), "test diagnostic line") {
		t.Fatalf("unexpected diagnostic.log content: err=%v raw=%q", err, string(raw))
	}
	if st, err := logger.SetEnabled(false); err != nil || st.Enabled {
		t.Fatalf("SetEnabled(false) failed: st=%+v err=%v", st, err)
	}
}
