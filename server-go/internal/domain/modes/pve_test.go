package modes_test

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"math"
	"testing"

	"github.com/bangbang/server-go/internal/domain/modes"
)

func TestPvECatalogAndLayoutParity(t *testing.T) {
	// 1. 49 canonical maps across 9 chapters
	if len(modes.PvEMaps) != 49 {
		t.Fatalf("expected 49 canonical maps, got %d", len(modes.PvEMaps))
	}
	if len(modes.Chapter1Maps) != 5 {
		t.Fatalf("chapter 1 must have 5 maps, got %d", len(modes.Chapter1Maps))
	}
	if len(modes.Chapter2Maps) != 6 || len(modes.Chapter3Maps) != 6 || len(modes.Chapter4Maps) != 6 ||
		len(modes.Chapter5Maps) != 6 || len(modes.Chapter6Maps) != 6 || len(modes.Chapter7Maps) != 6 ||
		len(modes.Chapter8Maps) != 6 || len(modes.Chapter9Maps) != 2 {
		t.Fatalf("unexpected chapter map slice lengths")
	}

	// 2. ChapterForMap returns 1..9 for all 49 maps
	for _, m := range modes.PvEMaps {
		ch := modes.ChapterForMap(m)
		if ch < 1 || ch > 9 {
			t.Fatalf("map %d has invalid chapter %d", m, ch)
		}
	}

	// 3. 44 hard aliases
	if len(modes.HardToNormalMap) != 44 {
		t.Fatalf("expected 44 hard-to-normal mappings, got %d", len(modes.HardToNormalMap))
	}
	for hard, normal := range modes.HardToNormalMap {
		canonical, diff, err := modes.ResolvePvERequest(hard)
		if err != nil || canonical != normal || diff != 1 {
			t.Fatalf("ResolvePvERequest(%d) = (%d, %d, %v), want (%d, 1, nil)", hard, canonical, diff, err, normal)
		}
	}

	// 4. Sequential unlock progression
	prog := modes.PvEProgress{
		Maps: make(map[int]modes.PvEMapProgress),
	}
	// Initially only map 201 is unlocked
	if !modes.IsPvEMapUnlocked(prog, 201) {
		t.Fatalf("map 201 must always be unlocked")
	}
	if modes.IsPvEMapUnlocked(prog, 204) {
		t.Fatalf("map 204 must be locked before 201 is cleared")
	}
	// Clear 201
	prog.Clears = 1
	prog.BestGrade = 7
	if !modes.IsPvEMapUnlocked(prog, 204) {
		t.Fatalf("map 204 must be unlocked after clearing 201")
	}
	// Hard map 5211 requires normal 211 cleared
	if modes.IsPvEMapUnlocked(prog, 5211) {
		t.Fatalf("hard map 5211 must be locked before normal 211 cleared")
	}
	prog.Maps[211] = modes.PvEMapProgress{Clears: 1, BestGrade: 6}
	if !modes.IsPvEMapUnlocked(prog, 5211) {
		t.Fatalf("hard map 5211 must be unlocked after clearing normal 211")
	}

	// 5. Boss NPC Templates across 9 chapters
	bosses := modes.ChapterBossTemplates()
	if len(bosses) != 9 {
		t.Fatalf("expected 9 chapters in ChapterBossTemplates, got %d", len(bosses))
	}
	// Chapter 1 boss templates include 1120, 233, 226
	found1120 := false
	for _, tpl := range bosses[1] {
		if tpl == 1120 {
			found1120 = true
		}
	}
	if !found1120 {
		t.Fatalf("chapter 1 bosses must include 1120")
	}
	// Chapter 9 boss templates include 3160111 and 3160211
	if len(bosses[9]) != 2 || bosses[9][0] != 3160111 || bosses[9][1] != 3160211 {
		t.Fatalf("unexpected chapter 9 bosses: %+v", bosses[9])
	}
}

