package economy

import (
	"context"
	"crypto/rand"
	"encoding/json"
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

const crystalPiecesTemplate = 8000024

type crystalPackageSpec struct {
	rollIdx int
	count   int
	price   int64
}

var crystalPackages = map[uint32]crystalPackageSpec{
	5: {rollIdx: 0, count: 1, price: 10},
	6: {rollIdx: 0, count: 5, price: 40},
	3: {rollIdx: 1, count: 1, price: 20},
	4: {rollIdx: 1, count: 5, price: 90},
}

type crystalBoardData struct {
	Name  string     `json:"name"`
	Items [30]uint32 `json:"items"`
}

func defaultCrystalBoardsJSON() []byte {
	raw, _ := json.Marshal(map[string]crystalBoardData{
		"1": {Name: ""},
		"2": {Name: ""},
	})
	return raw
}

func boardViewsFromMap(m map[string]crystalBoardData) []protocol.CrystalBoardView {
	type pair struct {
		id int
		bd crystalBoardData
	}
	list := make([]pair, 0, len(m))
	for k, v := range m {
		if id, err := strconv.Atoi(k); err == nil {
			list = append(list, pair{id: id, bd: v})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].id < list[j].id })
	out := make([]protocol.CrystalBoardView, 0, len(list))
	for _, p := range list {
		out = append(out, protocol.CrystalBoardView{
			ID:    uint32(p.id),
			Name:  p.bd.Name,
			Items: p.bd.Items,
		})
	}
	return out
}

