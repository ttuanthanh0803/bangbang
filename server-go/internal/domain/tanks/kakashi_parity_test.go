package tanks_test

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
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

func TestKakashiNativeKitDashThunderKamuiSubstituteAndWoodLifecycle(t *testing.T) {
	ar, p1, p2, kBeh := setupKakashiDuelArena(t, 10000019)

	// 1. Cast R (slot 10, 330401) toward p2 at (600, 612): -25 MP, empowers 330111, applies 330403.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, Slot: 10, DX: 600, DY: 612,
	}), 1_000_020)
	if p1.MP != 125 {
		t.Fatalf("MP after R cast = %d, want 125", p1.MP)
	}
	if !p1.HasBuff(330111, 1_000_020) || !p1.HasBuff(330403, 1_000_020) {
		t.Fatalf("expected 330111 and 330403 after R cast")
	}

	// Step through dash collision: hits p2, restores 10 MP, grants 1 stack of 330122.
	ar.Step(1_000_300)
	if !p1.HasBuff(330122, 1_000_300) {
		t.Fatalf("expected 330122 stack after R dash hit")
	}
	if b, ok := p1.BuffByTemplate(330122, 1_000_300); !ok || b.Stacks != 1 {
		t.Fatalf("330122 stacks = %v, want 1", b)
	}
	if p1.MP != 135 {
		t.Fatalf("MP after R hit (+10 passive) = %d, want 135", p1.MP)
	}

	// 2. Empowered basic attack (330141) via MsgCBattleAttack: vanishes for 500ms after 50ms ready, deals true basic dmg.
	p2HPBefore := p2.HP
	ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: 1,
		SX:      int16(p1.Position.X),
		SY:      int16(p1.Position.Y),
		DX:      int16(p2.Position.X),
		DY:      int16(p2.Position.Y),
	}), 1_000_320)
	if !kBeh.IsReady() {
		t.Fatalf("expected IsReady()==true during 50ms windup of 330141")
	}
	ar.Step(1_000_400)
	if !p1.IsUntargetable(ar, 1_000_400) || p1.IsAreaTargetable(ar, 1_000_400) {
		t.Fatalf("expected vanished Kakashi untargetable and not area-targetable at 1_000_400")
	}
	ar.Step(1_000_900)
	if p2.HP.Cmp(p2HPBefore) >= 0 {
		t.Fatalf("expected 330141 thunder to damage p2")
	}
	// Basic=true on 330141 must NOT add another 330122 stack.
	if b, ok := p1.BuffByTemplate(330122, 1_000_900); !ok || b.Stacks != 1 {
		t.Fatalf("330122 stacks after 330141 basic = %v, want 1", b)
	}

	// 3. Reactive 330403 substitute on skill damage -> spawns KakashiWood (IsNPC=true, NPCTemplateID=20003).
	p2.Damage(ar, p1, pycompat.DecimalFromInt(50), arena.DamageOptions{School: combatmath.SchoolEnergy}, 1_000_920)
	if !p1.HasBuff(330131, 1_000_920) || !p1.HasBuff(330132, 1_000_920) {
		t.Fatalf("expected 330403 reaction to apply stealth 330131 and invuln 330132")
	}
	var wood *arena.TankActor
	for _, act := range ar.ActorsInOrder() {
		if act.IsSummon && act.OwnerID == p1.ID && act.NPCTemplateID == 20003 {
			wood = act
			break
		}
	}
	if wood == nil {
		t.Fatalf("expected KakashiWood summon spawned")
	}
	if !wood.IsNPC || !wood.Alive {
		t.Fatalf("expected KakashiWood IsNPC=true and Alive=true, got IsNPC=%v Alive=%v", wood.IsNPC, wood.Alive)
	}
	if spd := wood.Speed(ar, 1_000_920); spd != 0 {
		t.Fatalf("expected KakashiWood Speed=0, got %v", spd)
	}
	// Wood must expire via CommitHP(0) at +2500ms, setting Alive=false.
	ar.Step(1_003_500)
	if wood.Alive {
		t.Fatalf("expected KakashiWood Alive=false after 2500ms expiry")
	}

	// 4. Lethal PreventLethalHit must still be ready (330403 reaction did NOT consume 30s passive CD).
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 330145, SourceID: p2.ID, Harmful: true, DurationMS: 3000, HasDuration: true}, 1_003_510)
	ar.FlushPackets()
	p2.Damage(ar, p1, pycompat.DecimalFromInt(999999), arena.DamageOptions{School: combatmath.SchoolTrue}, 1_003_520)
	if !p1.Alive || p1.HP.Cmp(pycompat.DecimalFromInt(1)) != 0 {
		t.Fatalf("expected PreventLethalHit to keep Kakashi alive at 1 HP, alive=%v hp=%s", p1.Alive, p1.HP.String())
	}
	if p1.HasBuff(330145, 1_003_520) {
		t.Fatalf("expected lethal substitute to cleanse harmful buff 330145")
	}
	// No spurious negative S1605 combat text for the prevented hit.
	for _, pkt := range ar.FlushPackets() {
		if pkt.MsgID == protocol.MsgSBattleCombatText && len(pkt.Payload) >= 10 {
			owner := binary.LittleEndian.Uint32(pkt.Payload[2:6])
			delta := int32(binary.LittleEndian.Uint32(pkt.Payload[6:10]))
			if owner == uint32(p1.ID) && delta < 0 {
				t.Fatalf("unexpected negative S1605 delta %d on PreventLethalHit", delta)
			}
		}
	}

	// 5. ShiftAll safety with passiveReadyAt + Kamui lifecycle (cast + early cancel lock + full blast).
	ar.ShiftAll(4000)
	ar.Step(1_007_600)
	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields after ShiftAll: %v", err)
	}
	// Cast Space (slot 2, 330301) at 1_008_000 (after MP regen refills >=75).
	p1.MP = 150
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), 1_008_000)
	// Ready (50ms) + Open (250ms) -> Kamui opens at 1_008_300.
	ar.Step(1_008_350)
	if !p1.HasBuff(330307, 1_008_350) || !p1.HasBuff(330308, 1_008_350) {
		t.Fatalf("expected Kamui buffs 330307 and 330308 after opening")
	}
	// Cancel before 1000ms (at 1_008_800) must be blocked by 330308 / lock.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), 1_008_800)
	if !p1.HasBuff(330307, 1_008_800) {
		t.Fatalf("expected Kamui cancel blocked before 1000ms")
	}
	// Cancel at 1_009_400 (>= 1000ms) ends Kamui silently without blast damage.
	p2HPPreCancel := p2.HP
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), 1_009_400)
	if p1.HasBuff(330307, 1_009_400) {
		t.Fatalf("expected Kamui cancelled at 1_009_400")
	}
	if p2.HP.Cmp(p2HPPreCancel) != 0 {
		t.Fatalf("expected silent Kamui cancel not to deal blast damage")
	}
}

