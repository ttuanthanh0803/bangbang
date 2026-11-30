package economy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// TankOpResult captures wire frames and updated profile fields after C203/C204/C207/C210.
type TankOpResult struct {
	Frames       [][]byte
	ErrorMsg     string
	BoosterScore int
}

var approvedLevelLooks = map[int]map[string]struct {
	external      int32
	requiredLevel int
}{
	10000094: {
		"level-look:761": {761, 1},
		"level-look:762": {762, 4},
		"level-look:763": {763, 5},
	},
	10000097: {
		"level-look:791": {791, 1},
		"level-look:792": {792, 4},
		"level-look:793": {793, 5},
	},
	10000113: {
		"level-look:892": {892, 1},
		"level-look:893": {893, 4},
		"level-look:894": {894, 5},
	},
}

var supportedHalos = map[uint32]bool{
	5500002: true,
	5500004: true,
	5500005: true,
	5500006: true,
	5500007: true,
}

func decodeTankUpgradeRequest(msgID uint16, payload []byte) (string, error) {
	r := protocol.NewReader(payload)
	tankUUID, consumed, err := protocol.DecodePStringChecked(r, 200)
	if err != nil || tankUUID == "" {
		return "", errors.New("malformed tank UUID")
	}
	if msgID == protocol.MsgCTankStrengthen {
		mode, err := r.ReadU32()
		if err != nil {
			return tankUUID, errors.New("malformed upgrade request")
		}
		if mode != 0 {
			return tankUUID, errors.New("only native material strengthening is supported")
		}
		consumed += 4
	} else if msgID != protocol.MsgCTankUpgrade {
		return tankUUID, errors.New("invalid upgrade operation")
	}
	if err := protocol.CheckTrailingZeroPadding(payload, consumed); err != nil {
		return tankUUID, errors.New("malformed upgrade request")
	}
	return tankUUID, nil
}

