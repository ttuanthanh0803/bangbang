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

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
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
	if res := economy.ApplyTankSkin(ctx, pool, cat, nil, prof.ProfileID, mkSkin("level-look:761"), false); res.ErrorMsg != "" {
		t.Fatalf("C207 level-look:761 failed: %s", res.ErrorMsg)
	}
	if res := economy.ApplyTankSkin(ctx, pool, cat, nil, prof.ProfileID, mkSkin("level-look:762"), false); res.ErrorMsg == "" {
		t.Fatal("expected level-look:762 to fail at level 1")
	}

	// 5. Upgrade IronMan (10000001) from level 3 -> 4 and verify level-award skin 2900111 is granted and equippable.
	ironLv3UUID := "tank-iron-lv3"
	if err := q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
		ProfileID: prof.ProfileID, Ordinal: 2, Uuid: ironLv3UUID, TankID: 10000001, Level: 3, OwnTime: 1700000000,
	}); err != nil {
		t.Fatalf("Insert IronMan lv3: %v", err)
	}
	lv3Needs := make(map[int]int32)
	lv3MaxStth := 0
	for stth := 1; stth <= 10; stth++ {
		r, err := cat.TableRow("TankStrengthenTemplate_table.xml", map[string]string{
			"nTankId": "10000001", "nTankLevel": "3", "nLevel": strconv.Itoa(stth),
		})
		if err != nil {
			break
		}
		lv3MaxStth = stth
		for i := 1; i <= 5; i++ {
			id, _ := strconv.Atoi(r[fmt.Sprintf("nItemId%d", i)])
			cnt, _ := strconv.Atoi(r[fmt.Sprintf("iItemCount%d", i)])
			if id > 0 && cnt > 0 {
				lv3Needs[id] += int32(cnt)
			}
		}
	}
	up3Row, err := cat.TableRow("TankUpTemplate_table.xml", map[string]string{"nTankId": "10000001", "nLevel": "3"})
	if err != nil {
		t.Fatalf("TankUpTemplate lv3: %v", err)
	}
	for i := 1; i <= 5; i++ {
		id, _ := strconv.Atoi(up3Row[fmt.Sprintf("nItemId%d", i)])
		cnt, _ := strconv.Atoi(up3Row[fmt.Sprintf("iItemCount%d", i)])
		if id > 0 && cnt > 0 {
			lv3Needs[id] += int32(cnt)
		}
	}
	for iid, cnt := range lv3Needs {
		if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
			ProfileID: prof.ProfileID, Container: 3, Uuid: fmt.Sprintf("mat-lv3-%d", iid),
			TemplateID: int32(iid), Count: cnt, CreateTime: 1700000000, SlotNo: slot,
		}); err != nil {
			t.Fatalf("InsertInventoryItem lv3 mat: %v", err)
		}
		slot++
	}
	w204Lv3 := protocol.NewWriter(8 + len(ironLv3UUID))
	w204Lv3.WritePString(ironLv3UUID)
	w204Lv3.WriteU32(0)
	for s := 1; s <= lv3MaxStth; s++ {
		if res := economy.ApplyTankUpgradeOrStrengthen(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCTankStrengthen, w204Lv3.Bytes(), false); res.ErrorMsg != "" {
			t.Fatalf("C204 lv3 step %d failed: %s", s, res.ErrorMsg)
		}
	}
	w203Lv3 := protocol.NewWriter(4 + len(ironLv3UUID))
	w203Lv3.WritePString(ironLv3UUID)
	resUp4 := economy.ApplyTankUpgradeOrStrengthen(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCTankUpgrade, w203Lv3.Bytes(), false)
	if resUp4.ErrorMsg != "" {
		t.Fatalf("C203 lv3->4 failed: %s", resUp4.ErrorMsg)
	}
	invItems, err := q.ListInventoryItemsByProfile(ctx, prof.ProfileID)
	if err != nil {
		t.Fatalf("ListInventoryItemsByProfile: %v", err)
	}
	var skin2900111UUID string
	for _, it := range invItems {
		if it.Container == 6 && it.TemplateID == 2900111 && it.Count > 0 {
			skin2900111UUID = it.Uuid
			break
		}
	}
	if skin2900111UUID == "" {
		t.Fatal("expected tank level 4 upgrade to grant skin 2900111 in container 6")
	}
	hasCont6Frame := false
	for _, fr := range resUp4.Frames {
		if len(fr) >= protocol.HeaderSize && protocol.FrameMsgID(fr) == protocol.MsgSInventoryList {
			r := protocol.NewReader(fr[protocol.HeaderSize:])
			if cont, err := r.ReadU32(); err == nil && cont == 6 {
				hasCont6Frame = true
				break
			}
		}
	}
	if !hasCont6Frame {
		t.Fatal("expected MsgSInventoryList for container 6 after granting level-4 skin")
	}
	w207 := protocol.NewWriter(8 + len(ironLv3UUID) + len(skin2900111UUID))
	w207.WritePString(ironLv3UUID)
	w207.WritePString(skin2900111UUID)
	w207.WriteU8(0)
	if res := economy.ApplyTankSkin(ctx, pool, cat, nil, prof.ProfileID, w207.Bytes(), false); res.ErrorMsg != "" {
		t.Fatalf("C207 equip level-4 skin 2900111 failed: %s", res.ErrorMsg)
	}
	gotIron4, _ := q.GetGarageTankByUUID(ctx, sqlcdb.GetGarageTankByUUIDParams{ProfileID: prof.ProfileID, Uuid: ironLv3UUID})
	if gotIron4.ExternalID != 124 {
		t.Fatalf("IronMan lv4 ExternalID=%d, want 124", gotIron4.ExternalID)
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

func TestMultiBoardCrystalSellingParity(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedProfileForEconomy(t, ctx, pool, "cryst_sell_user", 0, 1000, 0)
	cID := uint32(5610101)
	itRow, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.FormatUint(uint64(cID), 10)})
	if err != nil {
		t.Fatalf("ItemTemplate for %d: %v", cID, err)
	}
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
	if posIdx == 0 {
		t.Fatalf("no pos found for crystal type %d", cType)
	}

	// Player owns 2 of crystal cID in container 10.
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 10, Uuid: "crystal-test-1",
		TemplateID: int32(cID), Count: 2, CreateTime: 1700000000, SlotNo: 0,
	}); err != nil {
		t.Fatalf("Insert crystal: %v", err)
	}

	// Save crystal in Board 1 at posIdx.
	wBoard1 := protocol.NewWriter(124)
	wBoard1.WriteU32(1)
	for p := 1; p <= 30; p++ {
		if p == posIdx {
			wBoard1.WriteU32(cID)
		} else {
			wBoard1.WriteU32(0)
		}
	}
	if res := economy.ApplyCrystalOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCCrystalSaveBoard, wBoard1.Bytes(), false, nil); res.ErrorMsg != "" {
		t.Fatalf("C424 save board 1 failed: %s", res.ErrorMsg)
	}

	// Save SAME crystal in Board 2 at posIdx (both boards use 1 of cID).
	wBoard2 := protocol.NewWriter(124)
	wBoard2.WriteU32(2)
	for p := 1; p <= 30; p++ {
		if p == posIdx {
			wBoard2.WriteU32(cID)
		} else {
			wBoard2.WriteU32(0)
		}
	}
	if res := economy.ApplyCrystalOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCCrystalSaveBoard, wBoard2.Bytes(), false, nil); res.ErrorMsg != "" {
		t.Fatalf("C424 save board 2 failed: %s", res.ErrorMsg)
	}

	// Parity Check: Player owns 2, Board 1 uses 1, Board 2 uses 1.
	// Reserved count is max(1, 1) = 1 (NOT 1 + 1 = 2).
	// Player should be allowed to sell 1 spare crystal!
	wSell1 := protocol.NewWriter(10)
	wSell1.WriteU32(1)
	wSell1.WriteU16(1)
	wSell1.WriteU32(cID)
	resSell1 := economy.ApplyCrystalOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCCrystalSell, wSell1.Bytes(), false, nil)
	if resSell1.ErrorMsg != "" {
		t.Fatalf("expected selling 1 spare crystal to succeed across 2 boards, got error: %s", resSell1.ErrorMsg)
	}

	// Selling again should fail because the 1 remaining crystal is reserved by the boards.
	resSell2 := economy.ApplyCrystalOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCCrystalSell, wSell1.Bytes(), false, nil)
	if resSell2.ErrorMsg == "" {
		t.Fatal("expected selling the last reserved crystal to be rejected")
	}

	// Verify BuildCrystalBattleAttributes extracts board 1 attributes.
	tankUUID := prof.SelectedTankUuid
	if err := q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
		ProfileID: prof.ProfileID, Ordinal: 0, Uuid: tankUUID, TankID: 10000001, Level: 1, CrystalSchemeID: 1, OwnTime: 1700000000,
	}); err != nil {
		t.Fatalf("InsertGarageTank: %v", err)
	}
	attrs, err := economy.BuildCrystalBattleAttributes(ctx, q, cat, prof.ProfileID, tankUUID)
	if err != nil {
		t.Fatalf("BuildCrystalBattleAttributes: %v", err)
	}
	if len(attrs) == 0 {
		t.Fatalf("expected battle crystal attributes for board 1, got 0")
	}
}