func TestPvE3StarMechanism(t *testing.T) {
	targetSec := 200
	totalHP := int64(10000)

	// Case 1: 3 Stars (cleared in time, >= 85% damage, 0 deaths)
	b1 := modes.ComputePvEStars(true, 180, targetSec, 9000, totalHP, 0)
	if b1.Stars != 3 || !b1.TimeCondition || !b1.HarmCondition || !b1.DeadCondition {
		t.Fatalf("expected 3 stars, got %+v", b1)
	}

	// Case 2: 2 Stars (died once, but time & damage passed)
	b2 := modes.ComputePvEStars(true, 180, targetSec, 9000, totalHP, 1)
	if b2.Stars != 2 || !b2.TimeCondition || !b2.HarmCondition || b2.DeadCondition {
		t.Fatalf("expected 2 stars with 1 death, got %+v", b2)
	}

	// Case 3: 2 Stars (too slow > 150% target = 300s, but 0 deaths & damage passed)
	b3 := modes.ComputePvEStars(true, 350, targetSec, 9000, totalHP, 0)
	if b3.Stars != 2 || b3.TimeCondition || !b3.HarmCondition || !b3.DeadCondition {
		t.Fatalf("expected 2 stars when slow, got %+v", b3)
	}

	// Case 4: 1 Star (only 0 deaths met, damage < 85% and slow)
	b4 := modes.ComputePvEStars(true, 350, targetSec, 5000, totalHP, 0)
	if b4.Stars != 1 || b4.TimeCondition || b4.HarmCondition || !b4.DeadCondition {
		t.Fatalf("expected 1 star, got %+v", b4)
	}

	// Case 5: 0 Stars (lost match)
	b5 := modes.ComputePvEStars(false, 100, targetSec, 9000, totalHP, 0)
	if b5.Stars != 0 {
		t.Fatalf("lost match must give 0 stars, got %+v", b5)
	}

	// Verify 3 stars aligns with SSS qualification in EvaluatePvEMetrics
	res := modes.EvaluatePvEMetrics(modes.PvEScoringProfile{
		MapID:            201,
		RequestedMapID:   201,
		Difficulty:       0,
		HelperPower:      700,
		RecommendedPower: 489,
		TargetSeconds:    240,
	}, modes.PvEMetricsInput{
		Won:            true,
		Damage:         9000,
		DamageTotal:    10000,
		Deaths:         0,
		ElapsedSeconds: 200,
	})
	if !res.EligibleSSS || res.Grades[0] != 7 {
		t.Fatalf("expected EligibleSSS and grade 7 for 3-star conditions, got %+v", res)
	}
}

