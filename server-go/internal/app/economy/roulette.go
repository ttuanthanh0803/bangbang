package economy

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

// Roulette constants for Activity 350 (VNLuckSolt, type 13).
const (
	RouletteTypeDragonBoat = 13 // Activity 350: VNLuckSolt

	RouletteTicketDragonBoatID      = 2003170
	RouletteTicketDragonBoatGoodsID = 998007001

	RouletteJackpotItemID = 5000001

	RouletteDefaultAwardListLimit = 20
)

// Package-level defaults configurable by server config or tests.
var (
	RouletteTicketDragonBoatPriceCash = 20

	RouletteJackpotBaseGift  int64 = 10000
	RouletteJackpotIncrement int64 = 10
)

// RouletteSlot represents one entry from RouletteTemplate_table.xml.
type RouletteSlot struct {
	ID          int
	Type        int
	NeedItemID  int
	ItemID      int
	Count       int
	DropRate    int64
	ShowLucky   int
	SpecialType int
	BuyItemID   int
}

// RouletteRareHit records one rare spin result for S1515 and world announcements.
type RouletteRareHit struct {
	Entry    protocol.RouletteAwardEntry
	ItemID   int
	ItemName string
}

// RouletteSpinResult holds frames and side-effect metadata returned by SpinRoulette.
type RouletteSpinResult struct {
	Frames            [][]byte
	RouletteType      int
	NewGiftPool       int64
	SpinCount         int32
	RareHits          []RouletteRareHit
	BroadcastMessages []RouletteBroadcast
	ErrorMsg          string
}

// RouletteBroadcast represents a server-wide bulletin triggered by a rare roulette win.
type RouletteBroadcast struct {
	Message    string
	PlayItemID uint32
}

// RouletteTicketOfferByItemID returns the synthetic QuickShop ShopOffer for a roulette ticket item ID.
func RouletteTicketOfferByItemID(itemID int) (ShopOffer, bool) {
	switch itemID {
	case RouletteTicketDragonBoatID:
		return buildRouletteTicketOffer(
			RouletteTicketDragonBoatGoodsID,
			RouletteTicketDragonBoatID,
			"Vé Quay May Mắn",
			RouletteTicketDragonBoatPriceCash,
		), true
	default:
		return ShopOffer{}, false
	}
}

// RouletteTicketOfferByGoodsID returns the synthetic QuickShop ShopOffer by goods_id.
func RouletteTicketOfferByGoodsID(goodsID int) (ShopOffer, bool) {
	switch goodsID {
	case RouletteTicketDragonBoatGoodsID:
		return RouletteTicketOfferByItemID(RouletteTicketDragonBoatID)
	default:
		return ShopOffer{}, false
	}
}

func buildRouletteTicketOffer(goodsID, itemID int, name string, priceCash int) ShopOffer {
	if priceCash <= 0 {
		priceCash = 20
	}
	return ShopOffer{
		GoodsID:       goodsID,
		ItemID:        itemID,
		Tab:           4,
		GrantKind:     "item",
		Name:          name,
		ContainerType: 2,
		MaxCount:      9999,
		CanUseGift:    false,
		Payments: []ShopPayment{
			{Key: "primary", CoinType: 1, Price: priceCash, Quantity: 1},
		},
		Available: true,
	}
}

// LoadRouletteSlots parses RouletteTemplate_table.xml entries for rlteType in XML order.
func LoadRouletteSlots(cat *gamedata.Catalog, rlteType int) ([]RouletteSlot, error) {
	if cat == nil {
		return nil, errors.New("dữ liệu vòng quay chưa sẵn sàng")
	}
	tbl, ok := cat.Table("RouletteTemplate_table.xml")
	if !ok || tbl == nil {
		return nil, errors.New("không tìm thấy bảng cấu hình vòng quay")
	}
	var slots []RouletteSlot
	for _, row := range tbl.Rows() {
		if atoiDef(row["nType"]) != rlteType {
			continue
		}
		id := atoiDef(row["nID"])
		itemID := atoiDef(row["nItemID"])
		if id <= 0 || itemID <= 0 {
			continue
		}
		cnt := atoiDef(row["iCount"])
		if cnt <= 0 {
			cnt = 1
		}
		rate, _ := strconv.ParseInt(strings.TrimSpace(row["nDropRate"]), 10, 64)
		if rate < 0 {
			rate = 0
		}
		slots = append(slots, RouletteSlot{
			ID:          id,
			Type:        rlteType,
			NeedItemID:  atoiDef(row["nNeedItemId"]),
			ItemID:      itemID,
			Count:       cnt,
			DropRate:    rate,
			ShowLucky:   atoiDef(row["nShowLucky"]),
			SpecialType: atoiDef(row["nSpecialType"]),
			BuyItemID:   atoiDef(row["nBuyItemID"]),
		})
	}
	if len(slots) == 0 {
		return nil, fmt.Errorf("không có ô thưởng cho vòng quay loại %d", rlteType)
	}
	return slots, nil
}

