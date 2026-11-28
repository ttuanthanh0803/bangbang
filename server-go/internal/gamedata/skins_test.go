package gamedata_test

import (
	"testing"

	"github.com/bangbang/server-go/internal/gamedata"
)

func TestSkinXMLTables(t *testing.T) {
	cat, err := gamedata.Load(realDataDir(t))
	if err != nil {
		t.Fatalf("Load(realDataDir): %v", err)
	}

	chips := cat.AllSkinChipTemplates()
	if len(chips) != 192 {
		t.Fatalf("AllSkinChipTemplates len = %d, want 192", len(chips))
	}
	chip, ok := cat.SkinChipTemplate(2901001)
	if !ok {
		t.Fatal("missing SkinChipTemplate(2901001)")
	}
	if chip.Schedule != 150 || chip.CashCost != 99 || chip.TokenCost != 1 || chip.BatchCashCost != 980 || chip.BatchTokenCost != 10 {
		t.Fatalf("unexpected chip 2901001: %+v", chip)
	}

	attr, ok := cat.SkinAttrTemplate(10121)
	if !ok {
		t.Fatal("missing SkinAttrTemplate(10121)")
	}
	if attr.RepeatItemID != 3000151 || attr.RepeatItemCount != 60 {
		t.Fatalf("unexpected SkinAttrTemplate(10121): %+v", attr)
	}

	qRows := cat.SkinQualityAttrRows(10000001)
	if len(qRows) == 0 {
		t.Fatal("expected non-empty SkinQualityAttrRows(10000001)")
	}
	var foundRespawnBuff bool
	for _, r := range qRows {
		if r.ActiveType == 14 && r.SkinAttrType == 2 && r.Value == "10200629" {
			foundRespawnBuff = true
			break
		}
	}
	if !foundRespawnBuff {
		t.Fatalf("expected ActiveType=14 born_buff 10200629 in SkinQualityAttrRows(10000001), got %+v", qRows)
	}
}
