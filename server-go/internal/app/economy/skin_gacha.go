package economy

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const (
	// SkinResearchTokenItemID is 皮肤抽取卡 (Thẻ Nghiên Cứu Skin).
	SkinResearchTokenItemID = 8000009

	skinCoinTypeCash  uint32 = 1
	skinCoinTypeToken uint32 = 7
)

func isActiveSkinItem(it sqlcdb.InventoryItem, nowSec int64) bool {
	return it.Container == 6 && it.Count > 0 && (it.LifeTime == 0 || int64(it.LifeTime) > nowSec)
}

func hasPermanentSkin(items []sqlcdb.InventoryItem, skinTemplateID int) bool {
	for _, it := range items {
		if it.Container == 6 && int(it.TemplateID) == skinTemplateID && it.Count > 0 && it.LifeTime == 0 {
			return true
		}
	}
	return false
}

// ComputeOwnedSkinsForTank returns active owned skin entries for tankID.
func ComputeOwnedSkinsForTank(cat *gamedata.Catalog, items []sqlcdb.InventoryItem, tankID int, nowSec int64) []combatmath.OwnedSkin {
	if cat == nil || tankID <= 0 {
		return nil
	}
	tidStr := strconv.Itoa(tankID)
	var out []combatmath.OwnedSkin
	for _, it := range items {
		if !isActiveSkinItem(it, nowSec) {
			continue
		}
		row, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{
			"nItemId": strconv.Itoa(int(it.TemplateID)),
		})
		if err != nil {
			continue
		}
		if atoiDef(row["nType"]) != 29 || atoiDef(row["iReuseA"]) != tankID {
			continue
		}
		q := atoiDef(row["iQuality"])
		if q < 2 || q > 5 {
			continue
		}
		out = append(out, combatmath.OwnedSkin{
			TankID:        tidStr,
			Quality:       q,
			Owned:         true,
			ActivityValid: true,
		})
	}
	return out
}

// ComputeSkinFrameType returns 2 (orange), 1 (purple), or 0 (none) for tankID.
func ComputeSkinFrameType(cat *gamedata.Catalog, items []sqlcdb.InventoryItem, tankID int, nowSec int64) int16 {
	owned := ComputeOwnedSkinsForTank(cat, items, tankID, nowSec)
	active := combatmath.ActiveSkinTypes(strconv.Itoa(tankID), owned)
	if _, ok := active[13]; ok {
		return 2
	}
	if _, ok := active[12]; ok {
		return 1
	}
	return 0
}

// RecomputeTankSkinFramesTx updates garage_tanks.skin_frame_type and profiles.skin_frame_type
// for the given tankIDs (or all owned tanks when tankIDs is nil) and returns S1151 update frames.
func RecomputeTankSkinFramesTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	cat *gamedata.Catalog,
	profileID int64,
	tankIDs []int,
	nowSec int64,
) ([][]byte, error) {
	if cat == nil {
		return nil, nil
	}
	profile, err := q.GetProfileForUpdate(ctx, profileID)
	if err != nil {
		return nil, err
	}
	garage, err := q.ListGarageTanksByProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	items, err := q.ListInventoryItemsByProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}

	var filter map[int]bool
	if len(tankIDs) > 0 {
		filter = make(map[int]bool, len(tankIDs))
		for _, tid := range tankIDs {
			filter[tid] = true
		}
	}

	var frames [][]byte
	for _, tk := range garage {
		if filter != nil && !filter[int(tk.TankID)] {
			continue
		}
		wantFrame := ComputeSkinFrameType(cat, items, int(tk.TankID), nowSec)
		selected := profile.SelectedTankUuid == tk.Uuid || (profile.SelectedTankUuid == "" && profile.TankID == tk.TankID)
		if tk.SkinFrameType != wantFrame {
			if err := q.UpdateGarageTankSkinFrame(ctx, sqlcdb.UpdateGarageTankSkinFrameParams{
				ProfileID:     profileID,
				Uuid:          tk.Uuid,
				SkinFrameType: wantFrame,
			}); err != nil {
				return nil, err
			}
			tk.SkinFrameType = wantFrame
			frames = append(frames, protocol.EncodeTankUpdate(dbTankToWire(tk, selected), 0x0a))
		}
		if selected && profile.SkinFrameType != wantFrame {
			if err := q.UpdateProfileSkinFrame(ctx, sqlcdb.UpdateProfileSkinFrameParams{
				ProfileID:     profileID,
				SkinFrameType: wantFrame,
			}); err != nil {
				return nil, err
			}
			profile.SkinFrameType = wantFrame
		}
	}
	return frames, nil
}

