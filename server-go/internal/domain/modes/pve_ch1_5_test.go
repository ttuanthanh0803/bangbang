package modes

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

func loadPvETestCatalog(t *testing.T) *gamedata.Catalog {
	t.Helper()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	return cat
}

func newPvETestArena(t *testing.T, cat *gamedata.Catalog, mapID int, startMS int64) (*arena.Arena, *clock.FakeClock) {
	t.Helper()
	bm, err := geometry.LoadBattleMap(cat, mapID)
	if err != nil {
		t.Fatalf("LoadBattleMap(%d): %v", mapID, err)
	}
	clk := clock.NewFake(time.UnixMilli(startMS))
	a, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "pve-test",
		SceneID: 1,
		Mode:    "pve",
		MapID:   mapID,
		Map:     bm,
		Catalog: cat,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	return a, clk
}

func TestPvEBalanceOracleParity(t *testing.T) {
	cat := loadPvETestCatalog(t)
	dc := pycompat.NewDecimalContext()

	cases := []struct {
		mapID      int
		difficulty int
		reqMapID   int
		wantReq    int
		wantQual   int
		wantRec    int
		wantMin    int
		wantL1HP   string
		wantL1K    string
	}{
		{204, 0, 0, 204, 0, 892, 446, "29", "100"},
		{401, 0, 0, 401, 6, 1674, 837, "66", "130"},
		{401, 1, 5401, 5401, 10, 2415, 1374, "101", "150"},
	}
	for _, tc := range cases {
		prof, err := ProfileForRoom(cat, tc.mapID, tc.difficulty, tc.reqMapID, nil)
		if err != nil {
			t.Fatalf("ProfileForRoom(%d, %d): %v", tc.mapID, tc.difficulty, err)
		}
		if prof.RequestedMapID != tc.wantReq || prof.Quality != tc.wantQual ||
			prof.RecommendedPower != tc.wantRec || prof.MinimumPower != tc.wantMin {
			t.Fatalf("map %d diff %d got req=%d q=%d rec=%d min=%d",
				tc.mapID, tc.difficulty, prof.RequestedMapID, prof.Quality, prof.RecommendedPower, prof.MinimumPower)
		}
		if prof.Levels[1]["iHp"] != tc.wantL1HP || prof.Levels[1]["iK"] != tc.wantL1K {
			t.Fatalf("map %d lvl1 got hp=%s k=%s, want hp=%s k=%s",
				tc.mapID, prof.Levels[1]["iHp"], prof.Levels[1]["iK"], tc.wantL1HP, tc.wantL1K)
		}
	}

	prof204, err := ProfileForRoom(cat, 204, 0, 204, nil)
	if err != nil {
		t.Fatal(err)
	}
	stats219, err := PvENpcStats(dc, cat, prof204, 219, 0)
	if err != nil {
		t.Fatal(err)
	}
	if stats219["iHp"] != "65.250" || stats219["iAttack"] != "12.6" || stats219["iArmor"] != "129" || stats219["iCentesis"] != "33" {
		t.Fatalf("204 tpl=219 stats=%v", stats219)
	}
	hp219, err := PvEHPFor(dc, cat, prof204, 219, 0)
	if err != nil || hp219.String() != "65.250" {
		t.Fatalf("hp219=%v err=%v", hp219, err)
	}
	ik219, err := PvEArmorConstant(cat, prof204, 219)
	if err != nil || ik219.String() != "100" {
		t.Fatalf("ik219=%v err=%v", ik219, err)
	}
	if got := PvEEnemyMultiplier(cat, prof204, 219, "enemy_damage_multiplier", 0).String(); got != "1.2" {
		t.Fatalf("camp=0 dmg mult=%s, want 1.2", got)
	}
	if got := PvEEnemyMultiplier(cat, prof204, 219, "enemy_damage_multiplier", 1).String(); got != "1" {
		t.Fatalf("camp=1 dmg mult=%s, want 1", got)
	}

	prof505, err := ProfileForRoom(cat, 505, 0, 505, nil)
	if err != nil {
		t.Fatal(err)
	}
	stats555, err := PvENpcStats(dc, cat, prof505, 555, 0)
	if err != nil {
		t.Fatal(err)
	}
	if stats555["iHp"] != "7854.00" || stats555["iAttack"] != "1168.2" || stats555["iArmor"] != "1023" || stats555["iEgArmor"] != "2046" {
		t.Fatalf("505 tpl=555 stats=%v", stats555)
	}
	hp522, err := PvEHPFor(dc, cat, prof505, 522, 0)
	if err != nil || hp522.String() != "0" {
		t.Fatalf("505 tpl=522 hp_for=%v err=%v, want 0", hp522, err)
	}
}