func TestPvEStageProgressionAndBarrierTrigger(t *testing.T) {
	nowMS := int64(10000)
	st := modes.InstallPvE(201, nowMS)

	// 1. Check initial state
	if st.Stage != "ambush" || st.Lives != 3 || st.Finished || st.Triggered {
		t.Fatalf("unexpected initial pve state: %+v", st)
	}

	// 2. Ambush zone trigger: outside zone does nothing
	if st.CheckAmbushTrigger(100, 100, nowMS+3000) {
		t.Fatalf("ambush must not trigger outside ambush zone")
	}
	if st.Triggered || len(st.Spawns) != 0 {
		t.Fatalf("spawns must be empty before ambush")
	}

	// Ambush zone for 201: left=840, top=1464, w=456, h=168
	if !st.CheckAmbushTrigger(900, 1500, nowMS+3000) {
		t.Fatalf("ambush must trigger inside ambush zone")
	}
	if !st.Triggered || len(st.Spawns) != 1 {
		t.Fatalf("ambush mob must be scheduled")
	}
	ambushMob := st.Spawns[0]
	if ambushMob.Point != 27 || ambushMob.Template != 1109 {
		t.Fatalf("expected ambush mob point 27, template 1109, got %+v", ambushMob)
	}

	// Tick spawns at nowMS+3000
	spawns := modes.TickPvE(st, nowMS+3000)
	if len(spawns) != 1 || spawns[0].Template != 1109 {
		t.Fatalf("expected ambush mob spawned, got %+v", spawns)
	}

	// 3. Ambush mob dies: triggers PVE Barrier opening (instances 22, 23, 24 removed)
	barriers, won := st.OnPvENpcDeath(1109, 27, nowMS+4000)
	if won {
		t.Fatalf("ambush mob death must not finish the match")
	}
	if len(barriers) != 3 || barriers[0] != 22 || barriers[1] != 23 || barriers[2] != 24 {
		t.Fatalf("expected barriers 22, 23, 24 removed, got %+v", barriers)
	}
	if st.Stage != "boss" {
		t.Fatalf("stage must advance to 'boss'")
	}
	if !st.IsBarrierOpen(22) || !st.IsBarrierOpen(23) || !st.IsBarrierOpen(24) {
		t.Fatalf("barriers 22, 23, 24 must be recorded as opened")
	}
	// Scheduled waves: 2 at pt 10, 2 at pt 12, 1 boss at pt 6
	if len(st.Spawns) != 5 {
		t.Fatalf("expected 5 scheduled spawns after barrier open, got %d", len(st.Spawns))
	}

	// Advance to nowMS + 9000 (after 5s boss delay)
	dueSpawns := modes.TickPvE(st, nowMS+9000)
	if len(dueSpawns) != 5 {
		t.Fatalf("all waves should be due by nowMS+9000, got %d", len(dueSpawns))
	}

	// 4. Boss mob dies: completes match with Win
	barriers2, won2 := st.OnPvENpcDeath(1120, 6, nowMS+10000)
	if !won2 || !st.Finished || st.Winner != 1 || len(barriers2) != 0 {
		t.Fatalf("boss death must finish match with winner 1")
	}

	// 5. Player death handling
	st2 := modes.InstallPvE(201, nowMS)
	pkt1, lost1 := st2.OnPvEPlayerDeathWithPacket(1001)
	if lost1 || st2.Lives != 2 || len(pkt1) != 9 {
		t.Fatalf("player death with remaining lives must not lose match")
	}
	// Check S1560 packet fields: acctID=1001, delay=5, lives=2
	if binary.LittleEndian.Uint32(pkt1[0:4]) != 1001 || pkt1[4] != 5 || int32(binary.LittleEndian.Uint32(pkt1[5:9])) != 2 {
		t.Fatalf("S1560 packet malformed: %x", pkt1)
	}
	st2.OnPvEPlayerDeathWithPacket(1001)                // Lives = 1
	pkt3, lost3 := st2.OnPvEPlayerDeathWithPacket(1001) // Lives = 0 -> Lost!
	if !lost3 || st2.Lives != 0 || st2.Winner != 2 || !st2.Finished {
		t.Fatalf("player death at 0 lives must lose match")
	}
	if int32(binary.LittleEndian.Uint32(pkt3[5:9])) != 0 {
		t.Fatalf("expected 0 lives in final death packet")
	}
}