func crystalLoginBoardFrames(cp sqlcdb.CrystalProfile) ([][]byte, error) {
	var m map[string]crystalBoardData
	raw := cp.BoardsJson
	if len(raw) == 0 {
		raw = defaultCrystalBoardsJSON()
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	views := boardViewsFromMap(m)
	return [][]byte{
		protocol.EncodeCrystalBoardNames(views),
		protocol.EncodeCrystalBoardDetails(views),
	}, nil
}

// CrystalLoginFrames returns S1455, S1454, S1045, S1100(10) matching crystals.login_packets().
func CrystalLoginFrames(ctx context.Context, q *sqlcdb.Queries, profileID int64) ([][]byte, error) {
	cp, err := q.GetCrystalProfile(ctx, profileID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		cp = sqlcdb.CrystalProfile{ProfileID: profileID, BoardsJson: defaultCrystalBoardsJSON()}
	}
	frames, err := crystalLoginBoardFrames(cp)
	if err != nil {
		return nil, err
	}
	items, err := q.ListInventoryItemsByProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	var wire []protocol.InventoryItem
	for _, it := range items {
		if it.Container == 10 {
			wire = append(wire, dbItemToWire(it))
		}
	}
	frames = append(frames, protocol.EncodeCrystalLimit(cp.Rolls0, cp.Rolls1))
	frames = append(frames, protocol.EncodeFrame(protocol.MsgSInventoryList, protocol.EncodeInventoryList(10, wire, 1)))
	return frames, nil
}

// ApplyCrystalOp executes C423/C560/C424/C425/C426/C427/C430/C155 atomically on Postgres.
func ApplyCrystalOp(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	msgID uint16,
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
	if msgID == protocol.MsgCCrystalQueryLimit {
		r := protocol.NewReader(payload)
		kind, err := r.ReadU32()
		if err != nil || protocol.CheckTrailingZeroPadding(payload, 4) != nil {
			return cosmeticTipTank(msgID, "yêu cầu tinh thể không hợp lệ")
		}
		if kind != 20 {
			return TankOpResult{}
		}
		w := protocol.NewWriter(6)
		w.WriteU32(20)
		w.WriteU16(0)
		return TankOpResult{Frames: [][]byte{protocol.EncodeFrame(protocol.MsgSCrystalExtraLimit, w.Bytes())}}
	}
	if inBattle && msgID != protocol.MsgCCrystalList {
		return crystalFail(msgID, nil, "hãy về sảnh hoặc phòng chọn tank để đổi tinh thể")
	}
	if cat == nil {
		return crystalFail(msgID, nil, "catalog unavailable")
	}

	var res TankOpResult
	var failFrames [][]byte
	txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		cp, err := q.GetCrystalProfile(ctx, profileID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if errors.Is(err, pgx.ErrNoRows) {
			cp = sqlcdb.CrystalProfile{ProfileID: profileID, BoardsJson: defaultCrystalBoardsJSON()}
		}
		var boards map[string]crystalBoardData
		if err := json.Unmarshal(cp.BoardsJson, &boards); err != nil || len(boards) == 0 {
			boards = map[string]crystalBoardData{"1": {}, "2": {}}
		}

		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		before := append([]sqlcdb.InventoryItem(nil), items...)
		var frames [][]byte

		switch msgID {
		case protocol.MsgCCrystalList:
			if protocol.CheckTrailingZeroPadding(payload, 0) != nil {
				return errors.New("yêu cầu tinh thể không hợp lệ")
			}
			views := boardViewsFromMap(boards)
			res.Frames = [][]byte{
				protocol.EncodeCrystalBoardNames(views),
				protocol.EncodeCrystalBoardDetails(views),
			}
			return nil

		case protocol.MsgCCrystalSaveBoard:
			r := protocol.NewReader(payload)
			boardID, err := r.ReadU32()
			if err != nil {
				return errors.New("yêu cầu tinh thể không hợp lệ")
			}
			var vals [30]uint32
			for i := 0; i < 30; i++ {
				v, err := r.ReadU32()
				if err != nil {
					return errors.New("yêu cầu tinh thể không hợp lệ")
				}
				vals[i] = v
			}
			if err := protocol.CheckTrailingZeroPadding(payload, 124); err != nil {
				return errors.New("yêu cầu tinh thể không hợp lệ")
			}
			bd, exists := boards[strconv.FormatUint(uint64(boardID), 10)]
			if !exists {
				failFrames, _ = crystalLoginBoardFrames(cp)
				return errors.New("bảng tinh thể chưa tồn tại")
			}
			if err := validateCrystalBoard(cat, vals, items); err != nil {
				failFrames, _ = crystalLoginBoardFrames(cp)
				return err
			}
			bd.Items = vals
			boards[strconv.FormatUint(uint64(boardID), 10)] = bd
			views := boardViewsFromMap(boards)
			frames = append(frames,
				protocol.EncodeCrystalBoardNames(views),
				protocol.EncodeCrystalBoardDetails(views),
				protocol.EncodeStatusU32(protocol.MsgSCrystalSaveResult, 0),
			)

		case protocol.MsgCCrystalRenameBoard:
			r := protocol.NewReader(payload)
			boardID, err := r.ReadU32()
			if err != nil {
				return errors.New("yêu cầu tinh thể không hợp lệ")
			}
			name, cLen, err := protocol.DecodePStringChecked(r, 200)
			if err != nil || protocol.CheckTrailingZeroPadding(payload, 4+cLen) != nil {
				return errors.New("yêu cầu tinh thể không hợp lệ")
			}
			if len([]rune(name)) > 32 || hasControlChar(name) {
				failFrames, _ = crystalLoginBoardFrames(cp)
				return errors.New("tên bảng tinh thể không hợp lệ")
			}
			key := strconv.FormatUint(uint64(boardID), 10)
			if bd, exists := boards[key]; exists {
				bd.Name = name
				boards[key] = bd
			} else {
				if int(boardID) != len(boards)+1 || boardID > 255 {
					failFrames, _ = crystalLoginBoardFrames(cp)
					return errors.New("không thể thêm bảng tinh thể này")
				}
				boards[key] = crystalBoardData{Name: name}
			}
			views := boardViewsFromMap(boards)
			frames = append(frames,
				protocol.EncodeCrystalBoardNames(views),
				protocol.EncodeCrystalBoardDetails(views),
				protocol.EncodeStatusU32(protocol.MsgSCrystalRenameResult, 0),
			)

		case protocol.MsgCCrystalEquipBoard:
			r := protocol.NewReader(payload)
			boardID, err := r.ReadU32()
			if err != nil {
				return errors.New("yêu cầu tinh thể không hợp lệ")
			}
			tankUUID, cLen, err := protocol.DecodePStringChecked(r, 200)
			if err != nil || protocol.CheckTrailingZeroPadding(payload, 4+cLen) != nil {
				return errors.New("yêu cầu tinh thể không hợp lệ")
			}
			if _, exists := boards[strconv.FormatUint(uint64(boardID), 10)]; !exists {
				return errors.New("bảng tinh thể chưa tồn tại")
			}
			tank, err := q.GetGarageTankByUUID(ctx, sqlcdb.GetGarageTankByUUIDParams{
				ProfileID: profileID,
				Uuid:      tankUUID,
			})
			if err != nil {
				return errors.New("tank không thuộc sở hữu của bạn")
			}
			tank.CrystalSchemeID = int16(boardID)
			if err := q.UpdateGarageTankProgression(ctx, sqlcdb.UpdateGarageTankProgressionParams{
				ProfileID:       profileID,
				Uuid:            tankUUID,
				Level:           tank.Level,
				NExp:            tank.NExp,
				StthLevel:       tank.StthLevel,
				StthCount:       tank.StthCount,
				ExternalID:      tank.ExternalID,
				HaloID:          tank.HaloID,
				CrystalSchemeID: tank.CrystalSchemeID,
			}); err != nil {
				return err
			}
			selected := profile.SelectedTankUuid == tankUUID || (profile.SelectedTankUuid == "" && profile.TankID == tank.TankID)
			frames = append(frames, protocol.EncodeTankUpdate(dbTankToWire(tank, selected), 0x13))

		case protocol.MsgCCrystalCraft:
			r := protocol.NewReader(payload)
			kind, err := r.ReadU32()
			if err != nil || protocol.CheckTrailingZeroPadding(payload, 4) != nil {
				return errors.New("yêu cầu tinh thể không hợp lệ")
			}
			pkg, ok := crystalPackages[kind]
			if !ok {
				return errors.New("chỉ hỗ trợ hai gói chế tạo bằng xu khóa đã mở")
			}
			refID := fmt.Sprintf("crystal_craft:%d:%d:%d:%d", profileID, kind, cp.Rolls0, cp.Rolls1)
			if err := ApplyCurrencyDeltaTx(ctx, q, &profile, CurrencyVoucher, -pkg.price, "crystal_craft", refID); err != nil {
				if errors.Is(err, ErrInsufficientFunds) {
					return errors.New("không đủ xu khóa")
				}
				return err
			}
			drops := loadCrystalDrops(cat)
			var awardEntries []protocol.AwardEntry
			nowSec := int32(clk.Now().Unix())
			for i := 0; i < pkg.count; i++ {
				rollNum := int32(0)
				if pkg.rollIdx == 0 {
					cp.Rolls0++
					rollNum = cp.Rolls0
				} else {
					cp.Rolls1++
					rollNum = cp.Rolls1
				}
				group := 301
				if pkg.rollIdx != 0 {
					group = 321
				}
				if rollNum%5 == 0 {
					group += 10
				}
				chosenID := drawWeightedCrystal(drops[group], rngIntN)
				if chosenID == 0 {
					return errors.New("crystal drop table missing")
				}
				if err := addCrystalOrPiece(cat, &items, profileID, chosenID, 1, nowSec); err != nil {
					return err
				}
				awardEntries = append(awardEntries, protocol.AwardEntry{TemplateID: uint32(chosenID), Count: 1})
			}
			if err := persistCrystalBagChanges(ctx, q, profileID, before, items); err != nil {
				return err
			}
			frames = append(frames, bagDeltaFrames(before, items, []uint32{10})...)
			frames = append(frames,
				protocol.EncodeCurrencyUpdate(CurrenciesOf(profile)),
				protocol.EncodeCrystalLimit(cp.Rolls0, cp.Rolls1),
				protocol.EncodeSettleAward(19, awardEntries),
			)

		case protocol.MsgCCrystalSell:
			r := protocol.NewReader(payload)
			kind, err1 := r.ReadU32()
			cnt, err2 := r.ReadU16()
			if err1 != nil || err2 != nil || kind != 1 || cnt == 0 || cnt > 1000 {
				return errors.New("yêu cầu bán tinh thể không hợp lệ")
			}
			sellCounts := make(map[uint32]int)
			var sellOrder []uint32
			for i := 0; i < int(cnt); i++ {
				id, err := r.ReadU32()
				if err != nil {
					return errors.New("yêu cầu bán tinh thể không hợp lệ")
				}
				if sellCounts[id] == 0 {
					sellOrder = append(sellOrder, id)
				}
				sellCounts[id]++
			}
			if err := protocol.CheckTrailingZeroPadding(payload, 6+int(cnt)*4); err != nil {
				return errors.New("yêu cầu bán tinh thể không hợp lệ")
			}
			reserved := make(map[uint32]int)
			for _, bd := range boards {
				boardCounts := make(map[uint32]int)
				for _, cid := range bd.Items {
					if cid != 0 {
						boardCounts[cid]++
					}
				}
				for cid, cnt := range boardCounts {
					if cnt > reserved[cid] {
						reserved[cid] = cnt
					}
				}
			}
			ownedMap := crystalOwnedCounts(items)
			pieces := 0
			for _, cid := range sellOrder {
				avail := ownedMap[cid] - reserved[cid]
				if avail < sellCounts[cid] {
					return errors.New("tinh thể đang dùng trong bảng hoặc không đủ để bán")
				}
				cRow, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.FormatUint(uint64(cid), 10)})
				if err != nil || !isModernCrystalRow(cRow, int(cid)) {
					return errors.New("tinh thể đang dùng trong bảng hoặc không đủ để bán")
				}
				pieces += 10 * atoiDef(cRow["iReuseD"]) * sellCounts[cid]
			}
			for _, cid := range sellOrder {
				if err := consumeFromBag(items, 10, int(cid), sellCounts[cid]); err != nil {
					return err
				}
			}
			if err := addCrystalOrPiece(cat, &items, profileID, crystalPiecesTemplate, pieces, int32(clk.Now().Unix())); err != nil {
				return err
			}
			if err := persistCrystalBagChanges(ctx, q, profileID, before, items); err != nil {
				return err
			}
			items = pruneZeroItems(items)
			frames = append(frames, bagDeltaFrames(before, items, []uint32{3, 10})...)
			frames = append(frames, protocol.EncodeStatusU32(protocol.MsgSCrystalSellResult, 0))

		case protocol.MsgCExchangeCrystal:
			r := protocol.NewReader(payload)
			cnt, err := r.ReadU16()
			if err != nil || cnt == 0 || cnt > 100 {
				return errors.New("yêu cầu đổi tinh thể không hợp lệ")
			}
			type reqPair struct {
				recipeID uint32
				amount   uint32
			}
			reqs := make([]reqPair, 0, cnt)
			for i := 0; i < int(cnt); i++ {
				rid, err1 := r.ReadU32()
				amt, err2 := r.ReadU32()
				if err1 != nil || err2 != nil {
					return errors.New("yêu cầu đổi tinh thể không hợp lệ")
				}
				reqs = append(reqs, reqPair{recipeID: rid, amount: amt})
			}
			coinCount, err := r.ReadU16()
			if err != nil || coinCount > 10 {
				return errors.New("yêu cầu đổi tinh thể không hợp lệ")
			}
			for i := 0; i < int(coinCount); i++ {
				if _, err := r.ReadU32(); err != nil {
					return errors.New("yêu cầu đổi tinh thể không hợp lệ")
				}
				val, err := r.ReadI32()
				if err != nil || val < 0 {
					return errors.New("yêu cầu đổi tinh thể không hợp lệ")
				}
			}
			consumed := 2 + int(cnt)*8 + 2 + int(coinCount)*8
			if err := protocol.CheckTrailingZeroPadding(payload, consumed); err != nil {
				return errors.New("yêu cầu đổi tinh thể không hợp lệ")
			}

			nowSec := int32(clk.Now().Unix())
			awardCounts := make(map[uint32]int32)
			var awardOrder []uint32
			changedContainers := make(map[uint32]bool)
			hasCurrencyChange := false

			for _, rp := range reqs {
				if rp.amount == 0 || rp.amount > 9999 {
					return errors.New("Số lượng đổi không quá 9999")
				}
				convRow, err := cat.TableRow("ItemConvertTemplate_table.xml", map[string]string{
					"nId": strconv.FormatUint(uint64(rp.recipeID), 10),
				})
				if err != nil {
					return errors.New("công thức đổi chưa được mở")
				}
				recipeType := atoiDef(convRow["nType"])
				outID := atoiDef(convRow["nNewItemId"])
				if outID <= 0 {
					return errors.New("công thức đổi chưa được mở")
				}
				if recipeType == 29 {
					cRow, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(outID)})
					if err != nil || !isModernCrystalRow(cRow, outID) || (atoiDef(cRow["iReuseD"]) != 4 && atoiDef(cRow["iReuseD"]) != 5) {
						return errors.New("công thức đổi chưa được mở")
					}
				}
				if outRow, oErr := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(outID)}); oErr == nil && atoiDef(outRow["nType"]) == 29 {
					if rp.amount != 1 {
						return errors.New("mỗi lần chỉ có thể đổi 1 skin")
					}
					if hasPermanentSkin(items, outID) {
						return errors.New("bạn đã sở hữu skin này")
					}
				}

				// 1. Consume required materials (up to 5 material slots)
				for slot := 1; slot <= 5; slot++ {
					matID := atoiDef(convRow[fmt.Sprintf("nItemId%d", slot)])
					matCnt := atoiDef(convRow[fmt.Sprintf("iCount%d", slot)])
					if matID <= 0 || matCnt <= 0 {
						continue
					}
					totalCost := matCnt * int(rp.amount)
					matRow, mErr := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(matID)})
					matCont := int32(0)
					if mErr == nil {
						matCont = int32(atoiDef(matRow["nContType"]))
					}
					if matCont <= 0 {
						for _, it := range items {
							if int(it.TemplateID) == matID && it.Count > 0 {
								matCont = it.Container
								break
							}
						}
					}
					if matCont <= 0 {
						matCont = 3
					}
					if err := consumeFromBag(items, matCont, matID, totalCost); err != nil {
						found := false
						for _, it := range items {
							if int(it.TemplateID) == matID && it.Count > 0 && it.Container != matCont {
								if err2 := consumeFromBag(items, it.Container, matID, totalCost); err2 == nil {
									changedContainers[uint32(it.Container)] = true
									found = true
									break
								}
							}
						}
						if !found {
							return errors.New("không đủ vật phẩm")
						}
					} else {
						changedContainers[uint32(matCont)] = true
					}
				}

				// 2. Consume currency if required
				coinType := atoiDef(convRow["nCoinType"])
				price := atoiDef(convRow["iPrice"])
				if coinType > 0 && price > 0 {
					coinCost := int64(price) * int64(rp.amount)
					curName, err := CoinTypeToCurrency(coinType)
					if err != nil {
						return errors.New("loại tiền tệ không hợp lệ")
					}
					refID := fmt.Sprintf("convert:%d:%d:%d:%s", profileID, rp.recipeID, nowSec, newHex8())
					if err := ApplyCurrencyDeltaTx(ctx, q, &profile, curName, -coinCost, "item_convert", refID); err != nil {
						if errors.Is(err, ErrInsufficientFunds) {
							return fmt.Errorf("không đủ %s", strings.ToLower(CurrencyLabel(curName)))
						}
						return err
					}
					hasCurrencyChange = true
				}

				// 3. Award output items
				outCountPer := atoiDef(convRow["nNewItemCount"])
				if outCountPer <= 0 {
					outCountPer = 1
				}
				totalAward := outCountPer * int(rp.amount)
				if err := addCrystalOrPiece(cat, &items, profileID, outID, totalAward, nowSec); err != nil {
					return err
				}
				outRow, oErr := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(outID)})
				outCont := uint32(3)
				if oErr == nil {
					if c := atoiDef(outRow["nContType"]); c > 0 {
						outCont = uint32(c)
					}
				}
				changedContainers[outCont] = true

				uOut := uint32(outID)
				if awardCounts[uOut] == 0 {
					awardOrder = append(awardOrder, uOut)
				}
				awardCounts[uOut] += int32(totalAward)
			}
			if err := persistCrystalBagChanges(ctx, q, profileID, before, items); err != nil {
				return err
			}
			items = pruneZeroItems(items)
			var entries []protocol.AwardEntry
			for _, id := range awardOrder {
				entries = append(entries, protocol.AwardEntry{TemplateID: id, Count: awardCounts[id]})
			}
			var changedList []uint32
			for c := range changedContainers {
				changedList = append(changedList, c)
			}
			sort.Slice(changedList, func(i, j int) bool { return changedList[i] < changedList[j] })

			if hasCurrencyChange {
				frames = append(frames, protocol.EncodeCurrencyUpdate(CurrenciesOf(profile)))
			}
			frames = append(frames, bagDeltaFrames(before, items, changedList)...)
			if changedContainers[6] {
				if frameUpdates, fErr := RecomputeTankSkinFramesTx(ctx, q, cat, profileID, nil, int64(nowSec)); fErr != nil {
					return fErr
				} else {
					frames = append(frames, frameUpdates...)
				}
			}
			frames = append(frames, protocol.EncodeSettleAward(8, entries))

		default:
			return errors.New("thao tác tinh thể chưa hỗ trợ")
		}

		nextJSON, err := json.Marshal(boards)
		if err != nil {
			return err
		}
		if err := q.UpsertCrystalProfile(ctx, sqlcdb.UpsertCrystalProfileParams{
			ProfileID:  profileID,
			BoardsJson: nextJSON,
			Rolls0:     cp.Rolls0,
			Rolls1:     cp.Rolls1,
		}); err != nil {
			return err
		}
		res.Frames = frames
		return nil
	})
	if txErr != nil {
		return crystalFail(msgID, failFrames, txErr.Error())
	}
	return res
}

