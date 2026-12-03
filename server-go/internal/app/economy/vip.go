package economy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/vip"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

// VIPPayOffer defines a PayVipView package sold exclusively via /goodsshopquickquery.php + C250 GBT_OPEN_VIP (6).
type VIPPayOffer struct {
	GoodsID   int
	ItemID    int
	Name      string
	Hours     int64
	PriceCash int
}

var vipPayOffers = []VIPPayOffer{
	{GoodsID: 998006001, ItemID: 2200003, Name: "VIP Tháng (30 ngày)", Hours: 720, PriceCash: 100},
	{GoodsID: 998006002, ItemID: 2200006, Name: "VIP Quý (90 ngày)", Hours: 2160, PriceCash: 270},
	{GoodsID: 998006003, ItemID: 2200004, Name: "VIP Năm (365 ngày)", Hours: 8760, PriceCash: 960},
}

// VIPPayOfferByItemID finds a PayVIP package by ItemTemplate ID (2200003, 2200006, 2200004).
func VIPPayOfferByItemID(itemID int) (VIPPayOffer, bool) {
	for _, o := range vipPayOffers {
		if o.ItemID == itemID {
			return o, true
		}
	}
	return VIPPayOffer{}, false
}

// VIPPayOfferByGoodsID finds a PayVIP package by goods_id (998006001..998006003).
func VIPPayOfferByGoodsID(goodsID int) (VIPPayOffer, bool) {
	for _, o := range vipPayOffers {
		if o.GoodsID == goodsID {
			return o, true
		}
	}
	return VIPPayOffer{}, false
}

// ToShopOffer converts a VIPPayOffer into a ShopOffer for XML serialization.
func (o VIPPayOffer) ToShopOffer() ShopOffer {
	return ShopOffer{
		GoodsID:       o.GoodsID,
		ItemID:        o.ItemID,
		Tab:           4,
		GrantKind:     "item",
		Name:          o.Name,
		ContainerType: 2,
		MaxCount:      99,
		Payments: []ShopPayment{
			{Key: "primary", CoinType: 1, Price: o.PriceCash, Quantity: 1},
		},
		Available: true,
	}
}

func tiersOf(gd *gamedata.Catalog) []gamedata.VIPTier {
	if gd == nil {
		return nil
	}
	return gd.VIPTiers()
}