// CleanupExpiredSkinsTx removes expired container-6 timed skins, resets any tank wearing
// an expired or blocked skin exterior, and recomputes SkinFrameType for affected tanks.
func CleanupExpiredSkinsTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	cat *gamedata.Catalog,
	profileID int64,
	nowSec int64,
) ([][]byte, error) {
	items, err := q.ListInventoryItemsByProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	var expired []sqlcdb.InventoryItem
	for _, it := range items {
		if it.Container == 6 && it.Count > 0 && it.LifeTime > 0 && int64(it.LifeTime) <= nowSec {
			expired = append(expired, it)
		}
	}
	garage, err := q.ListGarageTanksByProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	hasBlocked := false
	for _, tk := range garage {
		if IsSkinBlocked(int(tk.TankID), int(tk.ExternalID)) {
			hasBlocked = true
			break
		}
	}
	if len(expired) == 0 && !hasBlocked {
		return nil, nil
	}

	expiredExts := make(map[int]map[int32]bool)
	affectedTanks := make(map[int]bool)
	var frames [][]byte

	if len(expired) > 0 {
		delSlots := make([]int16, 0, len(expired))
		delUUIDs := make([]string, 0, len(expired))
		for _, it := range expired {
			if err := q.DeleteInventoryItem(ctx, sqlcdb.DeleteInventoryItemParams{
				ProfileID: profileID,
				Container: 6,
				Uuid:      it.Uuid,
			}); err != nil {
				return nil, err
			}
			delSlots = append(delSlots, it.SlotNo)
			delUUIDs = append(delUUIDs, it.Uuid)
			if cat != nil {
				if _, tid, ext, ok := resolveSkinItemTemplate(cat, int(it.TemplateID)); ok {
					affectedTanks[tid] = true
					if expiredExts[tid] == nil {
						expiredExts[tid] = make(map[int32]bool)
					}
					expiredExts[tid][int32(ext)] = true
				}
			}
		}
		frames = append(frames, protocol.EncodeInventoryDelete(6, delSlots, delUUIDs))
	}

	// Check which active skins remain for each affected tank so we don't unequip an active duplicate.
	activeExts := make(map[int]map[int32]bool)
	if cat != nil && len(expired) > 0 {
		for _, it := range items {
			if !isActiveSkinItem(it, nowSec) {
				continue
			}
			if _, tid, ext, ok := resolveSkinItemTemplate(cat, int(it.TemplateID)); ok {
				if activeExts[tid] == nil {
					activeExts[tid] = make(map[int32]bool)
				}
				activeExts[tid][int32(ext)] = true
			}
		}
	}

	profile, err := q.GetProfileForUpdate(ctx, profileID)
	if err != nil {
		return nil, err
	}
	for _, tk := range garage {
		tid := int(tk.TankID)
		expiredEquipped := expiredExts[tid][tk.ExternalID] && !activeExts[tid][tk.ExternalID]
		blockedEquipped := IsSkinBlocked(tid, int(tk.ExternalID))
		if !expiredEquipped && !blockedEquipped {
			continue
		}
		tk.ExternalID = 0
		if err := q.UpdateGarageTankProgression(ctx, sqlcdb.UpdateGarageTankProgressionParams{
			ProfileID:       profileID,
			Uuid:            tk.Uuid,
			Level:           tk.Level,
			NExp:            tk.NExp,
			StthLevel:       tk.StthLevel,
			StthCount:       tk.StthCount,
			ExternalID:      0,
			HaloID:          tk.HaloID,
			CrystalSchemeID: tk.CrystalSchemeID,
		}); err != nil {
			return nil, err
		}
		selected := profile.SelectedTankUuid == tk.Uuid || (profile.SelectedTankUuid == "" && profile.TankID == tk.TankID)
		if selected {
			if err := q.UpdateProfileSelectedTankProgression(ctx, sqlcdb.UpdateProfileSelectedTankProgressionParams{
				ProfileID:        profileID,
				SelectedTankUuid: tk.Uuid,
				TankLevel:        tk.Level,
				TankStrength:     tk.StthLevel,
				TankExt:          0,
				HaloID:           tk.HaloID,
			}); err != nil {
				return nil, err
			}
		}
		frames = append(frames, protocol.EncodeTankUpdate(dbTankToWire(tk, selected), 0x0a))
	}

	var tankIDList []int
	for tid := range affectedTanks {
		tankIDList = append(tankIDList, tid)
	}
	if len(tankIDList) > 0 {
		frameUpdates, err := RecomputeTankSkinFramesTx(ctx, q, cat, profileID, tankIDList, nowSec)
		if err != nil {
			return nil, err
		}
		frames = append(frames, frameUpdates...)
	}
	return frames, nil
}

