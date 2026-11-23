package economy_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

type progressionGoldenVectors struct {
	MilitaryRank map[string]struct {
		Stars      int     `json:"stars"`
		Rank       int     `json:"rank"`
		Name       string  `json:"name"`
		Attributes [][]any `json:"attributes"`
		S85Hex     string  `json:"s85_hex"`
	} `json:"military_rank"`
	BoosterAttrs map[string]struct {
		HP          int `json:"hp"`
		Attack      int `json:"attack"`
		Armor       int `json:"armor"`
		Penetration int `json:"penetration"`
		Score       int `json:"score"`
	} `json:"booster_attrs"`
	Packets struct {
		S1153Hex string `json:"s1153_hex"`
		S1160Hex string `json:"s1160_hex"`
		S1056Hex string `json:"s1056_hex"`
		S1106Hex string `json:"s1106_hex"`
		S1045Hex string `json:"s1045_hex"`
		S1104Hex string `json:"s1104_hex"`
		S1455Hex string `json:"s1455_hex"`
		S1454Hex string `json:"s1454_hex"`
	} `json:"packets"`
}

func TestProgressionGoldenParity(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "progression_vectors.json"))
	if err != nil {
		t.Fatalf("ReadFile progression_vectors.json: %v", err)
	}
	var vec progressionGoldenVectors
	if err := json.Unmarshal(raw, &vec); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	cat := loadCatalogForEconomy(t)

	for starsStr, want := range vec.MilitaryRank {
		got, err := economy.BuildMilitaryRank(cat, want.Stars)
		if err != nil {
			t.Fatalf("BuildMilitaryRank(%s): %v", starsStr, err)
		}
		if got.RankID != want.Rank || len(got.Attributes) != len(want.Attributes) {
			t.Fatalf("stars=%s got (%d, %d attrs), want (%d, %d attrs)",
				starsStr, got.RankID, len(got.Attributes), want.Rank, len(want.Attributes))
		}
		for i, wa := range want.Attributes {
			ga := got.Attributes[i]
			wAttr := int(wa[0].(float64))
			wKind := int(wa[1].(float64))
			wVal := wa[2].(string)
			wantDec, _ := pycompat.ParseDecimal(wVal)
			gotDec, _ := pycompat.ParseDecimal(ga.Value)
			if ga.AttrType != wAttr || ga.ValueType != wKind || gotDec.Cmp(wantDec) != 0 {
				t.Fatalf("stars=%s attr[%d]=%+v, want (%d,%d,%s)", starsStr, i, ga, wAttr, wKind, wVal)
			}
		}
		s85Hex := hex.EncodeToString(protocol.EncodeMilitaryStarUpdate(uint32(want.Stars))[protocol.HeaderSize:])
		if s85Hex != want.S85Hex {
			t.Fatalf("stars=%s S85=%s, want %s", starsStr, s85Hex, want.S85Hex)
		}
	}

	b1, err := economy.ComputeBoosterAttributes(cat, sqlcdb.InventoryItem{TemplateID: 4440004, Level: 1})
	if err != nil {
		t.Fatalf("ComputeBoosterAttributes lv1: %v", err)
	}
	wb1 := vec.BoosterAttrs["starter_lv1"]
	if b1.HP != wb1.HP || b1.Attack != wb1.Attack || b1.Armor != wb1.Armor || b1.Penetration != wb1.Penetration || b1.Score != wb1.Score {
		t.Fatalf("booster lv1=%+v, want %+v", b1, wb1)
	}

	b2, err := economy.ComputeBoosterAttributes(cat, sqlcdb.InventoryItem{
		TemplateID: 4440004, Level: 10, UpLevel: 2, Rank: 1, UpCost: 50, RankCost: 50,
	})
	if err != nil {
		t.Fatalf("ComputeBoosterAttributes lv10: %v", err)
	}
	wb2 := vec.BoosterAttrs["upgraded_lv10"]
	if b2.HP != wb2.HP || b2.Attack != wb2.Attack || b2.Armor != wb2.Armor || b2.Penetration != wb2.Penetration || b2.Score != wb2.Score {
		t.Fatalf("booster lv10=%+v, want %+v", b2, wb2)
	}

	if got := hex.EncodeToString(protocol.EncodeTankUpgradeFail("tank-u1", 5)[protocol.HeaderSize:]); got != vec.Packets.S1153Hex {
		t.Fatalf("S1153=%s, want %s", got, vec.Packets.S1153Hex)
	}
	if got := hex.EncodeToString(protocol.EncodeTankHaloResult(true, "tank-u1", 5500002)[protocol.HeaderSize:]); got != vec.Packets.S1160Hex {
		t.Fatalf("S1160=%s, want %s", got, vec.Packets.S1160Hex)
	}
	if got := hex.EncodeToString(protocol.EncodeBoosterActive("pet-1")[protocol.HeaderSize:]); got != vec.Packets.S1056Hex {
		t.Fatalf("S1056=%s, want %s", got, vec.Packets.S1056Hex)
	}
	if got := hex.EncodeToString(protocol.EncodeBoosterResult(31, true, "pet-1", 1, 3)[protocol.HeaderSize:]); got != vec.Packets.S1106Hex {
		t.Fatalf("S1106=%s, want %s", got, vec.Packets.S1106Hex)
	}
	if got := hex.EncodeToString(protocol.EncodeCrystalLimit(7, 14)[protocol.HeaderSize:]); got != vec.Packets.S1045Hex {
		t.Fatalf("S1045=%s, want %s", got, vec.Packets.S1045Hex)
	}
	if got := hex.EncodeToString(protocol.EncodeSettleAward(19, []protocol.AwardEntry{{TemplateID: 1010101, Count: 1}, {TemplateID: 1010102, Count: 1}})[protocol.HeaderSize:]); got != vec.Packets.S1104Hex {
		t.Fatalf("S1104=%s, want %s", got, vec.Packets.S1104Hex)
	}
	boards := []protocol.CrystalBoardView{{ID: 1, Name: "A"}, {ID: 2, Name: "B"}}
	if got := hex.EncodeToString(protocol.EncodeCrystalBoardNames(boards)[protocol.HeaderSize:]); got != vec.Packets.S1455Hex {
		t.Fatalf("S1455=%s, want %s", got, vec.Packets.S1455Hex)
	}
	if got := hex.EncodeToString(protocol.EncodeCrystalBoardDetails(boards)[protocol.HeaderSize:]); got != vec.Packets.S1454Hex {
		t.Fatalf("S1454=%s, want %s", got, vec.Packets.S1454Hex)
	}
}

