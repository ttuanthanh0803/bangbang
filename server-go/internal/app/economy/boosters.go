package economy

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"sort"
	"strconv"

	"github.com/cockroachdb/apd/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const (
	starterBoosterTemplate = 4440004
	starterChipTemplate    = 3700002
	transferMaterialID     = 4000001
)

// BoosterAttrs holds HelperTool integer attributes + combat score matching boosters.attributes().
type BoosterAttrs struct {
	HP          int
	Attack      int
	Armor       int
	Penetration int
	Score       int
}

// ComputeBoosterAttributes mirrors server/app/economy/boosters.py::attributes using apd.Decimal.
func ComputeBoosterAttributes(cat *gamedata.Catalog, item sqlcdb.InventoryItem) (BoosterAttrs, error) {
	if cat == nil {
		return BoosterAttrs{}, errors.New("catalog unavailable")
	}
	itRow, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{
		"nItemId": strconv.Itoa(int(item.TemplateID)),
	})
	if err != nil || atoiDef(itRow["nType"]) != 36 {
		return BoosterAttrs{}, errors.New("trợ thủ không có cấu hình hợp lệ")
	}
	petRow, err := cat.TableRow("BoosterTemplate_table.xml", map[string]string{
		"nId": strconv.Itoa(atoiDef(itRow["iReuseA"])),
	})
	if err != nil {
		return BoosterAttrs{}, errors.New("trợ thủ không có cấu hình hợp lệ")
	}

	costs := make(map[[2]int]int64)
	if ct, ok := cat.Table("ConsumeLevelTemplate_table.xml"); ok {
		for _, r := range ct.Rows() {
			k := [2]int{atoiDef(r["nType"]), atoiDef(r["nLevel"])}
			costs[k] = int64(atoiDef(r["iCostMax"]))
		}
	}

	dc := pycompat.NewDecimalContext()
	progress := func(kind, level, consumed int) *apd.Decimal {
		maxCost := costs[[2]int{kind, level + 1}]
		if maxCost <= 0 {
			return pycompat.DecimalFromInt(int64(level))
		}
		var q, scaled apd.Decimal
		_ = dc.Quo(&q, apd.New(int64(consumed), 0), apd.New(maxCost, 0))
		_ = dc.Mul(&scaled, &q, apd.New(100, 0))
		fracInt, _ := decFloorInt(&scaled)
		var out apd.Decimal
		_ = dc.Add(&out, apd.New(int64(level), 0), apd.New(int64(fracInt), -2))
		return &out
	}

	rank := progress(2, int(item.Rank), int(item.RankCost))
	up := progress(1, int(item.UpLevel), int(item.UpCost))
	var lvlFactor, lvlMul apd.Decimal
	_ = dc.Mul(&lvlMul, apd.New(int64(item.Level), 0), apd.New(5, -2))
	_ = dc.Add(&lvlFactor, apd.New(1, 0), &lvlMul)

	var rankSq, rankTerm1, rankTerm2, rankBonus apd.Decimal
	_ = dc.Mul(&rankSq, rank, rank)
	_ = dc.Quo(&rankTerm1, &rankSq, apd.New(120, 0))
	_ = dc.Quo(&rankTerm2, rank, apd.New(12, 0))
	_ = dc.Add(&rankBonus, &rankTerm1, &rankTerm2)

	calcStat := func(attrCode int, field string) int {
		baseVal := int64(atoiDef(petRow[field]))
		var base, extra apd.Decimal
		_ = dc.Mul(&base, apd.New(baseVal, 0), &lvlFactor)
		for _, suf := range [2]string{"A", "B"} {
			if attrCode == atoiDef(petRow["nType"+suf]) {
				var p1, p2, p3, p4 apd.Decimal
				_ = dc.Mul(&p1, up, apd.New(int64(atoiDef(petRow["iAdd"+suf])), 0))
				_ = dc.Add(&p2, &p1, apd.New(int64(atoiDef(petRow["iValue"+suf])), 0))
				_ = dc.Mul(&p3, &base, &p2)
				_ = dc.Quo(&p4, &p3, apd.New(10_000_000, 0))
				extra = p4
				break
			}
		}
		var rb, s1, total apd.Decimal
		_ = dc.Mul(&rb, &base, &rankBonus)
		_ = dc.Add(&s1, &base, &extra)
		_ = dc.Add(&total, &s1, &rb)
		v, _ := decFloorInt(&total)
		return v
	}

	hp := calcStat(4, "iHp")
	atk := calcStat(1, "iAttack")
	arm := calcStat(3, "iArmor")
	pen := calcStat(2, "iCtsis")

	// Score = int(1000 * lvlFactor * (1 + nAptitude * 4 / 50) * (1.025 + rankBonus + 0.0125 * up))
	apt := apd.New(int64(atoiDef(petRow["nAptitude"])), 0)
	var aptRatio, aptFactor, upTerm, scoreFactor, tmp1, tmp2, scoreDec apd.Decimal
	_ = dc.Mul(&tmp1, apt, apd.New(4, 0))
	_ = dc.Quo(&aptRatio, &tmp1, apd.New(50, 0))
	_ = dc.Add(&aptFactor, apd.New(1, 0), &aptRatio)
	_ = dc.Mul(&upTerm, up, apd.New(125, -4))
	_ = dc.Add(&tmp2, apd.New(1025, -3), &rankBonus)
	_ = dc.Add(&scoreFactor, &tmp2, &upTerm)
	_ = dc.Mul(&tmp1, apd.New(1000, 0), &lvlFactor)
	_ = dc.Mul(&tmp2, &tmp1, &aptFactor)
	_ = dc.Mul(&scoreDec, &tmp2, &scoreFactor)
	score, _ := decFloorInt(&scoreDec)

	return BoosterAttrs{
		HP:          hp,
		Attack:      atk,
		Armor:       arm,
		Penetration: pen,
		Score:       score,
	}, nil
}

