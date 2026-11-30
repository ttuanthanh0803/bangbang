package gamedata

import (
	"strconv"
)

// SkinChipTemplate represents one row from TankSkinChipTemplate_table.xml.
type SkinChipTemplate struct {
	ID             int
	Schedule       int
	CashCost       int
	TokenCost      int
	BatchCashCost  int
	BatchTokenCost int
	Rate2          int
	Rate3          int
	Rate4          int
}

// SkinAttrTemplate represents one row from TankSkinAttrTemplate_table.xml.
type SkinAttrTemplate struct {
	ExternalID      int
	RepeatItemID    int
	RepeatItemCount int
	Weight          int
}

// SkinQualityAttrRow represents one row from SkinQualityAttrTemplate_table.xml.
type SkinQualityAttrRow struct {
	Row1Based    int
	TankID       int
	ActiveType   int
	SkinAttrType int
	AttrType     int
	ValueType    int
	Value        string
}

// AllSkinChipTemplates returns all rows from TankSkinChipTemplate_table.xml keyed by skin item ID.
func (c *Catalog) AllSkinChipTemplates() map[int]SkinChipTemplate {
	if c == nil {
		return nil
	}
	tbl, ok := c.Table("TankSkinChipTemplate_table.xml")
	if !ok || tbl == nil {
		return nil
	}
	rows := tbl.Rows()
	out := make(map[int]SkinChipTemplate, len(rows))
	for _, r := range rows {
		id := parseVIPInt(r["nID"], 0)
		if id <= 0 {
			continue
		}
		out[id] = SkinChipTemplate{
			ID:             id,
			Schedule:       parseVIPInt(r["nSchedule"], 150),
			CashCost:       parseVIPInt(r["nCashCost"], 99),
			TokenCost:      parseVIPInt(r["nTokenCost"], 1),
			BatchCashCost:  parseVIPInt(r["nBatchCashCost"], 980),
			BatchTokenCost: parseVIPInt(r["nBatchTokenCost"], 10),
			Rate2:          parseVIPInt(r["nSkinRate2"], 0),
			Rate3:          parseVIPInt(r["nSkinRate3"], 0),
			Rate4:          parseVIPInt(r["nSkinRate4"], 0),
		}
	}
	return out
}

// SkinChipTemplate returns the TankSkinChipTemplate_table.xml row for skinItemID.
func (c *Catalog) SkinChipTemplate(skinItemID int) (SkinChipTemplate, bool) {
	if c == nil || skinItemID <= 0 {
		return SkinChipTemplate{}, false
	}
	r, err := c.TableRowRef("TankSkinChipTemplate_table.xml", map[string]string{"nID": strconv.Itoa(skinItemID)})
	if err != nil {
		return SkinChipTemplate{}, false
	}
	return SkinChipTemplate{
		ID:             skinItemID,
		Schedule:       parseVIPInt(r["nSchedule"], 150),
		CashCost:       parseVIPInt(r["nCashCost"], 99),
		TokenCost:      parseVIPInt(r["nTokenCost"], 1),
		BatchCashCost:  parseVIPInt(r["nBatchCashCost"], 980),
		BatchTokenCost: parseVIPInt(r["nBatchTokenCost"], 10),
		Rate2:          parseVIPInt(r["nSkinRate2"], 0),
		Rate3:          parseVIPInt(r["nSkinRate3"], 0),
		Rate4:          parseVIPInt(r["nSkinRate4"], 0),
	}, true
}

// SkinAttrTemplate returns the TankSkinAttrTemplate_table.xml row for externalID.
func (c *Catalog) SkinAttrTemplate(externalID int) (SkinAttrTemplate, bool) {
	if c == nil || externalID <= 0 {
		return SkinAttrTemplate{}, false
	}
	r, err := c.TableRowRef("TankSkinAttrTemplate_table.xml", map[string]string{"nID": strconv.Itoa(externalID)})
	if err != nil {
		return SkinAttrTemplate{}, false
	}
	return SkinAttrTemplate{
		ExternalID:      externalID,
		RepeatItemID:    parseVIPInt(r["nRepeatItemId"], 0),
		RepeatItemCount: parseVIPInt(r["nItemCount"], 0),
		Weight:          parseVIPInt(r["nWeight"], 0),
	}, true
}

// SkinQualityAttrRows returns all SkinQualityAttrTemplate_table.xml rows for tankID.
func (c *Catalog) SkinQualityAttrRows(tankID int) []SkinQualityAttrRow {
	if c == nil || tankID <= 0 {
		return nil
	}
	tbl, ok := c.Table("SkinQualityAttrTemplate_table.xml")
	if !ok || tbl == nil {
		return nil
	}
	tidStr := strconv.Itoa(tankID)
	var out []SkinQualityAttrRow
	for idx, r := range tbl.Rows() {
		if r["nTankId"] != tidStr {
			continue
		}
		out = append(out, SkinQualityAttrRow{
			Row1Based:    idx + 1,
			TankID:       tankID,
			ActiveType:   parseVIPInt(r["nActiveType"], 0),
			SkinAttrType: parseVIPInt(r["nSkinAttrType"], 0),
			AttrType:     parseVIPInt(r["nAttrType"], 0),
			ValueType:    parseVIPInt(r["nValueType"], 0),
			Value:        r["fAttrValue"],
		})
	}
	return out
}
