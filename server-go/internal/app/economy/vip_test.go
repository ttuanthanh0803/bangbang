package economy_test

import (
	"context"
	"encoding/binary"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func encodeUseItem(container uint32, slot int16, count int32, autoUse uint8, target string) []byte {
	w := protocol.NewWriter(32)
	w.WriteU32(container)
	w.WriteI16(slot)
	w.WritePString(target)
	w.WriteI32(count)
	w.WriteU8(autoUse)
	return w.Bytes()
}

func encodeOpenVIPBuy(goodsID uint32, price int32, count int32) []byte {
	w := protocol.NewWriter(48)
	w.WriteI32(6) // GBT_OPEN_VIP
	w.WriteU32(goodsID)
	w.WriteU32(1) // COIN_CASH
	w.WriteI32(price)
	w.WriteI32(count)
	w.WriteU16(1) // 1 coin entry
	w.WriteU32(1) // COIN_CASH
	w.WriteI32(price * count)
	return w.Bytes()
}

func encodeStageReap(stageID uint32) []byte {
	w := protocol.NewWriter(8)
	w.WriteU32(stageID)
	w.WriteU8(1)
	return w.Bytes()
}

func hasMsgID(frames [][]byte, target uint16) bool {
	for _, f := range frames {
		if len(f) >= protocol.HeaderSize && binary.LittleEndian.Uint16(f[2:4]) == target {
			return true
		}
	}
	return false
}

func TestVIPQuickQueryOpenVIPStageRewardsAndGoldenPool(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	ctx := context.Background()
	q := sqlcdb.New(pool)

	// 1. Verify /goodsshopquickquery.php returns 2200003 (100), 2200006 (270), 2200004 (960)
	qs := url.Values{"tid": {"2200003,2200006,2200004"}}
	xmlBytes := economy.BuildQuickShopXML(cat, qs, 1700000000)
	xmlStr := string(xmlBytes)
	for _, want := range []string{`amount="3"`, `template_oid="2200003"`, `price1="100"`, `template_oid="2200006"`, `price1="270"`, `template_oid="2200004"`, `price1="960"`} {
		if !strings.Contains(xmlStr, want) {
			t.Fatalf("BuildQuickShopXML missing %s in:\n%s", want, xmlStr)
		}
	}

	profID, err := q.NextProfileID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	charUUID := "vip-overhaul-uuid"
	if _, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{Username: "vip_tester_full", PasswordHash: "hash"}); err != nil {
		t.Fatal(err)
	}
	_, err = q.CreateProfile(ctx, sqlcdb.CreateProfileParams{
		ProfileID:        profID,
		Username:         "vip_tester_full",
		CharUuid:         charUUID,
		Name:             "VIPTesterFull",
		Level:            10,
		Sex:              1,
		VipLevel:         0,
		Avatar:           2801001,
		DecorateID:       0,
		InventorySlots:   90,
		SelectedTankUuid: "tank-1",
		TankID:           10000001,
		TankLevel:        1,
		Gold:             1500,
		Silver:           5000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.EnsurePvEStamina(ctx, sqlcdb.EnsurePvEStaminaParams{
		ProfileID: profID, Thew: 100, Tickets: 3,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Open VIP Quarter (2200006 -> goods 998006002, price 270 Xu) via C250 GBT_OPEN_VIP
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	clk := clock.NewFake(now)
	openRes := economy.ApplyCosmeticBuy(ctx, pool, cat, clk, profID, encodeOpenVIPBuy(998006002, 270, 1), false)
	if openRes.ErrorMsg != "" || !openRes.VIPChanged {
		t.Fatalf("ApplyCosmeticBuy GBT_OPEN_VIP failed: err=%q vipChanged=%v", openRes.ErrorMsg, openRes.VIPChanged)
	}
	if !hasMsgID(openRes.Frames, protocol.MsgSNotifyVipChange) ||
		!hasMsgID(openRes.Frames, protocol.MsgSRankAttrUpdate) ||
		!hasMsgID(openRes.Frames, protocol.MsgSNotifyStageReward) {
		t.Fatalf("missing S1049/S85/S1306 in GBT_OPEN_VIP response frames (%d frames)", len(openRes.Frames))
	}
	pAfterOpen, _ := q.GetProfileByID(ctx, profID)
	// 270 Xu -> 270 VIP points -> VIP 2 (>= 250)! Super VIP stays 0. Daily ExtraThew (+25) granted.
	if pAfterOpen.Gold != 1230 || pAfterOpen.VipPoints != 270 || pAfterOpen.VipPointsToday != 270 ||
		pAfterOpen.VipLevel != 2 || pAfterOpen.SuperVipExpiresAt != 0 ||
		pAfterOpen.VipExpiresAt != now.Unix()+2160*3600 {
		t.Fatalf("unexpected profile after Quarter VIP: %+v", pAfterOpen)
	}
	stAfterOpen, _ := q.GetPvEStamina(ctx, profID)
	if stAfterOpen.Thew != 125 || stAfterOpen.ThewVip != 25 {
		t.Fatalf("expected ExtraThew 25 granted (thew=125, thew_vip=25), got (%d, %d)", stAfterOpen.Thew, stAfterOpen.ThewVip)
	}

	// 3. Claim VIP 2 Daily Gift (Stage 601 -> box 2001105) via C74
	dailyFrames := economy.ClaimVIPStageReward(ctx, pool, cat, clk, profID, encodeStageReap(601), false)
	if !hasMsgID(dailyFrames, protocol.MsgSNotifyStageReapResult) || !hasMsgID(dailyFrames, protocol.MsgSNotifyStageReward) {
		t.Fatalf("expected S1307 + S1306 on daily VIP claim")
	}
	// Duplicate claim same day must fail
	dupDaily := economy.ClaimVIPStageReward(ctx, pool, cat, clk, profID, encodeStageReap(601), false)
	if !hasMsgID(dupDaily, protocol.MsgSTip) {
		t.Fatalf("expected duplicate daily VIP claim rejection tip")
	}

	// 4. Claim VIP Level 1 gift (Stage 1600 -> box 2001121) then VIP Level 2 gift (Stage 1601 -> box 2001122)
	lvl1Frames := economy.ClaimVIPStageReward(ctx, pool, cat, clk, profID, encodeStageReap(1600), false)
	if !hasMsgID(lvl1Frames, protocol.MsgSNotifyStageReapResult) {
		t.Fatalf("expected S1307 on stage 1600 claim")
	}
	lvl2Frames := economy.ClaimVIPStageReward(ctx, pool, cat, clk, profID, encodeStageReap(1601), false)
	if !hasMsgID(lvl2Frames, protocol.MsgSNotifyStageReapResult) {
		t.Fatalf("expected S1307 on stage 1601 claim")
	}

	// Open VIP2 Level Gift Box (2001122) from inventory -> grants 25000 Silver + 2200007 card + materials
	invItems, _ := q.ListInventoryItemsByProfile(ctx, profID)
	var box2001122Slot int16 = -1
	for _, it := range invItems {
		if it.TemplateID == 2001122 {
			box2001122Slot = it.SlotNo
			break
		}
	}
	if box2001122Slot < 0 {
		t.Fatalf("2001122 gift box not found in inventory")
	}
	openBoxRes := economy.ApplyCosmeticUse(ctx, pool, cat, profID, charUUID, encodeUseItem(2, box2001122Slot, 1, 0, ""), false)
	if openBoxRes.ErrorMsg != "" {
		t.Fatalf("open 2001122 box failed: %s", openBoxRes.ErrorMsg)
	}
	pAfterBox, _ := q.GetProfileByID(ctx, profID)
	if pAfterBox.Silver != 5000+25000 {
		t.Fatalf("expected 30000 silver from 2001122, got %d", pAfterBox.Silver)
	}

	// 5. Golden Pool: accumulate and draw via C167 -> S1522 + S1039 + S85
	if _, err := q.UpdateProfileGoldenPool(ctx, sqlcdb.UpdateProfileGoldenPoolParams{
		ProfileID: profID, GoldenPool: 1200,
	}); err != nil {
		t.Fatal(err)
	}
	poolFrames := economy.DrawGoldenPool(ctx, pool, cat, clk, profID, false)
	if !hasMsgID(poolFrames, protocol.MsgSDrawGoldenPoolResult) || !hasMsgID(poolFrames, protocol.MsgSCurrencyUpdate) {
		t.Fatalf("expected S1522 + S1039 from DrawGoldenPool")
	}
	pAfterPool, _ := q.GetProfileByID(ctx, profID)
	if pAfterPool.GoldenPool != 0 || pAfterPool.Silver != 30000+1200 {
		t.Fatalf("unexpected golden pool state after draw: pool=%d silver=%d", pAfterPool.GoldenPool, pAfterPool.Silver)
	}

	// 6. Free inventory VIP card (0 points -> auto-bucked to >= 10 points = VIP 1) + expired decay (-5/day)
	prof2ID, _ := q.NextProfileID(ctx)
	_, _ = q.CreateUser(ctx, sqlcdb.CreateUserParams{Username: "vip_free_card_user", PasswordHash: "hash"})
	_, _ = q.CreateProfile(ctx, sqlcdb.CreateProfileParams{
		ProfileID: prof2ID, Username: "vip_free_card_user", CharUuid: "free-card-uuid", Name: "FreeCardUser",
		Level: 5, Sex: 1, Avatar: 2801001, InventorySlots: 90, SelectedTankUuid: "t2", TankID: 10000001, TankLevel: 1,
	})
	_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof2ID, Container: 2, Uuid: "free-3d-card", TemplateID: 2200007, Count: 1, SlotNo: 0,
	})
	freeRes := economy.ApplyCosmeticUse(ctx, pool, cat, prof2ID, "free-card-uuid", encodeUseItem(2, 0, 1, 0, ""), false)
	if freeRes.ErrorMsg != "" || !freeRes.VIPChanged || !hasMsgID(freeRes.Frames, protocol.MsgSNotifyVipChange) {
		t.Fatalf("free card use failed: err=%q", freeRes.ErrorMsg)
	}
	pFree, _ := q.GetProfileByID(ctx, prof2ID)
	if pFree.VipPoints != 10 || pFree.VipLevel != 1 {
		t.Fatalf("expected min 10 VIP points & level 1 after free card, got points=%d level=%d", pFree.VipPoints, pFree.VipLevel)
	}
	// Advance clock past expiry by 2 full days -> -10 points decay (10 -> 0)
	expiredAt := pFree.VipExpiresAt
	clkFuture := clock.NewFake(time.Unix(expiredAt, 0).Add(48 * time.Hour))
	pDecayed, err := economy.SyncProfileVIPState(ctx, pool, cat, clkFuture, prof2ID)
	if err != nil {
		t.Fatal(err)
	}
	if pDecayed.VipPoints != 0 || pDecayed.VipLevel != 0 {
		t.Fatalf("expected 10 -> 0 points decay 2 days after expiry, got points=%d level=%d", pDecayed.VipPoints, pDecayed.VipLevel)
	}
}