func syncProfileVIPTx(ctx context.Context, q *sqlcdb.Queries, gd *gamedata.Catalog, clk clock.Clock, profile *sqlcdb.Profile) (bool, error) {
	if profile == nil || q == nil {
		return false, nil
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	now := clk.Now()
	m := vip.ApplyDailyMaintenance(
		profile.VipExpiresAt,
		profile.VipLevel,
		profile.VipPoints,
		profile.VipPointsToday,
		profile.VipPointsDate,
		profile.VipDecayDate,
		now,
		tiersOf(gd),
	)
	if profile.SuperVipExpiresAt != 0 {
		m.Changed = true
	}
	if !m.Changed {
		return false, nil
	}
	updated, err := q.UpdateProfileVIP(ctx, sqlcdb.UpdateProfileVIPParams{
		ProfileID:         profile.ProfileID,
		VipLevel:          m.Level,
		VipExpiresAt:      profile.VipExpiresAt,
		SuperVipExpiresAt: 0,
		VipPoints:         m.Points,
		VipPointsToday:    m.PointsToday,
		VipPointsDate:     m.PointsDate,
		VipDecayDate:      m.DecayDate,
	})
	if err != nil {
		return false, err
	}
	*profile = updated
	return true, nil
}

func grantDailyVIPStaminaTx(ctx context.Context, q *sqlcdb.Queries, gd *gamedata.Catalog, clk clock.Clock, profile *sqlcdb.Profile) ([]byte, error) {
	if profile == nil || gd == nil || q == nil {
		return nil, nil
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	now := clk.Now()
	today := vip.DateKey(now)
	tier, active := vip.TierFor(profile.VipExpiresAt, 0, profile.VipPoints, now.Unix(), tiersOf(gd))
	if !active || tier.ExtraThew <= 0 || profile.VipThewDate == today {
		return nil, nil
	}
	if _, err := q.EnsurePvEStamina(ctx, sqlcdb.EnsurePvEStaminaParams{
		ProfileID: profile.ProfileID,
		Thew:      100,
		Tickets:   3,
	}); err != nil {
		return nil, err
	}
	st, err := q.GrantVIPDailyStamina(ctx, sqlcdb.GrantVIPDailyStaminaParams{
		ProfileID: profile.ProfileID,
		Thew:      int32(tier.ExtraThew),
		ThewVip:   int32(tier.ExtraThew),
	})
	if err != nil {
		return nil, err
	}
	if err := q.UpdateProfileVIPThewDate(ctx, sqlcdb.UpdateProfileVIPThewDateParams{
		ProfileID:   profile.ProfileID,
		VipThewDate: today,
	}); err != nil {
		return nil, err
	}
	profile.VipThewDate = today
	return modes.EncodeNotifyThew(st.Thew, st.ThewBuy, st.ThewVip), nil
}

// NeedsDailyVIPSync reports whether daily VIP maintenance or daily VIP stamina grant would mutate DB state.
func NeedsDailyVIPSync(gd *gamedata.Catalog, clk clock.Clock, p sqlcdb.Profile) bool {
	if clk == nil {
		clk = clock.NewReal()
	}
	now := clk.Now()
	if p.SuperVipExpiresAt != 0 {
		return true
	}
	m := vip.ApplyDailyMaintenance(
		p.VipExpiresAt,
		p.VipLevel,
		p.VipPoints,
		p.VipPointsToday,
		p.VipPointsDate,
		p.VipDecayDate,
		now,
		tiersOf(gd),
	)
	if m.Changed {
		return true
	}
	if gd != nil {
		today := vip.DateKey(now)
		tier, active := vip.TierFor(p.VipExpiresAt, 0, p.VipPoints, now.Unix(), tiersOf(gd))
		if active && tier.ExtraThew > 0 && p.VipThewDate != today {
			return true
		}
	}
	return false
}

// SyncProfileVIPState runs daily VIP maintenance (expired -5/day decay, today points reset, level sync, daily ExtraThew)
// and returns the refreshed profile.
func SyncProfileVIPState(ctx context.Context, pool *pgxpool.Pool, gd *gamedata.Catalog, clk clock.Clock, profileID int64) (sqlcdb.Profile, error) {
	if clk == nil {
		clk = clock.NewReal()
	}
	if pool == nil {
		return sqlcdb.Profile{}, errors.New("postgres pool unavailable")
	}
	var result sqlcdb.Profile
	err := pgstore.WithTx(ctx, pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		prof, err := q.GetProfileForUpdate(txCtx, profileID)
		if err != nil {
			return err
		}
		if _, err := syncProfileVIPTx(txCtx, q, gd, clk, &prof); err != nil {
			return err
		}
		if _, err := grantDailyVIPStaminaTx(txCtx, q, gd, clk, &prof); err != nil {
			return err
		}
		result = prof
		return nil
	})
	return result, err
}

func buildVIPUpdateFrames(gd *gamedata.Catalog, clk clock.Clock, p sqlcdb.Profile, addTimeSec uint32, thewFrame []byte) [][]byte {
	if clk == nil {
		clk = clock.NewReal()
	}
	today := vip.DateKey(clk.Now())
	pts := uint32(max(0, p.VipPoints))
	ptsToday := uint32(max(0, p.VipPointsToday))
	endUTC := vip.ExpiryTimestampU32(p.VipExpiresAt)
	lvl := uint32(max(0, p.VipLevel))

	frames := [][]byte{
		protocol.EncodeNotifyVipChange(pts, endUTC, addTimeSec, ptsToday, 0, 0),
		protocol.EncodeCharAttrUint(protocol.CharAttrVipLevel, lvl),
	}
	if len(thewFrame) > 0 {
		frames = append(frames, thewFrame)
	}
	frames = append(frames, BuildVIPStageRewardFrames(gd, p, today)...)
	return frames
}

// AddVIPPointsFromCashTx grants 1 VIP point per 1 Xu (Gold) spent and returns native VIP update frames.
func AddVIPPointsFromCashTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	gd *gamedata.Catalog,
	clk clock.Clock,
	profile *sqlcdb.Profile,
	goldSpent int64,
) ([][]byte, bool, error) {
	if profile == nil || goldSpent <= 0 {
		return nil, false, nil
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	if _, err := syncProfileVIPTx(ctx, q, gd, clk, profile); err != nil {
		return nil, false, err
	}
	now := clk.Now()
	nowUnix := now.Unix()
	today := vip.DateKey(now)
	oldLvl := profile.VipLevel
	newPts := vip.AddPoints(profile.VipPoints, goldSpent)
	newPtsToday := vip.AddPoints(profile.VipPointsToday, goldSpent)
	newLvl := vip.EffectiveLevel(profile.VipExpiresAt, 0, newPts, nowUnix, tiersOf(gd))

	updated, err := q.UpdateProfileVIP(ctx, sqlcdb.UpdateProfileVIPParams{
		ProfileID:         profile.ProfileID,
		VipLevel:          newLvl,
		VipExpiresAt:      profile.VipExpiresAt,
		SuperVipExpiresAt: 0,
		VipPoints:         newPts,
		VipPointsToday:    newPtsToday,
		VipPointsDate:     today,
		VipDecayDate:      profile.VipDecayDate,
	})
	if err != nil {
		return nil, false, err
	}
	*profile = updated
	thewFrame, _ := grantDailyVIPStaminaTx(ctx, q, gd, clk, profile)
	frames := buildVIPUpdateFrames(gd, clk, *profile, 0, thewFrame)
	return frames, updated.VipLevel != oldLvl || goldSpent > 0, nil
}

// BuildVIPChangeFrameForProfile reads profile and encodes S1049 + S85 + S1306 sync frames.
func BuildVIPChangeFrameForProfile(ctx context.Context, pool *pgxpool.Pool, gd *gamedata.Catalog, clk clock.Clock, profileID int64) [][]byte {
	if pool == nil || profileID <= 0 {
		return nil
	}
	prof, err := sqlcdb.New(pool).GetProfileByID(ctx, profileID)
	if err != nil {
		return nil
	}
	return buildVIPUpdateFrames(gd, clk, prof, 0, nil)
}

func buyOpenVIP(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	pkt protocol.BuyPacket,
) (CosmeticResult, bool) {
	if pkt.Kind != 6 {
		if _, isVIPGoods := VIPPayOfferByGoodsID(int(pkt.Goods)); !isVIPGoods {
			return CosmeticResult{}, false
		}
	}
	offer, ok := VIPPayOfferByGoodsID(int(pkt.Goods))
	if !ok {
		return cosmeticErr(protocol.MsgCBuyCosmetic, "Gói VIP không tồn tại."), true
	}
	if pkt.Kind != 6 || pkt.Count < 1 || pkt.Count > 99 {
		return cosmeticErr(protocol.MsgCBuyCosmetic, "Yêu cầu mở VIP không hợp lệ."), true
	}
	paidCash := int64(0)
	if len(pkt.Coins) == 0 {
		if pkt.Coin != 1 || int(pkt.Price) != offer.PriceCash {
			return cosmeticErr(protocol.MsgCBuyCosmetic, "Chỉ hỗ trợ mở VIP bằng Xu."), true
		}
		paidCash = int64(offer.PriceCash) * int64(pkt.Count)
	} else {
		amt, hasCash := pkt.Coins[1]
		if len(pkt.Coins) != 1 || !hasCash || amt <= 0 {
			return cosmeticErr(protocol.MsgCBuyCosmetic, "Chỉ hỗ trợ mở VIP bằng Xu."), true
		}
		paidCash = int64(amt)
		expected := int64(offer.PriceCash) * int64(pkt.Count)
		if paidCash != expected || (pkt.Price != 0 && int(pkt.Price) != offer.PriceCash) {
			return cosmeticErr(protocol.MsgCBuyCosmetic, "Giá gói VIP không khớp."), true
		}
	}
	if clk == nil {
		clk = clock.NewReal()
	}

	var res CosmeticResult
	err := pgstore.WithTx(ctx, pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(txCtx, profileID)
		if err != nil {
			return err
		}
		if _, err := syncProfileVIPTx(txCtx, q, cat, clk, &profile); err != nil {
			return err
		}
		refID := fmt.Sprintf("vip_open:%d:%d:%d", profileID, offer.GoodsID, clk.Now().UnixNano())
		if err := ApplyCurrencyDeltaTx(txCtx, q, &profile, CurrencyGold, -paidCash, "vip_open", refID); err != nil {
			if errors.Is(err, ErrInsufficientFunds) {
				return errors.New("Bạn không đủ Xu để mở hoặc gia hạn VIP.")
			}
			return err
		}

		now := clk.Now()
		nowUnix := now.Unix()
		today := vip.DateKey(now)
		tiers := tiersOf(cat)
		hours := offer.Hours * int64(pkt.Count)
		addSec := uint32(min(math.MaxUint32, hours*3600))
		newExp, _ := vip.ApplyTimeCard(profile.VipExpiresAt, 0, nowUnix, hours, 0)
		newPts := vip.AddPoints(profile.VipPoints, paidCash)
		newPtsToday := vip.AddPoints(profile.VipPointsToday, paidCash)
		minPts, extraMin := vip.EnsureMinActivePoints(newPts, tiers)
		if extraMin > 0 {
			newPts = minPts
			newPtsToday = vip.AddPoints(newPtsToday, int64(extraMin))
		}
		newLvl := vip.EffectiveLevel(newExp, 0, newPts, nowUnix, tiers)

		updated, err := q.UpdateProfileVIP(txCtx, sqlcdb.UpdateProfileVIPParams{
			ProfileID:         profileID,
			VipLevel:          newLvl,
			VipExpiresAt:      newExp,
			SuperVipExpiresAt: 0,
			VipPoints:         newPts,
			VipPointsToday:    newPtsToday,
			VipPointsDate:     today,
			VipDecayDate:      today,
		})
		if err != nil {
			return err
		}
		profile = updated
		thewFrame, _ := grantDailyVIPStaminaTx(txCtx, q, cat, clk, &profile)

		frames := [][]byte{protocol.EncodeCurrencyUpdate(CurrenciesOf(profile))}
		frames = append(frames, buildVIPUpdateFrames(cat, clk, profile, addSec, thewFrame)...)
		frames = append(frames, protocol.EncodeTip(
			uint32(protocol.MsgCBuyCosmetic),
			fmt.Sprintf("Kích hoạt %s thành công! Cấp VIP hiện tại: VIP %d.", offer.Name, profile.VipLevel),
		))
		res = CosmeticResult{
			Avatar:     profile.Avatar,
			DecorateID: profile.DecorateID,
			Frames:     frames,
			VIPChanged: true,
		}
		return nil
	})
	if err != nil {
		return cosmeticErr(protocol.MsgCBuyCosmetic, err.Error()), true
	}
	return res, true
}

