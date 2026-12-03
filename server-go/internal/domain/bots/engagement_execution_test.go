package bots_test

import (
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

func loadTestCatalog(t *testing.T) *gamedata.Catalog {
	t.Helper()
	return loadCatalogForBots(t)
}

func makeTestArena(t *testing.T, cat *gamedata.Catalog, mapID int) *arena.Arena {
	t.Helper()
	bm, err := geometry.LoadBattleMap(cat, mapID)
	if err != nil {
		t.Fatalf("LoadBattleMap(%d): %v", mapID, err)
	}
	fc := clock.NewFake(time.UnixMilli(0))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "test-bots",
		SceneID: 1,
		MapID:   mapID,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1, nil),
		IsPK:    true,
	})
	if err != nil {
		t.Fatalf("NewArena(%d): %v", mapID, err)
	}
	return ar
}

func spawnTestActor(t *testing.T, ar *arena.Arena, id, camp, tankID int, pos geometry.IntPoint, human bool) *arena.TankActor {
	t.Helper()
	stats, err := ar.Catalog.TankStats(tankID, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(%d): %v", tankID, err)
	}
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID:        id,
		AcctID:    uint32(1000 + id),
		Camp:      camp,
		TankID:    tankID,
		TankLevel: 5,
		Position:  pos,
		Human:     human,
		Stats:     stats,
		Behavior:  tanks.NewBehavior(tankID, ar.Catalog),
	})
	ar.AddActor(actor, 0)
	return actor
}

func TestBotLoadoutCatalogAndApplyParity(t *testing.T) {
	cat := loadTestCatalog(t)
	lc, err := bots.BuildLoadoutCatalog(cat)
	if err != nil {
		t.Fatalf("bots.Catalog: %v", err)
	}
	if len(lc.Builds) != 91 {
		t.Fatalf("len(Builds) = %d, want 91 (Python oracle)", len(lc.Builds))
	}
	if len(lc.GuildOwned) != 24 {
		t.Fatalf("len(GuildOwned) = %d, want 24 (Python oracle)", len(lc.GuildOwned))
	}

	type oracleCase struct {
		tankID     int
		role       string
		slot1Group int
		slot1Skill int
		boardTop3  [3]int
		native     bool
		recTank    int
	}
	cases := []oracleCase{
		{10000001, "caster", 3300, 511309, [3]int{5650104, 5650312, 5650207}, true, 10000001},
		{10000002, "tank", 1500, 510209, [3]int{5650103, 5650309, 5650205}, false, 10000032},
		{10000098, "caster", 3300, 511309, [3]int{5650104, 5650312, 5650207}, false, 10000086},
		{10000101, "marksman", 1800, 510309, [3]int{5650101, 5650310, 5650102}, true, 10000101},
	}
	for _, tc := range cases {
		b, ok := lc.Builds[tc.tankID]
		if !ok {
			t.Fatalf("missing build for tank %d", tc.tankID)
		}
		if b.Role != tc.role {
			t.Errorf("tank %d role = %q, want %q", tc.tankID, b.Role, tc.role)
		}
		s1 := b.Guild.Slots["1"]
		if s1.Group != tc.slot1Group || s1.Skill != tc.slot1Skill {
			t.Errorf("tank %d slot 1 = %+v, want group=%d skill=%d", tc.tankID, s1, tc.slot1Group, tc.slot1Skill)
		}
		if len(b.Board) != 30 {
			t.Fatalf("tank %d board len = %d, want 30", tc.tankID, len(b.Board))
		}
		gotTop3 := [3]int{b.Board[0], b.Board[1], b.Board[2]}
		if gotTop3 != tc.boardTop3 {
			t.Errorf("tank %d board[:3] = %v, want %v", tc.tankID, gotTop3, tc.boardTop3)
		}
		if b.Recommendation.Native != tc.native || b.Recommendation.Tank != tc.recTank {
			t.Errorf("tank %d rec = %+v, want native=%v tank=%d", tc.tankID, b.Recommendation, tc.native, tc.recTank)
		}
	}

	// Eligible checks.
	if !bots.Eligible(1, arena.LoadoutInfo{Human: true}) {
		t.Fatal("human actor must be eligible")
	}
	if !bots.Eligible(2, arena.LoadoutInfo{ObjectID: 2, BotLoadoutVersion: 1}) {
		t.Fatal("virtual bot 2 with BotLoadoutVersion=1 must be eligible")
	}
	if bots.Eligible(2, arena.LoadoutInfo{ObjectID: 2, BotLoadoutVersion: 1, NPCTemplate: 1601}) {
		t.Fatal("NPC must never be eligible")
	}
	if bots.Eligible(11, arena.LoadoutInfo{ObjectID: 11, BotLoadoutVersion: 1}) {
		t.Fatal("ident > 10 non-human must not be eligible")
	}

	// Ranked Gold+ (elo >= 1300) enables all three gear systems.
	bot := &bots.BotLoadoutTarget{TankID: 10000001, Elo: 1300, ObjectID: 2}
	info, guild, err := bots.ApplyWithCatalog(lc, bot, bots.LoadoutSetup{Ranked: true})
	if err != nil {
		t.Fatalf("ApplyWithCatalog ranked gold+: %v", err)
	}
	if !bot.BotRankFull || info.BotLoadoutVersion != 1 || len(info.Crystals) == 0 || len(info.MilitaryAttrs) == 0 || len(guild.Slots) != 5 {
		t.Fatalf("expected full ranked loadout, got info=%+v guild=%+v", info, guild)
	}
	if !bots.Eligible(2, info) {
		t.Fatal("applied ranked bot LoadoutInfo should be Eligible")
	}

	// Ranked Silver (elo == 1299) clears prior loadout.
	bot.Elo = 1299
	info2, guild2, err := bots.ApplyWithCatalog(lc, bot, bots.LoadoutSetup{Ranked: true})
	if err != nil {
		t.Fatalf("ApplyWithCatalog ranked silver: %v", err)
	}
	if bot.BotRankFull || info2.BotLoadoutVersion != 0 || len(info2.Crystals) != 0 || len(guild2.Slots) != 0 {
		t.Fatalf("expected cleared loadout for Silver ranked bot, got info=%+v guild=%+v", info2, guild2)
	}
}