func defaultCryptoInt64N(n int64) int64 {
	v, err := rand.Int(rand.Reader, big.NewInt(n))
	if err != nil {
		return 0
	}
	return v.Int64()
}

func drawWeightedRouletteSlot(slots []RouletteSlot, rngInt64N func(int64) int64) RouletteSlot {
	var total int64
	for _, s := range slots {
		total += s.DropRate
	}
	if total <= 0 {
		return slots[int(rngInt64N(int64(len(slots))))]
	}
	roll := rngInt64N(total)
	var acc int64
	for _, s := range slots {
		acc += s.DropRate
		if roll < acc {
			return s
		}
	}
	return slots[len(slots)-1]
}

func isRareRouletteSlot(_ int, slot RouletteSlot) bool {
	return slot.ShowLucky > 0 || slot.ItemID == RouletteJackpotItemID
}

func rouletteErrResult(rlteType int, msg string) RouletteSpinResult {
	return RouletteSpinResult{
		RouletteType: rlteType,
		ErrorMsg:     msg,
		Frames: [][]byte{
			// Send silent S1104 ExtInfo=1 reset so SlotRewardProxy unlocks btnStart (canOperact(true), STATE_NONE).
			protocol.EncodeSettleAwardFull(protocol.SettleAwardInfo{
				OpType:  protocol.SettleTypeRoulette,
				IsShow:  0,
				ExtInfo: 1,
			}),
			protocol.EncodeTip(uint32(protocol.MsgCRequestRoulette), msg),
		},
	}
}