func decFloorInt(d *apd.Decimal) (int, error) {
	var trunc apd.Decimal
	_, err := apd.BaseContext.RoundToIntegralValue(&trunc, d)
	if err != nil {
		// Fallback to string split on "."
		return atoiDef(truncBeforeDot(d.String())), nil
	}
	_ = trunc
	return atoiDef(truncBeforeDot(d.String())), nil
}

func truncBeforeDot(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			return s[:i]
		}
	}
	return s
}

// BoosterLoginFrames returns S1100(container=5) + S1056(activeUUID) for login/ready.
func BoosterLoginFrames(ctx context.Context, q *sqlcdb.Queries, profileID int64) ([][]byte, error) {
	bp, err := q.GetBoosterProfile(ctx, profileID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	items, err := q.ListInventoryItemsByProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	var wire []protocol.InventoryItem
	for _, it := range items {
		if it.Container == 5 {
			wire = append(wire, dbItemToWire(it))
		}
	}
	return [][]byte{
		protocol.EncodeFrame(protocol.MsgSInventoryList, protocol.EncodeInventoryList(5, wire, 1)),
		protocol.EncodeBoosterActive(bp.ActiveUuid),
	}, nil
}

// ApplyBoosterOp executes C156/C157/C158/C159/C166 atomically on Postgres.
func ApplyBoosterOp(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	msgID uint16,
	payload []byte,
	inRestrictedPhase bool,
	rngIntN func(n int) int,
) TankOpResult {
	if inRestrictedPhase {
		return cosmeticTipTank(msgID, "hãy về sảnh để đổi hoặc nuôi trợ thủ")
	}
	if cat == nil {
		return cosmeticTipTank(msgID, "catalog unavailable")
	}
	if rngIntN == nil {
		rngIntN = func(n int) int {
			v, _ := rand.Int(rand.Reader, big.NewInt(int64(n)))
			return int(v.Int64())
		}
	}

	var res TankOpResult
	txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		bp, err := q.GetBoosterProfile(ctx, profileID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if errors.Is(err, pgx.ErrNoRows) {
			bp = sqlcdb.BoosterProfile{ProfileID: profileID}
		}

		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		before := append([]sqlcdb.InventoryItem(nil), items...)
		var frames [][]byte

		switch msgID {
		case protocol.MsgCBoosterEquip:
			r := protocol.NewReader(payload)
			ident, c1, err := protocol.DecodePStringChecked(r, 200)
			if err != nil || protocol.CheckTrailingZeroPadding(payload, c1) != nil {
				return errors.New("yêu cầu trợ thủ không hợp lệ")
			}
			if _, _, err := findPetByUUID(cat, items, ident); err != nil {
				return err
			}
			if bp.ActiveUuid == ident {
				bp.ActiveUuid = ""
			} else {
				bp.ActiveUuid = ident
			}
			frames = append(frames, protocol.EncodeBoosterActive(bp.ActiveUuid))

		case protocol.MsgCBoosterFeed:
			if len(payload) < 6 {
				return errors.New("yêu cầu trợ thủ không hợp lệ")
			}
			r := protocol.NewReader(payload)
			slot, _ := r.ReadI16()
			expSlot, _ := r.ReadI32()
			if err := protocol.CheckTrailingZeroPadding(payload, 6); err != nil {
				return errors.New("yêu cầu trợ thủ không hợp lệ")
			}
			pet, petRow, err := findPetBySlot(cat, items, slot)
			if err != nil {
				return err
			}
			capLvl := int16(atoiDef(petRow["iLevelLimit"]))
			oldLvl := pet.Level
			if oldLvl >= capLvl {
				return errors.New("trợ thủ đã đạt cấp tối đa; không tiêu chip")
			}
			chip := findSlotInContainer(items, 3, int16(expSlot))
			if chip == nil || chip.Count <= 0 {
				return errors.New("hãy chọn chip EXP hợp lệ trong túi nguyên liệu")
			}
			chipRow, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{
				"nItemId": strconv.Itoa(int(chip.TemplateID)),
			})
			expGain := int32(atoiDef(chipRow["iReuseA"]))
			if err != nil || atoiDef(chipRow["nType"]) != 37 || expGain <= 0 {
				return errors.New("hãy chọn chip EXP hợp lệ trong túi nguyên liệu")
			}

			lvlNeeds := make(map[int16]int32)
			if bt, ok := cat.Table("BoosterLevelTemplate_table.xml"); ok {
				for _, row := range bt.Rows() {
					lvlNeeds[int16(atoiDef(row["nLevel"]))] = int32(atoiDef(row["iExp"]))
				}
			}

			for chip.Count > 0 && pet.Level < capLvl {
				pet.Exp += expGain
				chip.Count--
				for pet.Level < capLvl {
					need := lvlNeeds[pet.Level]
					if need <= 0 {
						return errors.New("thiếu cấu hình EXP; chưa tiêu chip")
					}
					if pet.Exp < need {
						break
					}
					pet.Exp -= need
					pet.Level++
				}
			}
			if pet.Level >= capLvl {
				pet.Exp = 0
			}
			if err := persistItemMutation(ctx, q, profileID, pet); err != nil {
				return err
			}
			if err := persistItemMutation(ctx, q, profileID, chip); err != nil {
				return err
			}
			items = pruneZeroItems(items)
			frames = append(frames, bagDeltaFrames(before, items, []uint32{3, 5})...)
			frames = append(frames, protocol.EncodeBoosterResult(31, true, pet.Uuid, int32(oldLvl), int32(pet.Level)))

		case protocol.MsgCBoosterStrengthen, protocol.MsgCBoosterRankUp:
			r := protocol.NewReader(payload)
			slot, err := r.ReadI16()
			if err != nil {
				return errors.New("yêu cầu nâng trợ thủ không hợp lệ")
			}
			consumed := 2
			var rateSlots []int16
			if msgID == protocol.MsgCBoosterRankUp {
				cnt, err := r.ReadU16()
				if err != nil || cnt > 3 {
					return errors.New("chỉ được dùng tối đa ba vật liệu tăng tỷ lệ")
				}
				consumed += 2
				for i := 0; i < int(cnt); i++ {
					rs, err := r.ReadI16()
					if err != nil {
						return errors.New("yêu cầu nâng trợ thủ không hợp lệ")
					}
					rateSlots = append(rateSlots, rs)
					consumed += 2
				}
			}
			if err := protocol.CheckTrailingZeroPadding(payload, consumed); err != nil {
				return errors.New("yêu cầu nâng trợ thủ không hợp lệ")
			}

			pet, petRow, err := findPetBySlot(cat, items, slot)
			if err != nil {
				return err
			}
			kind := 1
			curVal := int(pet.UpLevel)
			curCost := int(pet.UpCost)
			limitVal := atoiDef(petRow["iUpLevelLimit"])
			if msgID == protocol.MsgCBoosterRankUp {
				kind = 2
				curVal = int(pet.Rank)
				curCost = int(pet.RankCost)
				limitVal = atoiDef(petRow["iRankLimit"])
			}
			if curVal >= limitVal {
				return errors.New("trợ thủ đã đạt giới hạn nâng; không tiêu nguyên liệu")
			}
			upRow, err := cat.TableRow("ConsumeLevelTemplate_table.xml", map[string]string{
				"nType":  strconv.Itoa(kind),
				"nLevel": strconv.Itoa(curVal + 1),
			})
			if err != nil {
				return errors.New("thiếu cấu hình nâng trợ thủ; chưa tiêu nguyên liệu")
			}
			coinCost := int64(atoiDef(upRow["iCoin"]))
			baseItemID := atoiDef(upRow["nItemId"])
			baseAmount := atoiDef(upRow["iItemCount"])
			rate := atoiDef(upRow["iRate"])
			gain := atoiDef(upRow["iCost"])
			maxCost := atoiDef(upRow["iCostMax"])

			if coinCost < 0 || baseAmount <= 0 || gain <= 0 || maxCost <= 0 || rate < 0 || rate > 10_000_000 {
				return errors.New("cấu hình nâng trợ thủ không hợp lệ")
			}
			if coinCost > 0 {
				refID := fmt.Sprintf("booster_upgrade:%d:%s:%d:%d:%d:%s", profileID, pet.Uuid, kind, curVal, curCost, newHex8())
				if err := ApplyCurrencyDeltaTx(ctx, q, &profile, CurrencySilver, -coinCost, "booster_upgrade", refID); err != nil {
					if errors.Is(err, ErrInsufficientFunds) {
						return errors.New("không đủ bạc để nâng trợ thủ")
					}
					return err
				}
			}

			extraRate, err := computeBoosterExtraRate(cat, items, rateSlots, int(pet.Rank))
			if err != nil {
				return err
			}
			if err := consumeFromBag(items, 3, baseItemID, baseAmount); err != nil {
				return errors.New("không đủ nguyên liệu trợ thủ")
			}
			for _, rs := range rateSlots {
				it := findSlotInContainer(items, 3, rs)
				if it == nil || it.Count <= 0 {
					return errors.New("vật liệu tăng tỷ lệ không hợp lệ hoặc không đủ số lượng")
				}
				it.Count--
			}

			totalRate := rate + extraRate
			if totalRate > 10_000_000 {
				totalRate = 10_000_000
			}
			success := rngIntN(10_000_000) < totalRate
			oldVal := curVal
			if success || curCost+gain >= maxCost {
				curVal++
				curCost = 0
			} else {
				curCost += gain
			}
			if kind == 1 {
				pet.UpLevel = uint8Val(curVal)
				pet.UpCost = int32(curCost)
			} else {
				pet.Rank = uint8Val(curVal)
				pet.RankCost = int32(curCost)
			}
			for i := range items {
				if items[i].Container == 3 || items[i].Uuid == pet.Uuid {
					if err := persistItemMutation(ctx, q, profileID, &items[i]); err != nil {
						return err
					}
				}
			}
			items = pruneZeroItems(items)
			frames = append(frames, protocol.EncodeCurrencyUpdate(CurrenciesOf(profile)))
			frames = append(frames, bagDeltaFrames(before, items, []uint32{3, 5})...)
			frames = append(frames, protocol.EncodeBoosterResult(uint32(31+kind), curVal != oldVal, pet.Uuid, int32(oldVal), int32(curVal)))

		case protocol.MsgCBoosterTransfer:
			r := protocol.NewReader(payload)
			leftSlot, err1 := r.ReadI16()
			rightSlot, err2 := r.ReadI16()
			if err1 != nil || err2 != nil || protocol.CheckTrailingZeroPadding(payload, 4) != nil {
				return errors.New("yêu cầu chuyển tiến trình trợ thủ không hợp lệ")
			}
			left, leftRow, err := findPetBySlot(cat, items, leftSlot)
			if err != nil {
				return err
			}
			right, rightRow, err := findPetBySlot(cat, items, rightSlot)
			if err != nil {
				return err
			}
			if left.Uuid == right.Uuid {
				return errors.New("hãy chọn hai trợ thủ khác nhau")
			}
			checkCap := func(src *sqlcdb.InventoryItem, tgt gamedata.Row) error {
				if int(src.Level) > atoiDef(tgt["iLevelLimit"]) || (int(src.Level) == atoiDef(tgt["iLevelLimit"]) && src.Exp > 0) ||
					int(src.UpLevel) > atoiDef(tgt["iUpLevelLimit"]) || (int(src.UpLevel) == atoiDef(tgt["iUpLevelLimit"]) && src.UpCost > 0) ||
					int(src.Rank) > atoiDef(tgt["iRankLimit"]) || (int(src.Rank) == atoiDef(tgt["iRankLimit"]) && src.RankCost > 0) {
					return errors.New("tiến trình chuyển vượt giới hạn trợ thủ nhận; không tiêu nguyên liệu")
				}
				return nil
			}
			if err := checkCap(left, rightRow); err != nil {
				return err
			}
			if err := checkCap(right, leftRow); err != nil {
				return err
			}
			apt := max(atoiDef(leftRow["nAptitude"]), atoiDef(rightRow["nAptitude"]))
			cost := 10
			switch {
			case apt <= 10:
				cost = 1
			case apt <= 20:
				cost = 10
			case apt <= 50:
				cost = apt/5 - 1
			}
			if err := consumeFromBag(items, 3, transferMaterialID, cost); err != nil {
				return errors.New("không đủ nguyên liệu trợ thủ")
			}
			left.Level, right.Level = right.Level, left.Level
			left.Exp, right.Exp = right.Exp, left.Exp
			left.UpLevel, right.UpLevel = right.UpLevel, left.UpLevel
			left.UpCost, right.UpCost = right.UpCost, left.UpCost
			left.Rank, right.Rank = right.Rank, left.Rank
			left.RankCost, right.RankCost = right.RankCost, left.RankCost
			for i := range items {
				if items[i].Container == 3 || items[i].Uuid == left.Uuid || items[i].Uuid == right.Uuid {
					if err := persistItemMutation(ctx, q, profileID, &items[i]); err != nil {
						return err
					}
				}
			}
			items = pruneZeroItems(items)
			frames = append(frames, bagDeltaFrames(before, items, []uint32{3, 5})...)
			frames = append(frames, protocol.EncodeBoosterResult(34, true, left.Uuid, 0, 0))

		case protocol.MsgCSplitItem:
			cont, slots, err := protocol.DecodeSplitItem(payload)
			if err != nil {
				return err
			}
			if cont != 5 {
				return errors.New("chỉ hỗ trợ tách trợ thủ ở ngăn Trợ thủ")
			}
			if clk == nil {
				clk = clock.NewReal()
			}
			nowSec := int32(clk.Now().Unix())
			seenSlots := make(map[int16]bool, len(slots))
			rewards := make(map[int]int)
			splitCount := 0
			for _, slotNo := range slots {
				if seenSlots[slotNo] {
					continue
				}
				seenSlots[slotNo] = true
				it := findSlotInContainer(items, 5, slotNo)
				if it == nil {
					return errors.New("không tìm thấy trợ thủ trong ô đã chọn")
				}
				if it.Uuid == bp.ActiveUuid {
					return errors.New("trợ thủ đang làm chủ chiến, hãy tháo trang bị trước khi tách")
				}
				if uint32(it.ExtFlag)&2 != 0 {
					return errors.New("trợ thủ đang khóa bảo vệ; không thể tách")
				}
				if it.LifeTime != 0 {
					return errors.New("chưa hỗ trợ tách trợ thủ có thời hạn")
				}
				_, boosterRow, err := validatePetItem(cat, it)
				if err != nil {
					return err
				}
				itemRow, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{
					"nItemId": strconv.Itoa(int(it.TemplateID)),
				})
				if err != nil {
					return errors.New("trợ thủ không có cấu hình hợp lệ")
				}
				fragID, qty := splitBoosterReward(itemRow, boosterRow, rngIntN)
				it.Count = 0
				rewards[fragID] += qty
				splitCount++
			}
			if splitCount == 0 {
				return errors.New("chọn ít nhất một trợ thủ để tách")
			}
			fragIDs := make([]int, 0, len(rewards))
			for id := range rewards {
				fragIDs = append(fragIDs, id)
			}
			sort.Ints(fragIDs)
			awardEntries := make([]protocol.AwardEntry, 0, len(fragIDs))
			for _, id := range fragIDs {
				qty := rewards[id]
				if err := grantBoosterItem(cat, &items, profileID, id, qty, 0, nowSec); err != nil {
					return err
				}
				awardEntries = append(awardEntries, protocol.AwardEntry{
					TemplateID: uint32(id),
					Count:      int32(qty),
				})
			}
			if err := syncInventoryDeltaTx(ctx, q, profileID, before, items); err != nil {
				return err
			}
			items = pruneZeroItems(items)
			frames = append(frames, bagDeltaFrames(before, items, []uint32{3, 5})...)
			frames = append(frames, protocol.EncodeSettleAward(11, awardEntries))

		default:
			return errors.New("yêu cầu trợ thủ không được hỗ trợ")
		}

		if err := q.UpsertBoosterProfile(ctx, sqlcdb.UpsertBoosterProfileParams{
			ProfileID:       profileID,
			StarterReceived: bp.StarterReceived,
			ActiveUuid:      bp.ActiveUuid,
		}); err != nil {
			return err
		}
		res.Frames = frames
		score, _ := GetActiveBoosterScore(ctx, q, cat, profileID)
		res.BoosterScore = score
		return nil
	})
	if txErr != nil {
		return cosmeticTipTank(msgID, txErr.Error())
	}
	return res
}

