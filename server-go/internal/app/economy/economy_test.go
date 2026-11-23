package economy_test

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

type economyGoldenVectors struct {
	PublicCatalog struct {
		V          int    `json:"v"`
		Revision   string `json:"revision"`
		TabCount   int    `json:"tab_count"`
		OfferCount int    `json:"offer_count"`
		BoxCount   int    `json:"box_count"`
	} `json:"public_catalog"`
	Packets struct {
		Currencies [6]int32               `json:"currencies"`
		S1039Hex   string                 `json:"s1039_hex"`
		S1023Hex   string                 `json:"s1023_hex"`
		S85Hex     string                 `json:"s85_hex"`
		S1100Hex   string                 `json:"s1100_hex"`
		SampleItem protocol.InventoryItem `json:"sample_item"`
	} `json:"packets"`
}

func loadCatalogForEconomy(t *testing.T) *gamedata.Catalog {
	t.Helper()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	return cat
}

func seedProfileForEconomy(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string, gold, silver, voucher int64) sqlcdb.Profile {
	t.Helper()
	q := sqlcdb.New(pool)
	if _, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{
		Username:     name,
		PasswordHash: "hash",
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	pid, err := q.NextProfileID(ctx)
	if err != nil {
		t.Fatalf("NextProfileID: %v", err)
	}
	p, err := q.CreateProfile(ctx, sqlcdb.CreateProfileParams{
		ProfileID:        pid,
		Username:         name,
		CharUuid:         fmt.Sprintf("char-%d", pid),
		Name:             name,
		Level:            10,
		Sex:              1,
		Avatar:           2801001,
		InventorySlots:   45,
		SelectedTankUuid: fmt.Sprintf("tank-%d", pid),
		TankID:           10000001,
		TankLevel:        1,
		Gold:             gold,
		Silver:           silver,
		Voucher:          voucher,
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	return p
}

func encodeCosmeticBuyPayload(tplID uint32) []byte {
	w := protocol.NewWriter(38)
	w.WriteI32(1)
	w.WriteU32(protocol.CosmeticGoodsBase + tplID)
	w.WriteU32(protocol.CosmeticSilverCoin)
	w.WriteI32(protocol.CosmeticFixedPrice)
	w.WriteI32(1)
	w.WriteU16(1)
	w.WriteU32(protocol.CosmeticSilverCoin)
	w.WriteI32(protocol.CosmeticFixedPrice)
	return w.Bytes()
}

func encodeCosmeticUsePayload(container uint32, slot int16) []byte {
	w := protocol.NewWriter(13)
	w.WriteU32(container)
	w.WriteI16(slot)
	w.WritePString("")
	w.WriteI32(1)
	w.WriteU8(0)
	return w.Bytes()
}

func wrapShopV1Payload(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	out := make([]byte, 2+len(raw))
	binary.LittleEndian.PutUint16(out[:2], uint16(len(raw)))
	copy(out[2:], raw)
	return out
}

func decodeShopV1ReplyJSON(t *testing.T, frames [][]byte) map[string]any {
	t.Helper()
	for _, fr := range frames {
		if protocol.FrameMsgID(fr) == protocol.MsgSShopV1Reply {
			body := fr[protocol.HeaderSize:]
			if len(body) < 2 {
				t.Fatalf("truncated S60009 body")
			}
			var out map[string]any
			if err := json.Unmarshal(body[2:], &out); err != nil {
				t.Fatalf("Unmarshal S60009: %v", err)
			}
			return out
		}
	}
	t.Fatalf("missing S60009 frame in %d frames", len(frames))
	return nil
}

func TestEconomyGoldenParity(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "economy_shop_vectors.json"))
	if err != nil {
		t.Fatalf("ReadFile economy_shop_vectors.json: %v", err)
	}
	var vec economyGoldenVectors
	if err := json.Unmarshal(raw, &vec); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	cat := loadCatalogForEconomy(t)
	shopCat, err := economy.LoadNormalShopCatalog(cat)
	if err != nil {
		t.Fatalf("LoadNormalShopCatalog: %v", err)
	}
	pub := shopCat.PublicCatalogPayload()
	if pub["v"] != vec.PublicCatalog.V || pub["revision"] != vec.PublicCatalog.Revision {
		t.Fatalf("public catalog header mismatch: got v=%v rev=%v, want v=%d rev=%s",
			pub["v"], pub["revision"], vec.PublicCatalog.V, vec.PublicCatalog.Revision)
	}
	if len(shopCat.Tabs) != vec.PublicCatalog.TabCount ||
		len(shopCat.Offers) != vec.PublicCatalog.OfferCount ||
		len(shopCat.Boxes) != vec.PublicCatalog.BoxCount {
		t.Fatalf("public catalog counts=(%d,%d,%d), want (%d,%d,%d)",
			len(shopCat.Tabs), len(shopCat.Offers), len(shopCat.Boxes),
			vec.PublicCatalog.TabCount, vec.PublicCatalog.OfferCount, vec.PublicCatalog.BoxCount)
	}

	got1039 := hex.EncodeToString(protocol.EncodeCurrencyUpdate(vec.Packets.Currencies)[protocol.HeaderSize:])
	if got1039 != vec.Packets.S1039Hex {
		t.Fatalf("S1039 mismatch: got %s, want %s", got1039, vec.Packets.S1039Hex)
	}
	got1023 := hex.EncodeToString(protocol.EncodeAvatarUpdate(vec.Packets.SampleItem.TemplateID)[protocol.HeaderSize:])
	if got1023 != vec.Packets.S1023Hex {
		t.Fatalf("S1023 mismatch: got %s, want %s", got1023, vec.Packets.S1023Hex)
	}
	got85 := hex.EncodeToString(protocol.EncodeDecorateUpdate(2901001)[protocol.HeaderSize:])
	if got85 != vec.Packets.S85Hex {
		t.Fatalf("S85 mismatch: got %s, want %s", got85, vec.Packets.S85Hex)
	}
	got1100 := hex.EncodeToString(protocol.EncodeInventoryList(4, []protocol.InventoryItem{vec.Packets.SampleItem}, 2))
	if got1100 != vec.Packets.S1100Hex {
		t.Fatalf("S1100 mismatch: got %s, want %s", got1100, vec.Packets.S1100Hex)
	}
}

func TestConcurrentCosmeticBuyNoNegativeBalanceOrDupe(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	// Pick two valid avatar template IDs from cosmetic_shop_catalog.
	var cosMap map[string]struct {
		ID        int `json:"id"`
		Container int `json:"container"`
	}
	if err := json.Unmarshal(cat.CosmeticShopCatalog(), &cosMap); err != nil {
		t.Fatalf("Unmarshal CosmeticShopCatalog: %v", err)
	}
	var tplIDs []uint32
	for _, v := range cosMap {
		if v.Container == 4 {
			tplIDs = append(tplIDs, uint32(v.ID))
			if len(tplIDs) >= 8 {
				break
			}
		}
	}
	if len(tplIDs) < 2 {
		t.Fatal("expected at least 2 container-4 cosmetics in catalog")
	}

	// Case A: 8 concurrent requests buying different cosmetics with 150 silver -> max 1 succeeds, silver == 50 >= 0.
	p1 := seedProfileForEconomy(t, ctx, pool, "cos_limit", 0, 150, 0)
	var wg sync.WaitGroup
	successes := 0
	var mu sync.Mutex
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(tid uint32) {
			defer wg.Done()
			res := economy.ApplyCosmeticBuy(ctx, pool, cat, clk, p1.ProfileID, encodeCosmeticBuyPayload(tid), false)
			if res.ErrorMsg == "" {
				mu.Lock()
				successes++
				mu.Unlock()
			}
		}(tplIDs[i%len(tplIDs)])
	}
	wg.Wait()
	if successes != 1 {
		t.Fatalf("limited silver concurrent cosmetic buys succeeded=%d, want 1", successes)
	}
	q := sqlcdb.New(pool)
	gotP1, err := q.GetProfileByID(ctx, p1.ProfileID)
	if err != nil {
		t.Fatalf("GetProfileByID: %v", err)
	}
	if gotP1.Silver != 50 {
		t.Fatalf("final silver=%d, want 50", gotP1.Silver)
	}
	ledgerRows, _ := q.ListLedgerByProfile(ctx, sqlcdb.ListLedgerByProfileParams{ProfileID: p1.ProfileID, Limit: 20})
	if len(ledgerRows) != 1 || ledgerRows[0].Delta != -100 || ledgerRows[0].BalanceAfter != 50 {
		t.Fatalf("unexpected ledger rows: %+v", ledgerRows)
	}

	// Case B: 8 concurrent requests buying the SAME cosmetic with 1000 silver + C153 equip -> 1 purchase only.
	p2 := seedProfileForEconomy(t, ctx, pool, "cos_dupe", 0, 1000, 0)
	sameTpl := tplIDs[0]
	var wg2 sync.WaitGroup
	successes2 := 0
	for i := 0; i < 8; i++ {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			res := economy.ApplyCosmeticBuy(ctx, pool, cat, clk, p2.ProfileID, encodeCosmeticBuyPayload(sameTpl), false)
			if res.ErrorMsg == "" {
				mu.Lock()
				successes2++
				mu.Unlock()
			}
		}()
	}
	wg2.Wait()
	if successes2 != 1 {
		t.Fatalf("same-item concurrent cosmetic buys succeeded=%d, want 1", successes2)
	}
	items2, _ := q.ListInventoryItemsByProfile(ctx, p2.ProfileID)
	if len(items2) != 1 || uint32(items2[0].TemplateID) != sameTpl {
		t.Fatalf("expected 1 owned cosmetic item %d, got %+v", sameTpl, items2)
	}
	useRes := economy.ApplyCosmeticUse(ctx, pool, cat, p2.ProfileID, p2.CharUuid, encodeCosmeticUsePayload(4, items2[0].SlotNo), false)
	if useRes.ErrorMsg != "" || uint32(useRes.Avatar) != sameTpl {
		t.Fatalf("ApplyCosmeticUse failed: %+v", useRes)
	}
}