// ApplyTankUpgradeOrStrengthen executes C204 (strengthen) or C203 (level up) atomically on Postgres.
func ApplyTankUpgradeOrStrengthen(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	msgID uint16,
	payload []byte,
	inBattle bool,
) TankOpResult {
	tankUUID, err := decodeTankUpgradeRequest(msgID, payload)
	if err != nil {
		return tankUpgradeFail(msgID, tankUUID, err.Error())
	}
	if inBattle {
		return tankUpgradeFail(msgID, tankUUID, "cannot upgrade during a battle")
	}
	if cat == nil {
		return tankUpgradeFail(msgID, tankUUID, "catalog unavailable")
	}
	if clk == nil {
		clk = clock.NewReal()
	}

	var res TankOpResult
	txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		tank, err := q.GetGarageTankByUUID(ctx, sqlcdb.GetGarageTankByUUIDParams{
			ProfileID: profileID,
			Uuid:      tankUUID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errors.New("tank is not owned")
			}
			return err
		}
		if tank.ContType != 0 {
			return errors.New("tank is unavailable or rented")
		}

		nextStrengthRow, strengthErr := cat.TableRow("TankStrengthenTemplate_table.xml", map[string]string{
			"nTankId":    strconv.Itoa(int(tank.TankID)),
			"nTankLevel": strconv.Itoa(int(tank.Level)),
			"nLevel":     strconv.Itoa(int(tank.StthLevel) + 1),
		})
		var nextLevelRow gamedata.Row
		var recipeRow gamedata.Row
		var op uint8
		if msgID == protocol.MsgCTankStrengthen {
			if strengthErr != nil {
				return errors.New("already fully strengthened at this level")
			}
			recipeRow = nextStrengthRow
			op = 4
		} else {
			if strengthErr == nil {
				return errors.New("strengthen this level first, as required by UI1")
			}
			if tank.Level >= 6 {
				return errors.New("tank is already level 6")
			}
			nextLevelRow, err = cat.TableRow("TankUpTemplate_table.xml", map[string]string{
				"nTankId": strconv.Itoa(int(tank.TankID)),
				"nLevel":  strconv.Itoa(int(tank.Level) + 1),
			})
			if err != nil {
				return errors.New("next level template missing")
			}
			upRow, err := cat.TableRow("TankUpTemplate_table.xml", map[string]string{
				"nTankId": strconv.Itoa(int(tank.TankID)),
				"nLevel":  strconv.Itoa(int(tank.Level)),
			})
			if err != nil {
				return errors.New("missing upgrade recipe")
			}
			recipeRow = upRow
			op = 2
		}

		if atoiDef(recipeRow["nWinRate1"]) != 100 {
			return errors.New("unverified success rate")
		}
		reqCosts := make(map[int]int)
		var reqIDs []int
		for i := 1; i <= 5; i++ {
			iid := atoiDef(recipeRow[fmt.Sprintf("nItemId%d", i)])
			cnt := atoiDef(recipeRow[fmt.Sprintf("iItemCount%d", i)])
			if iid > 0 && cnt > 0 {
				if _, seen := reqCosts[iid]; !seen {
					reqIDs = append(reqIDs, iid)
				}
				reqCosts[iid] += cnt
			}
		}
		if len(reqCosts) == 0 {
			return errors.New("missing upgrade recipe")
		}
		sort.Ints(reqIDs)

		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		for _, iid := range reqIDs {
			need := reqCosts[iid]
			avail := 0
			for _, it := range items {
				if int(it.TemplateID) == iid {
					avail += int(it.Count)
				}
			}
			if avail < need {
				return fmt.Errorf("not enough material %d", iid)
			}
		}

		touchedConts := make(map[int32]bool)
		for _, iid := range reqIDs {
			need := reqCosts[iid]
			for i := range items {
				it := &items[i]
				if int(it.TemplateID) != iid || need == 0 || it.Count <= 0 {
					continue
				}
				take := min(need, int(it.Count))
				it.Count -= int32(take)
				need -= take
				touchedConts[it.Container] = true
				if it.Count == 0 {
					if err := q.DeleteInventoryItem(ctx, sqlcdb.DeleteInventoryItemParams{
						ProfileID: profileID,
						Container: it.Container,
						Uuid:      it.Uuid,
					}); err != nil {
						return err
					}
				} else {
					if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
						ProfileID: profileID,
						Container: it.Container,
						Uuid:      it.Uuid,
						Count:     it.Count,
						ExtFlag:   it.ExtFlag,
					}); err != nil {
						return err
					}
				}
			}
		}

		if msgID == protocol.MsgCTankStrengthen {
			tank.StthLevel++
		} else {
			tank.Level++
			tank.StthLevel = 0
			tank.StthCount = 0
			tank.NExp = 0
			if err := grantTankLevelAwardSkinTx(ctx, q, cat, clk, profileID, int(tank.TankID), nextLevelRow, &items, touchedConts); err != nil {
				return err
			}
		}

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
		if selected {
			if err := q.UpdateProfileSelectedTankProgression(ctx, sqlcdb.UpdateProfileSelectedTankProgressionParams{
				ProfileID:        profileID,
				SelectedTankUuid: tankUUID,
				TankLevel:        tank.Level,
				TankStrength:     tank.StthLevel,
				TankExt:          tank.ExternalID,
				HaloID:           tank.HaloID,
			}); err != nil {
				return err
			}
		}

		var frames [][]byte
		contList := make([]int32, 0, len(touchedConts))
		for c := range touchedConts {
			contList = append(contList, c)
		}
		sort.SliceStable(contList, func(i, j int) bool { return contList[i] < contList[j] })
		for _, c := range contList {
			var wire []protocol.InventoryItem
			for _, it := range items {
				if it.Container == c && it.Count > 0 {
					wire = append(wire, dbItemToWire(it))
				}
			}
			frames = append(frames, protocol.EncodeFrame(
				protocol.MsgSInventoryList,
				protocol.EncodeInventoryList(uint32(c), wire, 3),
			))
		}

		if msgID == protocol.MsgCTankUpgrade {
			garage, err := q.ListGarageTanksByProfile(ctx, profileID)
			if err != nil {
				return err
			}
			stars := CountMilitaryStars(garage)
			if err := RecordMilitaryStarsTx(ctx, q, profileID, stars, clk.Now().UnixNano()); err != nil {
				return err
			}
			frames = append(frames, protocol.EncodeMilitaryStarUpdate(uint32(stars)))
		}

		if touchedConts[6] {
			if frameUpdates, fErr := RecomputeTankSkinFramesTx(ctx, q, cat, profileID, []int{int(tank.TankID)}, clk.Now().Unix()); fErr != nil {
				return fErr
			} else {
				frames = append(frames, frameUpdates...)
				if updatedTank, gErr := q.GetGarageTankByUUID(ctx, sqlcdb.GetGarageTankByUUIDParams{ProfileID: profileID, Uuid: tankUUID}); gErr == nil {
					tank.SkinFrameType = updatedTank.SkinFrameType
				}
			}
		}

		frames = append(frames, protocol.EncodeTankUpdate(dbTankToWire(tank, selected), op))
		res.Frames = frames
		return nil
	})
	if txErr != nil {
		return tankUpgradeFail(msgID, tankUUID, txErr.Error())
	}
	return res
}