func validateCrystalBoard(cat *gamedata.Catalog, vals [30]uint32, items []sqlcdb.InventoryItem) error {
	schemeSlots := make(map[int]int)
	if st, ok := cat.Table("CrystalSchemeTemplate_table.xml"); ok {
		for _, r := range st.Rows() {
			schemeSlots[atoiDef(r["nPosId"])] = atoiDef(r["nCrystalType"])
		}
	}
	needed := make(map[uint32]int)
	for idx, cid := range vals {
		if cid == 0 {
			continue
		}
		cRow, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.FormatUint(uint64(cid), 10)})
		if err != nil || !isModernCrystalRow(cRow, int(cid)) || atoiDef(cRow["iReuseA"]) != schemeSlots[idx+1] {
			return errors.New("tinh thể không đúng loại ô")
		}
		needed[cid]++
	}
	ownedMap := crystalOwnedCounts(items)
	for cid, cnt := range needed {
		if ownedMap[cid] < cnt {
			return errors.New("không đủ tinh thể sở hữu để lưu bảng")
		}
	}
	return nil
}

func isModernCrystalRow(row gamedata.Row, itemID int) bool {
	return row != nil && atoiDef(row["nType"]) == 56 && itemID%10000 >= 100
}

func crystalOwnedCounts(items []sqlcdb.InventoryItem) map[uint32]int {
	out := make(map[uint32]int)
	for _, it := range items {
		if it.Container == 10 && it.Count > 0 {
			out[uint32(it.TemplateID)] += int(it.Count)
		}
	}
	return out
}