func TestConcurrentNormalShopBuyNoNegativeBalanceOrDupe(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	// Seed 250 voucher: 998005119 (Thạch anh mặt trời) costs 100 coinType=3 (voucher).
	prof := seedProfileForEconomy(t, ctx, pool, "shop_race", 0, 0, 250)
	sess := economy.NewShopSession()

	// Concurrent distinct operation_ids racing against a 250 voucher balance -> exactly 2 commit (final voucher = 50).
	const workers = 6
	proofs := make([]map[string]any, workers)
	for i := 0; i < workers; i++ {
		req := wrapShopV1Payload(t, map[string]any{
			"v":            1,
			"request_id":   fmt.Sprintf("req-%d", i),
			"operation_id": fmt.Sprintf("op-%d", i),
			"action":       "preview",
			"intent": map[string]any{
				"kind":     "buy",
				"goods_id": 998005119,
				"payment":  "primary",
				"quantity": 1,
			},
		})
		prev := economy.HandleShopV1(ctx, pool, cat, clk, sess, prof.ProfileID, false, req)
		reply := decodeShopV1ReplyJSON(t, prev.Frames)
		if reply["ok"] != true {
			t.Fatalf("preview %d failed: %+v", i, reply)
		}
		proofs[i] = reply["proof"].(map[string]any)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	committed := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			applyReq := wrapShopV1Payload(t, map[string]any{
				"v":            1,
				"request_id":   fmt.Sprintf("apply-%d", idx),
				"operation_id": fmt.Sprintf("op-%d", idx),
				"action":       "apply",
				"intent": map[string]any{
					"kind":     "buy",
					"goods_id": 998005119,
					"payment":  "primary",
					"quantity": 1,
				},
				"proof": proofs[idx],
			})
			res := economy.HandleShopV1(ctx, pool, cat, clk, sess, prof.ProfileID, false, applyReq)
			rep := decodeShopV1ReplyJSON(t, res.Frames)
			if rep["ok"] == true && rep["status"] == "committed" {
				mu.Lock()
				committed++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()

	if committed != 1 {
		t.Fatalf("concurrent normal shop buys with shared snapshot revision committed=%d, want 1 (stale-revision protection)", committed)
	}
	q := sqlcdb.New(pool)
	afterP, _ := q.GetProfileByID(ctx, prof.ProfileID)
	if afterP.Voucher != 150 {
		t.Fatalf("final voucher=%d, want 150 (never negative, no double spend!)", afterP.Voucher)
	}

	// Sequential second purchase after refreshing preview at 150 voucher -> voucher becomes 50.
	prev2 := economy.HandleShopV1(ctx, pool, cat, clk, sess, prof.ProfileID, false, wrapShopV1Payload(t, map[string]any{
		"v": 1, "request_id": "req-seq-2", "operation_id": "op-seq-2", "action": "preview",
		"intent": map[string]any{"kind": "buy", "goods_id": 998005119, "payment": "primary", "quantity": 1},
	}))
	repPrev2 := decodeShopV1ReplyJSON(t, prev2.Frames)
	if repPrev2["ok"] != true {
		t.Fatalf("second preview failed: %+v", repPrev2)
	}
	app2 := economy.HandleShopV1(ctx, pool, cat, clk, sess, prof.ProfileID, false, wrapShopV1Payload(t, map[string]any{
		"v": 1, "request_id": "app-seq-2", "operation_id": "op-seq-2", "action": "apply",
		"intent": map[string]any{"kind": "buy", "goods_id": 998005119, "payment": "primary", "quantity": 1},
		"proof":  repPrev2["proof"],
	}))
	if rep2 := decodeShopV1ReplyJSON(t, app2.Frames); rep2["ok"] != true || rep2["status"] != "committed" {
		t.Fatalf("second buy apply failed: %+v", rep2)
	}
	afterSeqP, _ := q.GetProfileByID(ctx, prof.ProfileID)
	if afterSeqP.Voucher != 50 {
		t.Fatalf("voucher after second buy=%d, want 50", afterSeqP.Voucher)
	}

	// Concurrent duplicate retries with the SAME operation_id ("op-seq-2") must stay idempotent without extra debit.
	var wgDup sync.WaitGroup
	for i := 0; i < workers; i++ {
		wgDup.Add(1)
		go func(idx int) {
			defer wgDup.Done()
			res := economy.HandleShopV1(ctx, pool, cat, clk, sess, prof.ProfileID, false, wrapShopV1Payload(t, map[string]any{
				"v": 1, "request_id": fmt.Sprintf("dup-%d", idx), "operation_id": "op-seq-2", "action": "apply",
				"intent": map[string]any{"kind": "buy", "goods_id": 998005119, "payment": "primary", "quantity": 1},
				"proof":  repPrev2["proof"],
			}))
			if rep := decodeShopV1ReplyJSON(t, res.Frames); rep["ok"] != true || rep["duplicate"] != true {
				t.Errorf("duplicate retry %d expected duplicate:true, got %+v", idx, rep)
			}
		}(i)
	}
	wgDup.Wait()
	afterRetryP, _ := q.GetProfileByID(ctx, prof.ProfileID)
	if afterRetryP.Voucher != 50 {
		t.Fatalf("retry modified voucher=%d, want 50", afterRetryP.Voucher)
	}
}

func TestNormalShopOpenBoxFixedAndRandomAllOrNothing(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	prof := seedProfileForEconomy(t, ctx, pool, "box_user", 10000, 10000, 10000)
	q := sqlcdb.New(pool)
	boxUUID := "box-egg-2009302"
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  prof.ProfileID,
		Container:  2,
		Uuid:       boxUUID,
		TemplateID: 2009302, // Trứng Xe Bí Ngô (random 10%/90%, main tank 10000052)
		Count:      2,
		CreateTime: 1700000000,
		SlotNo:     0,
	}); err != nil {
		t.Fatalf("InsertInventoryItem: %v", err)
	}

	sess := economy.NewShopSession()
	intent := map[string]any{
		"kind": "open_box",
		"item": map[string]any{
			"container":   2,
			"uuid":        boxUUID,
			"template_id": 2009302,
			"count":       2,
			"slot_no":     0,
		},
	}
	prev := economy.HandleShopV1(ctx, pool, cat, clk, sess, prof.ProfileID, false, wrapShopV1Payload(t, map[string]any{
		"v": 1, "request_id": "prev-box", "operation_id": "op-box-1", "action": "preview", "intent": intent,
	}))
	prevRep := decodeShopV1ReplyJSON(t, prev.Frames)
	if prevRep["ok"] != true {
		t.Fatalf("open_box preview failed: %+v", prevRep)
	}
	app := economy.HandleShopV1(ctx, pool, cat, clk, sess, prof.ProfileID, false, wrapShopV1Payload(t, map[string]any{
		"v": 1, "request_id": "app-box", "operation_id": "op-box-1", "action": "apply",
		"intent": intent, "proof": prevRep["proof"],
	}))
	appRep := decodeShopV1ReplyJSON(t, app.Frames)
	if appRep["ok"] != true || appRep["status"] != "committed" {
		t.Fatalf("open_box apply failed: %+v", appRep)
	}

	// Verify status replay confirms committed receipt and container 2 count dropped from 2 -> 1.
	stRes := economy.HandleShopV1(ctx, pool, cat, clk, sess, prof.ProfileID, false, wrapShopV1Payload(t, map[string]any{
		"v": 1, "request_id": "st-box", "operation_id": "op-box-1", "action": "status",
	}))
	stRep := decodeShopV1ReplyJSON(t, stRes.Frames)
	if stRep["status"] != "committed" {
		t.Fatalf("status=%v, want committed", stRep["status"])
	}
	itemsAfter, _ := q.ListInventoryItemsByProfile(ctx, prof.ProfileID)
	boxCount := int32(0)
	for _, it := range itemsAfter {
		if it.Uuid == boxUUID {
			boxCount = it.Count
		}
	}
	if boxCount != 1 {
		t.Fatalf("box count after open=%d, want 1", boxCount)
	}
}

