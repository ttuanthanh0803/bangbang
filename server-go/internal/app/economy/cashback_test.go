package economy_test

import (
	"context"
	"encoding/binary"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func encodeBuyCashbackPayload(kind int32, goods, coin uint32, price, count int32) []byte {
	w := protocol.NewWriter(32)
	w.WriteI32(kind)
	w.WriteU32(goods)
	w.WriteU32(coin)
	w.WriteI32(price)
	w.WriteI32(count)
	w.WriteU16(1)
	w.WriteU32(coin)
	w.WriteI32(price * count)
	return w.Bytes()
}

func assertSettleAwardFrame(t *testing.T, frames [][]byte, wantOpType uint32, wantGift int32, wantItemID uint32, wantItemCount int32) {
	t.Helper()
	for _, fr := range frames {
		if len(fr) < protocol.HeaderSize {
			continue
		}
		if binary.LittleEndian.Uint16(fr[2:4]) != protocol.MsgSSettleAward {
			continue
		}
		p := fr[protocol.HeaderSize:]
		if len(p) < 38 {
			t.Fatalf("short S1104 payload: %d bytes", len(p))
		}
		opType := binary.LittleEndian.Uint32(p[0:4])
		cash := int32(binary.LittleEndian.Uint32(p[4:8]))
		gift := int32(binary.LittleEndian.Uint32(p[8:12]))
		golden := int32(binary.LittleEndian.Uint32(p[12:16]))
		glory := int32(binary.LittleEndian.Uint32(p[16:20]))
		vecCount := binary.LittleEndian.Uint16(p[20:22])
		if opType != wantOpType || cash != 0 || gift != wantGift || golden != 0 || glory != 0 {
			t.Fatalf("unexpected S1104 header fields: op=%d cash=%d gift=%d golden=%d glory=%d", opType, cash, gift, golden, glory)
		}
		if vecCount != 1 {
			t.Fatalf("expected 1 settle item group, got %d", vecCount)
		}
		itemCount := binary.LittleEndian.Uint16(p[26:28])
		if itemCount != 1 {
			t.Fatalf("expected 1 settle item entry, got %d", itemCount)
		}
		tid := binary.LittleEndian.Uint32(p[28:32])
		cnt := int32(binary.LittleEndian.Uint32(p[32:36]))
		if tid != wantItemID || cnt != wantItemCount {
			t.Fatalf("unexpected S1104 item entry: id=%d count=%d, want id=%d count=%d", tid, cnt, wantItemID, wantItemCount)
		}
		// Remaining: tankVecCount(u16=0) + exp(i32=0) + fizz(u16=0) + isShow(u8=1) + extInfo(u32=0)
		isShow := p[36+2+4+2]
		if isShow != 1 {
			t.Fatalf("expected S1104 IsShow=1, got %d", isShow)
		}
		return
	}
	t.Fatalf("expected S1104 MsgSSettleAward frame")
}

func TestCashbackMonthCardLifecycle(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	// 2026-11-28 12:00:00 ICT (UTC+7)
	ict := time.FixedZone("ICT", 7*3600)
	clk := clock.NewFake(time.Date(2026, 11, 28, 12, 0, 0, 0, ict))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedProfileForEconomy(t, ctx, pool, "cashback_user", 1000, 0, 0)

	// 1. Buy Thẻ Tháng Xu Khóa via C250 GBT_CASH_BACK (kind=11, goods=402600008, coin=1, price=200)
	buyPayload := encodeBuyCashbackPayload(economy.CashbackBuyType, economy.CashbackCardGoodsID, 1, 200, 1)
	buyRes := economy.ApplyCosmeticBuy(ctx, pool, cat, clk, prof.ProfileID, buyPayload, false)
	if buyRes.ErrorMsg != "" {
		t.Fatalf("buy cashback card failed: %s", buyRes.ErrorMsg)
	}
	if !hasFrameMsgID(buyRes.Frames, protocol.MsgSCurrencyUpdate) || !hasFrameMsgID(buyRes.Frames, protocol.MsgSNotifyCashbackInfo) {
		t.Fatalf("expected S1039 and S81 in buy response, got %d frames", len(buyRes.Frames))
	}

	p1, err := q.GetProfileByID(ctx, prof.ProfileID)
	if err != nil {
		t.Fatalf("GetProfileByID: %v", err)
	}
	if p1.Gold != 800 {
		t.Fatalf("expected Gold=800 after 200 Xu purchase, got %d", p1.Gold)
	}
	t0 := time.Date(2026, 11, 28, 0, 0, 0, 0, ict).Unix()
	if p1.CashbackTimes != t0+30*86400-1 || p1.CashbackPicked != t0-86400 {
		t.Fatalf("unexpected cashback timestamps: times=%d picked=%d (t0=%d)", p1.CashbackTimes, p1.CashbackPicked, t0)
	}

	// 2. Claim Day 1 via C80 -> +30 Xu Khóa, +1 Bóng Thần Bí (2600004) with S1104 popup (no S1501 tip)
	claim1 := economy.ClaimCashback(ctx, pool, cat, clk, prof.ProfileID, false)
	if !hasFrameMsgID(claim1, protocol.MsgSCurrencyUpdate) || !hasFrameMsgID(claim1, protocol.MsgSNotifyCashbackInfo) {
		t.Fatalf("expected S1039 and S81 on claim1, got %d frames", len(claim1))
	}
	if hasFrameMsgID(claim1, protocol.MsgSTip) {
		t.Fatalf("expected no S1501 tip on successful claim1")
	}
	assertSettleAwardFrame(t, claim1, 3, 30, economy.CashbackDefaultBonusItem, 1)
	p2, _ := q.GetProfileByID(ctx, prof.ProfileID)
	if p2.Voucher != 30 || p2.CashbackPicked != t0 {
		t.Fatalf("expected Voucher=30 and CashbackPicked=%d, got Voucher=%d picked=%d", t0, p2.Voucher, p2.CashbackPicked)
	}
	items, _ := q.ListInventoryItemsByProfile(ctx, prof.ProfileID)
	var mysteryCount int32
	for _, it := range items {
		if it.TemplateID == economy.CashbackDefaultBonusItem {
			mysteryCount += it.Count
		}
	}
	if mysteryCount != 1 {
		t.Fatalf("expected 1x 2600004 after Day 1 claim, got %d", mysteryCount)
	}

	// 3. Claim again same day -> no duplicate reward (keeps S1501 tip, no S1104 popup)
	claimDup := economy.ClaimCashback(ctx, pool, cat, clk, prof.ProfileID, false)
	if hasFrameMsgID(claimDup, protocol.MsgSCurrencyUpdate) || hasFrameMsgID(claimDup, protocol.MsgSSettleAward) {
		t.Fatalf("expected no currency update or award popup on same-day duplicate claim")
	}
	if !hasFrameMsgID(claimDup, protocol.MsgSTip) {
		t.Fatalf("expected S1501 tip on same-day duplicate claim")
	}

	// 4. Advance clock by 3 days -> ClaimCashback grants 3 days (+90 Xu Khóa, +3 Bóng Thần Bí)
	clk.Advance(3 * 24 * time.Hour)
	claim3 := economy.ClaimCashback(ctx, pool, cat, clk, prof.ProfileID, false)
	if !hasFrameMsgID(claim3, protocol.MsgSCurrencyUpdate) || !hasFrameMsgID(claim3, protocol.MsgSNotifyCashbackInfo) {
		t.Fatalf("expected S1039 and S81 on 3-day claim")
	}
	if hasFrameMsgID(claim3, protocol.MsgSTip) {
		t.Fatalf("expected no S1501 tip on successful 3-day claim")
	}
	assertSettleAwardFrame(t, claim3, 3, 90, economy.CashbackDefaultBonusItem, 3)
	p3, _ := q.GetProfileByID(ctx, prof.ProfileID)
	if p3.Voucher != 120 {
		t.Fatalf("expected Voucher=120 after 3-day claim, got %d", p3.Voucher)
	}
	items, _ = q.ListInventoryItemsByProfile(ctx, prof.ProfileID)
	mysteryCount = 0
	for _, it := range items {
		if it.TemplateID == economy.CashbackDefaultBonusItem {
			mysteryCount += it.Count
		}
	}
	if mysteryCount != 4 {
		t.Fatalf("expected 4x 2600004 after 4 total claimed days, got %d", mysteryCount)
	}

	// 5. Renew while active via C250 kind=11 AND via C153 bag item 2600008
	renewRes := economy.ApplyCosmeticBuy(ctx, pool, cat, clk, prof.ProfileID, buyPayload, false)
	if renewRes.ErrorMsg != "" {
		t.Fatalf("renew cashback card failed: %s", renewRes.ErrorMsg)
	}
	p4, _ := q.GetProfileByID(ctx, prof.ProfileID)
	if p4.CashbackTimes != p3.CashbackTimes+30*86400 {
		t.Fatalf("expected CashbackTimes extended by 30d: before=%d after=%d", p3.CashbackTimes, p4.CashbackTimes)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 2, Uuid: "cb-card-1", TemplateID: economy.CashbackCardItemID, ExtFlag: 1, Count: 1, CreateTime: int32(clk.Now().Unix()), SlotNo: 5,
	}); err != nil {
		t.Fatalf("InsertInventoryItem 2600008: %v", err)
	}
	useW := protocol.NewWriter(16)
	useW.WriteU32(2)
	useW.WriteI16(5)
	useW.WritePString("")
	useW.WriteI32(1)
	useW.WriteU8(0)
	useRes := economy.ApplyCosmeticUse(ctx, pool, cat, prof.ProfileID, prof.CharUuid, useW.Bytes(), false)
	if useRes.ErrorMsg != "" {
		t.Fatalf("ApplyCosmeticUse 2600008 failed: %s", useRes.ErrorMsg)
	}
	p5, _ := q.GetProfileByID(ctx, prof.ProfileID)
	if p5.CashbackTimes != p4.CashbackTimes+30*86400 {
		t.Fatalf("expected bag use to extend CashbackTimes by 30d: before=%d after=%d", p4.CashbackTimes, p5.CashbackTimes)
	}

	// 6. Advance past expiry -> claim remaining days once, then further claims blocked
	clk.Advance(95 * 24 * time.Hour)
	_ = economy.ClaimCashback(ctx, pool, cat, clk, prof.ProfileID, false)
	afterExpiry := economy.ClaimCashback(ctx, pool, cat, clk, prof.ProfileID, false)
	if hasFrameMsgID(afterExpiry, protocol.MsgSCurrencyUpdate) {
		t.Fatalf("expected no currency update after expiry")
	}
}