func TestBotCosmeticRollAndSelectionParity(t *testing.T) {
	cat, err := bots.DefaultCosmeticCatalog()
	if err != nil {
		t.Fatalf("cosmetics.Catalog: %v", err)
	}
	if len(cat.Skins) != 91 || len(cat.Avatars) != 57 || len(cat.Backgrounds) != 9 || cat.AvatarRollCount != 94 {
		t.Fatalf("unexpected cosmetic catalog counts: skins=%d avatars=%d bg=%d rollCount=%d",
			len(cat.Skins), len(cat.Avatars), len(cat.Backgrounds), cat.AvatarRollCount)
	}
	if got := bots.ValidAvatar(cat, 2801002); got != 2801002 {
		t.Errorf("ValidAvatar(2801002) = %d, want 2801002", got)
	}
	if got := bots.ValidAvatar(cat, 9999999); got != 2801001 {
		t.Errorf("ValidAvatar(9999999) = %d, want 2801001", got)
	}

	// Python oracle: random.Random(12345) on tank 10000001 ->
	// {'tank_id': 10000001, 'tank_ext': 10121, 'cosmetics_tank_id': 10000001, 'avatar': 2802021, 'decorate_id': 0, 'halo_id': 5500004}
	b1 := &bots.BotCosmeticState{TankID: 10000001, InRoom: true}
	if err := bots.Roll(cat, b1, bots.NewCosmeticSeededRNG(12345), false); err != nil {
		t.Fatalf("Roll(12345): %v", err)
	}
	if b1.TankExt != 10121 || b1.CosmeticsTankID != 10000001 || b1.Avatar != 2802021 || b1.DecorateID != 0 || b1.HaloID != 5500004 {
		t.Fatalf("Roll(12345) = %+v, want TankExt=10121 Avatar=2802021 DecorateID=0 HaloID=5500004", b1)
	}

	// Python oracle: random.Random(99), skin_only=True on tank 10000038 ->
	// {'tank_id': 10000038, 'tank_ext': 234, 'cosmetics_tank_id': 10000038}
	b2 := &bots.BotCosmeticState{TankID: 10000038, InRoom: true}
	if err := bots.Roll(cat, b2, bots.NewCosmeticSeededRNG(99), true); err != nil {
		t.Fatalf("Roll(99, skinOnly): %v", err)
	}
	if b2.TankExt != 234 || b2.CosmeticsTankID != 10000038 || b2.Avatar != 0 || b2.DecorateID != 0 || b2.HaloID != 0 {
		t.Fatalf("Roll(99, skinOnly) = %+v, want TankExt=234 only", b2)
	}

	// PrepareSelection: respects BotCosmeticsPrepared when tanks match, re-rolls on tank change.
	sel := &bots.CosmeticSelectionState{
		BotCosmeticsPrepared: true,
		Bots:                 []*bots.BotCosmeticState{b1},
	}
	if err := bots.PrepareSelection(cat, sel, bots.NewCosmeticSeededRNG(777)); err != nil {
		t.Fatalf("PrepareSelection cached: %v", err)
	}
	if b1.TankExt != 10121 || sel.BotCosmeticsPrepared {
		t.Fatalf("expected cached cosmetics preserved and flag popped, got ext=%d flag=%v", b1.TankExt, sel.BotCosmeticsPrepared)
	}
	b1.TankID = 10000038
	if err := bots.PrepareSelection(cat, sel, bots.NewCosmeticSeededRNG(99)); err != nil {
		t.Fatalf("PrepareSelection reroll: %v", err)
	}
	if b1.CosmeticsTankID != 10000038 || b1.TankExt != 234 {
		t.Fatalf("expected rerolled tank 10000038, got %+v", b1)
	}
}