func TestPvERewardDropsAndSettlementPackets(t *testing.T) {
	// 1. Reward items (V3 vs Normal vs Second Pet)
	normItems := modes.PvERewardItems(true, false, false)
	if len(normItems) != 2 || normItems[0].TemplateID != 3700002 || normItems[0].Count != 2 ||
		normItems[1].TemplateID != 3800001 || normItems[1].Count != 1 {
		t.Fatalf("unexpected legacy reward items: %+v", normItems)
	}

	v3Items := modes.PvERewardItems(true, true, true)
	if len(v3Items) != 8 {
		t.Fatalf("expected 8 items with second pet, got %d", len(v3Items))
	}
	lastItem := v3Items[len(v3Items)-1]
	if lastItem.TemplateID != modes.PvERewardSecondPetID || lastItem.Count != 1 {
		t.Fatalf("expected second pet 4300000 as last item, got %+v", lastItem)
	}

	lossItems := modes.PvERewardItems(false, true, true)
	if len(lossItems) != 0 {
		t.Fatalf("loss must yield 0 items, got %+v", lossItems)
	}

	// 2. S1104 NotifySettleAward packet framing
	mid1104, pkt1104 := modes.EncodePvERewardPacket(true, true, true)
	if mid1104 != 1104 {
		t.Fatalf("expected msgID 1104, got %d", mid1104)
	}
	expectedLen := 28 + 8*8 + 13
	if len(pkt1104) != expectedLen {
		t.Fatalf("expected S1104 len %d, got %d", expectedLen, len(pkt1104))
	}
	// Verify kind = 1 at offset 0
	if binary.LittleEndian.Uint32(pkt1104[0:4]) != 1 {
		t.Fatalf("expected kind=1 at offset 0, got %d", binary.LittleEndian.Uint32(pkt1104[0:4]))
	}
	// Verify entries count = 8 at offset 26
	if binary.LittleEndian.Uint16(pkt1104[26:28]) != 8 {
		t.Fatalf("expected 8 entries count, got %d", binary.LittleEndian.Uint16(pkt1104[26:28]))
	}

	// 3. S1708 PvE Settlement Packet framing
	stats := [21]int32{0, 0, 5, 0, 0, 0, 2000, 0, 0, 0, 0, 0, 0, 500, 0, 0, 0, 0, 0, 0, 0}
	grades := [5]int{7, 5, 5, 5, 6}
	mid1708, pkt1708 := modes.EncodePvESettlementPacket(
		101, 201, 150, 1, 3, 1001, 10000001, 5, stats, true, grades, "pve_run_12345",
	)
	if mid1708 != 1708 {
		t.Fatalf("expected msgID 1708, got %d", mid1708)
	}
	// Header: 21 bytes, Row: 126 bytes, Tail: 41 + 13 bytes = 201 bytes
	expected1708Len := 21 + 126 + 41 + len("pve_run_12345")
	if len(pkt1708) != expected1708Len {
		t.Fatalf("expected S1708 len %d, got %d", expected1708Len, len(pkt1708))
	}
	// Header checks: sceneID=101, mapID=201, elapsed=150, modeFlag=4, winner=1, rowCount=1
	if binary.LittleEndian.Uint32(pkt1708[0:4]) != 101 ||
		binary.LittleEndian.Uint32(pkt1708[4:8]) != 201 ||
		binary.LittleEndian.Uint32(pkt1708[8:12]) != 150 ||
		pkt1708[12] != 4 ||
		pkt1708[13] != 1 ||
		binary.LittleEndian.Uint16(pkt1708[19:21]) != 1 {
		t.Fatalf("header malformed")
	}
	// Row checks: acctID at 21, tankID at 25, won=1 at 21+107=128, grades at 21+121=142
	rowOffset := 21
	if binary.LittleEndian.Uint32(pkt1708[rowOffset:rowOffset+4]) != 1001 ||
		binary.LittleEndian.Uint32(pkt1708[rowOffset+4:rowOffset+8]) != 10000001 ||
		pkt1708[rowOffset+107] != 1 {
		t.Fatalf("row fields malformed")
	}
	for i := 0; i < 5; i++ {
		if pkt1708[rowOffset+121+i] != uint8(grades[i]) {
			t.Fatalf("grade[%d] mismatch: got %d, want %d", i, pkt1708[rowOffset+121+i], grades[i])
		}
	}
	// Tail checks: float 1.0 at tailOffset+2 and tailOffset+6
	tailOffset := 21 + 126
	f1 := math.Float32frombits(binary.LittleEndian.Uint32(pkt1708[tailOffset+2 : tailOffset+6]))
	f2 := math.Float32frombits(binary.LittleEndian.Uint32(pkt1708[tailOffset+6 : tailOffset+10]))
	if f1 != 1.0 || f2 != 1.0 {
		t.Fatalf("expected float 1.0 in tail, got %f, %f", f1, f2)
	}

	// 4. S1707 ExitEnd framing
	mid1707, pkt1707 := modes.EncodePvEExitEndPacket(101, 1001)
	if mid1707 != 1707 || len(pkt1707) != 20 {
		t.Fatalf("S1707 packet malformed")
	}

	// 5. S1304 CityUpdate framing
	prog := modes.PvEProgress{Clears: 1, BestGrade: 7}
	mid1304, pkt1304 := modes.CityUpdatePacket(prog)
	if mid1304 != 1304 || len(pkt1304) != 2+49*18 {
		t.Fatalf("S1304 packet malformed: len %d", len(pkt1304))
	}

	// 6. Currency & Exp settlement calculation
	settle := modes.CalculatePvESettlement(201, true, 3, true, false)
	if !settle.Won || settle.Stars != 3 || settle.Gold <= 0 || settle.Silver <= 0 || settle.Exp <= 0 {
		t.Fatalf("settlement currencies must be positive: %+v", settle)
	}
	if !settle.SecondPet || len(settle.Items) != 8 {
		t.Fatalf("expected second pet in first clear of 201 V3")
	}

	// 7. Exact Python struct.pack golden byte verification for S1104, S1708, S1707
	want1104, _ := hex.DecodeString("010000000000000000000000000000000000000001000000000008002275380002000000c1fb390001000000c2fb3900010000008123430001000000822343000100000062823b000100000001093d0001000000e09c41000100000000000000000000000100000000")
	if !bytes.Equal(pkt1104, want1104) {
		t.Fatalf("S1104 golden mismatch:\n got: %x\nwant: %x", pkt1104, want1104)
	}

	_, pkt1708WithLives := modes.EncodePvESettlementPacketWithLives(
		101, 201, 150, 1, 1, 2, 1001, 10000001, 5, stats, true, grades, "pve_run_12345",
	)
	want1708, _ := hex.DecodeString("65000000c900000096000000040101020000000100e9030000819698001500000000000000000005000000000000000000000000000000d0070000000000000000000000000000000000000000000000000000f401000000000000000000000000000000000000000000000000000000000000000000000000000000000000000100000501010000000000000000070505050600000000803f0000803f00000000000000000000000000000000000000000000000000000000000d007076655f72756e5f3132333435")
	if !bytes.Equal(pkt1708WithLives, want1708) {
		t.Fatalf("S1708 golden mismatch:\n got: %x\nwant: %x", pkt1708WithLives, want1708)
	}

	want1707, _ := hex.DecodeString("0000000065000000e90300000100000000000000")
	if !bytes.Equal(pkt1707, want1707) {
		t.Fatalf("S1707 golden mismatch:\n got: %x\nwant: %x", pkt1707, want1707)
	}
}