func TestBoosterStarterAndScore(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedProfileForEconomy(t, ctx, pool, "booster_starter_user", 0, 5000, 0)

	// 1. Ensure booster starter grants 4440004 lvl 1 and 10x 3700002.
	if err := economy.EnsureBoosterStarter(ctx, pool, cat, clk, prof.ProfileID); err != nil {
		t.Fatalf("EnsureBoosterStarter: %v", err)
	}
	items, err := q.ListInventoryItemsByProfile(ctx, prof.ProfileID)
	if err != nil {
		t.Fatalf("ListInventoryItems: %v", err)
	}
	var starterPet *sqlcdb.InventoryItem
	var chips *sqlcdb.InventoryItem
	for i := range items {
		if items[i].Container == 5 && items[i].TemplateID == 4440004 {
			starterPet = &items[i]
		}
		if items[i].Container == 3 && items[i].TemplateID == 3700002 {
			chips = &items[i]
		}
	}
	if starterPet == nil || starterPet.Level != 1 || starterPet.Count != 1 {
		t.Fatalf("starter pet=%+v, want lvl 1 count 1 in cont 5", starterPet)
	}
	if chips == nil || chips.Count != 10 {
		t.Fatalf("chips=%+v, want count 10 in cont 3", chips)
	}

	// Second call must be idempotent no-op.
	if err := economy.EnsureBoosterStarter(ctx, pool, cat, clk, prof.ProfileID); err != nil {
		t.Fatalf("EnsureBoosterStarter idempotent: %v", err)
	}

	// 2. Equip starter pet and check score.
	w166 := protocol.NewWriter(2 + len(starterPet.Uuid))
	w166.WritePString(starterPet.Uuid)
	resEquip := economy.ApplyBoosterOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCBoosterEquip, w166.Bytes(), false, nil)
	if resEquip.ErrorMsg != "" {
		t.Fatalf("C166 equip failed: %s", resEquip.ErrorMsg)
	}
	score, err := economy.GetActiveBoosterScore(ctx, q, cat, prof.ProfileID)
	if err != nil {
		t.Fatalf("GetActiveBoosterScore: %v", err)
	}
	if score != 1162 {
		t.Fatalf("booster score=%d, want 1162", score)
	}
	if resEquip.BoosterScore != 1162 {
		t.Fatalf("resEquip.BoosterScore=%d, want 1162", resEquip.BoosterScore)
	}

	// 3. Test ApplyBoosterFlat.
	bAttrs, err := economy.ComputeBoosterAttributes(cat, *starterPet)
	if err != nil {
		t.Fatalf("ComputeBoosterAttributes: %v", err)
	}
	stats := make(map[string]*apd.Decimal)
	economy.ApplyBoosterFlat(stats, bAttrs)
	if stats["iHp"].String() != "345" || stats["iAttack"].String() != "92" || stats["iArmor"].String() != "66" || stats["iCentesis"].String() != "18" {
		t.Fatalf("ApplyBoosterFlat stats=%+v, want hp 345 atk 92 arm 66 pen 18", stats)
	}
}