// CleanupExpiredSkins runs CleanupExpiredSkinsTx inside a transaction.
func CleanupExpiredSkins(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	profileID int64,
	nowSec int64,
) ([][]byte, error) {
	if pool == nil || profileID <= 0 {
		return nil, nil
	}
	var frames [][]byte
	err := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		var err error
		frames, err = CleanupExpiredSkinsTx(ctx, q, cat, profileID, nowSec)
		return err
	})
	return frames, err
}

// CleanupExpiredSkinsTxForTest recomputes skin frames inside a transaction (for tests).
func CleanupExpiredSkinsTxForTest(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	profileID int64,
	nowSec int64,
) error {
	return pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		_, err := RecomputeTankSkinFramesTx(ctx, q, cat, profileID, nil, nowSec)
		return err
	})
}

// BuildSkinBattleBonuses computes SkinBonuses for profileID's tankID from active container-6 skins.
func BuildSkinBattleBonuses(
	ctx context.Context,
	q *sqlcdb.Queries,
	cat *gamedata.Catalog,
	profileID int64,
	tankID int,
	nowSec int64,
) (combatmath.SkinBonuses, error) {
	if q == nil || cat == nil || profileID <= 0 || tankID <= 0 {
		return combatmath.SkinBonuses{}, nil
	}
	items, err := q.ListInventoryItemsByProfile(ctx, profileID)
	if err != nil {
		return combatmath.SkinBonuses{}, err
	}
	owned := ComputeOwnedSkinsForTank(cat, items, tankID, nowSec)
	active := combatmath.ActiveSkinTypes(strconv.Itoa(tankID), owned)
	if len(active) == 0 {
		return combatmath.SkinBonuses{}, nil
	}
	xmlRows := cat.SkinQualityAttrRows(tankID)
	if len(xmlRows) == 0 {
		return combatmath.SkinBonuses{}, nil
	}
	rows := make([]combatmath.SkinBonusRow, 0, len(xmlRows))
	for _, r := range xmlRows {
		kind := "stat_modifier"
		buffID := 0
		amt := pycompat.DecimalFromInt(0)
		if r.SkinAttrType == 2 {
			kind = "born_buff_reference"
			buffID = atoiDef(r.Value)
		} else {
			dec, err := pycompat.ParseDecimal(r.Value)
			if err != nil {
				continue
			}
			amt = dec
		}
		rows = append(rows, combatmath.SkinBonusRow{
			Row1Based:   r.Row1Based,
			TankID:      strconv.Itoa(r.TankID),
			ActiveType:  r.ActiveType,
			Kind:        kind,
			BuffID:      buffID,
			ValueType:   r.ValueType,
			AttributeID: r.AttrType,
			Amount:      amt,
		})
	}
	return combatmath.NewCalculator(nil).ComputeSkinBonuses(strconv.Itoa(tankID), active, rows)
}

// BuildSkinChipLoginFrame encodes S1163 NotifyTankSkinChipInfo for login sync.
func BuildSkinChipLoginFrame(ctx context.Context, q *sqlcdb.Queries, profileID int64) ([]byte, error) {
	rows, err := q.ListSkinChipsByProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	chips := make([]protocol.TankSkinChipInfo, 0, len(rows))
	for _, r := range rows {
		if r.Schedule > 0 {
			chips = append(chips, protocol.TankSkinChipInfo{
				SkinID:   uint32(r.SkinItemID),
				Schedule: uint32(r.Schedule),
			})
		}
	}
	return protocol.EncodeTankSkinChipInfo(chips), nil
}