// ApplyTankSkin equips or unequips an approved C207 skin/level-look on an owned permanent tank.
func ApplyTankSkin(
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
	nowSec := clk.Now().Unix()
	r := protocol.NewReader(payload)
	tankUUID, c1, err := protocol.DecodePStringChecked(r, 200)
	if err != nil || tankUUID == "" {
		return cosmeticTipTank(protocol.MsgCTankSkin, "yêu cầu đổi skin không hợp lệ")
	}
	skinUUID, c2, err := protocol.DecodePStringChecked(r, 200)
	if err != nil {
		return cosmeticTipTank(protocol.MsgCTankSkin, "yêu cầu đổi skin không hợp lệ")
	}
	container, err := r.ReadU8()
	if err != nil || protocol.CheckTrailingZeroPadding(payload, c1+c2+1) != nil {
		return cosmeticTipTank(protocol.MsgCTankSkin, "yêu cầu đổi skin không hợp lệ")
	}
	if inBattle {
		return cosmeticTipTank(protocol.MsgCTankSkin, "hãy về sảnh hoặc phòng chờ để đổi skin")
	}
	if cat == nil {
		return cosmeticTipTank(protocol.MsgCTankSkin, "catalog unavailable")
	}

	var res TankOpResult
	txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		cleanupFrames, cErr := CleanupExpiredSkinsTx(ctx, q, cat, profileID, nowSec)
		if cErr != nil {
			return cErr
		}
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		tank, err := q.GetGarageTankByUUID(ctx, sqlcdb.GetGarageTankByUUIDParams{
			ProfileID: profileID,
			Uuid:      tankUUID,
		})
		if err != nil {
			return errors.New("bạn chưa sở hữu tank này")
		}
		if container != 0 || tank.ContType != 0 {
			return errors.New("tank này hiện chưa dùng được skin")
		}

		var external int32
		if strings.HasPrefix(skinUUID, "level-look:") {
			looks, ok := approvedLevelLooks[int(tank.TankID)]
			if !ok {
				return errors.New("ngoại hình theo cấp không thuộc tank này")
			}
			spec, ok := looks[skinUUID]
			if !ok {
				return errors.New("ngoại hình theo cấp không thuộc tank này")
			}
			if int(tank.Level) < spec.requiredLevel {
				return fmt.Errorf("ngoại hình này cần tank cấp %d", spec.requiredLevel)
			}
			external = spec.external
		} else if skinUUID != "" {
			items, err := q.ListInventoryItemsByProfile(ctx, profileID)
			if err != nil {
				return err
			}
			var skinItem *sqlcdb.InventoryItem
			for i := range items {
				if items[i].Container == 6 && items[i].Uuid == skinUUID && items[i].Count > 0 {
					skinItem = &items[i]
					break
				}
			}
			if skinItem == nil {
				return errors.New("bạn chưa sở hữu skin này")
			}
			if skinItem.LifeTime > 0 && int64(skinItem.LifeTime) <= nowSec {
				return errors.New("skin này đã hết hạn")
			}
			tplType, tplTankID, ext, ok := resolveSkinItemTemplate(cat, int(skinItem.TemplateID))
			if !ok || tplType != 29 || tplTankID != int(tank.TankID) {
				return errors.New("skin không thuộc tank này")
			}
			if IsSkinBlocked(int(tank.TankID), ext) {
				return errors.New("skin này đang được bảo trì và tạm khóa sử dụng")
			}
			if !skinEffectSupported(cat, int(skinItem.TemplateID), int(tank.TankID), ext) {
				return errors.New("skin này chưa được kiểm tra tài nguyên")
			}
			external = int32(ext)
		} else {
			// Restore approved temporary visual fallback if defined in settings
			settings, sErr := q.ListProfileSettingsByProfile(ctx, profileID)
			if sErr == nil {
				for _, row := range settings {
					if row.Value != "" {
						var parsed map[string]any
						if err := json.Unmarshal([]byte(row.Value), &parsed); err == nil {
							candidates := []map[string]any{parsed}
							if origRows, ok := parsed["original_rows"].([]any); ok {
								for _, r := range origRows {
									if rm, ok := r.(map[string]any); ok {
										candidates = append(candidates, rm)
									}
								}
							}
							if origGarage, ok := parsed["original_garage"].([]any); ok {
								for _, r := range origGarage {
									if rm, ok := r.(map[string]any); ok {
										candidates = append(candidates, rm)
									}
								}
							}
							for _, c := range candidates {
								if tid, ok := c["tank_id"].(float64); ok && int(tid) == int(tank.TankID) {
									if text, ok := c["temporary_external"].(float64); ok && int(text) > 0 {
										external = int32(text)
										break
									}
								}
							}
							if external != 0 {
								break
							}
						}
					}
				}
			}
		}

		tank.ExternalID = external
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
		if selected {
			if err := q.UpdateProfileSelectedTankProgression(ctx, sqlcdb.UpdateProfileSelectedTankProgressionParams{
				ProfileID:        profileID,
				SelectedTankUuid: tankUUID,
				TankLevel:        tank.Level,
				TankStrength:     tank.StthLevel,
				TankExt:          tank.ExternalID,
				HaloID:           tank.HaloID,
			}); err != nil {
				return err
			}
		}
		res.Frames = append(cleanupFrames, protocol.EncodeTankUpdate(dbTankToWire(tank, selected), 0x0a))
		return nil
	})
	if txErr != nil {
		return cosmeticTipTank(protocol.MsgCTankSkin, txErr.Error())
	}
	return res
}

