package gamedata

import (
	"sort"
	"strconv"
)

// VIPTier represents one row from VipTemplate_table.xml.
type VIPTier struct {
	Level              int
	Points             int32
	EpKick             bool
	RdReliveTime       int
	AddExp             int
	AddCoin            int
	AddToken           int
	AddPveDrop         int
	ExtraLife          int
	VipGiftItemID      int
	ColorName          int
	AutoOnline         bool
	TenSweep           bool
	ExtraLottery       int
	ExtraThew          int
	BoosterCompeteCool int
}

// StageRewardRow represents one row from StageTemplate_table.xml.
type StageRewardRow struct {
	Stage        int
	Type         int
	Request      int
	CharLv       int
	RewardItemID int
	Count        int
}

// PresentGrant represents one reward entry row from ItemPresentTemplate_table.xml.
type PresentGrant struct {
	PresentID int
	GiveType  int // 1 = item, 2 = currency coinType (1..6)
	TargetID  int // nReuseA (itemID or coinType)
	Count     int // iCount
	TimeDays  int // iTime
	Bind      int // iBind
}

// VIPTiers returns all VIP tiers parsed from VipTemplate_table.xml sorted by Level ascending.
func (c *Catalog) VIPTiers() []VIPTier {
	if c == nil {
		return nil
	}
	tbl, ok := c.Table("VipTemplate_table.xml")
	if !ok || tbl == nil {
		return nil
	}
	rows := tbl.Rows()
	out := make([]VIPTier, 0, len(rows))
	for _, r := range rows {
		id, err := strconv.Atoi(r["nId"])
		if err != nil || id <= 0 {
			continue
		}
		out = append(out, VIPTier{
			Level:              id,
			Points:             int32(parseVIPInt(r["nPoint"], 0)),
			EpKick:             parseVIPInt(r["bEpKick"], 0) > 0,
			RdReliveTime:       parseVIPInt(r["nRdReliveTime"], 0),
			AddExp:             parseVIPInt(r["nAddExp"], 0),
			AddCoin:            parseVIPInt(r["nAddCoin"], 0),
			AddToken:           parseVIPInt(r["nAddToken"], 0),
			AddPveDrop:         parseVIPInt(r["nAddPveDrop"], 0),
			ExtraLife:          parseVIPInt(r["nExtraLife"], 0),
			VipGiftItemID:      parseVIPInt(r["nVipGift"], 0),
			ColorName:          parseVIPInt(r["nColorName"], 0),
			AutoOnline:         parseVIPInt(r["nAutoOnline"], 0) > 0,
			TenSweep:           parseVIPInt(r["nTenSweep"], 0) > 0,
			ExtraLottery:       parseVIPInt(r["nExtraLottery"], 0),
			ExtraThew:          parseVIPInt(r["nExtraThew"], 0),
			BoosterCompeteCool: parseVIPInt(r["nBoosterCompeteCoolDec"], 0),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Level < out[j].Level
	})
	return out
}

// VIPTier returns the VIPTier matching level, or false if not found.
func (c *Catalog) VIPTier(level int) (VIPTier, bool) {
	if level <= 0 {
		return VIPTier{}, false
	}
	for _, tier := range c.VIPTiers() {
		if tier.Level == level {
			return tier, true
		}
	}
	return VIPTier{}, false
}

// StageRewardsByType returns all StageTemplate_table.xml rows matching stageType sorted by Stage ascending.
func (c *Catalog) StageRewardsByType(stageType int) []StageRewardRow {
	if c == nil || stageType <= 0 {
		return nil
	}
	tbl, ok := c.Table("StageTemplate_table.xml")
	if !ok || tbl == nil {
		return nil
	}
	var out []StageRewardRow
	for _, r := range tbl.Rows() {
		if parseVIPInt(r["nType"], 0) != stageType {
			continue
		}
		stage := parseVIPInt(r["nStage"], 0)
		if stage <= 0 {
			continue
		}
		cnt := parseVIPInt(r["nCount"], 1)
		if cnt <= 0 {
			cnt = 1
		}
		out = append(out, StageRewardRow{
			Stage:        stage,
			Type:         stageType,
			Request:      parseVIPInt(r["nRequest"], 0),
			CharLv:       parseVIPInt(r["nCharLv"], 0),
			RewardItemID: parseVIPInt(r["nReward"], 0),
			Count:        cnt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Stage < out[j].Stage
	})
	return out
}

// StageReward returns a single StageTemplate_table.xml row by nStage.
func (c *Catalog) StageReward(stageID int) (StageRewardRow, bool) {
	if c == nil || stageID <= 0 {
		return StageRewardRow{}, false
	}
	row, err := c.TableRowRef("StageTemplate_table.xml", map[string]string{"nStage": strconv.Itoa(stageID)})
	if err != nil {
		return StageRewardRow{}, false
	}
	cnt := parseVIPInt(row["nCount"], 1)
	if cnt <= 0 {
		cnt = 1
	}
	return StageRewardRow{
		Stage:        stageID,
		Type:         parseVIPInt(row["nType"], 0),
		Request:      parseVIPInt(row["nRequest"], 0),
		CharLv:       parseVIPInt(row["nCharLv"], 0),
		RewardItemID: parseVIPInt(row["nReward"], 0),
		Count:        cnt,
	}, true
}

// ItemPresentGrants returns all reward entries for presentID from ItemPresentTemplate_table.xml.
func (c *Catalog) ItemPresentGrants(presentID int) []PresentGrant {
	if c == nil || presentID <= 0 {
		return nil
	}
	tbl, ok := c.Table("ItemPresentTemplate_table.xml")
	if !ok || tbl == nil {
		return nil
	}
	var out []PresentGrant
	for _, r := range tbl.Rows() {
		pid := parseVIPInt(r["nPresentId"], 0)
		if pid != presentID {
			continue
		}
		giveType := parseVIPInt(r["nGiveType"], 0)
		targetID := parseVIPInt(r["nReuseA"], 0)
		cnt := parseVIPInt(r["iCount"], 0)
		if giveType <= 0 || targetID <= 0 || cnt <= 0 {
			continue
		}
		out = append(out, PresentGrant{
			PresentID: pid,
			GiveType:  giveType,
			TargetID:  targetID,
			Count:     cnt,
			TimeDays:  parseVIPInt(r["iTime"], 0),
			Bind:      parseVIPInt(r["iBind"], 0),
		})
	}
	return out
}

func parseVIPInt(s string, def int) int {
	if s == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return v
}