func encodeNormalBuyPayload(kind int32, goods, coin uint32, price, count int32, coins [][2]int32) []byte {
	w := protocol.NewWriter(22 + len(coins)*8)
	w.WriteI32(kind)
	w.WriteU32(goods)
	w.WriteU32(coin)
	w.WriteI32(price)
	w.WriteI32(count)
	w.WriteU16(uint16(len(coins)))
	for _, c := range coins {
		w.WriteU32(uint32(c[0]))
		w.WriteI32(c[1])
	}
	return w.Bytes()
}

func TestFlashNormalShopBuyGiftMix(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedProfileForEconomy(t, ctx, pool, "gift_mix", 500, 0, 40)

	// 1. Split payment: 40 voucher + 60 gold for 998005119 (coinType 3, price 100, canUseGift=true).
	res1 := economy.ApplyCosmeticBuy(
		ctx, pool, cat, clk, prof.ProfileID,
		encodeNormalBuyPayload(1, 998005119, 1, 100, 1, [][2]int32{{3, 40}, {1, 60}}),
		false,
	)
	if res1.ErrorMsg != "" {
		t.Fatalf("split gift+gold buy failed: %s", res1.ErrorMsg)
	}

	// 2. Gold-only payment on the same canUseGift=true, coinType=3 offer when voucher is now 0.
	res2 := economy.ApplyCosmeticBuy(
		ctx, pool, cat, clk, prof.ProfileID,
		encodeNormalBuyPayload(1, 998005119, 1, 100, 1, [][2]int32{{1, 100}}),
		false,
	)
	if res2.ErrorMsg != "" {
		t.Fatalf("gold-only buy on gift offer failed: %s", res2.ErrorMsg)
	}

	after, err := q.GetProfileByID(ctx, prof.ProfileID)
	if err != nil {
		t.Fatalf("GetProfileByID: %v", err)
	}
	if after.Voucher != 0 || after.Gold != 340 {
		t.Fatalf("after balances: gold=%d voucher=%d, want gold=340 voucher=0", after.Gold, after.Voucher)
	}
}