func computeBoosterExtraRate(cat *gamedata.Catalog, items []sqlcdb.InventoryItem, slots []int16, rank int) (int, error) {
	if len(slots) == 0 {
		return 0, nil
	}
	counts := make(map[int16]int, len(slots))
	for _, s := range slots {
		counts[s]++
	}
	qualified := 0
	extra := 0
	for _, s := range slots {
		it := findSlotInContainer(items, 3, s)
		if it == nil || int(it.Count) < counts[s] {
			return 0, errors.New("vật liệu tăng tỷ lệ không hợp lệ hoặc không đủ số lượng")
		}
		row, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{
			"nItemId": strconv.Itoa(int(it.TemplateID)),
		})
		if err != nil || atoiDef(row["nType"]) != 39 {
			return 0, errors.New("vật liệu tăng tỷ lệ không hợp lệ hoặc không đủ số lượng")
		}
		tier := atoiDef(row["iReuseB"])
		if tier >= rank/2 {
			qualified++
		}
		shift := rank/2 - tier
		if shift < 0 {
			shift = 0
		}
		extra += atoiDef(row["iReuseA"]) / (1 << shift)
	}
	switch qualified {
	case 2:
		extra += 2_000_000
	case 3:
		extra += 6_000_000
	}
	return extra, nil
}