// BuyTankSkinChip handles C212 RequestBuyTankSkinChip (single or 10x skin research).
func BuyTankSkinChip(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	payload []byte,
	inBattle bool,
	rngIntN func(n int) int,
) TankOpResult {
	if clk == nil {
		clk = clock.NewReal()
	}
	if rngIntN == nil {
		rngIntN = func(n int) int {
			v, _ := rand.Int(rand.Reader, big.NewInt(int64(n)))
			return int(v.Int64())
		}
	}
	r := protocol.NewReader(payload)
	batch, err := r.ReadU8()
	if err != nil {
		return TankOpResult{Frames: [][]byte{protocol.EncodeSkinChipResult(protocol.BuySkinChipErr, 0, 0)}, ErrorMsg: "invalid payload"}
	}
	skinID, err := r.ReadU32()
	if err != nil {
		return TankOpResult{Frames: [][]byte{protocol.EncodeSkinChipResult(protocol.BuySkinChipErr, 0, 0)}, ErrorMsg: "invalid payload"}
	}
	coinType, err := r.ReadU32()
	if err != nil || protocol.CheckTrailingZeroPadding(payload, 9) != nil {
		return TankOpResult{Frames: [][]byte{protocol.EncodeSkinChipResult(protocol.BuySkinChipErr, skinID, 0)}, ErrorMsg: "invalid payload"}
	}
	if inBattle {
		return TankOpResult{
			Frames: [][]byte{
				protocol.EncodeSkinChipResult(protocol.BuySkinChipErr, skinID, 0),
				protocol.EncodeTip(uint32(protocol.MsgCBuyTankSkinChip), "Hãy về sảnh để nghiên cứu skin"),
			},
			ErrorMsg: "in battle",
		}
	}
	if cat == nil {
		return TankOpResult{Frames: [][]byte{protocol.EncodeSkinChipResult(protocol.BuySkinChipErr, skinID, 0)}, ErrorMsg: "catalog unavailable"}
	}
	tmpl, ok := cat.SkinChipTemplate(int(skinID))
	if !ok || tmpl.Schedule <= 0 {
		return TankOpResult{Frames: [][]byte{protocol.EncodeSkinChipResult(protocol.BuySkinChipNotOpen, skinID, 0)}, ErrorMsg: "skin chip not open"}
	}
	tplType, tplTankID, ext, ok := resolveSkinItemTemplate(cat, int(skinID))
	if !ok || tplType != 29 || !skinEffectSupported(cat, int(skinID), tplTankID, ext) {
		return TankOpResult{Frames: [][]byte{protocol.EncodeSkinChipResult(protocol.BuySkinChipNotOpen, skinID, 0)}, ErrorMsg: "skin not supported"}
	}

	var res TankOpResult
	txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		curSchedule := 0
		if row, cErr := q.GetSkinChipForUpdate(ctx, sqlcdb.GetSkinChipForUpdateParams{
			ProfileID:  profileID,
			SkinItemID: int32(skinID),
		}); cErr == nil {
			curSchedule = int(row.Schedule)
		} else if !errors.Is(cErr, pgx.ErrNoRows) {
			return cErr
		}

		if hasPermanentSkin(items, int(skinID)) {
			res = TankOpResult{
				Frames:   [][]byte{protocol.EncodeSkinChipResult(protocol.BuySkinChipOwned, skinID, uint32(curSchedule))},
				ErrorMsg: "owned skin",
			}
			return nil
		}

		before := make([]sqlcdb.InventoryItem, len(items))
		copy(before, items)

		var frames [][]byte
		switch coinType {
		case skinCoinTypeCash:
			cost := int64(tmpl.CashCost)
			if batch != 0 {
				cost = int64(tmpl.BatchCashCost)
			}
			if cost <= 0 {
				res = TankOpResult{Frames: [][]byte{protocol.EncodeSkinChipResult(protocol.BuySkinChipErr, skinID, uint32(curSchedule))}, ErrorMsg: "invalid cost"}
				return nil
			}
			refID := fmt.Sprintf("skin_chip:%d:%d:%d:%s", profileID, skinID, clk.Now().UnixNano(), newHex8())
			if err := ApplyCurrencyDeltaTx(ctx, q, &profile, "gold", -cost, "skin_chip_buy", refID); err != nil {
				if errors.Is(err, ErrInsufficientFunds) {
					res = TankOpResult{Frames: [][]byte{protocol.EncodeSkinChipResult(protocol.BuySkinChipLackCoin, skinID, uint32(curSchedule))}, ErrorMsg: "insufficient cash"}
					return nil
				}
				return err
			}
			frames = append(frames, protocol.EncodeCurrencyUpdate(CurrenciesOf(profile)))

		case skinCoinTypeToken:
			cost := tmpl.TokenCost
			if batch != 0 {
				cost = tmpl.BatchTokenCost
			}
			if cost <= 0 {
				res = TankOpResult{Frames: [][]byte{protocol.EncodeSkinChipResult(protocol.BuySkinChipErr, skinID, uint32(curSchedule))}, ErrorMsg: "invalid token cost"}
				return nil
			}
			if err := consumeFromBag(items, 3, SkinResearchTokenItemID, cost); err != nil {
				res = TankOpResult{Frames: [][]byte{protocol.EncodeSkinChipResult(protocol.BuySkinChipLackCoin, skinID, uint32(curSchedule))}, ErrorMsg: "insufficient token"}
				return nil
			}
			if err := persistCrystalBagChanges(ctx, q, profileID, before, items); err != nil {
				return err
			}
			items = pruneZeroItems(items)
			frames = append(frames, bagDeltaFrames(before, items, []uint32{3})...)

		default:
			res = TankOpResult{Frames: [][]byte{protocol.EncodeSkinChipResult(protocol.BuySkinChipCoinTypeErr, skinID, uint32(curSchedule))}, ErrorMsg: "invalid coin type"}
			return nil
		}

		rolls := 1
		if batch != 0 {
			rolls = 10
		}
		newSchedule := curSchedule
		for i := 0; i < rolls; i++ {
			if newSchedule >= tmpl.Schedule {
				break
			}
			roll := rngIntN(10000)
			switch {
			case roll < tmpl.Rate2:
				newSchedule = tmpl.Schedule
			case roll < tmpl.Rate2+tmpl.Rate3:
				newSchedule += 3
			case roll < tmpl.Rate2+tmpl.Rate3+tmpl.Rate4:
				newSchedule += 2
			default:
				newSchedule++
			}
			if newSchedule >= tmpl.Schedule {
				newSchedule = tmpl.Schedule
				break
			}
		}

		if err := q.UpsertSkinChip(ctx, sqlcdb.UpsertSkinChipParams{
			ProfileID:  profileID,
			SkinItemID: int32(skinID),
			Schedule:   int32(newSchedule),
		}); err != nil {
			return err
		}

		frames = append(frames, protocol.EncodeSkinChipResult(protocol.BuySkinChipOK, skinID, uint32(newSchedule)))
		res = TankOpResult{Frames: frames}
		return nil
	})
	if txErr != nil {
		return TankOpResult{
			Frames:   [][]byte{protocol.EncodeSkinChipResult(protocol.BuySkinChipErr, skinID, 0)},
			ErrorMsg: txErr.Error(),
		}
	}
	return res
}

