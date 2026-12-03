package tanks_test

import (
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupNoelArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "noel-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1054, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sNoel, err := cat.TankStats(10000054, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000054): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Noel", TankID: 10000054, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sNoel, Loadout: loadout, Behavior: tanks.NewBehavior(10000054, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestNoelParityChargesAndCrystalCDR(t *testing.T) {
	ar, fc, noel, _ := setupNoelArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := noel.Behavior.(*tanks.NoelBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Rejected cast (start == dest) must not trigger cooldown
	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(noel.Position.X), DY: int16(noel.Position.Y),
	}), now)
	if noel.CooldownEnd(2) != 0 {
		t.Fatalf("expected rejected Space cast not to set cooldown, got %d", noel.CooldownEnd(2))
	}

	// Cast E (slot 1): consumes 1 charge, 6000ms regen with 20% crystal CDR -> 4800ms
	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during E windup")
	}
	cs1, ok := noel.Cooldowns.Get(1)
	if !ok || cs1.Charges == nil || cs1.Charges.Available != 2 {
		t.Fatalf("expected slot 1 Charges.Available == 2, got %+v", cs1)
	}
	if cs1.NextCharge.AtMS-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on E charge regen (4800), got %d", cs1.NextCharge.AtMS-now)
	}
}

type noelTestWaterWall struct {
	arena.BaseBehavior
	rect geometry.Rect
}

func (w *noelTestWaterWall) WaterWallRects(_ int64) []geometry.Rect {
	return []geometry.Rect{w.rect}
}

func TestNoelParityBasicAndEHealDamageAndTurretExclusion(t *testing.T) {
	ar, fc, noel, enemy := setupNoelArena(t, nil)
	cat := ar.Catalog
	sAlly, _ := cat.TankStats(10000019, 5, 0)
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(ally, now)

	// Spawn a Hulu turret (NPCTemplateID=20017) and Minion turret (NPCTemplateID=20006) along E's path.
	huluTurret := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, Name: "HuluTurret", TankID: 10000037, TankLevel: 5, NPCTemplateID: 20017,
		Camp: 2, IsNPC: true, IsSummon: true, Position: geometry.IntPoint{X: 560, Y: 612}, Stats: sAlly,
	})
	minionTurret := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, Name: "MinionTurret", TankID: 10000060, TankLevel: 5, NPCTemplateID: 20006,
		Camp: 1, IsNPC: true, IsSummon: true, Position: geometry.IntPoint{X: 580, Y: 612}, Stats: sAlly,
	})
	ar.AddActor(huluTurret, now)
	ar.AddActor(minionTurret, now)

	// Basic attack (C510) uses iEgAtk energy damage and does NOT drop a gift.
	enemyBeforeBasic := enemy.HP.String()
	ar.HandleInput(noel.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(noel.Position.X), SY: int16(noel.Position.Y), DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for step := int64(20); step <= 300; step += 20 {
		ar.Step(now + step)
	}
	if enemy.HP.String() == enemyBeforeBasic {
		t.Fatalf("expected basic attack 329100 to deal damage to enemy")
	}

	// Injure Noel, Ally, and MinionTurret before casting E.
	tE := now + 1000
	noel.CommitHP(ar, pycompat.MustDecimal("500"), enemy, false, tE)
	ally.CommitHP(ar, pycompat.MustDecimal("500"), enemy, false, tE)
	minionTurret.CommitHP(ar, pycompat.MustDecimal("500"), enemy, false, tE)
	huluBefore := huluTurret.HP.String()
	enemyBeforeE := enemy.HP.String()

	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), tE)
	beh := noel.Behavior.(*tanks.NoelBehavior)
	if !beh.IsReady() || noel.Speed(ar, tE) != 0 || !noel.Blocked(ar, "move", tE) {
		t.Fatalf("expected E windup to lock ready/speed=0/move blocked")
	}

	// Complete 50ms windup and reindeer flight across x=444..700.
	for step := int64(20); step <= 500; step += 20 {
		ar.Step(tE + step)
	}
	if beh.IsReady() {
		t.Fatalf("expected ready cleared after 50ms windup")
	}
	if noel.HP.Cmp(pycompat.MustDecimal("500")) <= 0 {
		t.Fatalf("expected E cast to heal Noel; hp=%s", noel.HP.String())
	}
	if ally.HP.Cmp(pycompat.MustDecimal("500")) <= 0 {
		t.Fatalf("expected E reindeer to heal ally; hp=%s", ally.HP.String())
	}
	if enemy.HP.Cmp(pycompat.MustDecimal(enemyBeforeE)) >= 0 {
		t.Fatalf("expected E reindeer to damage enemy; hp before=%s after=%s", enemyBeforeE, enemy.HP.String())
	}
	if huluTurret.HP.String() != huluBefore {
		t.Fatalf("expected E reindeer to skip Hulu turret (NPCTemplateID=20017), hp before=%s after=%s", huluBefore, huluTurret.HP.String())
	}
	if minionTurret.HP.String() != "500.000" && minionTurret.HP.String() != "500" {
		t.Fatalf("expected E reindeer to skip Minion turret (NPCTemplateID=20006), hp=%s", minionTurret.HP.String())
	}

	// Verify charge refill at tE+6000 emits S1572 cooldown packet.
	pkts := ar.Step(tE + 6000)
	sawRefillCD := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldown {
			if dec, err := arena.DecodeCooldown(p.Payload); err == nil && dec.OwnerID == uint32(noel.ID) && dec.Slot == 1 && dec.Count == 3 {
				sawRefillCD = true
			}
		}
	}
	if !sawRefillCD {
		t.Fatalf("expected E charge refill in Update to emit S1572 with Count=3")
	}
}

