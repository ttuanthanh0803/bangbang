package economy

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const (
	CashbackCardItemID       = 2600008
	CashbackCardGoodsID      = 402600008
	CashbackBuyType          = 11
	CashbackDefaultDays      = 30
	CashbackDefaultDailyGift = 30
	CashbackDefaultBonusItem = 2600004
	CashbackDefaultBonusCnt  = 1
	CashbackDefaultPriceCash = 200
)

var cashbackICTZone = time.FixedZone("ICT", 7*3600)

type cashbackSpec struct {
	Days        int64
	DailyGift   int64
	BonusItemID int
	BonusCount  int
	PriceCash   int
}

func cashbackCardSpec(cat *gamedata.Catalog, shopCat *NormalShopCatalog) cashbackSpec {
	spec := cashbackSpec{
		Days:        CashbackDefaultDays,
		DailyGift:   CashbackDefaultDailyGift,
		BonusItemID: CashbackDefaultBonusItem,
		BonusCount:  CashbackDefaultBonusCnt,
		PriceCash:   CashbackDefaultPriceCash,
	}
	if cat != nil {
		if row, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(CashbackCardItemID)}); err == nil {
			if d, err := strconv.ParseInt(row["iReuseA"], 10, 64); err == nil && d > 0 {
				spec.Days = d
			}
			if g, err := strconv.ParseInt(row["iReuseB"], 10, 64); err == nil && g > 0 {
				spec.DailyGift = g
			}
			if itemID, err := strconv.Atoi(row["iReuseC"]); err == nil && itemID > 0 {
				spec.BonusItemID = itemID
			}
			if cnt, err := strconv.Atoi(row["iReuseD"]); err == nil && cnt > 0 {
				spec.BonusCount = cnt
			}
		}
	}
	if shopCat != nil {
		for i := range shopCat.Offers {
			o := &shopCat.Offers[i]
			if o.Available && (o.GoodsID == CashbackCardGoodsID || o.ItemID == CashbackCardItemID) {
				for _, p := range o.Payments {
					if p.CoinType == 1 && p.Price > 0 {
						spec.PriceCash = p.Price
						break
					}
				}
				break
			}
		}
	}
	return spec
}

func cashbackDayStart(t time.Time) int64 {
	ict := t.In(cashbackICTZone)
	return time.Date(ict.Year(), ict.Month(), ict.Day(), 0, 0, 0, 0, cashbackICTZone).Unix()
}

func applyCashbackActivation(curTimes, curPicked int64, now time.Time, days int64) (newTimes, newPicked int64) {
	t0 := cashbackDayStart(now)
	if curTimes <= now.Unix() {
		newPicked = t0 - 86400
		newTimes = t0 + days*86400 - 1
		return newTimes, newPicked
	}
	newPicked = curPicked
	if newPicked == 0 {
		newPicked = t0 - 86400
	}
	newTimes = curTimes + days*86400
	return newTimes, newPicked
}

// BuildCashbackLoginFrame encodes S81 NotifyCashbackInfo for login sync.
func BuildCashbackLoginFrame(p sqlcdb.Profile) []byte {
	times := uint32(max(0, p.CashbackTimes))
	picked := uint32(max(0, p.CashbackPicked))
	return protocol.EncodeNotifyCashbackInfo(times, picked)
}