type crystalDrop struct {
	id     int
	weight int
}

func loadCrystalDrops(cat *gamedata.Catalog) map[int][]crystalDrop {
	out := make(map[int][]crystalDrop)
	t, ok := cat.Table("SecondDropTemplate_table.xml")
	if !ok {
		return out
	}
	for _, r := range t.Rows() {
		gid := atoiDef(r["nID"])
		if gid != 301 && gid != 311 && gid != 321 && gid != 331 {
			continue
		}
		w := atoiDef(r["iDropRate"])
		if w <= 0 {
			continue
		}
		out[gid] = append(out[gid], crystalDrop{id: atoiDef(r["nItemID"]), weight: w})
	}
	return out
}

func drawWeightedCrystal(pool []crystalDrop, rngIntN func(n int) int) int {
	if len(pool) == 0 {
		return 0
	}
	draw := rngIntN(10_000_000)
	for _, d := range pool {
		if draw < d.weight {
			return d.id
		}
		draw -= d.weight
	}
	return pool[len(pool)-1].id
}

func addCrystalOrPiece(cat *gamedata.Catalog, items *[]sqlcdb.InventoryItem, profileID int64, itemID int, qty int, nowSec int32) error {
	row, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(itemID)})
	if err != nil {
		return err
	}
	cont := int32(atoiDef(row["nContType"]))
	if cont <= 0 {
		cont = 3
	}
	capLimit := capacityForContainer(int(cont), sqlcdb.Profile{})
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
		if rem > 0 && int(it.TemplateID) == itemID && int(it.Count) < stackMax {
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
			return errors.New("túi đã đầy")
		}
		take := min(rem, stackMax)
		usedSlots[slot] = true
		*items = append(*items, sqlcdb.InventoryItem{
			ProfileID:  profileID,
			Container:  cont,
			Uuid:       fmt.Sprintf("crystal-%s-%s", strconv.Itoa(itemID), newHex8()),
			TemplateID: int32(itemID),
			ExtFlag:    1,
			Count:      int32(take),
			CreateTime: nowSec,
			SlotNo:     slot,
		})
		rem -= take
	}
	return nil
}