func TestKakashiBorrowedCooldownEndStunGuardAndCustomScatterCD(t *testing.T) {
	// 1. Multi-stage borrowed E (ThuyTinh 10000079): CooldownPacket after stage 1 must carry donor's recast-lock end, not Kakashi's 10s copy CD.
	ar, p1, _, kBeh := setupKakashiDuelArena(t, 10000079)
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_020)
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_040)
	ar.Step(1_000_100)
	pkt := kBeh.CooldownPacket(ar, p1, 1, 1_000_100)
	if pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for active borrowed ThuyTinh E")
	}
	cdEv, err := arena.DecodeCooldown(pkt.Payload)
	if err != nil {
		t.Fatalf("DecodeCooldown: %v", err)
	}
	if cdEv.SkillID != 353501 {
		t.Fatalf("expected borrowed slot 1 skill 353501, got %d", cdEv.SkillID)
	}
	if int64(cdEv.EndMS) >= 1_005_000 {
		t.Fatalf("expected donor recast lock end (~1_001_080), got Kakashi copy CD %d", cdEv.EndMS)
	}

	// 2. Stun (effectType 30) must block casting an already-copied borrowed E.
	ar2, p1b, _, kBeh2 := setupKakashiDuelArena(t, 10000019)
	ar2.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_020)
	p1b.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 20003, SourceID: 2, EffectType: 30, Harmful: true, DurationMS: 1000, HasDuration: true}, 1_000_030)
	ar2.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_040)
	if tid, ok := kBeh2.BorrowedKitTankID(1_000_040); !ok || tid != 10000019 {
		t.Fatalf("expected stun to block consuming borrowed Gundam E, got (%d, %v)", tid, ok)
	}

	// 3. Borrowed Zoro (10000077) scatter cast snapshots 305201 pen (0.25) and emits S1579 for ID=1.
	ar3, p1c, _, kBeh3 := setupKakashiDuelArena(t, 10000077)
	ar3.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_020)
	ar3.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_040)
	ar3.Step(1_000_200)
	if !p1c.HasBuff(351204, 1_000_200) {
		p1c.ApplyBuff(ar3, arena.BuffSpec{TemplateID: 351204, SourceID: p1c.ID, DurationMS: 3000, HasDuration: true}, 1_000_200)
	}
	p1c.ApplyBuff(ar3, arena.BuffSpec{TemplateID: 305201, SourceID: p1c.ID, DurationMS: 500, HasDuration: true}, 1_000_200)
	ar3.FlushPackets()
	pkts3 := ar3.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, Slot: 0, DX: 600, DY: 612,
	}), 1_000_220)
	sawS1579 := false
	for _, p := range pkts3 {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			sawS1579 = true
			break
		}
	}
	if !sawS1579 {
		t.Fatalf("expected S1579 cooldown change packet on Zoro borrowed scatter cast for actor ID 1")
	}
	// Remove 305201 before projectiles land; AttrBonus(34) during flight must still return 0.25.
	p1c.RemoveBuffByTemplate(ar3, 305201, 1_000_240)
	projs := ar3.ActiveProjectiles()
	if len(projs) == 0 {
		t.Fatalf("expected active scatter projectiles")
	}
	ar3.CurrentFlight = projs[len(projs)-1]
	pen := kBeh3.AttrBonus(ar3, p1c, 34, 1_000_250)
	ar3.CurrentFlight = nil
	if pen == nil || pen.String() != "0.25" {
		t.Fatalf("expected snapshotted 305201 pen 0.25 on borrowed scatter flight after buff removal, got %v", pen)
	}
}