func useVIPCard(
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
	if _, err := syncProfileVIPTx(ctx, q, cat, clk, &profile); err != nil {
		return CosmeticResult{}, err
	}

	nType := itemRow["nType"]
	var vipHours, addPts int64
	switch nType {
	case "22":
		if h, err := strconv.ParseInt(itemRow["iReuseA"], 10, 64); err == nil && h > 0 {
			vipHours = h
		}
		if vipHours <= 0 {
			return CosmeticResult{}, errors.New("Thẻ VIP có thời hạn không hợp lệ.")
		}
	case "54":
		p, err := strconv.ParseInt(itemRow["iReuseA"], 10, 64)
		if err != nil || p <= 0 {
			return CosmeticResult{}, errors.New("Thẻ điểm VIP có giá trị không hợp lệ.")
		}
		addPts = p
	default:
		return CosmeticResult{}, errors.New("Loại thẻ VIP không được hỗ trợ.")
	}

	now := clk.Now()
	nowUnix := now.Unix()
	today := vip.DateKey(now)
	tiers := tiersOf(cat)
	addSec := uint32(0)
	if vipHours > 0 {
		addSec = uint32(min(math.MaxUint32, vipHours*3600))
	}

	newVIPExp, _ := vip.ApplyTimeCard(profile.VipExpiresAt, 0, nowUnix, vipHours, 0)
	newPts := vip.AddPoints(profile.VipPoints, addPts)
	newPtsToday := vip.AddPoints(profile.VipPointsToday, addPts)
	if vipHours > 0 {
		minPts, extraMin := vip.EnsureMinActivePoints(newPts, tiers)
		if extraMin > 0 {
			newPts = minPts
			newPtsToday = vip.AddPoints(newPtsToday, int64(extraMin))
		}
	}
	newLvl := vip.EffectiveLevel(newVIPExp, 0, newPts, nowUnix, tiers)
	decayDate := profile.VipDecayDate
	if vip.IsActive(newVIPExp, 0, nowUnix) {
		decayDate = today
	}

	updated, err := q.UpdateProfileVIP(ctx, sqlcdb.UpdateProfileVIPParams{
		ProfileID:         profileID,
		VipLevel:          newLvl,
		VipExpiresAt:      newVIPExp,
		SuperVipExpiresAt: 0,
		VipPoints:         newPts,
		VipPointsToday:    newPtsToday,
		VipPointsDate:     today,
		VipDecayDate:      decayDate,
	})
	if err != nil {
		return CosmeticResult{}, err
	}
	profile = updated
	thewFrame, _ := grantDailyVIPStaminaTx(ctx, q, cat, clk, &profile)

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

	frames = append(frames, buildVIPUpdateFrames(cat, clk, profile, addSec, thewFrame)...)
	itemName := itemRow["szName"]
	if itemName == "" {
		itemName = "Thẻ VIP"
	}
	var tipMsg string
	if nType == "54" {
		tipMsg = fmt.Sprintf("Sử dụng %s thành công: +%d điểm VIP (VIP %d).", itemName, addPts, profile.VipLevel)
	} else {
		tipMsg = fmt.Sprintf("Kích hoạt %s thành công! Cấp VIP hiện tại: VIP %d.", itemName, profile.VipLevel)
	}
	frames = append(frames, protocol.EncodeTip(uint32(protocol.MsgCUseItem), tipMsg))

	return CosmeticResult{
		Avatar:     profile.Avatar,
		DecorateID: profile.DecorateID,
		Frames:     frames,
		VIPChanged: true,
	}, nil
}