func buyCashbackCard(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	pkt protocol.BuyPacket,
) (CosmeticResult, bool) {
	if pkt.Kind != CashbackBuyType {
		return CosmeticResult{}, false
	}
	if pkt.Goods != CashbackCardGoodsID || pkt.Count < 1 || pkt.Count > 99 {
		return cosmeticErr(protocol.MsgCBuyCosmetic, "Yêu cầu mua Thẻ Tháng Xu Khóa không hợp lệ."), true
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	shopCat, _ := LoadNormalShopCatalog(cat)
	spec := cashbackCardSpec(cat, shopCat)

	paidCash := int64(0)
	if len(pkt.Coins) == 0 {
		if pkt.Coin != 1 || int(pkt.Price) != spec.PriceCash {
			return cosmeticErr(protocol.MsgCBuyCosmetic, "Thẻ Tháng Xu Khóa chỉ hỗ trợ mua bằng Xu."), true
		}
		paidCash = int64(spec.PriceCash) * int64(pkt.Count)
	} else {
		amt, hasCash := pkt.Coins[1]
		if len(pkt.Coins) != 1 || !hasCash || amt <= 0 {
			return cosmeticErr(protocol.MsgCBuyCosmetic, "Thẻ Tháng Xu Khóa chỉ hỗ trợ mua bằng Xu."), true
		}
		paidCash = int64(amt)
		expected := int64(spec.PriceCash) * int64(pkt.Count)
		if paidCash != expected || (pkt.Price != 0 && int(pkt.Price) != spec.PriceCash) {
			return cosmeticErr(protocol.MsgCBuyCosmetic, "Giá Thẻ Tháng Xu Khóa không khớp."), true
		}
	}

	var res CosmeticResult
	err := pgstore.WithTx(ctx, pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(txCtx, profileID)
		if err != nil {
			return err
		}
		refID := fmt.Sprintf("cashback_buy:%d:%d:%d", profileID, pkt.Goods, clk.Now().UnixNano())
		if err := ApplyCurrencyDeltaTx(txCtx, q, &profile, CurrencyGold, -paidCash, "cashback_buy", refID); err != nil {
			if errors.Is(err, ErrInsufficientFunds) {
				return errors.New("Bạn không đủ Xu để mua Thẻ Tháng Xu Khóa.")
			}
			return err
		}
		totalDays := spec.Days * int64(pkt.Count)
		newTimes, newPicked := applyCashbackActivation(profile.CashbackTimes, profile.CashbackPicked, clk.Now(), totalDays)
		updated, err := q.UpdateProfileCashback(txCtx, sqlcdb.UpdateProfileCashbackParams{
			ProfileID:      profileID,
			CashbackTimes:  newTimes,
			CashbackPicked: newPicked,
		})
		if err != nil {
			return err
		}
		profile.CashbackTimes = updated.CashbackTimes
		profile.CashbackPicked = updated.CashbackPicked

		frames := [][]byte{
			protocol.EncodeCurrencyUpdate(CurrenciesOf(profile)),
			BuildCashbackLoginFrame(profile),
			protocol.EncodeTip(
				uint32(protocol.MsgCBuyCosmetic),
				fmt.Sprintf("Kích hoạt Thẻ Tháng Xu Khóa thành công (+%d ngày)!", totalDays),
			),
		}
		res = CosmeticResult{
			Avatar:     profile.Avatar,
			DecorateID: profile.DecorateID,
			Frames:     frames,
		}
		return nil
	})
	if err != nil {
		return cosmeticErr(protocol.MsgCBuyCosmetic, err.Error()), true
	}
	return res, true
}

func useCashbackCard(
	ctx context.Context,
	q *sqlcdb.Queries,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	profile sqlcdb.Profile,
	target *sqlcdb.InventoryItem,
	itemRow gamedata.Row,
) (CosmeticResult, error) {
	if uint32(target.ExtFlag)&2 != 0 {
		return CosmeticResult{}, errors.New("Vật phẩm đang khóa bảo vệ; không sử dụng.")
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	days := int64(CashbackDefaultDays)
	if d, err := strconv.ParseInt(itemRow["iReuseA"], 10, 64); err == nil && d > 0 {
		days = d
	}

	newTimes, newPicked := applyCashbackActivation(profile.CashbackTimes, profile.CashbackPicked, clk.Now(), days)
	updated, err := q.UpdateProfileCashback(ctx, sqlcdb.UpdateProfileCashbackParams{
		ProfileID:      profileID,
		CashbackTimes:  newTimes,
		CashbackPicked: newPicked,
	})
	if err != nil {
		return CosmeticResult{}, err
	}
	profile.CashbackTimes = updated.CashbackTimes
	profile.CashbackPicked = updated.CashbackPicked

	var frames [][]byte
	if target.Count <= 1 {
		if err := q.DeleteInventoryItem(ctx, sqlcdb.DeleteInventoryItemParams{
			ProfileID: profileID,
			Container: target.Container,
			Uuid:      target.Uuid,
		}); err != nil {
			return CosmeticResult{}, err
		}
		frames = append(frames, protocol.EncodeInventoryDelete(uint32(target.Container), []int16{target.SlotNo}, []string{target.Uuid}))
	} else {
		newCount := target.Count - 1
		if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
			ProfileID: profileID,
			Container: target.Container,
			Uuid:      target.Uuid,
			Count:     newCount,
			ExtFlag:   target.ExtFlag,
		}); err != nil {
			return CosmeticResult{}, err
		}
		copyItem := *target
		copyItem.Count = newCount
		frames = append(frames, protocol.EncodeFrame(
			protocol.MsgSInventoryList,
			protocol.EncodeInventoryList(uint32(target.Container), []protocol.InventoryItem{dbItemToWire(copyItem)}, 2),
		))
	}

	frames = append(frames,
		BuildCashbackLoginFrame(profile),
		protocol.EncodeTip(uint32(protocol.MsgCUseItem), fmt.Sprintf("Kích hoạt Thẻ Tháng Xu Khóa thành công (+%d ngày)!", days)),
	)
	return CosmeticResult{
		Avatar:     profile.Avatar,
		DecorateID: profile.DecorateID,
		Frames:     frames,
	}, nil
}