type m35SkinItemSpec struct {
	templateID int
	tankID     int
	external   int
	name       string
}

var m35SkinItemSpecs = map[int]m35SkinItemSpec{
	2903813: {2903813, 10000038, 10380, "Ghost Rider - Lục Hỏa U Linh"},
	2904014: {2904014, 10000040, 10400, "Wolverine - Kim Lang"},
	2906714: {2906714, 10000067, 10718, "Triệu Vân Lam Phong"},
	2906715: {2906715, 10000067, 10719, "Triệu Vân Tử Ảnh"},
	2904714: {2904714, 10000047, 10716, "Pikachu Tử Lôi"},
	2904813: {2904813, 10000048, 10720, "Sát Thủ Ám Dạ"},
	2907515: {2907515, 10000075, 10723, "Cơ Giáp Lữ Bố"},
}

func resolveSkinItemTemplate(cat *gamedata.Catalog, templateID int) (itemType, tankID, external int, ok bool) {
	if spec, exists := m35SkinItemSpecs[templateID]; exists {
		return 29, spec.tankID, spec.external, true
	}
	if cat == nil {
		return 0, 0, 0, false
	}
	itemRow, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{
		"nItemId": strconv.Itoa(templateID),
	})
	if err != nil {
		return 0, 0, 0, false
	}
	itemType = atoiDef(itemRow["nType"])
	tankID = atoiDef(itemRow["iReuseA"])
	external = atoiDef(itemRow["iReuseB"])
	if templateID == 2907415 && tankID == 10000074 {
		external = 3007415
	}
	return itemType, tankID, external, true
}

type tankSkinKey struct {
	tankID   int
	external int
}

var approvedOverrideSkinItems = map[tankSkinKey]map[int]bool{
	{10000107, 865}:     {2970211: true},
	{10000094, 10689}:   {2909413: true},
	{10000079, 10651}:   {2907913: true},
	{10000038, 10380}:   {2903813: true},
	{10000040, 10400}:   {2904014: true},
	{10000067, 10718}:   {2906714: true},
	{10000067, 10719}:   {2906715: true},
	{10000047, 10716}:   {2904714: true},
	{10000048, 10720}:   {2904813: true},
	{10000075, 10723}:   {2907515: true},
	{10000051, 10636}:   {2905122: true},
	{10000107, 866}:     {2970212: true},
	{10000074, 3007415}: {2907415: true},
}

var blockedSkinExts = map[tankSkinKey]bool{
	{10000008, 10142}: true,
	{10000052, 10701}: true,
	{10000074, 10701}: true,
	{10000078, 10648}: true,
}

// IsSkinBlocked reports whether a (tankID, external) cosmetic exterior is temporarily locked from battle use.
func IsSkinBlocked(tankID, external int) bool {
	return external > 0 && blockedSkinExts[tankSkinKey{tankID: tankID, external: external}]
}

func grantTankLevelAwardSkinTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	tankID int,
	nextLevelRow gamedata.Row,
	items *[]sqlcdb.InventoryItem,
	touchedConts map[int32]bool,
) error {
	if atoiDef(nextLevelRow["nAwardType1"]) != 2 {
		return nil
	}
	awardItemID := atoiDef(nextLevelRow["nAwardParam1"])
	if awardItemID <= 0 {
		return nil
	}
	itemRow, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{
		"nItemId": strconv.Itoa(awardItemID),
	})
	if err != nil {
		return nil
	}
	if atoiDef(itemRow["nType"]) != 29 || atoiDef(itemRow["nContType"]) != 6 || atoiDef(itemRow["iReuseA"]) != tankID {
		return nil
	}
	maxSlot := int16(-1)
	for _, it := range *items {
		if it.Container != 6 || it.Count <= 0 {
			continue
		}
		if int(it.TemplateID) == awardItemID {
			return nil
		}
		if it.SlotNo > maxSlot {
			maxSlot = it.SlotNo
		}
	}
	nowSec := int32(clk.Now().Unix())
	newIt := sqlcdb.InventoryItem{
		ProfileID:  profileID,
		Container:  6,
		Uuid:       fmt.Sprintf("tank-up-%s-%s", newHex8(), newHex8()),
		TemplateID: int32(awardItemID),
		ExtFlag:    1,
		Count:      1,
		CreateTime: nowSec,
		SlotNo:     maxSlot + 1,
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  newIt.ProfileID,
		Container:  newIt.Container,
		Uuid:       newIt.Uuid,
		TemplateID: newIt.TemplateID,
		ExtFlag:    newIt.ExtFlag,
		Count:      newIt.Count,
		CreateTime: newIt.CreateTime,
		SlotNo:     newIt.SlotNo,
	}); err != nil {
		return err
	}
	*items = append(*items, newIt)
	touchedConts[6] = true
	return nil
}

func isTankLevelAwardSkin(cat *gamedata.Catalog, templateID, tankID int) bool {
	if cat == nil || templateID <= 0 || tankID <= 0 {
		return false
	}
	tbl, ok := cat.Table("TankUpTemplate_table.xml")
	if !ok {
		return false
	}
	tidStr := strconv.Itoa(tankID)
	tplStr := strconv.Itoa(templateID)
	for _, row := range tbl.Rows() {
		if row["nTankId"] == tidStr && atoiDef(row["nAwardType1"]) == 2 && row["nAwardParam1"] == tplStr {
			return true
		}
	}
	return false
}

func skinEffectSupported(cat *gamedata.Catalog, templateID, tankID, external int) bool {
	if external <= 0 || IsSkinBlocked(tankID, external) {
		return false
	}
	key := tankSkinKey{tankID: tankID, external: external}
	if allowed, ok := approvedOverrideSkinItems[key]; ok {
		return allowed[templateID]
	}
	if isTankLevelAwardSkin(cat, templateID, tankID) {
		return true
	}
	if cat != nil {
		if _, ok := cat.SkinAttrTemplate(external); ok {
			return true
		}
		var raw map[string]map[string]any
		if err := json.Unmarshal(cat.SkinEffectMaps(), &raw); err == nil {
			if spec, ok := raw[strconv.Itoa(external)]; ok {
				specTank, ok := spec["tank"].(float64)
				return ok && int(specTank) == tankID
			}
		}
	}
	return false
}

