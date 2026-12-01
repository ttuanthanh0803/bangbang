package quest

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/gamedata"
)

//go:embed quest_vi.json
var questViJSON []byte

// Category groups quests into UI tabs.
type Category string

const (
	CategoryDaily  Category = "daily"
	CategoryMain   Category = "main"
	CategoryGrowth Category = "growth"
)

// CheckKind identifies how a quest's progress is evaluated or incremented.
type CheckKind string

const (
	CheckPvPPlay           CheckKind = "pvp_play"
	CheckPvPWin            CheckKind = "pvp_win"
	CheckRankedPlay        CheckKind = "ranked_play"
	CheckPvEWinCount       CheckKind = "pve_win_count"
	CheckPvEMapClear       CheckKind = "pve_map_clear"
	CheckShopBuy           CheckKind = "shop_buy"
	CheckStaminaBuy        CheckKind = "stamina_buy"
	CheckCharLevel         CheckKind = "char_level"
	CheckTankLevel         CheckKind = "tank_level"
	CheckBoosterLevel      CheckKind = "booster_level"
	CheckBoosterStrengthen CheckKind = "booster_strengthen"
	CheckBugleUse          CheckKind = "bugle_use"
)

// ItemReward describes an item grant from a quest.
type ItemReward struct {
	ItemID int    `json:"item_id"`
	Count  int    `json:"count"`
	Name   string `json:"name,omitempty"`
}

// Template describes a single active quest loaded from QuestTemplate_table.xml.
type Template struct {
	ID           int          `json:"id"`
	Category     Category     `json:"category"`
	PreQuestID   int          `json:"pre_quest_id,omitempty"`
	Title        string       `json:"title"`
	Desc         string       `json:"desc"`
	CheckDesc    string       `json:"check_desc"`
	CheckKind    CheckKind    `json:"check_kind"`
	CheckParam   int          `json:"check_param,omitempty"`
	Target       int          `json:"target"`
	LevelMin     int          `json:"level_min,omitempty"`
	LevelMax     int          `json:"level_max,omitempty"`
	RewardExp    int          `json:"reward_exp"`
	RewardSilver int64        `json:"reward_silver"`
	RewardFizz   int          `json:"reward_fizz"`
	Items        []ItemReward `json:"items,omitempty"`
	Heft         int          `json:"-"`
}

// DailyChestSpec describes a daily activity milestone chest.
type DailyChestSpec struct {
	Milestone int   `json:"milestone"`
	Silver    int64 `json:"silver"`
	Voucher   int64 `json:"voucher"`
}

// DailyChestMilestones are the 5 daily activity milestones.
var DailyChestMilestones = []DailyChestSpec{
	{Milestone: 20, Silver: 1500, Voucher: 20},
	{Milestone: 40, Silver: 3000, Voucher: 40},
	{Milestone: 60, Silver: 5000, Voucher: 60},
	{Milestone: 80, Silver: 8000, Voucher: 80},
	{Milestone: 100, Silver: 12000, Voucher: 120},
}

type viEntry struct {
	Name      string `json:"n"`
	Desc      string `json:"d"`
	CheckDesc string `json:"c"`
}