func TestTeamPvECitiesResolveAndUnlockPacket(t *testing.T) {
	cases := []struct {
		req      int
		wantMap  int
		wantDiff int
		wantLvl  int
	}{
		{13101, 303, 0, 1},
		{14101, 303, 1, 1},
		{23101, 306, 0, 2},
		{24101, 306, 1, 2},
		{33101, 506, 0, 3},
		{34101, 506, 1, 3},
	}
	for _, tc := range cases {
		canon, diff, err := modes.ResolvePvERequest(tc.req)
		if err != nil || canon != tc.wantMap || diff != tc.wantDiff {
			t.Fatalf("ResolvePvERequest(%d) = (%d, %d, %v), want (%d, %d, nil)", tc.req, canon, diff, err, tc.wantMap, tc.wantDiff)
		}
		lvl, isHero := modes.TeamPvEMinLevel(tc.req)
		if !isHero || lvl != tc.wantLvl {
			t.Fatalf("TeamPvEMinLevel(%d) = (%d, %v), want (%d, true)", tc.req, lvl, isHero, tc.wantLvl)
		}
	}

	prog := modes.PvEProgress{Maps: map[int]modes.PvEMapProgress{}}
	checkCityFlags := func(teamOpen bool, teamLevel int, want [3]uint32) {
		t.Helper()
		mid, body := modes.CityBodyPacketWithTeamPvE(prog, teamOpen, teamLevel)
		if mid != 1303 {
			t.Fatalf("mid = %d, want 1303", mid)
		}
		cnt := int(binary.LittleEndian.Uint16(body[0:2]))
		if cnt != 52 {
			t.Fatalf("city count = %d, want 52", cnt)
		}
		got := make(map[uint32]uint32)
		for i := 0; i < cnt; i++ {
			off := 2 + i*18
			cid := binary.LittleEndian.Uint32(body[off : off+4])
			flags := binary.LittleEndian.Uint32(body[off+4 : off+8])
			got[cid] = flags
		}
		cityIDs := [3]uint32{30701, 40701, 50701}
		for i, cid := range cityIDs {
			if got[cid] != want[i] {
				t.Fatalf("open=%v lvl=%d city %d flags=%d, want %d", teamOpen, teamLevel, cid, got[cid], want[i])
			}
		}
	}

	checkCityFlags(false, 3, [3]uint32{0, 0, 0})
	checkCityFlags(true, 1, [3]uint32{15, 0, 0})
	checkCityFlags(true, 2, [3]uint32{15, 15, 0})
	checkCityFlags(true, 3, [3]uint32{15, 15, 15})
}