func findPetByUUID(cat *gamedata.Catalog, items []sqlcdb.InventoryItem, ident string) (*sqlcdb.InventoryItem, gamedata.Row, error) {
	for i := range items {
		if items[i].Container == 5 && items[i].Uuid == ident {
			return validatePetItem(cat, &items[i])
		}
	}
	return nil, nil, errors.New("trợ thủ không thuộc túi của bạn")
}

func findPetBySlot(cat *gamedata.Catalog, items []sqlcdb.InventoryItem, slot int16) (*sqlcdb.InventoryItem, gamedata.Row, error) {
	for i := range items {
		if items[i].Container == 5 && items[i].SlotNo == slot {
			return validatePetItem(cat, &items[i])
		}
	}
	return nil, nil, errors.New("trợ thủ không thuộc túi của bạn")
}

func validatePetItem(cat *gamedata.Catalog, it *sqlcdb.InventoryItem) (*sqlcdb.InventoryItem, gamedata.Row, error) {
	if it.Count != 1 {
		return nil, nil, errors.New("trợ thủ không thuộc túi của bạn")
	}
	tRow, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(int(it.TemplateID))})
	if err != nil || atoiDef(tRow["nType"]) != 36 {
		return nil, nil, errors.New("trợ thủ không có cấu hình hợp lệ")
	}
	petRow, err := cat.TableRow("BoosterTemplate_table.xml", map[string]string{"nId": strconv.Itoa(atoiDef(tRow["iReuseA"]))})
	if err != nil {
		return nil, nil, errors.New("trợ thủ không có cấu hình hợp lệ")
	}
	return it, petRow, nil
}