// BuildVIPStageRewardFrames builds S1306 (and S1308 if all VIP level rewards claimed) for CSTAGE_VIP_DAILY (6) and CSTAGE_VIP_LEVEL (16).
func BuildVIPStageRewardFrames(_ *gamedata.Catalog, p sqlcdb.Profile, today string) [][]byte {
	lvl := int(p.VipLevel)
	// Daily VIP gift (600..611)
	stageDaily := uint32(600)
	bDailyReward := uint32(0)
	dailyReaped := uint32(0)
	if lvl >= 1 {
		idx := lvl - 1
		if idx > 11 {
			idx = 11
		}
		stageDaily = uint32(600 + idx)
		if p.VipDailyGiftDate == today {
			dailyReaped = 1
		} else {
			bDailyReward = 1
		}
	}
	fDaily := protocol.EncodeNotifyStageReward(stageDaily, bDailyReward, dailyReaped, 0, 0, 1, uint32(max(0, p.VipPoints)))

	// VIP Level gift (1600..1611)
	var getFlag uint32
	claimed := make(map[int]bool, len(p.VipClaimedLevelGifts))
	for _, c := range p.VipClaimedLevelGifts {
		if c >= 1 && c <= 12 {
			claimed[int(c)] = true
			getFlag |= 1 << uint(c-1)
		}
	}
	nextLevel := 0
	for l := 1; l <= 12; l++ {
		if !claimed[l] {
			nextLevel = l
			break
		}
	}
	var fLevel []byte
	if nextLevel == 0 {
		fLevel = protocol.EncodeNotifyStageCleared(1611, uint32(max(1, int(p.Level))))
	} else {
		stageLvl := uint32(1600 + nextLevel - 1)
		bLvlReward := uint32(0)
		if lvl >= nextLevel {
			bLvlReward = 1
		}
		fLevel = protocol.EncodeNotifyStageReward(stageLvl, bLvlReward, 0, 0, getFlag, 1, uint32(max(0, lvl)))
	}
	return [][]byte{fDaily, fLevel}
}