func TestNoelParityGiftsAndPickup(t *testing.T) {
	// Use RNG overrides to deterministically force Purple (329103), Green (329104), Red (329105) gifts.
	// Note: dropGift draws rng.Intn(3) for template, then rng.Intn(len(cands)) for candidate index.
	// With 0.0 -> tmpl[0]=329103, 0.4 -> tmpl[1]=329104, 0.8 -> tmpl[2]=329105.
	cat := loadCatalogForTanks(t)
	bm, _ := geometry.LoadBattleMap(cat, 101)
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, _ := arena.NewArena(arena.ArenaConfig{
		MatchID: "noel-gifts", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
		RNG: pycompat.NewPythonRandom(1, []float64{
			0.0, 0.0, // Gift 1: Purple 329103 at cand[0] (+72, 0)
			0.4, 0.0, // Gift 2: Green 329104 at cand[0] (+72, 0)
			0.8, 0.0, // Gift 3: Red 329105 at cand[0] (+72, 0)
		}),
	})
	sNoel, _ := cat.TankStats(10000054, 5, 0)
	sAlly, _ := cat.TankStats(10000019, 5, 0)
	noel := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Noel", TankID: 10000054, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sNoel, Behavior: tanks.NewBehavior(10000054, cat),
	})
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444 + 72, Y: 612},
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(noel, now)
	ar.AddActor(ally, now)

	// Cast Space (slot 2 -> 25000ms CD) -> drops Purple gift (329103) at (444+72, 612).
	// Both Noel (ID=1, dist=72) and Ally (ID=2, dist=0) are in 72px pickup range at frac=0; ID=1 wins tiebreaker.
	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 800, DY: 612,
	}), now)
	// Gift iLifeTime=1000 -> lands at now+1000, pollGift runs at now+1050.
	cdBeforePurple := noel.CooldownEnd(2)
	for step := int64(20); step <= 1100; step += 20 {
		ar.Step(now + step)
	}
	if !noel.HasBuff(329113, now+1100) || ally.HasBuff(329113, now+1100) {
		t.Fatalf("expected Noel (ID=1) to win tiebreaker for Purple gift 329113 (noel=%v ally=%v)",
			noel.HasBuff(329113, now+1100), ally.HasBuff(329113, now+1100))
	}
	if cdBeforePurple-noel.CooldownEnd(2) != 500 {
		t.Fatalf("expected Purple gift pickup to reduce Space CD by 500ms (before=%d after=%d)", cdBeforePurple, noel.CooldownEnd(2))
	}

	// Cast E (slot 1) -> drops Green gift (329104) at (444+72, 612).
	// Kill Noel before pickup so Ally picks up Green shield and dead Noel does NOT get CD reduction.
	t2 := now + 2000
	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 800, DY: 612,
	}), t2)
	noel.CommitHP(ar, pycompat.DecimalFromInt(0), ally, false, t2+500)
	cdBeforeGreen := noel.CooldownEnd(2)
	for step := int64(20); step <= 1100; step += 20 {
		ar.Step(t2 + step)
	}
	if !ally.HasBuff(329114, t2+1100) || len(ally.Shields) == 0 {
		t.Fatalf("expected ally to receive Green gift shield 329114")
	}
	if noel.CooldownEnd(2) != cdBeforeGreen {
		t.Fatalf("expected dead Noel not to receive gift CD reduction (before=%d after=%d)", cdBeforeGreen, noel.CooldownEnd(2))
	}

	// Respawn Noel, cast R (slot 10) -> drops Red gift (329105) at (444+72, 612).
	t3 := t2 + 10000
	noel.Respawn(ar, t3)
	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 800, DY: 612,
	}), t3)
	// Let gift land at t3+1000, picked up at t3+1050.
	cdBeforeRed := noel.CooldownEnd(2)
	for step := int64(20); step <= 1100; step += 20 {
		ar.Step(t3 + step)
	}
	pickupAt := t3 + 1050
	expectedRem := pycompat.Round(float64(max(int64(0), cdBeforeRed-pickupAt-500)) * 0.8)
	if noel.CooldownEnd(2) != pickupAt+expectedRem {
		t.Fatalf("expected Red gift to reduce Space CD to %d, got %d", pickupAt+expectedRem, noel.CooldownEnd(2))
	}
}