func TestMilitaryRankCombatParity(t *testing.T) {
	t.Parallel()
	cat := loadCatalogForEconomy(t)
	m50, err := economy.BuildMilitaryRank(cat, 50)
	if err != nil {
		t.Fatalf("BuildMilitaryRank(50): %v", err)
	}
	stats := make(map[string]*apd.Decimal)
	economy.ApplyMilitaryFlat(stats, m50)
	if stats["iAttack"].String() != "18.4" || stats["iArmor"].String() != "18.8" || stats["iHp"].String() != "240" {
		t.Fatalf("ApplyMilitaryFlat=%+v, want atk 18.4 arm 18.8 hp 240", stats)
	}
	cdRate := economy.MilitaryCooldownRate(m50)
	if cdRate.String() != "-0.005" {
		t.Fatalf("MilitaryCooldownRate=%s, want -0.005", cdRate.String())
	}
}

func TestMsgCExchangeCrystalParity(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedProfileForEconomy(t, ctx, pool, "exchange_crystal_user", 1000, 1000, 0)

	// 1. Seed 10x 3000051 (Hoàng ngọc) in container 3, slot 0
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  prof.ProfileID,
		Container:  3,
		Uuid:       "hoangngoc-1",
		TemplateID: 3000051,
		ExtFlag:    1,
		Count:      10,
		CreateTime: 1700000000,
		SlotNo:     0,
	}); err != nil {
		t.Fatalf("InsertInventoryItem: %v", err)
	}

	// 2. Build C155 packet: recipe 62 (5x 3000051 + 50 silver -> 1x 3000052)
	// count=1, recipe=62, amount=1, coins=1, coinType=2, coinVal=50
	w155 := protocol.NewWriter(32)
	w155.WriteU16(1)
	w155.WriteU32(62)
	w155.WriteU32(1)
	w155.WriteU16(1)
	w155.WriteU32(2)
	w155.WriteI32(50)
	// Add 6 zero bytes to match 8-byte trailer alignment (total consumed=20, payload=26)
	w155.WriteBytes(make([]byte, 6))

	res := economy.ApplyCrystalOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCExchangeCrystal, w155.Bytes(), false, nil)
	if res.ErrorMsg != "" {
		t.Fatalf("ApplyCrystalOp C155 generic exchange failed: %v", res.ErrorMsg)
	}

	// Verify inventory: 3000051 should have 5 left, 3000052 should have 1
	items, err := q.ListInventoryItemsByProfile(ctx, prof.ProfileID)
	if err != nil {
		t.Fatalf("ListInventoryItemsByProfile: %v", err)
	}
	var count51, count52 int32
	for _, it := range items {
		if it.TemplateID == 3000051 {
			count51 += it.Count
		}
		if it.TemplateID == 3000052 {
			count52 += it.Count
		}
	}
	if count51 != 5 {
		t.Fatalf("expected 5x 3000051 left, got %d", count51)
	}
	if count52 != 1 {
		t.Fatalf("expected 1x 3000052 awarded, got %d", count52)
	}

	// Verify wallet: 50 silver deducted (1000 - 50 = 950)
	updatedProf, err := q.GetProfileByID(ctx, prof.ProfileID)
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	if updatedProf.Silver != 950 {
		t.Fatalf("expected 950 silver left, got %d", updatedProf.Silver)
	}

	// 3. Test insufficient materials: try to exchange 2x (needs 10x 3000051, but only 5 left)
	w155Ex := protocol.NewWriter(32)
	w155Ex.WriteU16(1)
	w155Ex.WriteU32(62)
	w155Ex.WriteU32(2)
	w155Ex.WriteU16(1)
	w155Ex.WriteU32(2)
	w155Ex.WriteI32(100)
	w155Ex.WriteBytes(make([]byte, 6))

	resFail := economy.ApplyCrystalOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCExchangeCrystal, w155Ex.Bytes(), false, nil)
	if resFail.ErrorMsg != "không đủ vật phẩm" {
		t.Fatalf("expected 'không đủ vật phẩm', got %q", resFail.ErrorMsg)
	}

	// 4. Test modern crystal conversion: recipe 2927 (200x 8000024 -> 1x 5640101 Lv4 crystal)
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  prof.ProfileID,
		Container:  3,
		Uuid:       "pieces-1",
		TemplateID: 8000024,
		ExtFlag:    1,
		Count:      210,
		CreateTime: 1700000000,
		SlotNo:     2,
	}); err != nil {
		t.Fatalf("InsertInventoryItem pieces: %v", err)
	}

	wModern := protocol.NewWriter(18)
	wModern.WriteU16(1)
	wModern.WriteU32(2927)
	wModern.WriteU32(1)
	wModern.WriteU16(0)
	wModern.WriteBytes(make([]byte, 6)) // 6 bytes padding so (6+12+6) % 8 == 0

	resModern := economy.ApplyCrystalOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCExchangeCrystal, wModern.Bytes(), false, nil)
	if resModern.ErrorMsg != "" {
		t.Fatalf("ApplyCrystalOp C155 modern crystal failed: %v", resModern.ErrorMsg)
	}

	// Verify pieces deducted (210 - 200 = 10) and crystal 5640101 added to container 10
	itemsAfter, _ := q.ListInventoryItemsByProfile(ctx, prof.ProfileID)
	var piecesCount, crystalCount int32
	for _, it := range itemsAfter {
		if it.TemplateID == 8000024 {
			piecesCount += it.Count
		}
		if it.TemplateID == 5640101 && it.Container == 10 {
			crystalCount += it.Count
		}
	}
	if piecesCount != 10 {
		t.Fatalf("expected 10 pieces left, got %d", piecesCount)
	}
	if crystalCount != 1 {
		t.Fatalf("expected 1 modern crystal awarded in container 10, got %d", crystalCount)
	}
}

