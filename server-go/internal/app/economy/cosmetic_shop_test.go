package economy_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func encodeSaleItemPayload(container uint32, slot int16) []byte {
	w := protocol.NewWriter(6)
	w.WriteU32(container)
	w.WriteI16(slot)
	return w.Bytes()
}

func encodeCleanUpPayload(container uint32) []byte {
	w := protocol.NewWriter(4)
	w.WriteU32(container)
	return w.Bytes()
}

func TestCosmeticShopParity(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	// Locate valid avatar (container 4) and decorate (container 7) in cosmetic catalog.
	var cosMap map[string]struct {
		ID        int `json:"id"`
		Container int `json:"container"`
		Label     int `json:"label"`
	}
	if err := json.Unmarshal(cat.CosmeticShopCatalog(), &cosMap); err != nil {
		t.Fatalf("Unmarshal CosmeticShopCatalog: %v", err)
	}
	var avatarID, decorateID uint32
	for _, v := range cosMap {
		if v.Container == 4 && avatarID == 0 {
			avatarID = uint32(v.ID)
		}
		if v.Container == 7 && decorateID == 0 {
			decorateID = uint32(v.ID)
		}
	}
	if avatarID == 0 || decorateID == 0 {
		t.Fatalf("missing avatar or decorate in catalog: avatar=%d, decorate=%d", avatarID, decorateID)
	}

	// 1. BUY COSMETIC: Success and error branches.
	t.Run("BuyCosmetic", func(t *testing.T) {
		p := seedProfileForEconomy(t, ctx, pool, "buy_cos_user", 0, 50, 0)

		// Insufficient funds (< 100 silver).
		res := economy.ApplyCosmeticBuy(ctx, pool, cat, clk, p.ProfileID, encodeCosmeticBuyPayload(avatarID), false)
		if res.ErrorMsg != "Bạn không đủ 100 bạc." {
			t.Fatalf("expected 'Bạn không đủ 100 bạc.', got '%s'", res.ErrorMsg)
		}

		// Top up silver to 250.
		_ = economy.ApplyCurrencyDeltaTx(ctx, q, &p, economy.CurrencySilver, 200, "test_topup", "topup-1")

		// Success buy avatar.
		res = economy.ApplyCosmeticBuy(ctx, pool, cat, clk, p.ProfileID, encodeCosmeticBuyPayload(avatarID), false)
		if res.ErrorMsg != "" {
			t.Fatalf("buy avatar failed: %s", res.ErrorMsg)
		}
		if len(res.Frames) != 3 {
			t.Fatalf("expected 3 frames (1039, 1100, 1501), got %d", len(res.Frames))
		}

		// Verify silver balance reduced by 100.
		pUpdated, _ := q.GetProfileByID(ctx, p.ProfileID)
		if pUpdated.Silver != 150 {
			t.Fatalf("expected silver 150, got %d", pUpdated.Silver)
		}

		// Cannot buy already owned cosmetic.
		resDupe := economy.ApplyCosmeticBuy(ctx, pool, cat, clk, p.ProfileID, encodeCosmeticBuyPayload(avatarID), false)
		if resDupe.ErrorMsg != "Bạn đã sở hữu món này vĩnh viễn, không cần mua lại." {
			t.Fatalf("expected 'Bạn đã sở hữu món này vĩnh viễn, không cần mua lại.', got '%s'", resDupe.ErrorMsg)
		}

		// Buy decorate in container 7.
		resDeco := economy.ApplyCosmeticBuy(ctx, pool, cat, clk, p.ProfileID, encodeCosmeticBuyPayload(decorateID), false)
		if resDeco.ErrorMsg != "" {
			t.Fatalf("buy decorate failed: %s", resDeco.ErrorMsg)
		}
		pUpdated2, _ := q.GetProfileByID(ctx, p.ProfileID)
		if pUpdated2.Silver != 50 {
			t.Fatalf("expected silver 50, got %d", pUpdated2.Silver)
		}
	})

	// 2. USE COSMETIC: Equip avatar, equip background, unequip background (-1), ext_flag & 32.
	t.Run("UseCosmetic", func(t *testing.T) {
		p := seedProfileForEconomy(t, ctx, pool, "use_cos_user", 0, 1000, 0)

		// Buy avatar and decorate.
		resBuyA := economy.ApplyCosmeticBuy(ctx, pool, cat, clk, p.ProfileID, encodeCosmeticBuyPayload(avatarID), false)
		if resBuyA.ErrorMsg != "" {
			t.Fatalf("buy avatar failed: %s", resBuyA.ErrorMsg)
		}
		resBuyD := economy.ApplyCosmeticBuy(ctx, pool, cat, clk, p.ProfileID, encodeCosmeticBuyPayload(decorateID), false)
		if resBuyD.ErrorMsg != "" {
			t.Fatalf("buy decorate failed: %s", resBuyD.ErrorMsg)
		}

		// Equip avatar (slot 0 in container 4).
		resUseA := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayload(4, 0), false)
		if resUseA.ErrorMsg != "" {
			t.Fatalf("equip avatar failed: %s", resUseA.ErrorMsg)
		}
		if uint32(resUseA.Avatar) != avatarID {
			t.Fatalf("avatar not updated: got %d, want %d", resUseA.Avatar, avatarID)
		}

		// Check item in DB has ext_flag with bit 32 set.
		items, _ := q.ListInventoryItemsByProfile(ctx, p.ProfileID)
		for _, it := range items {
			if it.Container == 4 && it.SlotNo == 0 {
				if it.ExtFlag&32 == 0 {
					t.Fatalf("expected ext_flag & 32 != 0 on equipped avatar, got %d", it.ExtFlag)
				}
			}
		}

		// Equip background (slot 0 in container 7).
		resUseD := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayload(7, 0), false)
		if resUseD.ErrorMsg != "" {
			t.Fatalf("equip decorate failed: %s", resUseD.ErrorMsg)
		}
		if uint32(resUseD.DecorateID) != decorateID {
			t.Fatalf("decorate not updated: got %d, want %d", resUseD.DecorateID, decorateID)
		}

		// Unequip background (slot -1 in container 7).
		resUnequip := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayload(7, -1), false)
		if resUnequip.ErrorMsg != "" {
			t.Fatalf("unequip decorate failed: %s", resUnequip.ErrorMsg)
		}
		if resUnequip.DecorateID != 0 {
			t.Fatalf("decorate should be 0 after unequip, got %d", resUnequip.DecorateID)
		}

		// Check bit 32 is cleared on all container 7 items.
		itemsAfter, _ := q.ListInventoryItemsByProfile(ctx, p.ProfileID)
		for _, it := range itemsAfter {
			if it.Container == 7 {
				if it.ExtFlag&32 != 0 {
					t.Fatalf("expected ext_flag bit 32 cleared on unequipped decorate, got %d", it.ExtFlag)
				}
			}
		}
	})

	// 3. SALE ITEM (C151): Sell items from container 2 or 3, price and coinType from ItemTemplate.
	t.Run("SaleItem", func(t *testing.T) {
		p := seedProfileForEconomy(t, ctx, pool, "sale_user", 0, 100, 0)

		// Insert sellable item (4050041:次级记忆合金, iSalePrice=100, nSaleCoinType=2 (silver)) into container 2, slot 0, count 3.
		itemUUID := "test-sale-uuid-1"
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       itemUUID,
			TemplateID: 4050041,
			Count:      3,
			SlotNo:     0,
		})

		// Cannot sell container 4 (only 2 or 3 allowed).
		badContRes := economy.ApplySaleItem(ctx, pool, cat, p.ProfileID, encodeSaleItemPayload(4, 0), false)
		if badContRes.ErrorMsg != "Chỉ hỗ trợ bán vật phẩm ở ngăn Vật phẩm hoặc Nguyên liệu." {
			t.Fatalf("expected error for container 4, got '%s'", badContRes.ErrorMsg)
		}

		// Sell item in container 2, slot 0. Total = 100 * 3 = 300 silver.
		saleRes := economy.ApplySaleItem(ctx, pool, cat, p.ProfileID, encodeSaleItemPayload(2, 0), false)
		if saleRes.ErrorMsg != "" {
			t.Fatalf("sale failed: %s", saleRes.ErrorMsg)
		}
		if len(saleRes.Frames) != 3 {
			t.Fatalf("expected 3 frames (1039, 1103, 1501), got %d", len(saleRes.Frames))
		}

		// Verify silver balance increased by 300 (initial 100 -> 400).
		pAfter, _ := q.GetProfileByID(ctx, p.ProfileID)
		if pAfter.Silver != 400 {
			t.Fatalf("expected silver 400 after sale, got %d", pAfter.Silver)
		}

		// Verify item deleted from DB.
		items, _ := q.ListInventoryItemsByProfile(ctx, p.ProfileID)
		for _, it := range items {
			if it.Uuid == itemUUID {
				t.Fatalf("item should have been deleted, but found in DB: %+v", it)
			}
		}

		// Selling empty slot returns error.
		emptySlotRes := economy.ApplySaleItem(ctx, pool, cat, p.ProfileID, encodeSaleItemPayload(2, 0), false)
		if emptySlotRes.ErrorMsg != "Không tìm thấy vật phẩm trong ô đã chọn." {
			t.Fatalf("expected 'Không tìm thấy vật phẩm trong ô đã chọn.', got '%s'", emptySlotRes.ErrorMsg)
		}
	})

	// 4. CLEANUP CONTAINER (C152): Stacking and continuous slot compaction.
	t.Run("CleanUpCont", func(t *testing.T) {
		p := seedProfileForEconomy(t, ctx, pool, "cleanup_user", 0, 0, 0)

		// Insert two stacks of item 4050041 (iStackMax 9999) with gaps in slots.
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       "stack-uuid-1",
			TemplateID: 4050041,
			Count:      5,
			SlotNo:     3,
		})
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       "stack-uuid-2",
			TemplateID: 4050041,
			Count:      10,
			SlotNo:     7,
		})

		// Cleanup container 2.
		res := economy.ApplyCleanUpCont(ctx, pool, cat, p.ProfileID, encodeCleanUpPayload(2), false)
		if res.ErrorMsg != "" {
			t.Fatalf("cleanup container failed: %s", res.ErrorMsg)
		}

		// Items should be merged into 1 item of count 15 at slot 0.
		items, _ := q.ListInventoryItemsByProfile(ctx, p.ProfileID)
		var cont2 []sqlcdb.InventoryItem
		for _, it := range items {
			if it.Container == 2 {
				cont2 = append(cont2, it)
			}
		}
		if len(cont2) != 1 {
			t.Fatalf("expected 1 merged item, got %d: %+v", len(cont2), cont2)
		}
		if cont2[0].Count != 15 || cont2[0].SlotNo != 0 {
			t.Fatalf("expected merged item count=15, slot=0; got count=%d, slot=%d", cont2[0].Count, cont2[0].SlotNo)
		}
	})

	// 5. XML GOODS SHOP QUERY: Cosmetic tabs (3, 9) and fallback normal tabs.
	t.Run("XMLShopQuery", func(t *testing.T) {
		// gt=3, st=1, p=0, r=3 (Avatar)
		qs := url.Values{"gt": {"3"}, "st": {"1"}, "p": {"0"}, "r": {"3"}}
		xmlBytes := economy.BuildCosmeticShopXML(cat, qs, 1700000000)
		strXML := string(xmlBytes)
		if !strings.HasPrefix(strXML, "<?xml") || !strings.Contains(strXML, `first_label="3"`) || !strings.Contains(strXML, `goods_type="3"`) {
			t.Fatalf("unexpected avatar XML query response: %s", strXML)
		}

		// gt=9, st=1, p=0, r=3 (Background)
		qsDeco := url.Values{"gt": {"9"}, "st": {"1"}, "p": {"0"}, "r": {"3"}}
		xmlDeco := economy.BuildCosmeticShopXML(cat, qsDeco, 1700000000)
		strDeco := string(xmlDeco)
		if !strings.HasPrefix(strDeco, "<?xml") || !strings.Contains(strDeco, `first_label="9"`) || !strings.Contains(strDeco, `goods_type="8"`) {
			t.Fatalf("unexpected background XML query response: %s", strDeco)
		}

		// Fallback for invalid query values: defaults to 0,0,0,3 -> normal shop XML.
		qsBad := url.Values{"gt": {"invalid"}}
		xmlBad := economy.BuildCosmeticShopXML(cat, qsBad, 1700000000)
		if !strings.HasPrefix(string(xmlBad), "<?xml") {
			t.Fatalf("expected valid XML response for bad query params, got %s", string(xmlBad))
		}
	})

	// 6. USE ITEM / OPEN TANK EGG (C153): Opening egg or box in container 2.
	t.Run("OpenTankEggInContainer2", func(t *testing.T) {
		p := seedProfileForEconomy(t, ctx, pool, "egg_opener_user", 0, 1000, 0)

		// Seed a tank egg (2009302: Trứng Xe Bí Ngô) in container 2 slot 0.
		eggUUID := "egg-uuid-2009302"
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       eggUUID,
			TemplateID: 2009302,
			Count:      1,
			SlotNo:     0,
		})

		// Seed a non-box item in container 2 slot 1.
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       "mat-uuid-1",
			TemplateID: 4050041,
			Count:      5,
			SlotNo:     1,
		})

		// Test A: Opening egg while in restricted phase (battle) fails with clear tip.
		resRestricted := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayload(2, 0), true)
		if resRestricted.ErrorMsg != "Hãy về sảnh hoặc phòng chờ để mở trứng và sử dụng vật phẩm." {
			t.Fatalf("unexpected restricted error: %s", resRestricted.ErrorMsg)
		}

		// Test B: Opening empty slot returns error.
		resEmpty := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayload(2, 5), false)
		if resEmpty.ErrorMsg != "Không tìm thấy vật phẩm trong ô đã chọn." {
			t.Fatalf("unexpected empty slot error: %s", resEmpty.ErrorMsg)
		}

		// Test C: Using a non-box item returns unsupported mechanism.
		resNonBox := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayload(2, 1), false)
		if resNonBox.ErrorMsg != "Vật phẩm này chưa có cơ chế sử dụng được hỗ trợ." {
			t.Fatalf("unexpected non-box error: %s", resNonBox.ErrorMsg)
		}

		// Test D: Successfully open the tank egg.
		resOpen := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayload(2, 0), false)
		if resOpen.ErrorMsg != "" {
			t.Fatalf("failed to open tank egg: %s", resOpen.ErrorMsg)
		}
		if len(resOpen.Frames) < 4 {
			t.Fatalf("expected at least currency, delete, inventory, and settle award frames, got %d frames", len(resOpen.Frames))
		}

		hasSettleAward := false
		hasDeleteFrame := false
		for _, frame := range resOpen.Frames {
			if len(frame) >= 4 {
				msgID := binary.LittleEndian.Uint16(frame[2:4])
				if msgID == protocol.MsgSSettleAward {
					hasSettleAward = true
				}
				if msgID == protocol.MsgSInventoryDelete {
					hasDeleteFrame = true
				}
			}
		}
		if !hasSettleAward {
			t.Fatalf("expected S1104 NotifySettleAward frame in resOpen.Frames for award popup")
		}
		if !hasDeleteFrame {
			t.Fatalf("expected S1103 MsgSInventoryDelete frame in resOpen.Frames for consumed egg")
		}

		// Egg should be consumed from container 2 slot 0.
		itemsAfter, _ := q.ListInventoryItemsByProfile(ctx, p.ProfileID)
		for _, it := range itemsAfter {
			if it.Uuid == eggUUID {
				t.Fatalf("egg should have been consumed, found in DB: %+v", it)
			}
		}

		// Verify either garage gained a tank or container 3 gained materials.
		garageAfter, _ := q.ListGarageTanksByProfile(ctx, p.ProfileID)
		hasTank := len(garageAfter) > 0
		hasMats := false
		for _, it := range itemsAfter {
			if it.Container == 3 {
				hasMats = true
				break
			}
		}
		if !hasTank && !hasMats {
			t.Fatalf("expected rewards from egg (tank or materials), got none")
		}

		// Test E: Tank 10000052 (Bí Ngô) has a Thẻ Tank (2000027 Bí Ngô Vương).
		// When user already owns tank 10000052 in garage, opening another egg should succeed and convert
		// any duplicate tank grant into a Thẻ Tank item in Container 2!
		eggUUID2 := "egg-uuid-2"
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       eggUUID2,
			TemplateID: 2009302,
			Count:      1,
			SlotNo:     0,
		})
		if !hasTank {
			_ = q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
				ProfileID: p.ProfileID,
				Ordinal:   1,
				Uuid:      "tank-owned-1",
				TankID:    10000052,
				Level:     1,
				OwnTime:   1700000000,
			})
		}
		resOwned := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayload(2, 0), false)
		if resOwned.ErrorMsg != "" {
			t.Fatalf("expected duplicate tank to convert to Thẻ Tank successfully, got error: %s", resOwned.ErrorMsg)
		}

		// Second egg should be consumed.
		itemsCheck, _ := q.ListInventoryItemsByProfile(ctx, p.ProfileID)
		foundEgg2 := false
		for _, it := range itemsCheck {
			if it.Uuid == eggUUID2 {
				foundEgg2 = true
				break
			}
		}
		if foundEgg2 {
			t.Fatalf("second egg was not consumed!")
		}

		// Test F: Use Thẻ Tank (ItemTemplate nType == 46).
		// 1. Using card when tank is already owned in garage returns error.
		cardUUID := "card-uuid-test"
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       cardUUID,
			TemplateID: 2000027, // Thẻ Tank Bí Ngô Vương
			Count:      1,
			SlotNo:     2,
		})
		resCardOwned := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayload(2, 2), false)
		if !strings.Contains(resCardOwned.ErrorMsg, "Bạn đã sở hữu xe tank này trong Gara rồi") {
			t.Fatalf("expected 'Bạn đã sở hữu xe tank này trong Gara rồi', got: %s", resCardOwned.ErrorMsg)
		}

		// 2. Using card when tank is not owned grants tank to garage and consumes card.
		pNew := seedProfileForEconomy(t, ctx, pool, "player_card_user", 0, 100, 0)
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  pNew.ProfileID,
			Container:  2,
			Uuid:       "card-new-user",
			TemplateID: 2000027, // Thẻ Tank Bí Ngô Vương -> Tank 10000052
			Count:      1,
			SlotNo:     0,
		})
		resCardUse := economy.ApplyCosmeticUse(ctx, pool, cat, pNew.ProfileID, pNew.CharUuid, encodeCosmeticUsePayload(2, 0), false)
		if resCardUse.ErrorMsg != "" {
			t.Fatalf("use tank card failed: %s", resCardUse.ErrorMsg)
		}
		// Verify tank 10000052 is now in garage.
		newGarage, _ := q.ListGarageTanksByProfile(ctx, pNew.ProfileID)
		hasUnlockedTank := false
		for _, gt := range newGarage {
			if gt.TankID == 10000052 && gt.ContType == 0 {
				hasUnlockedTank = true
				break
			}
		}
		if !hasUnlockedTank {
			t.Fatalf("expected tank 10000052 in garage after using card, got none: %+v", newGarage)
		}
		// Verify card is consumed.
		newItems, _ := q.ListInventoryItemsByProfile(ctx, pNew.ProfileID)
		for _, it := range newItems {
			if it.Uuid == "card-new-user" {
				t.Fatalf("expected card to be consumed, found: %+v", it)
			}
		}
	})

	t.Run("BatchOpenTankEggsInContainer2", func(t *testing.T) {
		p := seedProfileForEconomy(t, ctx, pool, "player_batch_egg", 0, 1000, 0)

		// Find a valid tank egg in normal shop catalog boxes.
		shopCat, err := economy.LoadNormalShopCatalog(cat)
		if err != nil {
			t.Fatalf("LoadNormalShopCatalog: %v", err)
		}
		var eggBoxID int
		for idStr, b := range shopCat.Boxes {
			if b.Mode == "random" && len(b.MainRewards) > 0 && b.MainRewards[0].Kind == "tank" {
				eggBoxID, _ = strconv.Atoi(idStr)
				break
			}
		}
		if eggBoxID == 0 {
			t.Skip("no tank egg found in catalog")
		}

		// Insert 10 eggs in container 2 slot 0.
		eggUUID := "batch-egg-uuid-10"
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       eggUUID,
			TemplateID: int32(eggBoxID),
			Count:      10,
			SlotNo:     0,
		})

		// Test A: Batch open 3 eggs.
		res3 := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayloadWithCount(2, 0, 3), false)
		if res3.ErrorMsg != "" {
			t.Fatalf("batch open 3 failed: %s", res3.ErrorMsg)
		}

		// Check S1104 SettleAward frame is present.
		hasSettleAward := false
		for _, frame := range res3.Frames {
			if len(frame) >= 4 && binary.LittleEndian.Uint16(frame[2:4]) == protocol.MsgSSettleAward {
				hasSettleAward = true
				break
			}
		}
		if !hasSettleAward {
			t.Fatalf("expected S1104 SettleAward frame in batch open 3")
		}

		itemsAfter3, _ := q.ListInventoryItemsByProfile(ctx, p.ProfileID)
		var eggCountAfter3 int32 = -1
		for _, it := range itemsAfter3 {
			if it.Uuid == eggUUID {
				eggCountAfter3 = it.Count
				break
			}
		}
		if eggCountAfter3 < 7 || eggCountAfter3 > 9 {
			t.Fatalf("expected egg count after opening up to 3 to be 7..9, got %d", eggCountAfter3)
		}

		// Test B: "Dùng tất cả" (count = 0).
		// Since duplicate tanks convert to Thẻ Tank cards, all remaining eggs are opened without early stop.
		resAll := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayloadWithCount(2, 0, 0), false)
		if resAll.ErrorMsg != "" {
			t.Fatalf("use all failed: %s", resAll.ErrorMsg)
		}
		itemsAfterAll, _ := q.ListInventoryItemsByProfile(ctx, p.ProfileID)
		var eggCountAfterAll int32 = 0
		for _, it := range itemsAfterAll {
			if it.Uuid == eggUUID {
				eggCountAfterAll = it.Count
				break
			}
		}
		if eggCountAfterAll != 0 {
			t.Fatalf("expected 0 eggs remaining after use-all, got %d", eggCountAfterAll)
		}
	})

	t.Run("OpenVNTankEgg9055", func(t *testing.T) {
		p := seedProfileForEconomy(t, ctx, pool, "player_vn_egg_9055", 0, 1000, 0)

		// Seed 20x 2003503 (Trứng Tư Mã Ý), 1x 2003504 (Trứng Hoa Mộc Lan), 1x 2003506 (Trứng Chu Du).
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       "vn-egg-2003503",
			TemplateID: 2003503,
			Count:      20,
			SlotNo:     0,
		})
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       "vn-egg-2003504",
			TemplateID: 2003504,
			Count:      1,
			SlotNo:     1,
		})
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       "vn-egg-2003506",
			TemplateID: 2003506,
			Count:      1,
			SlotNo:     2,
		})

		// Open all 20x Trứng Tư Mã Ý.
		res := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayloadWithCount(2, 0, 0), false)
		if res.ErrorMsg != "" {
			t.Fatalf("open 2003503 failed: %s", res.ErrorMsg)
		}
		// Open Trứng Hoa Mộc Lan & Trứng Chu Du.
		if r2 := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayloadWithCount(2, 1, 1), false); r2.ErrorMsg != "" {
			t.Fatalf("open 2003504 failed: %s", r2.ErrorMsg)
		}
		if r3 := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayloadWithCount(2, 2, 1), false); r3.ErrorMsg != "" {
			t.Fatalf("open 2003506 failed: %s", r3.ErrorMsg)
		}

		itemsAfter, _ := q.ListInventoryItemsByProfile(ctx, p.ProfileID)
		cardID, _, _ := cat.FindTankCardItem(10000098)
		allowedTemplates := map[int32]bool{
			2900074:       true, // Mảnh Tư Mã Ý
			2003279:       true, // Mảnh Hoa Mộc Lan
			2003505:       true, // Mảnh Chu Du
			3000051:       true, // Topaz
			3000001:       true, // Mảnh Sắt
			3000147:       true, // Thủy Tinh Moonlight
			3000148:       true, // Thạch Anh Mặt Trời
			int32(cardID): true, // Thẻ Tank Tư Mã Ý (if duplicate)
		}
		for _, it := range itemsAfter {
			if it.Uuid == "vn-egg-2003503" || it.Uuid == "vn-egg-2003504" || it.Uuid == "vn-egg-2003506" {
				t.Fatalf("expected egg %s to be fully consumed, count=%d", it.Uuid, it.Count)
			}
			if !allowedTemplates[it.TemplateID] {
				t.Fatalf("unexpected reward item template_id=%d count=%d", it.TemplateID, it.Count)
			}
		}
	})

	t.Run("OpenBrightStone3000153Batch", func(t *testing.T) {
		p := seedProfileForEconomy(t, ctx, pool, "player_bright_stone", 0, 1000, 0)
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       "bright-stone-uuid-75",
			TemplateID: 3000153,
			ExtFlag:    1,
			Count:      75,
			SlotNo:     11,
		})

		res := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayloadWithCount(2, 11, 75), false)
		if res.ErrorMsg != "" {
			t.Fatalf("open 3000153 failed: %s", res.ErrorMsg)
		}

		itemsAfter, _ := q.ListInventoryItemsByProfile(ctx, p.ProfileID)
		var crystalTotal int32
		for _, it := range itemsAfter {
			if it.Uuid == "bright-stone-uuid-75" {
				t.Fatalf("expected all 75 Đá Bright to be consumed, remaining count=%d", it.Count)
			}
			if it.Container == 3 && (it.TemplateID == 3000147 || it.TemplateID == 3000148) {
				crystalTotal += it.Count
			}
		}
		if crystalTotal != 75 {
			t.Fatalf("expected 75 total crystals (3000147 + 3000148), got %d", crystalTotal)
		}
	})

	t.Run("UsePreviouslyUnsupportedItems", func(t *testing.T) {
		p := seedProfileForEconomy(t, ctx, pool, "player_all_usable_items", 0, 1000, 0)

		// 1. nType=44 Guild Contribution Card (2700004): requires guild membership.
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       "guild-card-2700004",
			TemplateID: 2700004,
			ExtFlag:    1,
			Count:      2,
			SlotNo:     0,
		})
		resNoGuild := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayloadWithCount(2, 0, 1), false)
		if !strings.Contains(resNoGuild.ErrorMsg, "Bạn chưa tham gia Guild") {
			t.Fatalf("expected guild required error, got %q", resNoGuild.ErrorMsg)
		}

		// Create guild and use 2x 2700004 -> +20000 guild coin & merit.
		g, err := q.CreateGuild(ctx, sqlcdb.CreateGuildParams{
			Name:            "TestGuildItems",
			Level:           1,
			Coin:            1000,
			LeaderProfileID: p.ProfileID,
			ResearchJson:    []byte("{}"),
		})
		if err != nil {
			t.Fatalf("CreateGuild: %v", err)
		}
		gt, err := q.CreateGuildTeam(ctx, sqlcdb.CreateGuildTeamParams{
			GuildID:         g.ID,
			Name:            "Team1",
			LeaderProfileID: p.ProfileID,
			Level:           1,
		})
		if err != nil {
			t.Fatalf("CreateGuildTeam: %v", err)
		}
		if err := q.UpsertGuildMember(ctx, sqlcdb.UpsertGuildMemberParams{
			ProfileID: p.ProfileID,
			GuildID:   g.ID,
			TeamID:    gt.ID,
		}); err != nil {
			t.Fatalf("UpsertGuildMember: %v", err)
		}
		resGuild := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayloadWithCount(2, 0, 0), false)
		if resGuild.ErrorMsg != "" {
			t.Fatalf("use 2700004 in guild failed: %s", resGuild.ErrorMsg)
		}
		gAfter, _ := q.GetGuildByID(ctx, g.ID)
		mAfter, _ := q.GetGuildMemberByProfile(ctx, p.ProfileID)
		if gAfter.Coin != 21000 || mAfter.Merit != 20000 || mAfter.AllMerit != 20000 {
			t.Fatalf("unexpected guild totals after 2x 2700004: coin=%d merit=%d all_merit=%d", gAfter.Coin, mAfter.Merit, mAfter.AllMerit)
		}

		// 2. Non-VN nType=69 egg (2003065), nType=27 tank egg (2003067), random boxes (2001512, 2004155, 3000152),
		// voucher card nType=51 (2004279), EXP card nType=25 (2500003).
		testItems := []struct {
			uuid string
			tid  int32
			slot int16
		}{
			{"egg-2003065", 2003065, 1},
			{"egg-2003067", 2003067, 2},
			{"box-2001512", 2001512, 3},
			{"box-2004155", 2004155, 4},
			{"mat-3000152", 3000152, 5},
			{"voucher-2004279", 2004279, 6},
			{"exp-2500003", 2500003, 7},
		}
		for _, ti := range testItems {
			_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
				ProfileID:  p.ProfileID,
				Container:  2,
				Uuid:       ti.uuid,
				TemplateID: ti.tid,
				ExtFlag:    1,
				Count:      1,
				SlotNo:     ti.slot,
			})
			r := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayloadWithCount(2, ti.slot, 1), false)
			if r.ErrorMsg != "" {
				t.Fatalf("use item %d (%s) failed: %s", ti.tid, ti.uuid, r.ErrorMsg)
			}
		}

		pAfter, _ := q.GetProfileByID(ctx, p.ProfileID)
		if pAfter.Voucher < 500 {
			t.Fatalf("expected voucher >= 500 after 2004279, got %d", pAfter.Voucher)
		}
		if pAfter.Exp < 200 && pAfter.Level <= 10 {
			t.Fatalf("expected exp >= 200 or level up after 2500003, got level=%d exp=%d", pAfter.Level, pAfter.Exp)
		}

		// 3. Hammer-gated item (3000257 Áo Xanh requires 3000156 Búa Vạn Năng).
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       "mat-3000257",
			TemplateID: 3000257,
			ExtFlag:    1,
			Count:      1,
			SlotNo:     8,
		})
		resNoHammer := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayloadWithCount(2, 8, 1), false)
		if !strings.Contains(resNoHammer.ErrorMsg, "Cần có") {
			t.Fatalf("expected missing hammer error, got %q", resNoHammer.ErrorMsg)
		}
		_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  p.ProfileID,
			Container:  2,
			Uuid:       "hammer-3000156",
			TemplateID: 3000156,
			ExtFlag:    1,
			Count:      1,
			SlotNo:     9,
		})
		resWithHammer := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayloadWithCount(2, 8, 1), false)
		if resWithHammer.ErrorMsg != "" {
			t.Fatalf("smash 3000257 with hammer failed: %s", resWithHammer.ErrorMsg)
		}

		// 4. Verify Box Animal (2600078) and all Box Movie..Manga (2600075..2600082) + Roulette items resolve and open cleanly.
		for idx, tid := range []int32{2600075, 2600076, 2600077, 2600078, 2600079, 2600080, 2600081, 2600082, 2001521, 2003004, 2009417, 2009418, 2009436, 2009437, 2009444, 2009445} {
			slot := int16(10 + idx)
			_ = q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
				ProfileID:  p.ProfileID,
				Container:  2,
				Uuid:       "box-extra-" + strconv.Itoa(int(tid)),
				TemplateID: tid,
				ExtFlag:    1,
				Count:      1,
				SlotNo:     slot,
			})
			rb := economy.ApplyCosmeticUse(ctx, pool, cat, p.ProfileID, p.CharUuid, encodeCosmeticUsePayloadWithCount(2, slot, 1), false)
			if rb.ErrorMsg != "" {
				t.Fatalf("open special box %d failed: %s", tid, rb.ErrorMsg)
			}
		}
	})
}

func encodeCosmeticUsePayloadWithCount(container uint32, slot int16, count int32) []byte {
	w := protocol.NewWriter(13)
	w.WriteU32(container)
	w.WriteI16(slot)
	w.WritePString("")
	w.WriteI32(count)
	w.WriteU8(0)
	return w.Bytes()
}
