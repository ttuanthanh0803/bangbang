package economy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const cosmeticPriceSilver = 100

var cosmeticCapacities = map[int]int{
	4: 100,
	7: 80,
}

type cosmeticCatalogEntry struct {
	ID        int `json:"id"`
	Container int `json:"container"`
	Label     int `json:"label"`
}

// CosmeticResult captures the wire frames and resulting avatar/decorate state after C250/C153.
type CosmeticResult struct {
	Frames     [][]byte
	Avatar     int32
	DecorateID int32
	ErrorMsg   string
}

func cosmeticCatalogMap(cat *gamedata.Catalog) (map[int]cosmeticCatalogEntry, error) {
	if cat == nil {
		return nil, errors.New("catalog unavailable")
	}
	var raw map[string]cosmeticCatalogEntry
	if err := json.Unmarshal(cat.CosmeticShopCatalog(), &raw); err != nil {
		return nil, err
	}
	out := make(map[int]cosmeticCatalogEntry, len(raw))
	for k, v := range raw {
		if id, err := strconv.Atoi(k); err == nil {
			if v.ID == 0 {
				v.ID = id
			}
			out[id] = v
		}
	}
	return out, nil
}

// ApplyCosmeticBuy executes an atomic C250 permanent avatar/decorate purchase for 100 silver.
func ApplyCosmeticBuy(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	payload []byte,
	inRestrictedPhase bool,
) CosmeticResult {
	if inRestrictedPhase {
		return cosmeticErr(protocol.MsgCBuyCosmetic, "Hãy về sảnh hoặc phòng chờ để mua/chọn avatar và nền.")
	}
	if normRes, handled := tryNormalShopBuy(ctx, pool, cat, clk, profileID, payload); handled {
		return normRes
	}
	tplID, err := protocol.DecodeCosmeticBuy(payload)
	if err != nil {
		return cosmeticErr(protocol.MsgCBuyCosmetic, err.Error())
	}
	cosMap, err := cosmeticCatalogMap(cat)
	if err != nil {
		return cosmeticErr(protocol.MsgCBuyCosmetic, "Danh mục shop chưa sẵn sàng.")
	}
	entry, ok := cosMap[int(tplID)]
	if !ok {
		return cosmeticErr(protocol.MsgCBuyCosmetic, "Món này chưa đủ tài nguyên để mở bán.")
	}
	capLimit := cosmeticCapacities[entry.Container]
	if capLimit <= 0 {
		return cosmeticErr(protocol.MsgCBuyCosmetic, "Túi không hỗ trợ vật phẩm này.")
	}
	if clk == nil {
		clk = clock.NewReal()
	}

	var res CosmeticResult
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		occupied := make(map[int16]bool)
		for _, it := range items {
			if int(it.Container) != entry.Container {
				continue
			}
			if it.TemplateID == int32(tplID) && it.Count > 0 {
				return errors.New("bạn đã sở hữu món này vĩnh viễn, không cần mua lại")
			}
			occupied[it.SlotNo] = true
		}
		freeSlot := int16(-1)
		for s := int16(0); int(s) < capLimit; s++ {
			if !occupied[s] {
				freeSlot = s
				break
			}
		}
		if freeSlot < 0 {
			return errors.New("túi avatar/nền đã đầy")
		}

		refID := fmt.Sprintf("cosmetic_buy:%d:%d", profileID, tplID)
		if err := ApplyCurrencyDeltaTx(ctx, q, &profile, CurrencySilver, -cosmeticPriceSilver, "cosmetic_buy", refID); err != nil {
			if errors.Is(err, ErrInsufficientFunds) {
				return errors.New("bạn không đủ 100 bạc")
			}
			return err
		}

		var rnd [16]byte
		_, _ = rand.Read(rnd[:])
		itemUUID := "cosmetic-" + hex.EncodeToString(rnd[:])
		nowSec := int32(clk.Now().Unix())
		if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  profileID,
			Container:  int32(entry.Container),
			Uuid:       itemUUID,
			TemplateID: int32(tplID),
			Count:      1,
			CreateTime: nowSec,
			SlotNo:     freeSlot,
		}); err != nil {
			return err
		}

		wireItem := protocol.InventoryItem{
			UUID:       itemUUID,
			TemplateID: tplID,
			Count:      1,
			CreateTime: uint32(nowSec),
			SlotNo:     freeSlot,
		}
		res.Avatar = profile.Avatar
		res.DecorateID = profile.DecorateID
		res.Frames = [][]byte{
			protocol.EncodeCurrencyUpdate(CurrenciesOf(profile)),
			protocol.EncodeFrame(protocol.MsgSInventoryList, protocol.EncodeInventoryList(uint32(entry.Container), []protocol.InventoryItem{wireItem}, 2)),
			protocol.EncodeTip(uint32(protocol.MsgCBuyCosmetic), "Đã mua vĩnh viễn. Vào Túi đồ để chọn sử dụng."),
		}
		return nil
	})
	if err != nil {
		return cosmeticErr(protocol.MsgCBuyCosmetic, err.Error())
	}
	return res
}