func persistCrystalBagChanges(ctx context.Context, q *sqlcdb.Queries, profileID int64, before, after []sqlcdb.InventoryItem) error {
	beforeMap := make(map[string]sqlcdb.InventoryItem, len(before))
	afterMap := make(map[string]sqlcdb.InventoryItem, len(after))
	for _, it := range before {
		beforeMap[it.Uuid] = it
	}
	for _, it := range after {
		if it.Count > 0 {
			afterMap[it.Uuid] = it
		}
	}
	for _, it := range before {
		if _, ok := afterMap[it.Uuid]; !ok {
			if err := q.DeleteInventoryItem(ctx, sqlcdb.DeleteInventoryItemParams{
				ProfileID: profileID,
				Container: it.Container,
				Uuid:      it.Uuid,
			}); err != nil {
				return err
			}
		}
	}
	for _, it := range after {
		if it.Count <= 0 {
			continue
		}
		old, existed := beforeMap[it.Uuid]
		if !existed {
			if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
				ProfileID:  it.ProfileID,
				Container:  it.Container,
				Uuid:       it.Uuid,
				TemplateID: it.TemplateID,
				ExtFlag:    it.ExtFlag,
				Count:      it.Count,
				CreateTime: it.CreateTime,
				SlotNo:     it.SlotNo,
			}); err != nil {
				return err
			}
		} else if old != it {
			if err := persistItemMutation(ctx, q, profileID, &it); err != nil {
				return err
			}
		}
	}
	return nil
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 32 {
			return true
		}
	}
	return false
}