// SpinRoulette executes 1x or 10x roulette spin atomically inside a Postgres transaction.
// rngInt64N may be nil to use crypto/rand.
func SpinRoulette(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	rlteType int,
	batch uint8,
	inRestrictedPhase bool,
	rngInt64N func(int64) int64,
) RouletteSpinResult {
	if inRestrictedPhase {
		return rouletteErrResult(rlteType, "Hãy về sảnh hoặc phòng chờ để quay vòng quay.")
	}
	if rlteType != RouletteTypeDragonBoat {
		return rouletteErrResult(rlteType, "Loại vòng quay không hợp lệ.")
	}
	if batch > 1 {
		return rouletteErrResult(rlteType, "Số lần quay không hợp lệ.")
	}
	slots, err := LoadRouletteSlots(cat, rlteType)
	if err != nil {
		return rouletteErrResult(rlteType, err.Error())
	}
	needItemID := slots[0].NeedItemID
	if needItemID <= 0 {
		needItemID = RouletteTicketDragonBoatID
	}
	spinTimes := 1
	if batch == 1 {
		spinTimes = 10
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	if rngInt64N == nil {
		rngInt64N = defaultCryptoInt64N
	}

	var res RouletteSpinResult
	res.RouletteType = rlteType

	err = pgstore.WithTx(ctx, pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(txCtx, profileID)
		if err != nil {
			return err
		}
		basePool := int64(0)
		if rlteType == RouletteTypeDragonBoat {
			basePool = RouletteJackpotBaseGift
		}
		if err := q.EnsureRoulettePoolRow(txCtx, sqlcdb.EnsureRoulettePoolRowParams{
			RouletteType: int32(rlteType),
			GiftPool:     basePool,
		}); err != nil {
			return err
		}
		poolRow, err := q.GetRoulettePoolForUpdate(txCtx, int32(rlteType))
		if err != nil {
			return err
		}
		if rlteType == RouletteTypeDragonBoat && poolRow.GiftPool < RouletteJackpotBaseGift {
			poolRow.GiftPool = RouletteJackpotBaseGift
		}

		items, err := q.ListInventoryItemsByProfile(txCtx, profileID)
		if err != nil {
			return err
		}
		before := append([]sqlcdb.InventoryItem(nil), items...)

		// 1. Consume required spin tickets from bag (container 2 or any matching container).
		needCont := itemContainerHint(cat, needItemID, 2)
		if err := consumeFromBag(items, needCont, needItemID, spinTimes); err != nil {
			consumedAlt := false
			for _, it := range items {
				if int(it.TemplateID) == needItemID && it.Count > 0 && it.Container != needCont {
					if err2 := consumeFromBag(items, it.Container, needItemID, spinTimes); err2 == nil {
						consumedAlt = true
						needCont = it.Container
						break
					}
				}
			}
			if !consumedAlt {
				return errors.New("không đủ vé quay")
			}
		}

		nowSec := clk.Now().Unix()
		changedContainers := map[uint32]bool{uint32(needCont): true}
		giftPool := poolRow.GiftPool
		var jackpotGiftTotal int64
		var lastRollID int
		var settleOrder []uint32
		settleCounts := make(map[uint32]int32)

		recordSettle := func(tid uint32, cnt int32) {
			if settleCounts[tid] == 0 {
				settleOrder = append(settleOrder, tid)
			}
			settleCounts[tid] += cnt
		}

		// 2. Draw outcomes & update jackpot/rare hits.
		for i := 0; i < spinTimes; i++ {
			if rlteType == RouletteTypeDragonBoat {
				giftPool += RouletteJackpotIncrement
			}
			won := drawWeightedRouletteSlot(slots, rngInt64N)
			lastRollID = won.ID
			recordSettle(uint32(won.ItemID), int32(won.Count))

			awardCount := int32(won.Count)
			if rlteType == RouletteTypeDragonBoat && won.ItemID == RouletteJackpotItemID {
				wonGift := giftPool
				awardCount = int32(wonGift)
				jackpotGiftTotal += wonGift
				giftPool = RouletteJackpotBaseGift
				refID := fmt.Sprintf("roulette_jackpot:%d:%d:%d:%s", profileID, nowSec, i, newHex8())
				if err := ApplyCurrencyDeltaTx(txCtx, q, &profile, CurrencyVoucher, wonGift, "roulette_jackpot", refID); err != nil {
					return err
				}
				res.BroadcastMessages = append(res.BroadcastMessages, RouletteBroadcast{
					Message:    fmt.Sprintf("Chúc mừng %s quay Vòng Quay May Mắn trúng Hũ Jackpot %d Lễ Kim!", profile.Name, wonGift),
					PlayItemID: RouletteJackpotItemID,
				})
			} else {
				cont, err := addRouletteBagItem(cat, profile, &items, profileID, won.ItemID, won.Count, int32(nowSec))
				if err != nil {
					return err
				}
				changedContainers[cont] = true
			}

			if isRareRouletteSlot(rlteType, won) {
				if _, err := q.InsertRouletteAward(txCtx, sqlcdb.InsertRouletteAwardParams{
					RouletteType: int32(rlteType),
					ProfileID:    profileID,
					CharName:     profile.Name,
					RollID:       int32(won.ID),
					ItemCount:    awardCount,
					CreatedAt:    nowSec,
				}); err != nil {
					return err
				}
				res.RareHits = append(res.RareHits, RouletteRareHit{
					Entry: protocol.RouletteAwardEntry{
						Name:    profile.Name,
						RollID:  uint32(won.ID),
						Count:   awardCount,
						TimeSec: uint32(nowSec),
					},
					ItemID:   won.ItemID,
					ItemName: resolveRouletteItemName(cat, won.ItemID),
				})
			}
		}

		// 3. Persist inventory, pool, and spin stats atomically.
		if err := persistCrystalBagChanges(txCtx, q, profileID, before, items); err != nil {
			return err
		}
		items = pruneZeroItems(items)

		if rlteType == RouletteTypeDragonBoat {
			if _, err := q.UpdateRoulettePoolGift(txCtx, sqlcdb.UpdateRoulettePoolGiftParams{
				RouletteType: int32(rlteType),
				GiftPool:     giftPool,
			}); err != nil {
				return err
			}
		}
		res.NewGiftPool = giftPool

		newSpinCount, err := q.UpsertRoulettePlayerSpin(txCtx, sqlcdb.UpsertRoulettePlayerSpinParams{
			RouletteType: int32(rlteType),
			SeasonID:     poolRow.SeasonID,
			ProfileID:    profileID,
			SpinCount:    int32(spinTimes),
		})
		if err != nil {
			return err
		}
		res.SpinCount = newSpinCount

		// 5. Build wire frames.
		var changedList []uint32
		for c := range changedContainers {
			changedList = append(changedList, c)
		}
		sort.Slice(changedList, func(i, j int) bool { return changedList[i] < changedList[j] })

		var frames [][]byte
		frames = append(frames, bagDeltaFrames(before, items, changedList)...)
		if jackpotGiftTotal > 0 {
			frames = append(frames, protocol.EncodeCurrencyUpdate(CurrenciesOf(profile)))
		}
		frames = append(frames, protocol.EncodeNotifyRouletteCount(uint32(rlteType), uint32(newSpinCount), 0))
		if rlteType == RouletteTypeDragonBoat {
			frames = append(frames, protocol.EncodeNotifyGlobalRouletteGiftNum(uint32(giftPool)))
		}

		entries := make([]protocol.AwardEntry, 0, len(settleOrder))
		for _, tid := range settleOrder {
			entries = append(entries, protocol.AwardEntry{
				TemplateID: tid,
				Count:      settleCounts[tid],
			})
		}
		extInfo := uint32(0)
		if batch == 1 {
			extInfo = 1
		}
		frames = append(frames, protocol.EncodeSettleAwardFull(protocol.SettleAwardInfo{
			OpType:  protocol.SettleTypeRoulette,
			Gift:    int32(jackpotGiftTotal),
			Entries: entries,
			IsShow:  1,
			ExtInfo: extInfo,
		}))
		// S1107 triggers the single-spin wheel deceleration tween; 10x batch completes directly via S1104 ExtInfo=1.
		if batch == 0 {
			frames = append(frames, protocol.EncodeNotifyRouletteRet(uint32(lastRollID), 0))
		}
		res.Frames = frames
		return nil
	})
	if err != nil {
		return rouletteErrResult(rlteType, err.Error())
	}
	return res
}