// GetTankSkin handles C213 RequestGetTankSkin when schedule reaches nSchedule (150).
func GetTankSkin(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	payload []byte,
	inBattle bool,
) TankOpResult {
	if clk == nil {
		clk = clock.NewReal()
	}
	r := protocol.NewReader(payload)
	skinID, err := r.ReadU32()
	if err != nil || protocol.CheckTrailingZeroPadding(payload, 4) != nil {
		return TankOpResult{Frames: [][]byte{protocol.EncodeGetTankSkinResult(protocol.GetTankSkinErr, 0)}, ErrorMsg: "invalid payload"}
	}
	if inBattle {
		return TankOpResult{Frames: [][]byte{protocol.EncodeGetTankSkinResult(protocol.GetTankSkinErr, skinID)}, ErrorMsg: "in battle"}
	}
	if cat == nil {
		return TankOpResult{Frames: [][]byte{protocol.EncodeGetTankSkinResult(protocol.GetTankSkinErr, skinID)}, ErrorMsg: "catalog unavailable"}
	}
	tmpl, ok := cat.SkinChipTemplate(int(skinID))
	if !ok || tmpl.Schedule <= 0 {
		return TankOpResult{Frames: [][]byte{protocol.EncodeGetTankSkinResult(protocol.GetTankSkinErr, skinID)}, ErrorMsg: "skin chip not open"}
	}
	tplType, tplTankID, ext, ok := resolveSkinItemTemplate(cat, int(skinID))
	if !ok || tplType != 29 {
		return TankOpResult{Frames: [][]byte{protocol.EncodeGetTankSkinResult(protocol.GetTankSkinErr, skinID)}, ErrorMsg: "invalid skin item"}
	}

	nowSec := clk.Now().Unix()
	var res TankOpResult
	txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		if _, err := q.GetProfileForUpdate(ctx, profileID); err != nil {
			return err
		}
		chip, err := q.GetSkinChipForUpdate(ctx, sqlcdb.GetSkinChipForUpdateParams{
			ProfileID:  profileID,
			SkinItemID: int32(skinID),
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				res = TankOpResult{Frames: [][]byte{protocol.EncodeGetTankSkinResult(protocol.GetTankSkinNotComplete, skinID)}, ErrorMsg: "not complete"}
				return nil
			}
			return err
		}
		if int(chip.Schedule) < tmpl.Schedule {
			res = TankOpResult{Frames: [][]byte{protocol.EncodeGetTankSkinResult(protocol.GetTankSkinNotComplete, skinID)}, ErrorMsg: "not complete"}
			return nil
		}

		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		before := make([]sqlcdb.InventoryItem, len(items))
		copy(before, items)

		var frames [][]byte
		if hasPermanentSkin(items, int(skinID)) {
			// Duplicate permanent skin -> convert to repeat item from TankSkinAttrTemplate_table.xml.
			repeatID := 3000151
			repeatCnt := 25
			if attr, ok := cat.SkinAttrTemplate(ext); ok && attr.RepeatItemID > 0 && attr.RepeatItemCount > 0 {
				repeatID = attr.RepeatItemID
				repeatCnt = attr.RepeatItemCount
			}
			if err := addCrystalOrPiece(cat, &items, profileID, repeatID, repeatCnt, int32(nowSec)); err != nil {
				return err
			}
			if err := persistCrystalBagChanges(ctx, q, profileID, before, items); err != nil {
				return err
			}
			items = pruneZeroItems(items)
			cont := uint32(3)
			if row, rErr := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(repeatID)}); rErr == nil {
				if c := atoiDef(row["nContType"]); c > 0 {
					cont = uint32(c)
				}
			}
			frames = append(frames, bagDeltaFrames(before, items, []uint32{cont})...)
			frames = append(frames, protocol.EncodeRepeatGiveTankSkin(uint32(repeatID)))
		} else {
			// Remove any timed copy of the same skin before granting permanent copy.
			for i := range items {
				if items[i].Container == 6 && int(items[i].TemplateID) == int(skinID) && items[i].Count > 0 {
					items[i].Count = 0
				}
			}
			if err := addCrystalOrPiece(cat, &items, profileID, int(skinID), 1, int32(nowSec)); err != nil {
				return err
			}
			if err := persistCrystalBagChanges(ctx, q, profileID, before, items); err != nil {
				return err
			}
			items = pruneZeroItems(items)
			frames = append(frames, bagDeltaFrames(before, items, []uint32{6})...)
			frameUpdates, err := RecomputeTankSkinFramesTx(ctx, q, cat, profileID, []int{tplTankID}, nowSec)
			if err != nil {
				return err
			}
			frames = append(frames, frameUpdates...)
		}

		if err := q.DeleteSkinChip(ctx, sqlcdb.DeleteSkinChipParams{
			ProfileID:  profileID,
			SkinItemID: int32(skinID),
		}); err != nil {
			return err
		}

		frames = append(frames, protocol.EncodeGetTankSkinResult(protocol.GetTankSkinOK, skinID))
		if chipFrame, err := BuildSkinChipLoginFrame(ctx, q, profileID); err == nil && len(chipFrame) > 0 {
			frames = append(frames, chipFrame)
		}
		sort.SliceStable(frames, func(i, j int) bool { return false })
		res = TankOpResult{Frames: frames}
		return nil
	})
	if txErr != nil {
		return TankOpResult{
			Frames:   [][]byte{protocol.EncodeGetTankSkinResult(protocol.GetTankSkinErr, skinID)},
			ErrorMsg: txErr.Error(),
		}
	}
	return res
}