func encodeSplitPayload(container uint32, slots ...int16) []byte {
	w := protocol.NewWriter(6 + 2*len(slots))
	w.WriteU32(container)
	w.WriteU16(uint16(len(slots)))
	for _, s := range slots {
		w.WriteI16(s)
	}
	return w.Bytes()
}

func TestBoosterSplitItem(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedProfileForEconomy(t, ctx, pool, "split_user", 0, 0, 0)
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 5, Uuid: "pet-active",
		TemplateID: 4440004, Count: 1, Level: 1, CreateTime: 1700000000, SlotNo: 0,
	}); err != nil {
		t.Fatalf("Insert active pet: %v", err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 5, Uuid: "pet-h1",
		TemplateID: 4100000, Count: 1, Level: 1, CreateTime: 1700000000, SlotNo: 1,
	}); err != nil {
		t.Fatalf("Insert h1 pet: %v", err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 5, Uuid: "pet-h2",
		TemplateID: 4100900, Count: 1, Level: 1, CreateTime: 1700000000, SlotNo: 2,
	}); err != nil {
		t.Fatalf("Insert h2 pet: %v", err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 5, Uuid: "pet-locked",
		TemplateID: 4100000, Count: 1, Level: 1, ExtFlag: 2, CreateTime: 1700000000, SlotNo: 3,
	}); err != nil {
		t.Fatalf("Insert locked pet: %v", err)
	}

	// Equip pet-active.
	w166 := protocol.NewWriter(2 + len("pet-active"))
	w166.WritePString("pet-active")
	if res := economy.ApplyBoosterOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCBoosterEquip, w166.Bytes(), false, nil); res.ErrorMsg != "" {
		t.Fatalf("equip failed: %s", res.ErrorMsg)
	}

	// Splitting equipped or locked booster must fail.
	if res := economy.ApplyBoosterOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCSplitItem, encodeSplitPayload(5, 0), false, nil); res.ErrorMsg == "" {
		t.Fatal("expected error splitting active booster")
	}
	if res := economy.ApplyBoosterOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCSplitItem, encodeSplitPayload(5, 3), false, nil); res.ErrorMsg == "" {
		t.Fatal("expected error splitting locked booster")
	}

	// Split unequipped pet-h1 (slot 1 -> H1=4030001) and pet-h2 (slot 2 -> H2=4030002).
	res := economy.ApplyBoosterOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCSplitItem, encodeSplitPayload(5, 1, 2), false, func(n int) int {
		return n - 1 // always pick max (2 fragments each)
	})
	if res.ErrorMsg != "" {
		t.Fatalf("split failed: %s", res.ErrorMsg)
	}

	var saw1103, saw1100, saw1104, saw1501 bool
	for _, fr := range res.Frames {
		if len(fr) < 4 {
			continue
		}
		msgID := uint16(fr[2]) | uint16(fr[3])<<8
		switch msgID {
		case protocol.MsgSInventoryDelete:
			saw1103 = true
		case protocol.MsgSInventoryList:
			saw1100 = true
		case protocol.MsgSSettleAward:
			saw1104 = true
		case protocol.MsgSTip:
			saw1501 = true
		}
	}
	if !saw1103 || !saw1100 || !saw1104 || saw1501 {
		t.Fatalf("expected S1103, S1100, S1104 without S1501 tip, got delete=%v list=%v award=%v tip=%v", saw1103, saw1100, saw1104, saw1501)
	}

	itemsAfter, err := q.ListInventoryItemsByProfile(ctx, prof.ProfileID)
	if err != nil {
		t.Fatalf("ListInventoryItemsByProfile: %v", err)
	}
	var h1Count, h2Count int32
	for _, it := range itemsAfter {
		if it.Uuid == "pet-h1" || it.Uuid == "pet-h2" {
			t.Fatalf("expected split booster %s to be deleted", it.Uuid)
		}
		if it.Container == 3 && it.TemplateID == 4030001 {
			h1Count += it.Count
		}
		if it.Container == 3 && it.TemplateID == 4030002 {
			h2Count += it.Count
		}
	}
	if h1Count != 2 || h2Count != 2 {
		t.Fatalf("expected 2x 4030001 and 2x 4030002, got h1=%d h2=%d", h1Count, h2Count)
	}
}