func TestEngagementGhostSoulAndGuardsParity(t *testing.T) {
	cat := loadTestCatalog(t)
	ar := makeTestArena(t, cat, 1)
	ghost := spawnTestActor(t, ar, 2, 1, 10000038, geometry.IntPoint{X: 600, Y: 600}, false)
	nowMS := int64(5000)

	var obs arena.Deadline
	obs.Set(nowMS - 250)
	seen := []bots.ContactSample{
		{ID: 11, Generation: 1, Pos: geometry.Point{X: 700, Y: 600}, HP: 0.9, ObservedAt: obs},
		{ID: 12, Generation: 1, Pos: geometry.Point{X: 720, Y: 640}, HP: 0.9, ObservedAt: obs},
	}
	target := seen[0]
	br := &bots.Brain{}

	// Without soul buff: isolated against 2 threats -> retreats.
	if !bots.PrepareEngagement(ar, ghost, br, seen, &target, false, false, nowMS, bots.PolicyElite) {
		t.Fatal("expected Ghost Rider without soul buff to retreat from 2 isolated threats")
	}
	if !br.IsolatedContact {
		t.Fatal("expected IsolatedContact=true without soul buff")
	}

	// With Ghost Rider soul buff 312161: bot_ai10.soul(actor) returns retreat early.
	ghost.ApplyBuff(ar, arena.BuffSpec{TemplateID: 312161, SourceID: ghost.ID, DurationMS: 4000, HasDuration: true}, nowMS)
	if bots.PrepareEngagement(ar, ghost, br, seen, &target, false, false, nowMS, bots.PolicyElite) {
		t.Fatal("expected Ghost Rider in soul form (312161) to return retreat=false early")
	}
	if br.IsolatedContact {
		t.Fatal("expected IsolatedContact=false when in soul form")
	}

	// SpacingRange untargetable guard.
	ghost.UntargetableFlag = true
	if got := bots.SpacingRange(ar, ghost, target, &bots.TeamOrder{Task: "skirmish"}, 180, nowMS, bots.PolicyElite); got != 180 {
		t.Fatalf("SpacingRange while untargetable = %v, want 180", got)
	}
}