func findSlotInContainer(items []sqlcdb.InventoryItem, container int32, slot int16) *sqlcdb.InventoryItem {
	for i := range items {
		if items[i].Container == container && items[i].SlotNo == slot {
			return &items[i]
		}
	}
	return nil
}

func consumeFromBag(items []sqlcdb.InventoryItem, container int32, templateID int, count int) error {
	avail := 0
	var matches []*sqlcdb.InventoryItem
	for i := range items {
		if items[i].Container == container && int(items[i].TemplateID) == templateID && items[i].Count > 0 {
			avail += int(items[i].Count)
			matches = append(matches, &items[i])
		}
	}
	if avail < count {
		return errors.New("insufficient bag materials")
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].SlotNo < matches[j].SlotNo })
	for _, it := range matches {
		take := min(count, int(it.Count))
		it.Count -= int32(take)
		count -= take
		if count == 0 {
			break
		}
	}
	return nil
}

func persistItemMutation(ctx context.Context, q *sqlcdb.Queries, profileID int64, it *sqlcdb.InventoryItem) error {
	if it.Count <= 0 {
		return q.DeleteInventoryItem(ctx, sqlcdb.DeleteInventoryItemParams{
			ProfileID: profileID,
			Container: it.Container,
			Uuid:      it.Uuid,
		})
	}
	return q.UpdateInventoryItemProgression(ctx, sqlcdb.UpdateInventoryItemProgressionParams{
		ProfileID: profileID,
		Container: it.Container,
		Uuid:      it.Uuid,
		Count:     it.Count,
		Level:     it.Level,
		UpLevel:   it.UpLevel,
		Exp:       it.Exp,
		Rank:      it.Rank,
		UpCost:    it.UpCost,
		RankCost:  it.RankCost,
		ExtFlag:   it.ExtFlag,
	})
}