func TestBoosterFeedConsumesFullStack(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedProfileForEconomy(t, ctx, pool, "feed_stack_user", 0, 0, 0)
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 5, Uuid: "pet-feed-stack",
		TemplateID: 4440004, Count: 1, Level: 1, CreateTime: 1700000000, SlotNo: 0,
	}); err != nil {
		t.Fatalf("Insert pet: %v", err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 3, Uuid: "chip-stack-10",
		TemplateID: 3700002, Count: 10, CreateTime: 1700000000, SlotNo: 0,
	}); err != nil {
		t.Fatalf("Insert chip stack: %v", err)
	}

	w156 := protocol.NewWriter(6)
	w156.WriteI16(0)
	w156.WriteI32(0)
	res := economy.ApplyBoosterOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCBoosterFeed, w156.Bytes(), false, nil)
	if res.ErrorMsg != "" {
		t.Fatalf("C156 failed: %s", res.ErrorMsg)
	}

	itemsAfter, err := q.ListInventoryItemsByProfile(ctx, prof.ProfileID)
	if err != nil {
		t.Fatalf("ListInventoryItemsByProfile: %v", err)
	}
	var petItem *sqlcdb.InventoryItem
	for i := range itemsAfter {
		it := &itemsAfter[i]
		if it.Uuid == "chip-stack-10" && it.Count > 0 {
			t.Fatalf("expected entire chip stack to be consumed, remaining=%d", it.Count)
		}
		if it.Uuid == "pet-feed-stack" {
			petItem = it
		}
	}
	if petItem == nil {
		t.Fatal("pet-feed-stack missing after feed")
	}
	if petItem.Level <= 1 {
		t.Fatalf("expected pet level > 1 after consuming 10 chips, got level=%d", petItem.Level)
	}

	// Huge stack should stop consuming once pet reaches iLevelLimit.
	itemRow, err := cat.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": "4440004"})
	if err != nil {
		t.Fatalf("ItemTemplate 4440004: %v", err)
	}
	petRow, err := cat.TableRow("BoosterTemplate_table.xml", map[string]string{"nId": itemRow["iReuseA"]})
	if err != nil {
		t.Fatalf("BoosterTemplate %s: %v", itemRow["iReuseA"], err)
	}
	capLvl, _ := strconv.Atoi(petRow["iLevelLimit"])
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: prof.ProfileID, Container: 3, Uuid: "chip-stack-huge",
		TemplateID: 3700002, Count: 100000, CreateTime: 1700000001, SlotNo: 1,
	}); err != nil {
		t.Fatalf("Insert huge chip stack: %v", err)
	}
	w156Huge := protocol.NewWriter(6)
	w156Huge.WriteI16(0)
	w156Huge.WriteI32(1)
	resHuge := economy.ApplyBoosterOp(ctx, pool, cat, clk, prof.ProfileID, protocol.MsgCBoosterFeed, w156Huge.Bytes(), false, nil)
	if resHuge.ErrorMsg != "" {
		t.Fatalf("C156 huge stack failed: %s", resHuge.ErrorMsg)
	}
	itemsHuge, err := q.ListInventoryItemsByProfile(ctx, prof.ProfileID)
	if err != nil {
		t.Fatalf("ListInventoryItemsByProfile huge: %v", err)
	}
	var remainingHuge int32
	var lvlAfter int16
	var expAfter int32
	for _, it := range itemsHuge {
		if it.Uuid == "chip-stack-huge" {
			remainingHuge = it.Count
		}
		if it.Uuid == "pet-feed-stack" {
			lvlAfter = it.Level
			expAfter = it.Exp
		}
	}
	if int(lvlAfter) != capLvl || expAfter != 0 {
		t.Fatalf("expected pet at cap=%d exp=0, got level=%d exp=%d", capLvl, lvlAfter, expAfter)
	}
	if remainingHuge <= 0 || remainingHuge >= 100000 {
		t.Fatalf("expected partial consumption of huge stack, remaining=%d", remainingHuge)
	}
}

func BenchmarkBuildMilitaryRank(b *testing.B) {
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		b.Fatalf("gamedata.Load: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := economy.BuildMilitaryRank(cat, 180); err != nil {
			b.Fatalf("BuildMilitaryRank: %v", err)
		}
	}
}