func TestFullPvENpcFlagsAndCombat(t *testing.T) {
	cat := loadPvETestCatalog(t)
	a, clk := newPvETestArena(t, cat, 505, 10000)
	prof, err := ProfileForRoom(cat, 505, 0, 505, nil)
	if err != nil {
		t.Fatal(err)
	}
	st := InstallPvE(505, clk.NowMillis())
	ctrl := NewChapter1To5Controller(a, st, prof)

	// Template 522 in Ch5 has negative fHpCoef -> hostage + immune + iHp=1.
	beh522, stats522, err := NewFullPvENpcBehavior(a, ctrl, 522, 1, 0, 0, 1, 1, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !beh522.PvEHostage || !beh522.PvEStationary || stats522["iHp"] != "1" {
		t.Fatalf("522 flags hostage=%v stationary=%v hp=%s", beh522.PvEHostage, beh522.PvEStationary, stats522["iHp"])
	}
	if err := arena.ValidateNoUnregisteredTimeFields(beh522); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields(beh522): %v", err)
	}

	// Template 555 is hostile with 1.2x damage multiplier.
	beh555, _, err := NewFullPvENpcBehavior(a, ctrl, 555, 901, 0, 0, 1, 0, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if beh555.PvEHostage || beh555.PvEDamageMultiplier.String() != "1.2" {
		t.Fatalf("555 hostage=%v dmgMult=%v", beh555.PvEHostage, beh555.PvEDamageMultiplier)
	}
	actor555 := arena.NewTankActor(arena.TankActorConfig{
		ID:            1001,
		Camp:          0,
		IsNPC:         true,
		NPCTemplateID: 555,
		Stats:         stats522,
		Position:      geometry.IntPoint{X: 1980, Y: 1956},
		Behavior:      beh555,
	})
	a.AddActor(actor555, clk.NowMillis())
	bonus := beh555.DamageBonus(a, actor555, nil, arena.DamageOptions{}, clk.NowMillis())
	if bonus.String() != "1.2" {
		t.Fatalf("DamageBonus=%s, want 1.2", bonus.String())
	}
}

func TestPvEBombPuzzlesAndHazards(t *testing.T) {
	cat := loadPvETestCatalog(t)
	a, clk := newPvETestArena(t, cat, 302, 10000)
	prof, err := ProfileForRoom(cat, 302, 0, 302, nil)
	if err != nil {
		t.Fatal(err)
	}
	st := InstallPvE(302, clk.NowMillis())
	ctrl := NewChapter1To5Controller(a, st, prof)

	groups := PvEBombPuzzleGroups(a, ctrl.MapData, prof)
	if len(groups) != 5 {
		t.Fatalf("map 302 bomb groups=%d, want 5", len(groups))
	}
	if !ctrl.BombGuard(a)(geometry.MapNPC{Instance: 177, Template: 2002, Camp: 2, HP: 100}) {
		t.Fatalf("expected brick 177 on map 302 to be bomb-protected")
	}
	if ctrl.BombGuard(a)(geometry.MapNPC{Instance: 9999, Template: 2002, Camp: 2, HP: 100}) {
		t.Fatalf("unexpected bomb protection on non-puzzle brick 9999")
	}
	rad20 := PvEBombActivationRadius(a, ctrl.MapData, prof, &PvEHazardRecord{
		Source:   20,
		Template: 800,
		Position: geometry.IntPoint{X: 804, Y: 1332},
	})
	if rad20 != 144 {
		t.Fatalf("map 302 prop 20 radius=%v, want 144", rad20)
	}
	rad1 := PvEBombActivationRadius(a, ctrl.MapData, prof, &PvEHazardRecord{
		Source:   1,
		Template: 800,
		Position: geometry.IntPoint{X: 972, Y: 3516},
	})
	if rad1 != 72 {
		t.Fatalf("map 302 prop 1 radius=%v, want 72", rad1)
	}

	arena.InstallMapObjectsWithBombGuard(a, ctrl.BombGuard(a), clk.NowMillis())
	brick177, ok := a.Actor((3 << 26) | 177)
	if !ok || !brick177.Alive {
		t.Fatalf("expected brick 177 to be installed alive")
	}
	if !brick177.DamageImmune(a, nil, arena.DamageOptions{School: combatmath.SchoolPhysical}, clk.NowMillis()) {
		t.Fatalf("expected brick 177 to be DamageImmune to ordinary combat")
	}
}

func TestPvEFactory505AndTransportTraps(t *testing.T) {
	cat := loadPvETestCatalog(t)
	a505, clk505 := newPvETestArena(t, cat, 505, 10000)
	prof505, err := ProfileForRoom(cat, 505, 0, 505, nil)
	if err != nil {
		t.Fatal(err)
	}
	arena.InstallMapObjects(a505, clk505.NowMillis())
	st505 := InstallPvE(505, clk505.NowMillis())
	ctrl505 := NewChapter1To5Controller(a505, st505, prof505)

	var rec901 PvESpawnRecord
	found := false
	for _, r := range ctrl505.MapData.PvESpawns {
		if r.Point == 901 {
			rec901 = r
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("missing point 901 in map 505")
	}
	ctrl505.spawnEvent(a505, &PvEChapterSpawnEvent{Rule: rec901.Index, Template: 555}, clk505.NowMillis())
	var spawned555 *arena.TankActor
	for _, act := range a505.ActorsInOrder() {
		if act.NPCTemplateID == 555 {
			spawned555 = act
			break
		}
	}
	if spawned555 == nil {
		t.Fatalf("expected template 555 to spawn")
	}
	if spawned555.Position != (geometry.IntPoint{X: 1980, Y: 1956}) {
		t.Fatalf("505/901 factory exit pos=%v, want (1980, 1956)", spawned555.Position)
	}

	// Transport trap on map 501 point 6 (origin 1740, 1572, dir -1, 0)
	a501, clk501 := newPvETestArena(t, cat, 501, 10000)
	prof501, err := ProfileForRoom(cat, 501, 0, 501, nil)
	if err != nil {
		t.Fatal(err)
	}
	st501 := InstallPvE(501, clk501.NowMillis())
	ctrl501 := NewChapter1To5Controller(a501, st501, prof501)
	beh519, stats519, err := NewFullPvENpcBehavior(a501, ctrl501, 519, 6, 0, 0, 1, 0, false, true)
	if err != nil {
		t.Fatal(err)
	}
	emitter := arena.NewTankActor(arena.TankActorConfig{
		ID:            2001,
		Camp:          0,
		IsNPC:         true,
		NPCTemplateID: 519,
		Stats:         stats519,
		Position:      geometry.IntPoint{X: 1740, Y: 1572},
		Behavior:      beh519,
	})
	a501.AddActor(emitter, clk501.NowMillis())

	player := arena.NewTankActor(arena.TankActorConfig{
		ID:       101,
		Camp:     1,
		Human:    true,
		Stats:    gamedata.Row{"iHp": "2000", "iSpeed": "150", "iFireInterv": "500"},
		Position: geometry.IntPoint{X: 1500, Y: 1572},
	})
	player.InRoom = true
	a501.AddActor(player, clk501.NowMillis())

	pveTransportPull(a501, ctrl501, emitter, player, [2]int{501, 6}, geometry.IntPoint{X: 1740, Y: 1572}, geometry.IntPoint{X: -1, Y: 0}, clk501.NowMillis())
	if player.Position != (geometry.IntPoint{X: 1740, Y: 1572}) {
		t.Fatalf("player pulled to %v, want (1740, 1572)", player.Position)
	}
}

func TestChapter1To5ControllerProgressionAndDeadlines(t *testing.T) {
	cat := loadPvETestCatalog(t)
	a, clk := newPvETestArena(t, cat, 405, 10000)
	prof, err := ProfileForRoom(cat, 405, 0, 405, nil)
	if err != nil {
		t.Fatal(err)
	}
	st := InstallPvE(405, clk.NowMillis())
	ctrl := NewChapter1To5Controller(a, st, prof)

	ctrl.Tick(a, clk.NowMillis())
	if !ctrl.Started || ctrl.Stage != 1 || len(ctrl.Spawns) == 0 {
		t.Fatalf("expected Ch3 405 to start at stage 1 with scheduled spawns, got started=%v stage=%d spawns=%d",
			ctrl.Started, ctrl.Stage, len(ctrl.Spawns))
	}
	if err := arena.ValidateNoUnregisteredTimeFields(ctrl); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields(ctrl): %v", err)
	}

	// Verify ShiftAll advances spawn deadlines cleanly.
	firstDueBefore := ctrl.Spawns[0].SpawnDueAt.AtMS
	a.ShiftAll(5000)
	if ctrl.Spawns[0].SpawnDueAt.AtMS != firstDueBefore+5000 {
		t.Fatalf("ShiftAll did not shift spawn deadline: got %d, want %d",
			ctrl.Spawns[0].SpawnDueAt.AtMS, firstDueBefore+5000)
	}
	if math.MaxInt64 != math.MaxInt64 {
		t.Fatal("unreachable")
	}

	// Verify Ch3 multi-kill GOALS on map 405 (1437 x 2 -> win).
	var rule1437 int
	for _, r := range ctrl.MapData.PvESpawns {
		for _, tpl := range r.Templates {
			if tpl == 1437 {
				rule1437 = r.Index
				break
			}
		}
	}
	behBoss, statsBoss, err := NewFullPvENpcBehavior(a, ctrl, 1437, 1, rule1437, 0, 1, 0, false, false)
	if err != nil {
		t.Fatal(err)
	}
	b1 := arena.NewTankActor(arena.TankActorConfig{ID: 3001, Camp: 0, IsNPC: true, NPCTemplateID: 1437, Stats: statsBoss, Behavior: behBoss})
	b2 := arena.NewTankActor(arena.TankActorConfig{ID: 3002, Camp: 0, IsNPC: true, NPCTemplateID: 1437, Stats: statsBoss, Behavior: behBoss})
	ctrl.OnNPCDeath(a, b1, clk.NowMillis())
	if a.Finished() {
		t.Fatalf("map 405 should not finish after only 1 of 2 template 1437 kills")
	}
	ctrl.OnNPCDeath(a, b2, clk.NowMillis())
	if !a.Finished() || !st.Finished || st.Winner != 1 {
		t.Fatalf("map 405 should finish with winner=1 after 2 template 1437 kills; finished=%v winner=%d", a.Finished(), st.Winner)
	}
}

func TestPvEShootableDoorSwitches402_403_406(t *testing.T) {
	cat := loadPvETestCatalog(t)
	a, clk := newPvETestArena(t, cat, 402, 10000)
	player := arena.NewTankActor(arena.TankActorConfig{
		ID:       101,
		Camp:     1,
		Human:    true,
		Stats:    gamedata.Row{"iHp": "2000", "iAttack": "200", "iSpeed": "180", "iFireInterv": "500"},
		Position: geometry.IntPoint{X: 708, Y: 1956},
	})
	player.InRoom = true
	a.AddActor(player, clk.NowMillis())

	st := InstallPvE(402, clk.NowMillis())
	pveCtrl, err := AttachPvEArena(a, st, 402, player, nil, clk.NowMillis())
	if err != nil {
		t.Fatalf("AttachPvEArena(402): %v", err)
	}
	ctrl := pveCtrl.Ch1To5

	// Advance past 3s PvE intro + switch delay (1s) + door delay (3s).
	for i := 0; i < 350; i++ {
		clk.Advance(20 * time.Millisecond)
		a.Step(clk.NowMillis())
	}

	var sw416, door414 *arena.TankActor
	for _, act := range a.ActorsInOrder() {
		if act.Alive && act.NPCTemplateID == 416 {
			sw416 = act
		}
		if act.Alive && act.NPCTemplateID == 414 {
			door414 = act
		}
	}
	if sw416 == nil {
		t.Fatalf("expected shootable switch 416 to spawn on map 402")
	}
	if sw416.Position != (geometry.IntPoint{X: 708, Y: 1860}) {
		t.Fatalf("416 position = %v, want (708, 1860)", sw416.Position)
	}
	if door414 == nil {
		t.Fatalf("expected door 414 to spawn on map 402")
	}
	if _, blocked := a.Map.WallContact(geometry.Point{X: 252, Y: 1820}, geometry.Point{X: 252, Y: 1900}, 0, nil, false); !blocked {
		t.Fatalf("expected barrier at door 3 to block before shooting switch 416")
	}

	// Player shoots the red button at (708, 1860) across the movement wall.
	proj := player.Shoot(a, geometry.Point{X: 708, Y: 1860}, arena.ShootOptions{
		SkillTemplate: 1000001,
		School:        combatmath.SchoolPhysical,
		Basic:         true,
		Raw:           pycompat.DecimalFromInt(500),
	}, clk.NowMillis())
	if proj == nil {
		t.Fatalf("expected player bullet toward red button to launch")
	}

	for i := 0; i < 30; i++ {
		clk.Advance(20 * time.Millisecond)
		a.Step(clk.NowMillis())
	}

	if sw416.Alive {
		t.Fatalf("expected switch 416 to be destroyed by shot (hp=%s)", sw416.HP.String())
	}
	if !ctrl.OpenDoors[3] {
		t.Fatalf("expected door 3 to open after destroying switch 416")
	}
	if door414.Alive {
		t.Fatalf("expected door 414 actor to be removed after switch 416 destroyed")
	}
	if _, blocked := a.Map.WallContact(geometry.Point{X: 252, Y: 1820}, geometry.Point{X: 252, Y: 1900}, 0, nil, false); blocked {
		t.Fatalf("expected barrier at door 3 to be removed after switch 416 destroyed")
	}
	if st.Damage != 0 {
		t.Fatalf("expected decor switch 416 damage to stay unscored, got %d", st.Damage)
	}

	// Switch 416 must not respawn once triggered.
	for i := 0; i < 150; i++ {
		clk.Advance(20 * time.Millisecond)
		a.Step(clk.NowMillis())
	}
	for _, act := range a.ActorsInOrder() {
		if act.Alive && act.NPCTemplateID == 416 {
			t.Fatalf("switch 416 respawned unexpectedly after opening door")
		}
	}

	// Verify 403 and 406 switch endpoints and shooting triggers as well.
	cases := []struct {
		mapID   int
		tpl     int
		shooter geometry.IntPoint
		wantPos geometry.IntPoint
		door    int
	}{
		{403, 416, geometry.IntPoint{X: 972, Y: 1884}, geometry.IntPoint{X: 972, Y: 1764}, 4},
		{403, 416, geometry.IntPoint{X: 828, Y: 1884}, geometry.IntPoint{X: 828, Y: 1764}, 3},
		{403, 416, geometry.IntPoint{X: 684, Y: 1884}, geometry.IntPoint{X: 684, Y: 1764}, 2},
		{403, 416, geometry.IntPoint{X: 132, Y: 1524}, geometry.IntPoint{X: 132, Y: 1404}, 65},
		{406, 1416, geometry.IntPoint{X: 540, Y: 1260}, geometry.IntPoint{X: 540, Y: 1140}, 48},
	}
	for _, tc := range cases {
		ar, c2 := newPvETestArena(t, cat, tc.mapID, 10000)
		p := arena.NewTankActor(arena.TankActorConfig{
			ID:       101,
			Camp:     1,
			Human:    true,
			Stats:    gamedata.Row{"iHp": "2000", "iAttack": "200", "iSpeed": "180", "iFireInterv": "500"},
			Position: tc.shooter,
		})
		p.InRoom = true
		ar.AddActor(p, c2.NowMillis())
		s2 := InstallPvE(tc.mapID, c2.NowMillis())
		pc2, err := AttachPvEArena(ar, s2, tc.mapID, p, nil, c2.NowMillis())
		if err != nil {
			t.Fatalf("AttachPvEArena(%d): %v", tc.mapID, err)
		}
		for i := 0; i < 350; i++ {
			c2.Advance(20 * time.Millisecond)
			ar.Step(c2.NowMillis())
		}
		var sw *arena.TankActor
		for _, act := range ar.ActorsInOrder() {
			if act.Alive && act.NPCTemplateID == tc.tpl && act.Position == tc.wantPos {
				sw = act
				break
			}
		}
		if sw == nil {
			t.Fatalf("map %d: expected switch %d at %v", tc.mapID, tc.tpl, tc.wantPos)
		}
		p.Shoot(ar, geometry.Point{X: float64(tc.wantPos.X), Y: float64(tc.wantPos.Y)}, arena.ShootOptions{
			SkillTemplate: 1000001,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           pycompat.DecimalFromInt(500),
		}, c2.NowMillis())
		for i := 0; i < 30; i++ {
			c2.Advance(20 * time.Millisecond)
			ar.Step(c2.NowMillis())
		}
		if sw.Alive || !pc2.Ch1To5.OpenDoors[tc.door] {
			t.Fatalf("map %d switch %v: alive=%v openDoor[%d]=%v", tc.mapID, tc.wantPos, sw.Alive, tc.door, pc2.Ch1To5.OpenDoors[tc.door])
		}
	}
}