func TestTankUpgradeSkinHaloE2E(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedProfileForEconomy(t, ctx, pool, "prog_tank", 0, 5000, 0)
	tankUUID := prof.SelectedTankUuid
	if err := q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
		ProfileID: prof.ProfileID, Ordinal: 0, Uuid: tankUUID, TankID: 10000001, Level: 1, OwnTime: 1700000000,
	}); err != nil {
		t.Fatalf("InsertGarageTank: %v", err)
	}

	// Collect all required strengthen + upgrade items for tank 10000001 level 1 -> 2.
	needItems := make(map[int]int32)
	maxStth := 0
	for stth := 1; stth <= 10; stth++ {
		r, err := cat.TableRow("TankStrengthenTemplate_table.xml", map[string]string{
			"nTankId": "10000001", "nTankLevel": "1", "nLevel": strconv.Itoa(stth),
		})
		if err != nil {
			break
		}
		maxStth = stth
		for i := 1; i <= 5; i++ {
			id, _ := strconv.Atoi(r[fmt.Sprintf("nItemId%d", i)])
			cnt, _ := strconv.Atoi(r[fmt.Sprintf("iItemCount%d", i)])
			if id > 0 && cnt > 0 {
				needItems[id] += int32(cnt)
			}
		}
	}
	if maxStth == 0 {
		t.Fatal("expected strengthen rows for IronMan lv1")
	}
	upRow, err := cat.TableRow("TankUpTemplate_table.xml", map[string]string{"nTankId": "10000001", "nLevel": "1"})
	if err != nil {
		t.Fatalf("TankUpTemplate lv1: %v", err)
	}
	for i := 1; i <= 5; i++ {
		id, _ := strconv.Atoi(upRow[fmt.Sprintf("nItemId%d", i)])
		cnt, _ := strconv.Atoi(upRow[fmt.Sprintf("iItemCount%d", i)])
		if id > 0 && cnt > 0 {
			needItems[id] += int32(cnt)
		}
	}
	slot := int16(0)
	for iid, cnt := range needItems {
		if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID: prof.ProfileID, Container: 3, Uuid: fmt.Sprintf("mat-%d", iid),
			TemplateID: int32(iid), Count: cnt, CreateTime: 1700000000, SlotNo: slot,
		}); err != nil {
			t.Fatalf("InsertInventoryItem mat: %v", err)
		}
		slot++
	}

	// 1. Strengthen all tiers for level 1.
	w204 := protocol.NewWriter(8 + len(tankUUID))
	w204.WritePString(tankUUID)
	w204.WriteU32(0)
	for s := 1; s <= maxStth; s++ {
		res := economy.ApplyTankUpgradeOrStrengthen(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCTankStrengthen, w204.Bytes(), false)
		if res.ErrorMsg != "" {
			t.Fatalf("C204 step %d failed: %s", s, res.ErrorMsg)
		}
	}
	// 2. Upgrade level 1 -> 2 and verify military star == 1.
	w203 := protocol.NewWriter(4 + len(tankUUID))
	w203.WritePString(tankUUID)
	resUp := economy.ApplyTankUpgradeOrStrengthen(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCTankUpgrade, w203.Bytes(), false)
	if resUp.ErrorMsg != "" {
		t.Fatalf("C203 failed: %s", resUp.ErrorMsg)
	}
	gotTank, _ := q.GetGarageTankByUUID(ctx, sqlcdb.GetGarageTankByUUIDParams{ProfileID: prof.ProfileID, Uuid: tankUUID})
	if gotTank.Level != 2 || gotTank.StthLevel != 0 {
		t.Fatalf("after C203 tank=%+v, want level=2 stth=0", gotTank)
	}
	milStamp, err := q.GetMilitaryRankStamp(ctx, prof.ProfileID)
	if err != nil || milStamp.Stars != 1 {
		t.Fatalf("military rank stamp=%+v err=%v, want stars=1", milStamp, err)
	}

	// 3. Equip Halo 5500002 (C210).
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 9, Uuid: "halo-5500002",
		TemplateID: 5500002, Count: 1, CreateTime: 1700000000, SlotNo: 0,
	}); err != nil {
		t.Fatalf("Insert halo: %v", err)
	}
	w210 := protocol.NewWriter(8 + len(tankUUID))
	w210.WritePString(tankUUID)
	w210.WriteU32(5500002)
	resHalo := economy.ApplyTankHalo(ctx, pool, cat, prof.ProfileID, w210.Bytes(), false)
	if resHalo.ErrorMsg != "" {
		t.Fatalf("C210 failed: %s", resHalo.ErrorMsg)
	}
	gotTank, _ = q.GetGarageTankByUUID(ctx, sqlcdb.GetGarageTankByUUIDParams{ProfileID: prof.ProfileID, Uuid: tankUUID})
	if gotTank.HaloID != 5500002 {
		t.Fatalf("HaloID=%d, want 5500002", gotTank.HaloID)
	}

	// 4. Equip level-look:761 on LacLongQuan (10000094) via C207, and reject level-look:762 (requires lvl 4).
	lacUUID := "tank-lac-1"
	if err := q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
		ProfileID: prof.ProfileID, Ordinal: 1, Uuid: lacUUID, TankID: 10000094, Level: 1, OwnTime: 1700000000,
	}); err != nil {
		t.Fatalf("Insert Lac tank: %v", err)
	}
	mkSkin := func(look string) []byte {
		w := protocol.NewWriter(8 + len(lacUUID) + len(look))
		w.WritePString(lacUUID)
		w.WritePString(look)
		w.WriteU8(0)
		return w.Bytes()
	}
	if res := economy.ApplyTankSkin(ctx, pool, cat, prof.ProfileID, mkSkin("level-look:761"), false); res.ErrorMsg != "" {
		t.Fatalf("C207 level-look:761 failed: %s", res.ErrorMsg)
	}
	if res := economy.ApplyTankSkin(ctx, pool, cat, prof.ProfileID, mkSkin("level-look:762"), false); res.ErrorMsg == "" {
		t.Fatal("expected level-look:762 to fail at level 1")
	}
}