func crystalFail(msgID uint16, boardFrames [][]byte, msg string) TankOpResult {
	frames := [][]byte{protocol.EncodeTip(uint32(msgID), msg)}
	frames = append(frames, boardFrames...)
	switch msgID {
	case protocol.MsgCCrystalSaveBoard:
		frames = append(frames, protocol.EncodeStatusU32(protocol.MsgSCrystalSaveResult, 1))
	case protocol.MsgCCrystalRenameBoard:
		frames = append(frames, protocol.EncodeStatusU32(protocol.MsgSCrystalRenameResult, 1))
	}
	return TankOpResult{
		Frames:   frames,
		ErrorMsg: strings.TrimSpace(msg),
	}
}

// CrystalBattleAttr mirrors (attrType, valueType, fAttrValue) from CrystalAttrTemplate_table.xml.
type CrystalBattleAttr struct {
	AttrType  int
	ValueType int
	Value     string
}

// BuildCrystalBattleAttributes extracts the active board attributes for the given tank,
// matching Python server/app/lobby/crystals.py::battle_build().
func BuildCrystalBattleAttributes(
	ctx context.Context,
	q *sqlcdb.Queries,
	cat *gamedata.Catalog,
	profileID int64,
	tankUUID string,
) ([]CrystalBattleAttr, error) {
	if cat == nil {
		return nil, errors.New("catalog unavailable")
	}
	tank, err := q.GetGarageTankByUUID(ctx, sqlcdb.GetGarageTankByUUIDParams{
		ProfileID: profileID,
		Uuid:      tankUUID,
	})
	if err != nil {
		return nil, nil
	}
	schemeID := tank.CrystalSchemeID
	if schemeID <= 0 {
		schemeID = 1
	}
	cp, err := q.GetCrystalProfile(ctx, profileID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	var boards map[string]crystalBoardData
	if err := json.Unmarshal(cp.BoardsJson, &boards); err != nil {
		return nil, err
	}
	bd, ok := boards[strconv.Itoa(int(schemeID))]
	if !ok {
		return nil, nil
	}
	items, err := q.ListInventoryItemsByProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	if err := validateCrystalBoard(cat, bd.Items, items); err != nil {
		return nil, err
	}

	attrTable, ok := cat.Table("CrystalAttrTemplate_table.xml")
	if !ok {
		return nil, errors.New("missing CrystalAttrTemplate_table.xml")
	}
	attrGroups := make(map[int][]CrystalBattleAttr)
	for _, r := range attrTable.Rows() {
		gid := atoiDef(r["nAttrGroupId"])
		at := atoiDef(r["nAttrType"])
		vt := atoiDef(r["nValueType"])
		attrGroups[gid] = append(attrGroups[gid], CrystalBattleAttr{
			AttrType:  at,
			ValueType: vt,
			Value:     r["fAttrValue"],
		})
	}

	var out []CrystalBattleAttr
	for _, cid := range bd.Items {
		if cid == 0 {
			continue
		}
		cRow, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.FormatUint(uint64(cid), 10)})
		if err != nil {
			continue
		}
		gid := atoiDef(cRow["iReuseC"])
		out = append(out, attrGroups[gid]...)
	}
	return out, nil
}