func pruneZeroItems(items []sqlcdb.InventoryItem) []sqlcdb.InventoryItem {
	out := make([]sqlcdb.InventoryItem, 0, len(items))
	for _, it := range items {
		if it.Count > 0 {
			out = append(out, it)
		}
	}
	return out
}

func bagDeltaFrames(before, after []sqlcdb.InventoryItem, containers []uint32) [][]byte {
	var frames [][]byte
	sortedCont := append([]uint32(nil), containers...)
	sort.SliceStable(sortedCont, func(i, j int) bool { return sortedCont[i] < sortedCont[j] })
	for _, cont := range sortedCont {
		oldMap := make(map[string]sqlcdb.InventoryItem)
		newMap := make(map[string]sqlcdb.InventoryItem)
		var newOrdered []sqlcdb.InventoryItem
		for _, it := range before {
			if uint32(it.Container) == cont {
				oldMap[it.Uuid] = it
			}
		}
		for _, it := range after {
			if uint32(it.Container) == cont {
				newMap[it.Uuid] = it
				newOrdered = append(newOrdered, it)
			}
		}
		var delSlots []int16
		var delUUIDs []string
		for _, it := range before {
			if uint32(it.Container) != cont {
				continue
			}
			if _, ok := newMap[it.Uuid]; !ok {
				delSlots = append(delSlots, it.SlotNo)
				delUUIDs = append(delUUIDs, it.Uuid)
			}
		}
		if len(delUUIDs) > 0 {
			frames = append(frames, protocol.EncodeInventoryDelete(cont, delSlots, delUUIDs))
		}
		var changed []protocol.InventoryItem
		for _, it := range newOrdered {
			if old, ok := oldMap[it.Uuid]; !ok || old != it {
				changed = append(changed, dbItemToWire(it))
			}
		}
		if len(changed) > 0 {
			frames = append(frames, protocol.EncodeFrame(
				protocol.MsgSInventoryList,
				protocol.EncodeInventoryList(cont, changed, 2),
			))
		}
	}
	return frames
}

func uint8Val(v int) int16 {
	return int16(v)
}

// ActiveBoosterBrief summarizes the equipped booster item and combat score for room/battle briefs.
type ActiveBoosterBrief struct {
	TemplateID int
	Level      int
	Rank       int
	UpLevel    int
	UpCost     int
	RankCost   int
	Score      int
	Attrs      BoosterAttrs
}