// ApplyCosmeticUse equips or unequips an owned permanent avatar/background (C153).
func ApplyCosmeticUse(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	profileID int64,
	charUUID string,
	payload []byte,
	inRestrictedPhase bool,
) CosmeticResult {
	if inRestrictedPhase {
		return cosmeticErr(protocol.MsgCUseItem, "Hãy về sảnh hoặc phòng chờ để mua/chọn avatar và nền.")
	}
	container, slot, err := protocol.DecodeCosmeticUse(payload, charUUID)
	if err != nil {
		return cosmeticErr(protocol.MsgCUseItem, err.Error())
	}
	cosMap, err := cosmeticCatalogMap(cat)
	if err != nil {
		return cosmeticErr(protocol.MsgCUseItem, "Danh mục shop chưa sẵn sàng.")
	}

	var res CosmeticResult
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		var contItems []sqlcdb.InventoryItem
		var target *sqlcdb.InventoryItem
		for _, it := range items {
			if uint32(it.Container) != container {
				continue
			}
			contItems = append(contItems, it)
			if it.SlotNo == slot && it.Count > 0 {
				copyIt := it
				target = &copyIt
			}
		}
		removing := container == 7 && slot == -1
		if !removing && (target == nil || target.LifeTime != 0) {
			return errors.New("không tìm thấy avatar/nền vĩnh viễn trong túi")
		}
		if !removing {
			entry, ok := cosMap[int(target.TemplateID)]
			if !ok || uint32(entry.Container) != container {
				return errors.New("món này chưa đủ tài nguyên để sử dụng")
			}
		}

		newVal := int32(0)
		if !removing {
			newVal = target.TemplateID
		}
		if container == 4 {
			profile.Avatar = newVal
		} else {
			profile.DecorateID = newVal
		}
		if err := q.UpdateProfileCosmetic(ctx, sqlcdb.UpdateProfileCosmeticParams{
			ProfileID:  profileID,
			Avatar:     profile.Avatar,
			DecorateID: profile.DecorateID,
		}); err != nil {
			return err
		}

		wireItems := make([]protocol.InventoryItem, 0, len(contItems))
		for _, it := range contItems {
			nextFlag := it.ExtFlag &^ 32
			if target != nil && it.Uuid == target.Uuid {
				nextFlag |= 32
			}
			if nextFlag != it.ExtFlag {
				if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
					ProfileID: profileID,
					Container: it.Container,
					Uuid:      it.Uuid,
					Count:     it.Count,
					ExtFlag:   nextFlag,
				}); err != nil {
					return err
				}
				it.ExtFlag = nextFlag
			}
			wireItems = append(wireItems, dbItemToWire(it))
		}

		var notifyFrame []byte
		if container == 4 {
			notifyFrame = protocol.EncodeAvatarUpdate(uint32(profile.Avatar))
		} else {
			notifyFrame = protocol.EncodeDecorateUpdate(uint32(profile.DecorateID))
		}
		res.Avatar = profile.Avatar
		res.DecorateID = profile.DecorateID
		res.Frames = [][]byte{
			protocol.EncodeFrame(protocol.MsgSInventoryList, protocol.EncodeInventoryList(container, wireItems, 1)),
			notifyFrame,
		}
		return nil
	})
	if err != nil {
		return cosmeticErr(protocol.MsgCUseItem, err.Error())
	}
	return res
}

func dbItemToWire(it sqlcdb.InventoryItem) protocol.InventoryItem {
	return protocol.InventoryItem{
		UUID:       it.Uuid,
		TemplateID: uint32(it.TemplateID),
		LifeTime:   uint32(it.LifeTime),
		ExtFlag:    uint32(it.ExtFlag),
		Count:      it.Count,
		Level:      uint8(it.Level),
		UpLevel:    uint8(it.UpLevel),
		Exp:        it.Exp,
		Rank:       uint8(it.Rank),
		UpCost:     it.UpCost,
		RankCost:   it.RankCost,
		CreateTime: uint32(it.CreateTime),
		SlotNo:     it.SlotNo,
	}
}