// ApplyTankHalo equips or clears a verified container-9 permanent halo (C210).
func ApplyTankHalo(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	profileID int64,
	payload []byte,
	inBattle bool,
) TankOpResult {
	r := protocol.NewReader(payload)
	tankUUID, c1, err := protocol.DecodePStringChecked(r, 200)
	if err != nil || tankUUID == "" {
		return haloFail(tankUUID, 0, "yêu cầu vòng sáng không hợp lệ")
	}
	haloID, err := r.ReadU32()
	if err != nil || protocol.CheckTrailingZeroPadding(payload, c1+4) != nil {
		return haloFail(tankUUID, 0, "yêu cầu vòng sáng không hợp lệ")
	}
	if inBattle {
		return haloFail(tankUUID, haloID, "hãy về sảnh hoặc phòng chờ để đổi vòng sáng")
	}
	if haloID != 0 && !supportedHalos[haloID] {
		return haloFail(tankUUID, haloID, "vòng sáng này chưa đủ tài nguyên gốc để sử dụng")
	}
	if cat == nil {
		return haloFail(tankUUID, haloID, "catalog unavailable")
	}

	var res TankOpResult
	txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		tank, err := q.GetGarageTankByUUID(ctx, sqlcdb.GetGarageTankByUUIDParams{
			ProfileID: profileID,
			Uuid:      tankUUID,
		})
		if err != nil {
			return errors.New("bạn chưa sở hữu tank này")
		}
		if tank.ContType != 0 {
			return errors.New("chỉ trang bị vòng sáng cho tank đang sở hữu vĩnh viễn")
		}
		if haloID != 0 {
			items, err := q.ListInventoryItemsByProfile(ctx, profileID)
			if err != nil {
				return err
			}
			hasPerm := false
			hasAny := false
			for _, it := range items {
				if it.Container == 9 && uint32(it.TemplateID) == haloID && it.Count > 0 {
					hasAny = true
					if it.LifeTime == 0 {
						hasPerm = true
						break
					}
				}
			}
			if !hasAny {
				return errors.New("bạn chưa sở hữu vòng sáng này")
			}
			if !hasPerm {
				return errors.New("hiện chỉ hỗ trợ trang bị vòng sáng vĩnh viễn")
			}
			itemRow, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.FormatUint(uint64(haloID), 10)})
			if err != nil || atoiDef(itemRow["nType"]) != 55 || atoiDef(itemRow["nContType"]) != 9 {
				return errors.New("dữ liệu vòng sáng không hợp lệ")
			}
		}

		tank.HaloID = int32(haloID)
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
		if selected {
			if err := q.UpdateProfileSelectedTankProgression(ctx, sqlcdb.UpdateProfileSelectedTankProgressionParams{
				ProfileID:        profileID,
				SelectedTankUuid: tankUUID,
				TankLevel:        tank.Level,
				TankStrength:     tank.StthLevel,
				TankExt:          tank.ExternalID,
				HaloID:           tank.HaloID,
			}); err != nil {
				return err
			}
		}
		res.Frames = [][]byte{protocol.EncodeTankHaloResult(true, tankUUID, haloID)}
		return nil
	})
	if txErr != nil {
		return haloFail(tankUUID, haloID, txErr.Error())
	}
	return res
}

func dbTankToWire(g sqlcdb.GarageTank, selected bool) protocol.GarageTank {
	flag := uint32(g.ExtFlag) &^ 2
	if selected {
		flag |= 2
	}
	return protocol.GarageTank{
		UUID:            g.Uuid,
		TankID:          uint32(g.TankID),
		Level:           uint8(g.Level),
		Exp:             uint32(g.NExp),
		ExtFlag:         flag,
		StthLevel:       uint8(g.StthLevel),
		ExternalID:      uint32(g.ExternalID),
		WarCount:        uint32(g.WarCount),
		WeekWarCount:    uint32(g.WeekWarCount),
		ContType:        uint8(g.ContType),
		CashHire:        uint8(g.CashHire),
		CoinHire:        uint8(g.CoinHire),
		ExistTime:       uint32(g.ExistTime),
		HaloID:          uint32(g.HaloID),
		SkinFrameType:   uint8(g.SkinFrameType),
		OwnTime:         uint32(g.OwnTime),
		StthCount:       uint8(g.StthCount),
		ComSkillID:      uint32(g.ComSkillID),
		CrystalSchemeID: uint8(g.CrystalSchemeID),
		TalPageUUID:     g.TalPageUuid,
		ProfVal:         uint32(g.ProfVal),
		BattleGains:     g.BattleGains,
	}
}

func atoiDef(s string) int {
	v, _ := strconv.Atoi(strings.TrimSpace(s))
	return v
}

func tankUpgradeFail(msgID uint16, tankUUID, msg string) TankOpResult {
	code := uint32(3)
	if msgID == protocol.MsgCTankStrengthen {
		code = 5
	}
	return TankOpResult{
		Frames:   [][]byte{protocol.EncodeTankUpgradeFail(tankUUID, code)},
		ErrorMsg: msg,
	}
}

func cosmeticTipTank(reqMsgID uint16, msg string) TankOpResult {
	return TankOpResult{
		Frames:   [][]byte{protocol.EncodeTip(uint32(reqMsgID), msg)},
		ErrorMsg: msg,
	}
}

func haloFail(tankUUID string, haloID uint32, msg string) TankOpResult {
	return TankOpResult{
		Frames: [][]byte{
			protocol.EncodeTip(uint32(protocol.MsgCTankHalo), msg),
			protocol.EncodeTankHaloResult(false, tankUUID, haloID),
		},
		ErrorMsg: msg,
	}
}
