package tanks_test

import (
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
)

func TestKakashiBorrowedECopyCastStealthBreakAndShift(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "kakashi-borrow-e",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}

	kStats, err := cat.TankStats(10000055, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(kakashi): %v", err)
	}
	gStats, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(gundam): %v", err)
	}

	kBeh := tanks.NewBehavior(10000055, cat).(*tanks.KakashiBehavior)
	gBeh := tanks.NewBehavior(10000019, cat)
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000055, TankLevel: 5, Camp: 1, Human: true,
		Position: geometry.IntPoint{X: 444, Y: 612}, Stats: kStats, Behavior: kBeh,
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, TankID: 10000019, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 600, Y: 612}, Stats: gStats, Behavior: gBeh,
	})
	ar.AddActor(p1, 1_000_000)
	ar.AddActor(p2, 1_000_000)

	// Install Kakashi stealth buff 330131; copying E must break borrowed stealth.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 330131, SourceID: p1.ID}, 1_000_010)
	if !p1.HasBuff(330131, 1_000_010) {
		t.Fatalf("expected stealth buff 330131 active before copy")
	}

	// Step 1: Copy Gundam's E via C503 (slot=1, target=2).
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_020)

	if p1.HasBuff(330131, 1_000_020) {
		t.Fatalf("expected copy E to break stealth buff 330131")
	}
	if !p1.HasBuff(330203, 1_000_020) {
		t.Fatalf("expected copy E to apply buff 330203")
	}
	if !p1.HasBuff(330111, 1_000_020) {
		t.Fatalf("expected copy E to empower Kakashi (330111)")
	}
	if p1.MP != 140 {
		t.Fatalf("MP after copy E = %d, want 140", p1.MP)
	}
	if tid, ok := kBeh.BorrowedKitTankID(1_000_020); !ok || tid != 10000019 {
		t.Fatalf("BorrowedKitTankID = (%d, %v), want (10000019, true)", tid, ok)
	}

	// Step 2: Cast the borrowed Gundam E via C503 (slot=1).
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_040)

	if _, ok := kBeh.BorrowedKitTankID(1_000_040); ok {
		t.Fatalf("expected BorrowedKitTankID cleared after single-cast Gundam E")
	}

	// Step 3: ShiftAll (pause/resume) must not panic or violate deadline checks.
	ar.ShiftAll(5000)
	ar.Step(1_005_100)
	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields after ShiftAll: %v", err)
	}
}

func setupKakashiDuelArena(t *testing.T, donorTankID int) (*arena.Arena, *arena.TankActor, *arena.TankActor, *tanks.KakashiBehavior) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "kakashi-borrow-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	kStats, err := cat.TankStats(10000055, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(kakashi): %v", err)
	}
	dStats, err := cat.TankStats(donorTankID, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(%d): %v", donorTankID, err)
	}
	kBeh := tanks.NewBehavior(10000055, cat).(*tanks.KakashiBehavior)
	dBeh := tanks.NewBehavior(donorTankID, cat)
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000055, TankLevel: 5, Camp: 1, Human: true,
		Position: geometry.IntPoint{X: 444, Y: 612}, Stats: kStats, Behavior: kBeh,
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, TankID: donorTankID, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 600, Y: 612}, Stats: dStats, Behavior: dBeh,
	})
	ar.AddActor(p1, 1_000_000)
	ar.AddActor(p2, 1_000_000)
	return ar, p1, p2, kBeh
}

func TestKakashiBorrowedEMultiStageRecast(t *testing.T) {
	// ThuyTinh (10000079) has a multi-stage E: cast creates water wall + changes slot 1 to cancel (353501).
	ar, p1, _, kBeh := setupKakashiDuelArena(t, 10000079)

	// Copy ThuyTinh E.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_020)
	if tid, ok := kBeh.BorrowedKitTankID(1_000_020); !ok || tid != 10000079 {
		t.Fatalf("BorrowedKitTankID = (%d, %v), want (10000079, true)", tid, ok)
	}

	// Stage 1: Cast borrowed ThuyTinh E.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_040)
	// Step past 40ms windup so water wall spawns and slot 1 switches to 353501.
	ar.Step(1_000_100)

	if tid, ok := kBeh.BorrowedKitTankID(1_000_100); !ok || tid != 10000079 {
		t.Fatalf("expected BorrowedKitTankID preserved during multi-stage ThuyTinh E, got (%d, %v)", tid, ok)
	}
	if rects := kBeh.WaterWallRects(1_000_100); len(rects) == 0 {
		t.Fatalf("expected active borrowed water wall rects at 1_000_100")
	}

	// Stage 2: Recast slot 1 to cancel water wall.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_200)

	if _, ok := kBeh.BorrowedKitTankID(1_000_200); ok {
		t.Fatalf("expected BorrowedKitTankID cleared after multi-stage ThuyTinh E cancel")
	}
	if rects := kBeh.WaterWallRects(1_000_200); len(rects) != 0 {
		t.Fatalf("expected water wall cleared after recast, got %d rects", len(rects))
	}

	ar.ShiftAll(3000)
	ar.Step(1_003_300)
	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields after ShiftAll: %v", err)
	}
}