func TestNoelParityRSnowballAndInterrupts(t *testing.T) {
	ar, fc, noel, enemy := setupNoelArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.Position = geometry.IntPoint{X: 444 + 720, Y: 612}

	// 1. Interrupt R windup via silence (buff 329305 has nEffectType=66, fEffectValB=62).
	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 1500, DY: 612,
	}), now)
	beh := noel.Behavior.(*tanks.NoelBehavior)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() during R windup")
	}
	noel.ApplyBuff(ar, arena.BuffSpec{TemplateID: 329305, SourceID: enemy.ID}, now+10)
	if beh.IsReady() {
		t.Fatalf("expected silence (nEffectType=66) to interrupt R windup")
	}
	ar.Step(now + 60)
	// Enemy should NOT be damaged since R windup was interrupted.
	if enemy.HP.Cmp(enemy.MaxHP) != 0 {
		t.Fatalf("expected no R snowball after windup interrupt, enemy HP=%s", enemy.HP.String())
	}

	// 2. Normal R cast beyond 720px clamps to 720px and explodes AoE (damaging + slowing enemy).
	tR := now + 20000
	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 2000, DY: 612,
	}), tR)
	for step := int64(20); step <= 900; step += 20 {
		ar.Step(tR + step)
	}
	if enemy.HP.Cmp(enemy.MaxHP) >= 0 {
		t.Fatalf("expected R snowball AoE to damage enemy at 720px clamp")
	}
	if !enemy.HasBuff(329402, tR+800) {
		t.Fatalf("expected R snowball AoE to apply slow buff 329402")
	}
}

func TestNoelParityBoxLifecycleAndShiftAll(t *testing.T) {
	ar, fc, noel, enemy := setupNoelArena(t, nil)
	cat := ar.Catalog
	sEnemyAlly, _ := cat.TankStats(10000019, 5, 0)
	enemyAlly := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "EnemyAlly", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sEnemyAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(enemyAlly, now)

	// Give enemy an active cooldown on slot 1 to verify FreezeCooldowns.
	enemy.SetCooldown(1, 100201, now+5000)

	// 1. Space hit -> cleanse 329302 before 830ms cancels box spawn.
	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for step := int64(20); step <= 300; step += 20 {
		ar.Step(now + step)
	}
	if !enemy.HasBuff(329302, now+300) {
		t.Fatalf("expected Space projectile to apply 329302 mark")
	}
	enemy.Cleanse(ar, now+400)
	ar.Step(now + 1000)
	if enemy.NoelBoxID != 0 {
		t.Fatalf("expected cleansed 329302 to cancel box spawn")
	}

	// 2. Second Space after CD -> spawns NoelBox after 830ms, freezes enemy CD across ShiftAll, rescued by EnemyAlly.
	t2 := now + 26000
	enemy.SetCooldown(1, 100201, t2+5000)
	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), t2)
	for step := int64(20); step <= 1000; step += 20 {
		ar.Step(t2 + step)
	}
	if enemy.NoelBoxID == 0 {
		t.Fatalf("expected enemy to be trapped in NoelBox")
	}
	box, ok := ar.Actor(enemy.NoelBoxID)
	if !ok || !box.Alive || box.NPCTemplateID != 329303 || !box.IsNPC {
		t.Fatalf("expected living NoelBox with NPCTemplateID=329303 IsNPC=true, got %+v", box)
	}
	// Verify box blocks ally shield 329114 and heals.
	if box.AddBuffShield(ar, 329114, pycompat.DecimalFromInt(500), noel, 0, false, t2+1000) {
		t.Fatalf("expected NoelBox to reject shield buff 329114")
	}
	box.CommitHP(ar, pycompat.DecimalFromInt(3000), enemyAlly, false, t2+1000)
	if res, _ := box.RestoreHP(ar, pycompat.DecimalFromInt(500), noel, t2+1000); (res.EffectiveHeal != nil && !res.EffectiveHeal.IsZero()) || box.HP.String() != "3000.000" {
		t.Fatalf("expected NoelBox HealBlocked, res=%+v hp=%s", res, box.HP.String())
	}
	// Verify PositionOverride pins box even if Position is mutated.
	origPos := box.Position
	box.Position = geometry.IntPoint{X: 999, Y: 999}
	if p := box.PositionAt(t2 + 1000); p.X != float64(origPos.X) || p.Y != float64(origPos.Y) {
		t.Fatalf("expected NoelBox PositionOverride to pin %v, got %v", origPos, p)
	}
	box.Position = origPos

	// Pause/Resume ShiftAll(1000) while trapped and verify cooldown freezes across ticks.
	cdBeforeFreeze := enemy.CooldownEnd(1)
	ar.Step(t2 + 1500)
	ar.ShiftAll(1000)
	ar.Step(t2 + 3000)
	if enemy.CooldownEnd(1)-cdBeforeFreeze < 1500 {
		t.Fatalf("expected enemy cooldown to freeze across Step+ShiftAll (before=%d after=%d)", cdBeforeFreeze, enemy.CooldownEnd(1))
	}

	// EnemyAlly breaks the box by dealing lethal damage -> early release.
	_, _ = enemyAlly.Damage(ar, box, pycompat.DecimalFromInt(6000), arena.DamageOptions{School: "true", IgnoreArmor: true}, t2+3020)
	if box.Alive {
		t.Fatalf("expected NoelBox to die from 6000 true damage")
	}
	if enemy.NoelBoxID != 0 {
		t.Fatalf("expected enemy NoelBoxID cleared on box destruction, got %d", enemy.NoelBoxID)
	}
	if enemy.HasBuff(329304, t2+3020) || enemy.HasBuff(329305, t2+3020) || enemy.HasBuff(329306, t2+3020) {
		t.Fatalf("expected box buffs removed on rescue")
	}

	// 3. Verify 8000ms auto-expiry release.
	t3 := t2 + 30000
	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), t3)
	for step := int64(20); step <= 1000; step += 20 {
		ar.Step(t3 + step)
	}
	if enemy.NoelBoxID == 0 {
		t.Fatalf("expected second NoelBox trap")
	}
	box2ID := enemy.NoelBoxID
	// Advance past 830ms box spawn + 8000ms box duration.
	for step := int64(1050); step <= 9200; step += 50 {
		ar.Step(t3 + step)
	}
	if enemy.NoelBoxID != 0 {
		t.Fatalf("expected NoelBox %d to auto-release after 8000ms", box2ID)
	}
}