func TestExecutionBotAI08BasicAllowedParity(t *testing.T) {
	cat := loadTestCatalog(t)
	ar := makeTestArena(t, cat, 7)
	spidey := spawnTestActor(t, ar, 2, 1, 10000008, geometry.IntPoint{X: 600, Y: 600}, false)
	nowMS := int64(5000)
	spidey.ApplyBuff(ar, arena.BuffSpec{TemplateID: 303113, SourceID: spidey.ID, DurationMS: 3000, HasDuration: true}, nowMS)

	// Goal is behind Spider-Man (400, 600); target is ahead (1000, 600).
	// During flag_hold, 303113 dash-basic would pull Spider-Man away from the flag goal -> suppressed!
	br := &bots.Brain{EliteTask: "flag_hold"}
	br.SetGoal(geometry.Point{X: 400, Y: 600})
	target := bots.ContactSample{ID: 11, Generation: 1, Pos: geometry.Point{X: 1000, Y: 600}}

	if !bots.HoldSuppressedWithBrain(ar, spidey, br, target, false, nowMS) {
		t.Fatal("expected HoldSuppressedWithBrain=true when 303113 dash-basic moves away from flag_hold goal")
	}
	// Structure target bypasses 303113 mobility check.
	structTarget := target
	structTarget.Structure = true
	if bots.HoldSuppressedWithBrain(ar, spidey, br, structTarget, false, nowMS) {
		t.Fatal("expected HoldSuppressedWithBrain=false for structure target")
	}
	// 5-arg HoldSuppressed remains compatible with controller.go.
	if bots.HoldSuppressed(ar, spidey, target, false, nowMS) {
		t.Fatal("expected 5-arg HoldSuppressed=false with nil brain")
	}
}