var fallbackVi = map[int]viEntry{
	1003: {Name: "Nạp Tinh Lực", Desc: "Mua thể lực 1 lần trong ngày.", CheckDesc: "Mua thể lực 1 lần"},
	1004: {Name: "Mua Sắm", Desc: "Mua 1 vật phẩm bất kỳ trong Cửa hàng.", CheckDesc: "Mua 1 vật phẩm"},
	1009: {Name: "Đấu So Tài", Desc: "Tham gia 3 trận Đấu Thường (So Tài) bất kỳ.", CheckDesc: "Tham gia 3 trận So Tài"},
	1010: {Name: "Chiến Thắng So Tài", Desc: "Giành chiến thắng 1 trận Đấu Thường (So Tài).", CheckDesc: "Thắng 1 trận So Tài"},
	1013: {Name: "Phụ Bản Thường", Desc: "Vượt ải PvE thành công 6 lần trong ngày.", CheckDesc: "Vượt ải PvE 6 lần"},
	1014: {Name: "Cuồng Nhân Phụ Bản", Desc: "Vượt ải PvE thành công 15 lần trong ngày.", CheckDesc: "Vượt ải PvE 15 lần"},
	1017: {Name: "Đại Chiến Xếp Hạng", Desc: "Tham gia 1 trận Đấu Xếp Hạng.", CheckDesc: "Tham gia 1 trận Xếp Hạng"},
	8007: {Name: "Nhiệt Huyết Diệt Địch", Desc: "Tham gia 1 trận Đấu Thường (So Tài) với người chơi hoặc bot.", CheckDesc: "Hoàn thành 1 trận So Tài"},
	4701:  {Name: "Chúa Tể Chiến Tranh", Desc: "Tham gia chiến đấu để nâng cấp nhân vật lên cấp 6.", CheckDesc: "Đạt cấp nhân vật 6"},
}

// Catalog holds all active quest templates indexed by ID.
type Catalog struct {
	List []Template
	ByID map[int]Template
}

// BuildCatalog parses QuestTemplate_table.xml from gd and returns the supported active quests.
func BuildCatalog(gd *gamedata.Catalog) *Catalog {
	out := &Catalog{
		ByID: make(map[int]Template),
	}
	if gd == nil {
		return out
	}
	tbl, ok := gd.Table("QuestTemplate_table.xml")
	if !ok || tbl == nil {
		return out
	}

	var viMap map[string]viEntry
	_ = json.Unmarshal(questViJSON, &viMap)

	var rawList []Template
	for _, row := range tbl.Rows() {
		if row["nShow"] != "1" {
			continue
		}
		qid, err := strconv.Atoi(row["nQuestId"])
		if err != nil || qid <= 0 {
			continue
		}
		ntype, _ := strconv.Atoi(row["nType"])
		var cat Category
		switch ntype {
		case 1:
			cat = CategoryDaily
		case 3:
			cat = CategoryMain
		case 4:
			cat = CategoryGrowth
		default:
			continue
		}

		ct, _ := strconv.Atoi(row["nCheckType"])
		cid, _ := strconv.Atoi(row["nCheckId"])
		cc, _ := strconv.Atoi(row["nCheckCount"])
		if cc <= 0 {
			cc = 1
		}

		kind, param, ok := mapCheckKind(qid, ntype, ct, cid)
		if !ok {
			continue
		}

		preID, _ := strconv.Atoi(row["szPreQuestId"])
		lvlMin, _ := strconv.Atoi(row["nLevelMin"])
		lvlMax, _ := strconv.Atoi(row["nLevelMax"])
		exp, _ := strconv.Atoi(row["nRewardExp"])
		gold, _ := strconv.ParseInt(row["nRewardGolden"], 10, 64)
		fizz, _ := strconv.Atoi(row["iFizz"])
		heft, _ := strconv.Atoi(row["nHeft"])

		var items []ItemReward
		for idx := 1; idx <= 5; idx++ {
			idStr := row[fmt.Sprintf("nItemId%d", idx)]
			cntStr := row[fmt.Sprintf("nItemCount%d", idx)]
			itemID, err1 := strconv.Atoi(idStr)
			itemCnt, err2 := strconv.Atoi(cntStr)
			if err1 == nil && err2 == nil && itemID > 0 && itemCnt > 0 {
				items = append(items, ItemReward{
					ItemID: itemID,
					Count:  itemCnt,
					Name:   resolveItemName(gd, itemID),
				})
			}
		}

		title := strings.TrimSpace(row["szName"])
		desc := strings.TrimSpace(row["szDesc"])
		cdesc := strings.TrimSpace(row["szCheckDesc"])
		if fb, hasFB := fallbackVi[qid]; hasFB {
			if fb.Name != "" {
				title = fb.Name
			}
			if fb.Desc != "" {
				desc = fb.Desc
			}
			if fb.CheckDesc != "" {
				cdesc = fb.CheckDesc
			}
		} else if v, hasV := viMap[strconv.Itoa(qid)]; hasV {
			if v.Name != "" {
				title = v.Name
			}
			if v.Desc != "" {
				desc = v.Desc
			}
			if v.CheckDesc != "" {
				cdesc = v.CheckDesc
			}
		}

		tpl := Template{
			ID:           qid,
			Category:     cat,
			PreQuestID:   preID,
			Title:        title,
			Desc:         desc,
			CheckDesc:    cdesc,
			CheckKind:    kind,
			CheckParam:   param,
			Target:       cc,
			LevelMin:     lvlMin,
			LevelMax:     lvlMax,
			RewardExp:    exp,
			RewardSilver: gold,
			RewardFizz:   fizz,
			Items:        items,
			Heft:         heft,
		}
		rawList = append(rawList, tpl)
		out.ByID[qid] = tpl
	}

	// Clear PreQuestID references that point outside our supported catalog so no chain is deadlocked.
	for i := range rawList {
		if rawList[i].PreQuestID != 0 {
			if _, exists := out.ByID[rawList[i].PreQuestID]; !exists {
				rawList[i].PreQuestID = 0
				out.ByID[rawList[i].ID] = rawList[i]
			}
		}
	}

	catOrder := map[Category]int{CategoryDaily: 0, CategoryMain: 1, CategoryGrowth: 2}
	sort.SliceStable(rawList, func(i, j int) bool {
		if rawList[i].Category != rawList[j].Category {
			return catOrder[rawList[i].Category] < catOrder[rawList[j].Category]
		}
		if rawList[i].Category == CategoryMain && rawList[i].Heft != rawList[j].Heft {
			return rawList[i].Heft > rawList[j].Heft
		}
		return rawList[i].ID < rawList[j].ID
	})

	out.List = rawList
	return out
}