// ClaimVIPStageReward handles C74 (RequestReapStageReward) for CSTAGE_VIP_DAILY (600..611) and CSTAGE_VIP_LEVEL (1600..1611).
func ClaimVIPStageReward(
	ctx context.Context,
	pool *pgxpool.Pool,
	gd *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	payload []byte,
	inRestrictedPhase bool,
) [][]byte {
	stageID, _, err := protocol.DecodeStageReapReward(payload)
	if err != nil {
		return [][]byte{protocol.EncodeTip(uint32(protocol.MsgCStageReapReward), "Yêu cầu nhận thưởng không hợp lệ.")}
	}
	if inRestrictedPhase {
		return [][]byte{
			protocol.EncodeNotifyStageReapResult(1, stageID),
			protocol.EncodeTip(uint32(protocol.MsgCStageReapReward), "Hãy về sảnh hoặc phòng chờ để nhận quà VIP."),
		}
	}
	if pool == nil || gd == nil {
		return [][]byte{protocol.EncodeNotifyStageReapResult(1, stageID)}
	}
	if clk == nil {
		clk = clock.NewReal()
	}

	var outFrames [][]byte
	txErr := pgstore.WithTx(ctx, pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(txCtx, profileID)
		if err != nil {
			return err
		}
		if _, err := syncProfileVIPTx(txCtx, q, gd, clk, &profile); err != nil {
			return err
		}
		today := vip.DateKey(clk.Now())
		lvl := int(profile.VipLevel)

		isDaily := stageID >= 600 && stageID <= 611
		isLevel := stageID >= 1600 && stageID <= 1611
		if !isDaily && !isLevel {
			return errors.New("Mốc thưởng chưa được hỗ trợ.")
		}
		if lvl < 1 {
			return errors.New("Bạn cần kích hoạt VIP để nhận quà.")
		}

		var claimedLevel int
		if isDaily {
			expectedStage := uint32(600 + min(11, lvl-1))
			if stageID != expectedStage {
				return errors.New("Gói quà VIP ngày không khớp cấp VIP hiện tại.")
			}
			if profile.VipDailyGiftDate == today {
				return errors.New("Hôm nay bạn đã nhận quà VIP ngày rồi.")
			}
		} else {
			nextLvl := 0
			for l := 1; l <= 12; l++ {
				if !slices.Contains(profile.VipClaimedLevelGifts, int32(l)) {
					nextLvl = l
					break
				}
			}
			if nextLvl == 0 {
				return errors.New("Bạn đã nhận hết quà thăng cấp VIP.")
			}
			if lvl < nextLvl || stageID != uint32(1600+nextLvl-1) {
				return errors.New("Chưa đủ cấp VIP hoặc sai thứ tự nhận quà thăng cấp.")
			}
			claimedLevel = nextLvl
		}

		sr, ok := gd.StageReward(int(stageID))
		if !ok || sr.RewardItemID <= 0 {
			return errors.New("Không tìm thấy cấu hình phần thưởng VIP.")
		}
		shopCat, err := LoadNormalShopCatalog(gd)
		if err != nil {
			return err
		}
		items, err := q.ListInventoryItemsByProfile(txCtx, profileID)
		if err != nil {
			return err
		}
		garage, err := q.ListGarageTanksByProfile(txCtx, profileID)
		if err != nil {
			return err
		}

		cnt := max(1, sr.Count)
		grants := []BoxRewardGrant{{Kind: "item", ID: sr.RewardItemID, Quantity: cnt}}
		sim := cloneSimState(profile, items, garage)
		if err := simulateGrants(&sim, grants, shopCat, gd); err != nil {
			var se *shopError
			if errors.As(err, &se) {
				return errors.New(se.message)
			}
			return err
		}
		opID := fmt.Sprintf("vip-stage-%d-%d", stageID, clk.Now().UnixNano())
		frames, err := commitShopBranch(txCtx, q, gd, clk, profileID, opID, &profile, &items, &garage, plannedBranch{
			outcome: "stage_reward",
			grants:  grants,
		}, shopCat)
		if err != nil {
			return err
		}

		if isDaily {
			if err := q.UpdateProfileVIPDailyGift(txCtx, sqlcdb.UpdateProfileVIPDailyGiftParams{
				ProfileID:        profileID,
				VipDailyGiftDate: today,
			}); err != nil {
				return err
			}
			profile.VipDailyGiftDate = today
		} else {
			nextClaimed := append(append([]int32(nil), profile.VipClaimedLevelGifts...), int32(claimedLevel))
			if err := q.UpdateProfileVIPClaimedLevelGifts(txCtx, sqlcdb.UpdateProfileVIPClaimedLevelGiftsParams{
				ProfileID:            profileID,
				VipClaimedLevelGifts: nextClaimed,
			}); err != nil {
				return err
			}
			profile.VipClaimedLevelGifts = nextClaimed
		}

		receiptBytes, _ := json.Marshal(map[string]any{
			"operation_id": opID,
			"stage":        stageID,
			"reward_item":  sr.RewardItemID,
			"count":        cnt,
		})
		_ = q.InsertShopReceipt(txCtx, sqlcdb.InsertShopReceiptParams{
			ProfileID:   profileID,
			OperationID: opID,
			IntentHash:  "vip_stage_reward",
			ReceiptJson: receiptBytes,
		})

		frames = append(frames, protocol.EncodeSettleAwardFull(protocol.SettleAwardInfo{
			OpType:  3,
			Entries: []protocol.AwardEntry{{TemplateID: uint32(sr.RewardItemID), Count: int32(cnt)}},
			IsShow:  1,
		}))
		frames = append(frames, protocol.EncodeNotifyStageReapResult(0, stageID))
		frames = append(frames, BuildVIPStageRewardFrames(gd, profile, today)...)
		outFrames = frames
		return nil
	})
	if txErr != nil {
		return [][]byte{
			protocol.EncodeNotifyStageReapResult(1, stageID),
			protocol.EncodeTip(uint32(protocol.MsgCStageReapReward), txErr.Error()),
		}
	}
	return outFrames
}