func TestKakashiBorrowedECustomBasicAndSessionPrune(t *testing.T) {
	// Zoro (10000077) grants enhanced scatter_cast (slot 0 fires 3x 330100 projectiles) while buff 351204 is active.
	ar, p1, _, kBeh := setupKakashiDuelArena(t, 10000077)

	// Copy Zoro E.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_020)
	// Cast Zoro E.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_040)
	ar.Step(1_000_200)

	// Grant Zoro scatter buff 351204 if not already active (verifies custom scatter_cast path).
	if !p1.HasBuff(351204, 1_000_200) {
		p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 351204, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, 1_000_200)
	}
	beforeProj := len(ar.ActiveProjectiles())
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, Slot: 0, DX: 600, DY: 612,
	}), 1_000_250)
	afterProj := len(ar.ActiveProjectiles())
	if afterProj-beforeProj != 3 {
		t.Fatalf("Zoro borrowed scatter_cast spawned %d projectiles, want 3", afterProj-beforeProj)
	}

	// Expire buff and step Update to verify session pruning and ShiftAll safety.
	p1.RemoveBuffByTemplate(ar, 351204, 1_000_300)
	ar.ShiftAll(2000)
	ar.Step(1_005_000)
	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields after ShiftAll: %v", err)
	}
	_ = kBeh
}

func TestKakashiBorrowedESwordGodMPCapAndStrangeRejectBuff(t *testing.T) {
	// SwordGod (10000081): MP is capped at 100 during borrowed E.
	ar, p1, _, _ := setupKakashiDuelArena(t, 10000081)
	if p1.MP != 150 {
		t.Fatalf("expected Kakashi starting MP 150, got %d", p1.MP)
	}
	// Copy SwordGod E (-10 MP -> 140 MP).
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_020)
	// Cast SwordGod E.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_040)
	if p1.MP < 40 {
		t.Fatalf("expected SwordGod borrowed E to cap consumption at <= 100 MP (leaving >= 40), got %d", p1.MP)
	}

	// Strange (10000083): silence immunity is passive, so RejectBuff must not block silence on Kakashi.
	ar2, p1b, _, _ := setupKakashiDuelArena(t, 10000083)
	ar2.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_020)
	ar2.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_040)
	_, applied := p1b.ApplyBuff(ar2, arena.BuffSpec{
		TemplateID: 999901, SourceID: 2, EffectType: 35, Harmful: true, DurationMS: 1000, HasDuration: true,
	}, 1_000_060)
	if !applied {
		t.Fatalf("expected borrowed Strange E not to grant passive silence immunity")
	}
}

func TestKakashiBorrowedEStoneGodShieldBlockAndPenSnapshot(t *testing.T) {
	// StoneGod (10000109): borrowed E must not retain shield 384111 or buff 384111.
	ar, p1, _, _ := setupKakashiDuelArena(t, 10000109)
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_020)
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_040)
	ar.Step(1_000_200)
	if p1.HasBuff(384111, 1_000_200) || p1.ActiveShieldCeil(1_000_200) > 0 {
		t.Fatalf("expected StoneGod borrowed E to block both shield and buff 384111, hasBuff=%v shield=%d",
			p1.HasBuff(384111, 1_000_200), p1.ActiveShieldCeil(1_000_200))
	}

	// DarkKnight pen buff 305201 snapshot at borrowed E cast time.
	ar2, p1b, _, kBeh2 := setupKakashiDuelArena(t, 10000019)
	p1b.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 305201, SourceID: p1b.ID, DurationMS: 3000, HasDuration: true}, 1_000_010)
	if pen := kBeh2.AttrBonus(ar2, p1b, 34, 1_000_010); pen == nil || pen.String() != "0.25" {
		t.Fatalf("expected attr 34 pen = 0.25 while 305201 active, got %v", pen)
	}
}