func cosmeticErr(reqMsgID uint16, msg string) CosmeticResult {
	return CosmeticResult{
		Frames:   [][]byte{protocol.EncodeTip(uint32(reqMsgID), msg)},
		ErrorMsg: msg,
	}
}

func tryNormalShopBuy(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	payload []byte,
) (CosmeticResult, bool) {
	pkt, err := protocol.DecodeBuyPacket(payload)
	if err != nil || cat == nil {
		return CosmeticResult{}, false
	}
	shopCat, err := LoadNormalShopCatalog(cat)
	if err != nil {
		return CosmeticResult{}, false
	}
	var offer *ShopOffer
	for i := range shopCat.Offers {
		if shopCat.Offers[i].Available && shopCat.Offers[i].GoodsID == int(pkt.Goods) {
			offer = &shopCat.Offers[i]
			break
		}
	}
	if offer == nil {
		return CosmeticResult{}, false
	}

	paidCoins := make(map[uint32]int64, len(pkt.Coins))
	var paidTotal int64
	for k, v := range pkt.Coins {
		if v > 0 {
			paidCoins[k] = int64(v)
			paidTotal += int64(v)
		}
	}

	var payment *ShopPayment
	if len(pkt.Coins) == 0 {
		for i := range offer.Payments {
			if offer.Payments[i].CoinType == int(pkt.Coin) {
				payment = &offer.Payments[i]
				break
			}
		}
	} else if len(paidCoins) == 1 {
		var onlyCoin uint32
		for k := range paidCoins {
			onlyCoin = k
		}
		for i := range offer.Payments {
			if offer.Payments[i].CoinType == int(onlyCoin) {
				payment = &offer.Payments[i]
				break
			}
		}
		if payment == nil && offer.CanUseGift && (onlyCoin == 1 || onlyCoin == 3) {
			for i := range offer.Payments {
				if offer.Payments[i].CoinType == 1 || offer.Payments[i].CoinType == 3 {
					payment = &offer.Payments[i]
					break
				}
			}
		}
	} else if len(paidCoins) == 2 && offer.CanUseGift && paidCoins[1] > 0 && paidCoins[3] > 0 {
		for i := range offer.Payments {
			if offer.Payments[i].CoinType == 1 || offer.Payments[i].CoinType == 3 {
				payment = &offer.Payments[i]
				break
			}
		}
	}

	if payment == nil || pkt.Count < 1 || (len(pkt.Coins) > 0 && len(paidCoins) == 0) {
		return cosmeticErr(protocol.MsgCBuyCosmetic, "Cách trả hoặc số lượng mua không hợp lệ."), true
	}
	expectedTotal := int64(payment.Price) * int64(pkt.Count)
	if len(pkt.Coins) == 0 {
		if int64(pkt.Price) != int64(payment.Price) {
			return cosmeticErr(protocol.MsgCBuyCosmetic, "Giá hoặc loại tiền thanh toán không khớp danh mục."), true
		}
		paidCoins[uint32(payment.CoinType)] = expectedTotal
	} else {
		if (int64(pkt.Price) != int64(payment.Price) && pkt.Price != 0) || paidTotal != expectedTotal {
			return cosmeticErr(protocol.MsgCBuyCosmetic, "Giá hoặc loại tiền thanh toán không khớp danh mục."), true
		}
	}
	splitGiftMix := len(paidCoins) > 1 || paidCoins[uint32(payment.CoinType)] != expectedTotal
	if clk == nil {
		clk = clock.NewReal()
	}

	var res CosmeticResult
	opID := "flash-" + newHex8()
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		garage, err := q.ListGarageTanksByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		req := &shopRequest{
			IntentKind: "buy",
			BuyGoodsID: offer.GoodsID,
			BuyPayment: payment.Key,
			BuyQty:     int(pkt.Count),
		}
		planProfile := profile
		if splitGiftMix {
			for _, ct := range []uint32{1, 3} {
				amt := paidCoins[ct]
				if amt <= 0 {
					continue
				}
				curCol, err := CoinTypeToCurrency(int(ct))
				if err != nil {
					return err
				}
				if err := ApplyCurrencyDeltaTx(
					ctx, q, &profile, curCol, -amt,
					"normal_shop_buy", fmt.Sprintf("shop_v1:%s:debit:%d", opID, ct),
				); err != nil {
					if errors.Is(err, ErrInsufficientFunds) {
						return errors.New("Không đủ " + CurrencyLabel(curCol) + "; chưa mua.")
					}
					return err
				}
			}
			if payment.CoinType == 1 && planProfile.Gold < expectedTotal {
				planProfile.Gold = expectedTotal
			}
			if payment.CoinType == 3 && planProfile.Voucher < expectedTotal {
				planProfile.Voucher = expectedTotal
			}
		}
		_, branches, err := planShopAction(req, shopCat, planProfile, items, garage)
		if err != nil {
			return err
		}
		branch := branches[0]
		if splitGiftMix {
			branch.debit.amount = 0
		}
		frames, err := commitShopBranch(ctx, q, cat, clk, profileID, opID, &profile, &items, &garage, branch, shopCat)
		if err != nil {
			return err
		}
		if splitGiftMix {
			frames = append([][]byte{protocol.EncodeCurrencyUpdate(CurrenciesOf(profile))}, frames...)
		}
		frames = append(frames, protocol.EncodeTip(uint32(protocol.MsgCBuyCosmetic), fmt.Sprintf("Đã mua %s.", offer.Name)))
		res.Frames = frames
		return nil
	})
	if err != nil {
		return cosmeticErr(protocol.MsgCBuyCosmetic, err.Error()), true
	}
	return res, true
}