// AddGoldenPoolTx adds delta Silver to profile.GoldenPool (capped at 10000) and returns S85 update frame if increased.
func AddGoldenPoolTx(ctx context.Context, q *sqlcdb.Queries, profile *sqlcdb.Profile, delta int64) ([]byte, error) {
	if profile == nil || q == nil || delta <= 0 {
		return nil, nil
	}
	next := vip.AddGoldenPool(profile.GoldenPool, delta)
	if next == profile.GoldenPool {
		return nil, nil
	}
	updated, err := q.UpdateProfileGoldenPool(ctx, sqlcdb.UpdateProfileGoldenPoolParams{
		ProfileID:  profile.ProfileID,
		GoldenPool: next,
	})
	if err != nil {
		return nil, err
	}
	*profile = updated
	return protocol.EncodeCharAttrUint(protocol.CharAttrGoldenPool, uint32(next)), nil
}

// DrawGoldenPool handles C167 (RequestDrawGoldenPool) -> S1039 + S85 + S1522.
func DrawGoldenPool(
	ctx context.Context,
	pool *pgxpool.Pool,
	gd *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	inRestrictedPhase bool,
) [][]byte {
	if inRestrictedPhase {
		return [][]byte{protocol.EncodeTip(uint32(protocol.MsgCDrawGoldenPool), "Hãy về sảnh hoặc phòng chờ để rút Bể Vàng.")}
	}
	if pool == nil {
		return [][]byte{protocol.EncodeDrawGoldenPoolResult(protocol.DrawGoldenPoolNotVIP, 0)}
	}
	if clk == nil {
		clk = clock.NewReal()
	}

	var outFrames [][]byte
	err := pgstore.WithTx(ctx, pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		prof, err := q.GetProfileForUpdate(txCtx, profileID)
		if err != nil {
			return err
		}
		if _, err := syncProfileVIPTx(txCtx, q, gd, clk, &prof); err != nil {
			return err
		}
		if !vip.IsActive(prof.VipExpiresAt, 0, clk.Now().Unix()) || prof.VipLevel < 1 {
			outFrames = [][]byte{protocol.EncodeDrawGoldenPoolResult(protocol.DrawGoldenPoolNotVIP, 0)}
			return nil
		}
		if prof.GoldenPool <= 0 {
			outFrames = [][]byte{protocol.EncodeDrawGoldenPoolResult(protocol.DrawGoldenPoolNoGolden, 0)}
			return nil
		}
		amt := int64(prof.GoldenPool)
		refID := fmt.Sprintf("vip_golden_pool:%d:%d", profileID, clk.Now().UnixNano())
		if err := ApplyCurrencyDeltaTx(txCtx, q, &prof, CurrencySilver, amt, "vip_golden_pool", refID); err != nil {
			return err
		}
		updated, err := q.UpdateProfileGoldenPool(txCtx, sqlcdb.UpdateProfileGoldenPoolParams{
			ProfileID:  profileID,
			GoldenPool: 0,
		})
		if err != nil {
			return err
		}
		prof = updated
		outFrames = [][]byte{
			protocol.EncodeCurrencyUpdate(CurrenciesOf(prof)),
			protocol.EncodeCharAttrUint(protocol.CharAttrGoldenPool, 0),
			protocol.EncodeDrawGoldenPoolResult(protocol.DrawGoldenPoolOK, uint32(amt)),
		}
		return nil
	})
	if err != nil {
		return [][]byte{protocol.EncodeTip(uint32(protocol.MsgCDrawGoldenPool), err.Error())}
	}
	return outFrames
}