func TestBoostersAndCrystalsLedgerAndConcurrency(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	// Seed with 15 vouchers, 5000 silver, starter booster + chips + strengthen material.
	prof := seedProfileForEconomy(t, ctx, pool, "bc_user", 0, 5000, 15)
	petUUID := "booster-starter-1"
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 5, Uuid: petUUID,
		TemplateID: 4440004, Count: 1, Level: 1, CreateTime: 1700000000, SlotNo: 0,
	}); err != nil {
		t.Fatalf("Insert pet: %v", err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 3, Uuid: "chip-1",
		TemplateID: 3700002, Count: 5, CreateTime: 1700000000, SlotNo: 0,
	}); err != nil {
		t.Fatalf("Insert chip: %v", err)
	}
	upRow, err := cat.TableRow("ConsumeLevelTemplate_table.xml", map[string]string{"nType": "1", "nLevel": "1"})
	if err != nil {
		t.Fatalf("ConsumeLevelTemplate (1,1): %v", err)
	}
	matID, _ := strconv.Atoi(upRow["nItemId"])
	matCnt, _ := strconv.Atoi(upRow["iItemCount"])
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 3, Uuid: "bmat-1",
		TemplateID: int32(matID), Count: int32(matCnt), CreateTime: 1700000000, SlotNo: 1,
	}); err != nil {
		t.Fatalf("Insert booster mat: %v", err)
	}

	// Equip booster (C166) + Feed chip (C156) + Strengthen (C157).
	w166 := protocol.NewWriter(2 + len(petUUID))
	w166.WritePString(petUUID)
	if res := economy.ApplyBoosterOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCBoosterEquip, w166.Bytes(), false, nil); res.ErrorMsg != "" {
		t.Fatalf("C166 failed: %s", res.ErrorMsg)
	}
	w156 := protocol.NewWriter(6)
	w156.WriteI16(0)
	w156.WriteI32(0)
	if res := economy.ApplyBoosterOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCBoosterFeed, w156.Bytes(), false, nil); res.ErrorMsg != "" {
		t.Fatalf("C156 failed: %s", res.ErrorMsg)
	}
	w157 := protocol.NewWriter(2)
	w157.WriteI16(0)
	res157 := economy.ApplyBoosterOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCBoosterStrengthen, w157.Bytes(), false, func(int) int { return 0 })
	if res157.ErrorMsg != "" {
		t.Fatalf("C157 failed: %s", res157.ErrorMsg)
	}

	// Concurrent crystal craft (C430 kind=5, cost 10 voucher from 15 voucher wallet) -> max 1 succeeds!
	w430 := protocol.NewWriter(4)
	w430.WriteU32(5)
	var wg sync.WaitGroup
	var mu sync.Mutex
	crafts := 0
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := economy.ApplyCrystalOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCCrystalCraft, w430.Bytes(), false, nil)
			if res.ErrorMsg == "" {
				mu.Lock()
				crafts++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if crafts != 1 {
		t.Fatalf("concurrent crystal craft succeeded=%d, want 1", crafts)
	}
	afterP, _ := q.GetProfileByID(ctx, prof.ProfileID)
	if afterP.Voucher != 5 {
		t.Fatalf("voucher after craft=%d, want 5", afterP.Voucher)
	}

	// Save crystal into board 1 (C424) matching its slot type, then verify selling it (C426) is blocked!
	itemsAfter, _ := q.ListInventoryItemsByProfile(ctx, prof.ProfileID)
	var ownedCrystal uint32
	for _, it := range itemsAfter {
		if it.Container == 10 && it.Count > 0 {
			ownedCrystal = uint32(it.TemplateID)
			break
		}
	}
	if ownedCrystal == 0 {
		t.Fatal("expected crafted crystal in container 10")
	}
	itRow, _ := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.FormatUint(uint64(ownedCrystal), 10)})
	cType, _ := strconv.Atoi(itRow["iReuseA"])
	posIdx := 0
	if st, ok := cat.Table("CrystalSchemeTemplate_table.xml"); ok {
		for _, r := range st.Rows() {
			tVal, _ := strconv.Atoi(r["nCrystalType"])
			pVal, _ := strconv.Atoi(r["nPosId"])
			if tVal == cType {
				posIdx = pVal
				break
			}
		}
	}
	w424 := protocol.NewWriter(124)
	w424.WriteU32(1)
	for p := 1; p <= 30; p++ {
		if p == posIdx {
			w424.WriteU32(ownedCrystal)
		} else {
			w424.WriteU32(0)
		}
	}
	if res := economy.ApplyCrystalOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCCrystalSaveBoard, w424.Bytes(), false, nil); res.ErrorMsg != "" {
		t.Fatalf("C424 save board failed: %s", res.ErrorMsg)
	}

	w426 := protocol.NewWriter(10)
	w426.WriteU32(1)
	w426.WriteU16(1)
	w426.WriteU32(ownedCrystal)
	if res := economy.ApplyCrystalOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCCrystalSell, w426.Bytes(), false, nil); res.ErrorMsg == "" {
		t.Fatal("expected selling equipped crystal in board 1 to be rejected")
	}

	// Unequip board 1 and sell crystal -> grants crystal pieces 8000024 in container 3.
	w424Empty := protocol.NewWriter(124)
	w424Empty.WriteU32(1)
	for p := 1; p <= 30; p++ {
		w424Empty.WriteU32(0)
	}
	if res := economy.ApplyCrystalOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCCrystalSaveBoard, w424Empty.Bytes(), false, nil); res.ErrorMsg != "" {
		t.Fatalf("C424 clear failed: %s", res.ErrorMsg)
	}
	if res := economy.ApplyCrystalOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCCrystalSell, w426.Bytes(), false, nil); res.ErrorMsg != "" {
		t.Fatalf("C426 sell unequipped crystal failed: %s", res.ErrorMsg)
	}
}