// ApplySaleItem handles Flash C151 RequestSaleItem (<Ih: container, slot_no) atomically.
func ApplySaleItem(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	profileID int64,
	payload []byte,
	inRestrictedPhase bool,
) CosmeticResult {
	if inRestrictedPhase {
		return cosmeticErr(protocol.MsgCSaleItem, "Hãy về sảnh hoặc phòng chờ để bán vật phẩm.")
	}
	container, slotNo, err := protocol.DecodeSaleItem(payload)
	if err != nil {
		return cosmeticErr(protocol.MsgCSaleItem, err.Error())
	}
	if container != 2 && container != 3 {
		return cosmeticErr(protocol.MsgCSaleItem, "Chỉ hỗ trợ bán vật phẩm ở ngăn Vật phẩm hoặc Nguyên liệu.")
	}
	if cat == nil {
		return cosmeticErr(protocol.MsgCSaleItem, "Danh mục vật phẩm chưa sẵn sàng.")
	}

	var res CosmeticResult
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		var target *sqlcdb.InventoryItem
		for i := range items {
			if uint32(items[i].Container) == container && items[i].SlotNo == slotNo && items[i].Count > 0 {
				target = &items[i]
				break
			}
		}
		if target == nil {
			return errors.New("không tìm thấy vật phẩm trong ô đã chọn")
		}
		row, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(int(target.TemplateID))})
		if err != nil {
			return errors.New("vật phẩm này không thể bán")
		}
		salePrice, _ := strconv.Atoi(row["iSalePrice"])
		saleCoin, _ := strconv.Atoi(row["nSaleCoinType"])
		if salePrice <= 0 || saleCoin < 1 || saleCoin > 6 {
			return errors.New("vật phẩm này không thể bán")
		}
		curCol, err := CoinTypeToCurrency(saleCoin)
		if err != nil {
			return err
		}
		total := int64(salePrice) * int64(target.Count)
		if err := q.DeleteInventoryItem(ctx, sqlcdb.DeleteInventoryItemParams{
			ProfileID: profileID,
			Container: target.Container,
			Uuid:      target.Uuid,
		}); err != nil {
			return err
		}
		if err := ApplyCurrencyDeltaTx(ctx, q, &profile, curCol, total, "sale_item", "sale:"+target.Uuid); err != nil {
			return err
		}
		name := strings.TrimSpace(row["szName"])
		if name == "" {
			name = fmt.Sprintf("#%d", target.TemplateID)
		}
		res.Frames = [][]byte{
			protocol.EncodeCurrencyUpdate(CurrenciesOf(profile)),
			protocol.EncodeInventoryDelete(container, []int16{slotNo}, []string{target.Uuid}),
			protocol.EncodeTip(uint32(protocol.MsgCSaleItem), fmt.Sprintf("Đã bán %s x%d.", name, target.Count)),
		}
		return nil
	})
	if err != nil {
		return cosmeticErr(protocol.MsgCSaleItem, err.Error())
	}
	return res
}

