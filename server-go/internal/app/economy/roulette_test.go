package economy_test

import (
	"context"
	"encoding/binary"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func encodeC250Buy(goods uint32, coin uint32, price, count int32) []byte {
	w := protocol.NewWriter(32)
	w.WriteI32(1) // GBT_NORMAL
	w.WriteU32(goods)
	w.WriteU32(coin)
	w.WriteI32(price)
	w.WriteI32(count)
	w.WriteU16(1)
	w.WriteU32(coin)
	w.WriteI32(price * count)
	return w.Bytes()
}

func encodeC155Convert(recipeID, amount uint32) []byte {
	w := protocol.NewWriter(12)
	w.WriteU16(1)
	w.WriteU32(recipeID)
	w.WriteU32(amount)
	w.WriteU16(0) // coinCount = 0
	return w.Bytes()
}

func findFrame(frames [][]byte, msgID uint16) ([]byte, bool) {
	for _, fr := range frames {
		if len(fr) >= protocol.HeaderSize && binary.LittleEndian.Uint16(fr[2:4]) == msgID {
			return fr[protocol.HeaderSize:], true
		}
	}
	return nil, false
}

func countItemsInContainer(ctx context.Context, t *testing.T, q *sqlcdb.Queries, profileID int64, itemID int32) int32 {
	t.Helper()
	items, err := q.ListInventoryItemsByProfile(ctx, profileID)
	if err != nil {
		t.Fatalf("ListInventoryItemsByProfile: %v", err)
	}
	var total int32
	for _, it := range items {
		if it.TemplateID == itemID {
			total += it.Count
		}
	}
	return total
}

func TestRouletteQuickShopAndBothEventsLifecycle(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1783500000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedProfileForEconomy(t, ctx, pool, "rlte_hero", 2000, 0, 0)

	// 1. QuickShop XML returns Activity 350 ticket (2003170) at 20 Cash.
	qs := url.Values{"tid": {"2003170"}}
	xmlRaw := string(economy.BuildQuickShopXML(cat, qs, clk.Now().Unix()))
	if !strings.Contains(xmlRaw, `template_oid="2003170"`) || !strings.Contains(xmlRaw, `price1="20"`) {
		t.Fatalf("unexpected QuickShop XML:\n%s", xmlRaw)
	}

	// 2. Buy 11x 2003170 (Activity 350) via C250.
	b1 := economy.ApplyCosmeticBuy(ctx, pool, cat, clk, prof.ProfileID, encodeC250Buy(economy.RouletteTicketDragonBoatGoodsID, 1, 20, 11), false)
	if b1.ErrorMsg != "" {
		t.Fatalf("buy 2003170 failed: %s", b1.ErrorMsg)
	}
	if cnt := countItemsInContainer(ctx, t, q, prof.ProfileID, economy.RouletteTicketDragonBoatID); cnt != 11 {
		t.Fatalf("2003170 count = %d, want 11", cnt)
	}

	// 3. Activity 350 (type 13) 1x spin hitting non-jackpot (roll=0 -> nID=170, 2600065 x88, nShowLucky=1).
	res13 := economy.SpinRoulette(ctx, pool, cat, clk, prof.ProfileID, economy.RouletteTypeDragonBoat, 0, false, func(int64) int64 { return 0 })
	if res13.ErrorMsg != "" {
		t.Fatalf("spin13 1x failed: %s", res13.ErrorMsg)
	}
	if res13.NewGiftPool != 10010 || res13.SpinCount != 1 {
		t.Fatalf("spin13 state = (%d, %d), want (10010, 1)", res13.NewGiftPool, res13.SpinCount)
	}
	if _, ok := findFrame(res13.Frames, protocol.MsgSNotifyRouletteRet); !ok {
		t.Fatal("expected S1107 on 1x spin")
	}
	if p1104, ok := findFrame(res13.Frames, protocol.MsgSSettleAward); !ok {
		t.Fatal("expected S1104 on 1x spin")
	} else {
		op := binary.LittleEndian.Uint32(p1104[0:4])
		if op != protocol.SettleTypeRoulette {
			t.Fatalf("S1104 OpType = %d, want 9", op)
		}
	}

	// 4. Activity 350 (type 13) 10x batch spin hitting Jackpot 5000001 on 1st roll, then normal item on rest.
	// In XML, nID=176 (5000001) cumulative rate starts at 10000+1800000+1800000+500000+150000+1000000 = 5,260,000.
	callIdx := 0
	res13Batch := economy.SpinRoulette(ctx, pool, cat, clk, prof.ProfileID, economy.RouletteTypeDragonBoat, 1, false, func(total int64) int64 {
		callIdx++
		if callIdx == 1 {
			return 5260000 // lands inside nID=176 (5000001)
		}
		return 10000 // lands inside nID=171 (3000148)
	})
	if res13Batch.ErrorMsg != "" {
		t.Fatalf("spin13 10x failed: %s", res13Batch.ErrorMsg)
	}
	if _, ok := findFrame(res13Batch.Frames, protocol.MsgSNotifyRouletteRet); ok {
		t.Fatal("did not expect S1107 on 10x batch spin")
	}
	if len(res13Batch.BroadcastMessages) != 1 || res13Batch.BroadcastMessages[0].PlayItemID != economy.RouletteJackpotItemID {
		t.Fatalf("expected jackpot world broadcast, got %+v", res13Batch.BroadcastMessages)
	}
	// Pool was 10010 -> +10 = 10020 won on spin 1 -> reset to 10000 -> +9*10 = 10090.
	if res13Batch.NewGiftPool != 10090 {
		t.Fatalf("pool after jackpot+9 spins = %d, want 10090", res13Batch.NewGiftPool)
	}
	pAfter13, _ := q.GetProfileByID(ctx, prof.ProfileID)
	if pAfter13.Voucher != 10020 {
		t.Fatalf("Voucher after jackpot = %d, want 10020", pAfter13.Voucher)
	}
	awards13, _, err := economy.GetRouletteAwardList(ctx, pool, economy.RouletteTypeDragonBoat, 20)
	if err != nil || len(awards13) < 2 || awards13[0].RollID != 176 || awards13[0].Count != 10020 {
		t.Fatalf("jackpot award history = (%+v, %v), want latest roll=176 count=10020", awards13, err)
	}

	// Insufficient tickets on type 13 must fail cleanly and emit S1104 unlock + S1501 tip.
	res13Empty := economy.SpinRoulette(ctx, pool, cat, clk, prof.ProfileID, economy.RouletteTypeDragonBoat, 0, false, nil)
	if res13Empty.ErrorMsg == "" {
		t.Fatal("expected error when 2003170 tickets exhausted")
	}
	if p1104Err, ok := findFrame(res13Empty.Frames, protocol.MsgSSettleAward); !ok {
		t.Fatal("expected S1104 UI reset frame on error")
	} else {
		op := binary.LittleEndian.Uint32(p1104Err[0:4])
		extInfo := binary.LittleEndian.Uint32(p1104Err[len(p1104Err)-4:])
		isShow := p1104Err[len(p1104Err)-5]
		if op != protocol.SettleTypeRoulette || isShow != 0 || extInfo != 1 {
			t.Fatalf("unexpected error S1104 reset: op=%d isShow=%d extInfo=%d", op, isShow, extInfo)
		}
	}
	if _, ok := findFrame(res13Empty.Frames, protocol.MsgSTip); !ok {
		t.Fatal("expected S1501 tip frame on error")
	}

	// Activity 351 (type 14) must be rejected cleanly now that it is removed.
	resRemoved := economy.SpinRoulette(ctx, pool, cat, clk, prof.ProfileID, 14, 0, false, nil)
	if resRemoved.ErrorMsg == "" {
		t.Fatal("expected type 14 to be rejected")
	}
}

func TestRouletteRollbackOnFullBag(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1783500000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedProfileForEconomy(t, ctx, pool, "rlte_fullbag", 0, 0, 0)
	// Fill all 90 slots of container 2, keeping 5 tickets in slot 0.
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  prof.ProfileID,
		Container:  2,
		Uuid:       "rlte-ticket-0",
		TemplateID: economy.RouletteTicketDragonBoatID,
		ExtFlag:    1,
		Count:      5,
		SlotNo:     0,
	}); err != nil {
		t.Fatalf("insert ticket: %v", err)
	}
	for slot := int16(1); slot < 90; slot++ {
		if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  prof.ProfileID,
			Container:  2,
			Uuid:       "filler-" + string(rune('a'+slot/26)) + string(rune('a'+slot%26)),
			TemplateID: 2003017,
			ExtFlag:    1,
			Count:      9999,
			SlotNo:     slot,
		}); err != nil {
			t.Fatalf("insert filler slot %d: %v", slot, err)
		}
	}

	// Spin hitting 2600065 (nContType=2) -> bag is full -> must fail and NOT consume tickets!
	res := economy.SpinRoulette(ctx, pool, cat, clk, prof.ProfileID, economy.RouletteTypeDragonBoat, 0, false, func(int64) int64 { return 0 })
	if res.ErrorMsg == "" {
		t.Fatal("expected bag-full error")
	}
	if _, ok := findFrame(res.Frames, protocol.MsgSSettleAward); !ok {
		t.Fatal("expected S1104 UI reset frame on bag-full error")
	}
	if cnt := countItemsInContainer(ctx, t, q, prof.ProfileID, economy.RouletteTicketDragonBoatID); cnt != 5 {
		t.Fatalf("tickets mutated on failed spin: got %d, want 5", cnt)
	}
}