func itemContainerHint(cat *gamedata.Catalog, itemID int, fallback int32) int32 {
	if cat != nil {
		if row, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(itemID)}); err == nil {
			if c := int32(atoiDef(row["nContType"])); c > 0 {
				return c
			}
		}
	}
	return fallback
}

func resolveRouletteItemName(cat *gamedata.Catalog, itemID int) string {
	if cat != nil {
		if row, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(itemID)}); err == nil {
			if name := strings.TrimSpace(row["szName"]); name != "" {
				return name
			}
		}
	}
	return fmt.Sprintf("Vật phẩm #%d", itemID)
}

func addRouletteBagItem(
	cat *gamedata.Catalog,
	profile sqlcdb.Profile,
	items *[]sqlcdb.InventoryItem,
	profileID int64,
	itemID int,
	qty int,
	nowSec int32,
) (uint32, error) {
	cont := int32(2)
	stackMax := 9999
	if cat != nil {
		if row, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(itemID)}); err == nil {
			if c := int32(atoiDef(row["nContType"])); c > 0 {
				cont = c
			}
			if sm := atoiDef(row["iStackMax"]); sm > 0 {
				stackMax = sm
			} else {
				stackMax = 1
			}
		}
	}
	capLimit := capacityForContainer(int(cont), profile)
	rem := qty
	usedSlots := make(map[int16]bool)
	for i := range *items {
		it := &(*items)[i]
		if it.Container != cont || it.Count <= 0 {
			continue
		}
		usedSlots[it.SlotNo] = true
		if rem > 0 && int(it.TemplateID) == itemID && it.LifeTime == 0 &&
			it.Level == 0 && it.UpLevel == 0 && it.Rank == 0 && int(it.Count) < stackMax {
			take := min(rem, stackMax-int(it.Count))
			it.Count += int32(take)
			rem -= take
		}
	}
	slot := int16(0)
	for rem > 0 {
		for int(slot) < capLimit && usedSlots[slot] {
			slot++
		}
		if int(slot) >= capLimit {
			return 0, errors.New("túi đã đầy, hãy dọn túi trước khi quay")
		}
		take := min(rem, stackMax)
		usedSlots[slot] = true
		*items = append(*items, sqlcdb.InventoryItem{
			ProfileID:  profileID,
			Container:  cont,
			Uuid:       fmt.Sprintf("rlte-%d-%s", itemID, newHex8()),
			TemplateID: int32(itemID),
			ExtFlag:    1,
			Count:      int32(take),
			CreateTime: nowSec,
			SlotNo:     slot,
		})
		rem -= take
	}
	return uint32(cont), nil
}