// ApplyCleanUpCont handles Flash C152 RequestCleanUpCont (<I: container) by stacking, sorting, and compacting slots.
func ApplyCleanUpCont(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	profileID int64,
	payload []byte,
	inRestrictedPhase bool,
) CosmeticResult {
	if inRestrictedPhase {
		return cosmeticErr(protocol.MsgCCleanUpCont, "Hãy về sảnh hoặc phòng chờ để sắp xếp túi.")
	}
	container, err := protocol.DecodeCleanUpCont(payload)
	if err != nil {
		return cosmeticErr(protocol.MsgCCleanUpCont, err.Error())
	}
	switch container {
	case 2, 3, 4, 5, 7:
	default:
		return cosmeticErr(protocol.MsgCCleanUpCont, "Ngăn túi không hỗ trợ sắp xếp.")
	}
	stackLimits := make(map[int32]int32)
	if cat != nil {
		if tbl, ok := cat.Table("ItemTemplate_table.xml"); ok {
			for _, r := range tbl.Rows() {
				id, idErr := strconv.Atoi(r["nItemId"])
				if idErr != nil {
					continue
				}
				lim, _ := strconv.Atoi(r["iStackMax"])
				if lim < 1 {
					lim = 1
				}
				stackLimits[int32(id)] = int32(lim)
			}
		}
	}

	var res CosmeticResult
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		var contItems []sqlcdb.InventoryItem
		for _, it := range items {
			if uint32(it.Container) == container && it.Count > 0 {
				contItems = append(contItems, it)
			}
		}
		merged := make([]sqlcdb.InventoryItem, 0, len(contItems))
		for _, it := range contItems {
			lim := stackLimits[it.TemplateID]
			if lim <= 1 || it.Count >= lim {
				merged = append(merged, it)
				continue
			}
			rem := it.Count
			for j := range merged {
				ex := &merged[j]
				if ex.TemplateID == it.TemplateID &&
					ex.LifeTime == it.LifeTime &&
					ex.ExtFlag == it.ExtFlag &&
					ex.Level == it.Level &&
					ex.UpLevel == it.UpLevel &&
					ex.Exp == it.Exp &&
					ex.Rank == it.Rank &&
					ex.Count < lim {
					take := lim - ex.Count
					if rem < take {
						take = rem
					}
					ex.Count += take
					rem -= take
					if rem == 0 {
						break
					}
				}
			}
			if rem > 0 {
				it.Count = rem
				merged = append(merged, it)
			}
		}
		sort.Slice(merged, func(i, j int) bool {
			a, b := merged[i], merged[j]
			if a.TemplateID != b.TemplateID {
				return a.TemplateID < b.TemplateID
			}
			if a.Level != b.Level {
				return a.Level > b.Level
			}
			if a.Count != b.Count {
				return a.Count > b.Count
			}
			if a.CreateTime != b.CreateTime {
				return a.CreateTime < b.CreateTime
			}
			return a.Uuid < b.Uuid
		})
		for _, old := range contItems {
			if err := q.DeleteInventoryItem(ctx, sqlcdb.DeleteInventoryItemParams{
				ProfileID: profileID,
				Container: old.Container,
				Uuid:      old.Uuid,
			}); err != nil {
				return err
			}
		}
		wireItems := make([]protocol.InventoryItem, 0, len(merged))
		for idx := range merged {
			merged[idx].SlotNo = int16(idx)
			it := merged[idx]
			if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
				ProfileID:  profileID,
				Container:  it.Container,
				Uuid:       it.Uuid,
				TemplateID: it.TemplateID,
				LifeTime:   it.LifeTime,
				ExtFlag:    it.ExtFlag,
				Count:      it.Count,
				Level:      it.Level,
				UpLevel:    it.UpLevel,
				Exp:        it.Exp,
				Rank:       it.Rank,
				UpCost:     it.UpCost,
				RankCost:   it.RankCost,
				CreateTime: it.CreateTime,
				SlotNo:     it.SlotNo,
			}); err != nil {
				return err
			}
			wireItems = append(wireItems, dbItemToWire(it))
		}
		res.Frames = [][]byte{
			protocol.EncodeFrame(protocol.MsgSInventoryList, protocol.EncodeInventoryList(container, wireItems, 1)),
			protocol.EncodeTip(uint32(protocol.MsgCCleanUpCont), "Đã sắp xếp túi đồ."),
		}
		return nil
	})
	if err != nil {
		return cosmeticErr(protocol.MsgCCleanUpCont, err.Error())
	}
	return res
}