func TestNoelParityWaterWallAndBorrowedMode(t *testing.T) {
	ar, fc, noel, enemy := setupNoelArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.Position = geometry.IntPoint{X: 700, Y: 612}

	// Place a temporary water wall between Noel (444,612) and Enemy (700,612).
	wall := arena.NewTankActor(arena.TankActorConfig{
		ID: 99, Name: "Wall", TankID: 10000051, TankLevel: 5, Camp: 2,
		IsNPC: true, IsSummon: true, Position: geometry.IntPoint{X: 550, Y: 612},
		Stats:    enemy.Stats,
		Behavior: &noelTestWaterWall{rect: geometry.Rect{Left: 530, Top: 560, Right: 570, Bottom: 660}},
	})
	ar.AddActor(wall, now)

	// E reindeer (329201) should be stopped by water wall before reaching enemy at 700.
	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now)
	for step := int64(20); step <= 500; step += 20 {
		ar.Step(now + step)
	}
	if enemy.HP.Cmp(enemy.MaxHP) != 0 {
		t.Fatalf("expected water wall to block 329201 E reindeer before enemy, hp=%s", enemy.HP.String())
	}

	// Drain Noel's own passive gift from the E cast at now before testing borrowed mode.
	for step := int64(520); step <= 1500; step += 20 {
		ar.Step(now + step)
	}

	// Borrowed mode: SetBorrowedMode(true) suppresses _gift and host slot-1 Charges overwrite.
	tBorrow := now + 2000
	donor := tanks.NewBehavior(10000054, ar.Catalog)
	bb, ok := donor.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("NoelBehavior must implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)
	cat := ar.Catalog
	sKakashi, _ := cat.TankStats(10000055, 5, 0)
	kakashi := arena.NewTankActor(arena.TankActorConfig{
		ID: 50, AcctID: 1050, Name: "Kakashi", TankID: 10000055, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 500},
		Stats: sKakashi,
	})
	ar.AddActor(kakashi, tBorrow)
	if !donor.Cast(ar, kakashi, arena.CastRequest{
		Slot:  1,
		Start: kakashi.Position,
		Dest:  geometry.IntPoint{X: 700, Y: 500},
	}, tBorrow) {
		t.Fatalf("expected borrowed Noel E Cast to succeed")
	}
	if cs1, ok := kakashi.Cooldowns.Get(1); ok && cs1.Charges != nil {
		t.Fatalf("borrowed Noel E must not overwrite host slot-1 Charges")
	}
	for step := int64(20); step <= 1200; step += 20 {
		for _, p := range ar.Step(tBorrow + step) {
			if p.MsgID == protocol.MsgSBattleSpawnObj {
				t.Fatalf("borrowed Noel E must not drop passive gifts (got S1556)")
			}
		}
	}
}