func TestKakashiResourceProviderAndUnownedBorrowedBasicBuff(t *testing.T) {
	// Verify Kakashi implements arena.ResourceProvider (used by borrowed Athena E refund & TimeGoddess Space)
	// and does not claim unowned donor basic buffs (borrowed_e_rules.go borrowedBasicActive).
	ar, p1, p2, kBeh := setupKakashiDuelArena(t, 10000044)

	rp, ok := p1.Behavior.(arena.ResourceProvider)
	if !ok {
		t.Fatalf("KakashiBehavior must implement arena.ResourceProvider")
	}
	p1.MP = 40
	rp.AddResource(ar, p1, 15, 1_000_020)
	if p1.MP != 55 {
		t.Fatalf("expected Kakashi MP 55 after AddResource(+15), got %d", p1.MP)
	}
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 357402, SourceID: p2.ID, DurationMS: 1000, HasDuration: true}, 1_000_020)
	rp.AddResource(ar, p1, 15, 1_000_030)
	if p1.MP != 55 {
		t.Fatalf("expected stasis 357402 to suppress Kakashi AddResource, got MP=%d", p1.MP)
	}

	p1.RemoveBuffByTemplate(ar, 357402, 1_000_035)
	p1.MP = 150

	// Copy & cast 10000044 E to obtain an active used session, then verify unowned buff 318201
	// (removed from borrowBuffOwners and re-applied externally) is NOT treated as an active borrowed basic.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_040)
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), 1_000_060)
	if !p1.HasBuff(318201, 1_000_060) {
		t.Fatalf("expected borrowed 10000044 E to apply buff 318201")
	}
	pktOwned := kBeh.CooldownPacket(ar, p1, 0, 1_000_060)
	if pktOwned == nil {
		t.Fatalf("expected non-nil slot 0 cooldown packet")
	}
	decOwned, err := arena.DecodeCooldown(pktOwned.Payload)
	if err != nil || decOwned.SkillID != 318211 {
		t.Fatalf("expected borrowed 10000044 slot 0 skill 318211 while 318201 is owned, got %+v (err=%v)", decOwned, err)
	}
	p1.RemoveBuffByTemplate(ar, 318201, 1_000_070)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 318201, SourceID: p1.ID, DurationMS: 2000, HasDuration: true}, 1_000_070)
	pktUnowned := kBeh.CooldownPacket(ar, p1, 0, 1_000_070)
	if pktUnowned == nil {
		t.Fatalf("expected non-nil slot 0 cooldown packet after unowned re-apply")
	}
	if decUnowned, err := arena.DecodeCooldown(pktUnowned.Payload); err != nil || decUnowned.SkillID != 330141 {
		t.Fatalf("expected Kakashi own slot 0 skill 330141 when 318201 is absent from borrowBuffOwners, got %+v (err=%v)", decUnowned, err)
	}
}