func mapCheckKind(qid, ntype, ct, cid int) (CheckKind, int, bool) {
	switch ct {
	case 49:
		return CheckShopBuy, 0, true
	case 75:
		return CheckStaminaBuy, 0, true
	case 74:
		return CheckPvEWinCount, 0, true
	case 63:
		if cid > 0 {
			return CheckPvEMapClear, cid, true
		}
	case 46:
		if _, isNorm := modes.PvECityIDs[cid]; isNorm {
			return CheckPvEMapClear, cid, true
		}
		if _, isHard := modes.HardToNormalMap[cid]; isHard {
			return CheckPvEMapClear, cid, true
		}
	case 24:
		return CheckCharLevel, 0, true
	case 36:
		return CheckTankLevel, 0, true
	case 64:
		return CheckBoosterLevel, 0, true
	case 65:
		return CheckBoosterStrengthen, 0, true
	case 59:
		if cid > 0 {
			return CheckBugleUse, cid, true
		}
	case 1:
		if cid == 2 {
			return CheckPvPWin, 0, true
		}
	case 5:
		if cid == 2 {
			return CheckPvPPlay, 0, true
		}
		if cid == 5 {
			return CheckRankedPlay, 0, true
		}
		if ntype == 4 && cid == 0 {
			if qid >= 9907200 && qid < 9907300 {
				return CheckCharLevel, 0, true
			}
			if qid >= 9907300 && qid < 9907400 {
				return CheckTankLevel, 0, true
			}
		}
	}
	return "", 0, false
}

func resolveItemName(gd *gamedata.Catalog, itemID int) string {
	if gd == nil {
		return fmt.Sprintf("Vật phẩm #%d", itemID)
	}
	if row, err := gd.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(itemID)}); err == nil {
		if name := strings.TrimSpace(row["szName"]); name != "" {
			return name
		}
	}
	return fmt.Sprintf("Vật phẩm #%d", itemID)
}