// GetRouletteAwardList loads recent rare winners and encodes S1515.
func GetRouletteAwardList(ctx context.Context, pool *pgxpool.Pool, rlteType int, limit int) ([]protocol.RouletteAwardEntry, []byte, error) {
	if limit <= 0 {
		limit = RouletteDefaultAwardListLimit
	}
	q := sqlcdb.New(pool)
	rows, err := q.ListRecentRouletteAwards(ctx, sqlcdb.ListRecentRouletteAwardsParams{
		RouletteType: int32(rlteType),
		Limit:        int32(limit),
	})
	if err != nil {
		return nil, nil, err
	}
	entries := make([]protocol.RouletteAwardEntry, 0, len(rows))
	for _, r := range rows {
		entries = append(entries, protocol.RouletteAwardEntry{
			Name:    r.CharName,
			RollID:  uint32(r.RollID),
			Count:   r.ItemCount,
			TimeSec: uint32(r.CreatedAt),
		})
	}
	return entries, protocol.EncodeNotifyRouletteAwardList(uint32(rlteType), entries), nil
}

// GetRouletteGiftPool returns the current global jackpot gift pool for rlteType.
func GetRouletteGiftPool(ctx context.Context, pool *pgxpool.Pool, rlteType int) (int64, error) {
	q := sqlcdb.New(pool)
	row, err := q.GetRoulettePool(ctx, int32(rlteType))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) && rlteType == RouletteTypeDragonBoat {
			return RouletteJackpotBaseGift, nil
		}
		return 0, err
	}
	if rlteType == RouletteTypeDragonBoat && row.GiftPool < RouletteJackpotBaseGift {
		return RouletteJackpotBaseGift, nil
	}
	return row.GiftPool, nil
}

// GetRouletteLoginFrames builds initial S4223 (type 13 pool) and S1030 (type 13 spin count) on login.
func GetRouletteLoginFrames(ctx context.Context, pool *pgxpool.Pool, profileID int64) ([][]byte, error) {
	if pool == nil {
		return nil, nil
	}
	q := sqlcdb.New(pool)
	var frames [][]byte
	giftPool, err := GetRouletteGiftPool(ctx, pool, RouletteTypeDragonBoat)
	if err == nil {
		frames = append(frames, protocol.EncodeNotifyGlobalRouletteGiftNum(uint32(giftPool)))
	}
	for _, rt := range []int32{RouletteTypeDragonBoat} {
		seasonID := int32(1)
		if pRow, err := q.GetRoulettePool(ctx, rt); err == nil && pRow.SeasonID > 0 {
			seasonID = pRow.SeasonID
		}
		cnt, err := q.GetRoulettePlayerSpin(ctx, sqlcdb.GetRoulettePlayerSpinParams{
			RouletteType: rt,
			SeasonID:     seasonID,
			ProfileID:    profileID,
		})
		if err == nil {
			frames = append(frames, protocol.EncodeNotifyRouletteCount(uint32(rt), uint32(cnt), 0))
		}
	}
	return frames, nil
}