func TestTeamworkDedicatedModePlannersParity(t *testing.T) {
	cat := loadTestCatalog(t)
	nowMS := int64(10000)

	// 1. Flag / Occupy mode (Map 7) -> planFlag.
	arFlag := makeTestArena(t, cat, 7)
	b1 := spawnTestActor(t, arFlag, 2, 1, 10000003, geometry.IntPoint{X: 500, Y: 500}, false)
	b2 := spawnTestActor(t, arFlag, 3, 1, 10000001, geometry.IntPoint{X: 550, Y: 500}, false)
	ctrlFlag := bots.NewController(arFlag, bots.PolicyElite, nil)
	tdFlag := &bots.TeamDirector{
		Occupy: modes.InstallOccupy([]*modes.FlagState{
			{Index: 0, Position: geometry.IntPoint{X: 1000, Y: 600}, Camp: 0, Score: 10, CaptureMS: 2000},
		}, 0),
	}
	ordersFlag := tdFlag.Orders(arFlag, ctrlFlag, 1, nowMS)
	if len(ordersFlag) != 2 {
		t.Fatalf("expected 2 flag orders, got %d", len(ordersFlag))
	}
	if ordersFlag[b1.ID].Task != "flag_hold" || ordersFlag[b1.ID].Group != "flag:0" || ordersFlag[b1.ID].HoldRadius != 60 {
		t.Fatalf("expected frontline flag_hold order on flag:0, got %+v", ordersFlag[b1.ID])
	}
	if ordersFlag[b2.ID].Group != "flag:0" {
		t.Fatalf("expected second bot in flag:0, got %+v", ordersFlag[b2.ID])
	}

	// 2. Base mode (Map 12) -> planBase + ResolveOrder.
	arBase := makeTestArena(t, cat, 12)
	bBase := spawnTestActor(t, arBase, 2, 1, 10000001, geometry.IntPoint{X: 400, Y: 600}, false)
	home1 := arena.NewTankActor(arena.TankActorConfig{ID: 101, Name: "base", Camp: 1, IsMapObject: true, Position: geometry.IntPoint{X: 250, Y: 600}, Stats: gamedata.Row{"iHp": "10000", "base": "1"}, Behavior: arena.NewMapObjectBehavior(0, geometry.Rect{}, false)})
	arBase.AddActor(home1, 0)
	home2 := arena.NewTankActor(arena.TankActorConfig{ID: 102, Name: "base", Camp: 2, IsMapObject: true, Position: geometry.IntPoint{X: 1700, Y: 600}, Stats: gamedata.Row{"iHp": "10000", "base": "1"}, Behavior: arena.NewMapObjectBehavior(0, geometry.Rect{}, false)})
	arBase.AddActor(home2, 0)
	_ = home1
	ctrlBase := bots.NewController(arBase, bots.PolicyElite, nil)
	tdBase := &bots.TeamDirector{}
	ordersBase := tdBase.Orders(arBase, ctrlBase, 1, nowMS)
	oBase := ordersBase[bBase.ID]
	if oBase == nil || oBase.Group != "base:push" || oBase.SiegeTarget != home2.ID {
		t.Fatalf("expected base:push order targeting enemy home %d, got %+v", home2.ID, oBase)
	}
	resolved := tdBase.ResolveOrder(arBase, bBase, *oBase, nowMS)
	if resolved.Task != "base_push" && resolved.Task != "clear_path" {
		t.Fatalf("ResolveOrder returned unexpected task %q", resolved.Task)
	}

	// 3. Escort mode (Map 70) -> planEscort.
	arEscort := makeTestArena(t, cat, 70)
	bEsc := spawnTestActor(t, arEscort, 2, 1, 10000003, geometry.IntPoint{X: 400, Y: 600}, false)
	ctrlEscort := bots.NewController(arEscort, bots.PolicyElite, nil)
	tdEscort := &bots.TeamDirector{
		Escort: modes.InstallEscort([]*modes.BombCartState{
			modes.NewBombCart(101, 1, geometry.IntPoint{X: 450, Y: 600}, []geometry.IntPoint{{X: 450, Y: 600}, {X: 1600, Y: 600}}),
			modes.NewBombCart(102, 2, geometry.IntPoint{X: 1600, Y: 600}, []geometry.IntPoint{{X: 1600, Y: 600}, {X: 450, Y: 600}}),
		}),
	}
	ordersEscort := tdEscort.Orders(arEscort, ctrlEscort, 1, nowMS)
	if ordersEscort[bEsc.ID] == nil || ordersEscort[bEsc.ID].Task != "bomb_escort" || ordersEscort[bEsc.ID].Group != "bomb:escort" {
		t.Fatalf("expected bomb_escort order, got %+v", ordersEscort[bEsc.ID])
	}

	// 4. Survival mode (Map 30) -> planSurvival with CollapseWarned.
	arSurv := makeTestArena(t, cat, 30)
	bSurv := spawnTestActor(t, arSurv, 2, 1, 10000003, geometry.IntPoint{X: 900, Y: 800}, false)
	ctrlSurv := bots.NewController(arSurv, bots.PolicyElite, nil)
	tdSurv := &bots.TeamDirector{CollapseWarned: true}
	ordersSurv := tdSurv.Orders(arSurv, ctrlSurv, 1, nowMS)
	if ordersSurv[bSurv.ID] == nil || ordersSurv[bSurv.ID].Task != "survive" || ordersSurv[bSurv.ID].HoldRadius != 250 {
		t.Fatalf("expected survive order with HoldRadius=250, got %+v", ordersSurv[bSurv.ID])
	}

	// Deadline safety on TeamDirector & TeamOrder.
	if err := arena.ValidateNoUnregisteredTimeFields(tdFlag); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields(TeamDirector): %v", err)
	}
	_ = pycompat.Round(0)
}