// ClaimCashback handles C80 (MSG_REQUEST_PICK_CASHBACK) to claim daily Xu Khóa + Bóng Thần Bí rewards.
func ClaimCashback(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	inRestrictedPhase bool,
) [][]byte {
	if inRestrictedPhase {
		return [][]byte{protocol.EncodeTip(uint32(protocol.MsgCRequestPickCashback), "Hãy về sảnh hoặc phòng chờ để nhận thưởng Thẻ Tháng Xu Khóa.")}
	}
	if pool == nil {
		return [][]byte{protocol.EncodeTip(uint32(protocol.MsgCRequestPickCashback), "Dịch vụ tạm thời không khả dụng.")}
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	shopCat, err := LoadNormalShopCatalog(cat)
	if err != nil {
		return [][]byte{protocol.EncodeTip(uint32(protocol.MsgCRequestPickCashback), "Danh mục vật phẩm chưa sẵn sàng.")}
	}
	spec := cashbackCardSpec(cat, shopCat)

	var outFrames [][]byte
	txErr := pgstore.WithTx(ctx, pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(txCtx, profileID)
		if err != nil {
			return err
		}
		if profile.CashbackTimes == 0 || profile.CashbackTimes <= profile.CashbackPicked {
			outFrames = [][]byte{
				BuildCashbackLoginFrame(profile),
				protocol.EncodeTip(uint32(protocol.MsgCRequestPickCashback), "Bạn chưa kích hoạt Thẻ Tháng Xu Khóa hoặc đã hết hạn."),
			}
			return nil
		}
		t0 := cashbackDayStart(clk.Now())
		capTS := min(t0, profile.CashbackTimes)
		claimDays := (capTS - profile.CashbackPicked) / 86400
		if claimDays <= 0 {
			outFrames = [][]byte{
				BuildCashbackLoginFrame(profile),
				protocol.EncodeTip(uint32(protocol.MsgCRequestPickCashback), "Hôm nay bạn đã nhận thưởng Thẻ Tháng Xu Khóa rồi."),
			}
			return nil
		}

		items, err := q.ListInventoryItemsByProfile(txCtx, profileID)
		if err != nil {
			return err
		}
		garage, err := q.ListGarageTanksByProfile(txCtx, profileID)
		if err != nil {
			return err
		}

		bonusQty := int(claimDays) * spec.BonusCount
		grants := []BoxRewardGrant{{Kind: "item", ID: spec.BonusItemID, Quantity: bonusQty}}
		sim := cloneSimState(profile, items, garage)
		if err := simulateGrants(&sim, grants, shopCat, cat); err != nil {
			var se *shopError
			if errors.As(err, &se) {
				return errors.New(se.message)
			}
			return err
		}

		opID := fmt.Sprintf("cashback-claim-%d-%d", profileID, clk.Now().UnixNano())
		frames, err := commitShopBranch(txCtx, q, cat, clk, profileID, opID, &profile, &items, &garage, plannedBranch{
			outcome: "cashback_claim",
			grants:  grants,
		}, shopCat)
		if err != nil {
			return err
		}

		giftAmt := claimDays * spec.DailyGift
		refID := fmt.Sprintf("cashback_claim:%d:%d", profileID, clk.Now().UnixNano())
		if err := ApplyCurrencyDeltaTx(txCtx, q, &profile, CurrencyVoucher, giftAmt, "cashback_claim", refID); err != nil {
			return err
		}

		newPicked := profile.CashbackPicked + claimDays*86400
		updated, err := q.UpdateProfileCashback(txCtx, sqlcdb.UpdateProfileCashbackParams{
			ProfileID:      profileID,
			CashbackTimes:  profile.CashbackTimes,
			CashbackPicked: newPicked,
		})
		if err != nil {
			return err
		}
		profile.CashbackTimes = updated.CashbackTimes
		profile.CashbackPicked = updated.CashbackPicked

		var entries []protocol.AwardEntry
		if bonusQty > 0 {
			entries = []protocol.AwardEntry{{TemplateID: uint32(spec.BonusItemID), Count: int32(bonusQty)}}
		}
		outFrames = append(outFrames, protocol.EncodeCurrencyUpdate(CurrenciesOf(profile)))
		outFrames = append(outFrames, frames...)
		outFrames = append(outFrames,
			BuildCashbackLoginFrame(profile),
			protocol.EncodeSettleAwardFull(protocol.SettleAwardInfo{
				OpType:  3,
				Gift:    clampI32(giftAmt),
				Entries: entries,
				IsShow:  1,
			}),
		)
		return nil
	})
	if txErr != nil {
		return [][]byte{protocol.EncodeTip(uint32(protocol.MsgCRequestPickCashback), txErr.Error())}
	}
	return outFrames
}