// GetActiveBoosterBrief returns the equipped booster template, progression fields, and combat score.
func GetActiveBoosterBrief(ctx context.Context, q *sqlcdb.Queries, cat *gamedata.Catalog, profileID int64) (ActiveBoosterBrief, error) {
	bp, err := q.GetBoosterProfile(ctx, profileID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ActiveBoosterBrief{}, nil
		}
		return ActiveBoosterBrief{}, err
	}
	if bp.ActiveUuid == "" {
		return ActiveBoosterBrief{}, nil
	}
	items, err := q.ListInventoryItemsByProfile(ctx, profileID)
	if err != nil {
		return ActiveBoosterBrief{}, err
	}
	for _, it := range items {
		if it.Container == 5 && it.Uuid == bp.ActiveUuid && it.Count > 0 {
			var attrs BoosterAttrs
			if cat != nil {
				var err error
				attrs, err = ComputeBoosterAttributes(cat, it)
				if err != nil {
					return ActiveBoosterBrief{}, err
				}
			}
			return ActiveBoosterBrief{
				TemplateID: int(it.TemplateID),
				Level:      int(it.Level),
				Rank:       int(it.Rank),
				UpLevel:    int(it.UpLevel),
				UpCost:     int(it.UpCost),
				RankCost:   int(it.RankCost),
				Score:      attrs.Score,
				Attrs:      attrs,
			}, nil
		}
	}
	return ActiveBoosterBrief{}, nil
}

// GetActiveBoosterScore returns the combat score of the active equipped booster for the profile,
// matching Python server/app/economy/boosters.py::score().
func GetActiveBoosterScore(ctx context.Context, q *sqlcdb.Queries, cat *gamedata.Catalog, profileID int64) (int, error) {
	brief, err := GetActiveBoosterBrief(ctx, q, cat, profileID)
	if err != nil {
		return 0, err
	}
	return brief.Score, nil
}

// EnsureBoosterStarter grants the starter booster (4440004 lvl 1) and 10x exp chips (3700002)
// on first initialization, matching Python server/app/economy/boosters.py::initialize().
func EnsureBoosterStarter(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
) error {
	if cat == nil {
		return errors.New("catalog unavailable")
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	return pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		return EnsureBoosterStarterTx(ctx, q, cat, clk, profileID)
	})
}

// EnsureBoosterStarterTx grants the starter booster and chips inside an existing transaction.
func EnsureBoosterStarterTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
) error {
	bp, err := q.GetBoosterProfile(ctx, profileID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil && bp.StarterReceived {
		return nil
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	nowSec := int32(clk.Now().Unix())

	items, err := q.ListInventoryItemsByProfile(ctx, profileID)
	if err != nil {
		return err
	}
	before := append([]sqlcdb.InventoryItem(nil), items...)

	if err := grantBoosterItem(cat, &items, profileID, starterBoosterTemplate, 1, 1, nowSec); err != nil {
		return err
	}
	if err := grantBoosterItem(cat, &items, profileID, starterChipTemplate, 10, 0, nowSec); err != nil {
		return err
	}

	for _, it := range items {
		found := false
		for _, b := range before {
			if b.Uuid == it.Uuid {
				found = true
				if b != it {
					if err := persistItemMutation(ctx, q, profileID, &it); err != nil {
						return err
					}
				}
				break
			}
		}
		if !found {
			if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
				ProfileID:  profileID,
				Container:  it.Container,
				Uuid:       it.Uuid,
				TemplateID: it.TemplateID,
				ExtFlag:    1,
				Count:      it.Count,
				CreateTime: it.CreateTime,
				SlotNo:     it.SlotNo,
				Level:      it.Level,
			}); err != nil {
				return err
			}
		}
	}

	return q.UpsertBoosterProfile(ctx, sqlcdb.UpsertBoosterProfileParams{
		ProfileID:       profileID,
		StarterReceived: true,
		ActiveUuid:      bp.ActiveUuid,
	})
}

func grantBoosterItem(cat *gamedata.Catalog, items *[]sqlcdb.InventoryItem, profileID int64, itemID int, qty int, level int16, nowSec int32) error {
	row, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(itemID)})
	if err != nil {
		return err
	}
	cont := int32(atoiDef(row["nContType"]))
	stackMax := atoiDef(row["iStackMax"])
	if stackMax <= 0 {
		stackMax = 1
	}
	rem := qty
	usedSlots := make(map[int16]bool)
	for i := range *items {
		it := &(*items)[i]
		if it.Container != cont || it.Count <= 0 {
			continue
		}
		usedSlots[it.SlotNo] = true
		if rem > 0 && int(it.TemplateID) == itemID && it.Level == level && int(it.Count) < stackMax {
			take := min(rem, stackMax-int(it.Count))
			it.Count += int32(take)
			rem -= take
		}
	}
	slot := int16(0)
	for rem > 0 {
		for int(slot) < 135 && usedSlots[slot] {
			slot++
		}
		if int(slot) >= 135 {
			return errors.New("túi trợ thủ/nguyên liệu đã đầy; hãy để trống ô rồi đăng nhập lại để nhận quà")
		}
		take := min(rem, stackMax)
		usedSlots[slot] = true
		*items = append(*items, sqlcdb.InventoryItem{
			ProfileID:  profileID,
			Container:  cont,
			Uuid:       fmt.Sprintf("booster-%d-%s", itemID, newHex8()),
			TemplateID: int32(itemID),
			ExtFlag:    1,
			Count:      int32(take),
			Level:      level,
			CreateTime: nowSec,
			SlotNo:     slot,
		})
		rem -= take
	}
	return nil
}

var splitDescRegexp = regexp.MustCompile(`(\d+)~(\d+)个H(\d+)型AI残片`)

func splitBoosterReward(itemRow, boosterRow gamedata.Row, rngIntN func(n int) int) (int, int) {
	minQty, maxQty, tier := 1, 2, 0
	if m := splitDescRegexp.FindStringSubmatch(itemRow["szDesc"]); len(m) == 4 {
		minQty = atoiDef(m[1])
		maxQty = atoiDef(m[2])
		tier = atoiDef(m[3])
	}
	if tier <= 0 {
		apt := atoiDef(boosterRow["nAptitude"])
		switch {
		case apt >= 45:
			tier = 9
		case apt >= 40:
			tier = 8
		case apt >= 35:
			tier = 7
		case apt >= 30:
			tier = 6
		case apt >= 25:
			tier = 5
		case apt >= 20:
			tier = 4
		case apt >= 15:
			tier = 3
		case apt >= 10:
			tier = 2
		default:
			tier = 1
		}
	}
	if tier < 1 {
		tier = 1
	} else if tier > 9 {
		tier = 9
	}
	if minQty < 1 {
		minQty = 1
	}
	if maxQty < minQty {
		maxQty = minQty
	}
	qty := minQty
	if maxQty > minQty {
		qty += rngIntN(maxQty - minQty + 1)
	}
	return 4030000 + tier, qty
}

func syncInventoryDeltaTx(ctx context.Context, q *sqlcdb.Queries, profileID int64, before, after []sqlcdb.InventoryItem) error {
	beforeMap := make(map[string]sqlcdb.InventoryItem, len(before))
	for _, b := range before {
		beforeMap[b.Uuid] = b
	}
	for i := range after {
		it := after[i]
		if old, ok := beforeMap[it.Uuid]; ok {
			if old != it {
				if err := persistItemMutation(ctx, q, profileID, &it); err != nil {
					return err
				}
			}
			continue
		}
		if it.Count <= 0 {
			continue
		}
		if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID:  profileID,
			Container:  it.Container,
			Uuid:       it.Uuid,
			TemplateID: it.TemplateID,
			ExtFlag:    it.ExtFlag,
			Count:      it.Count,
			CreateTime: it.CreateTime,
			SlotNo:     it.SlotNo,
			Level:      it.Level,
		}); err != nil {
			return err
		}
	}
	return nil
}

var boosterFlatFields = map[string][]string{
	"hp":          {"iHp"},
	"attack":      {"iAttack", "iEgAtk"},
	"armor":       {"iArmor", "iEgArmor"},
	"penetration": {"iCentesis", "iEgCtsis"},
}

// ApplyBoosterFlat applies PvE flat booster attribute bonuses to stats map.
func ApplyBoosterFlat(stats map[string]*apd.Decimal, attrs BoosterAttrs) {
	dc := pycompat.NewDecimalContext()
	statVals := map[string]int{
		"hp":          attrs.HP,
		"attack":      attrs.Attack,
		"armor":       attrs.Armor,
		"penetration": attrs.Penetration,
	}
	for name, fields := range boosterFlatFields {
		val := pycompat.DecimalFromInt(int64(statVals[name]))
		for _, f := range fields {
			cur := stats[f]
			if cur == nil {
				cur = pycompat.DecimalFromInt(0)
			}
			var sum apd.Decimal
			_ = dc.Add(&sum, cur, val)
			stats[f] = &sum
		}
	}
}

// ApplyBoosterFlatRow applies PvE flat booster attribute bonuses to a gamedata.Row stats map in place,
// matching server/app/economy/boosters.py::apply_flat.
func ApplyBoosterFlatRow(dc *pycompat.DecimalContext, stats gamedata.Row, attrs BoosterAttrs) gamedata.Row {
	if stats == nil {
		return nil
	}
	if dc == nil {
		dc = pycompat.NewDecimalContext()
	}
	statVals := map[string]int{
		"hp":          attrs.HP,
		"attack":      attrs.Attack,
		"armor":       attrs.Armor,
		"penetration": attrs.Penetration,
	}
	for name, fields := range boosterFlatFields {
		v := statVals[name]
		if v == 0 {
			continue
		}
		val := pycompat.DecimalFromInt(int64(v))
		for _, f := range fields {
			curStr := stats[f]
			if curStr == "" {
				curStr = "0"
			}
			cur, err := pycompat.ParseDecimal(curStr)
			if err != nil {
				continue
			}
			var sum apd.Decimal
			if err := dc.Add(&sum, cur, val); err == nil {
				stats[f] = pycompat.FormatString(&sum)
			}
		}
	}
	return stats
}
