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

func setupZhaoYunArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "zhaoyun-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1067, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sZY, err := cat.TankStats(10000067, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000067): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "ZhaoYun", TankID: 10000067, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sZY, Loadout: loadout, Behavior: tanks.NewBehavior(10000067, cat),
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

func TestZhaoYunParityChargesCrystalCDRAndIsReady(t *testing.T) {
	ar, fc, zy, _ := setupZhaoYunArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := zy.Behavior.(*tanks.ZhaoYunBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}
	for _, slot := range []int{1, 10} {
		cs, ok := zy.Cooldowns.Get(slot)
		if !ok || cs == nil || cs.Charges == nil || cs.Charges.Available != 2 {
			t.Fatalf("expected slot %d charges=2 on spawn, got %+v", slot, cs)
		}
	}

	now := fc.Now().UnixMilli()
	// Cast slot 2 (Space): IsReady() during 100ms windup, 25000ms * 0.8 = 20000ms crystal CDR.
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during slot 2 windup")
	}
	if zy.CooldownEnd(2)-now != 20000 {
		t.Fatalf("expected 20%% crystal CDR on Space (20000), got %d", zy.CooldownEnd(2)-now)
	}
	// Advance past slot 2 windup (100ms) so dash (slot 1) is not blocked.
	fc.Advance(150 * time.Millisecond)
	now2 := fc.Now().UnixMilli()
	ar.Step(now2)

	// Cast slot 1 (E): charge regen 8000ms * 0.8 = 6400ms; inter-cast 1500ms.
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now2)
	cs1After, _ := zy.Cooldowns.Get(1)
	if cs1After.Charges.Available != 1 || cs1After.NextCharge.AtMS != now2+6400 {
		t.Fatalf("expected E charge=1, nextCharge=%d, got %+v", now2+6400, cs1After)
	}
	if zy.CooldownEnd(1)-now2 != 1500 {
		t.Fatalf("expected inter-cast CD 1500 on charge slot 1, got %d", zy.CooldownEnd(1)-now2)
	}
	if pkt := beh.CooldownPacket(ar, zy, 1, now2); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}

func TestZhaoYunBasicShotAndChannelInputs(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 37)
	if err != nil {
		t.Fatalf("LoadBattleMap(37): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "zhaoyun-map37",
		SceneID: 1,
		MapID:   37,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1067, nil),
	})
	if err != nil {
		t.Fatalf("NewArena(37): %v", err)
	}
	sZY, err := cat.TankStats(10000067, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000067): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	zy := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "ZhaoYun", TankID: 10000067, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 180, Y: 492},
		Stats: sZY, Behavior: tanks.NewBehavior(10000067, cat),
	})
	enemyEast := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "EnemyEast", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 300, Y: 492},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	enemyNorth := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "EnemyNorth", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 180, Y: 392},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	enemySouth := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "EnemySouth", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 180, Y: 592},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(zy, now)
	ar.AddActor(enemyEast, now)
	ar.AddActor(enemyNorth, now)
	ar.AddActor(enemySouth, now)

	// Unsolicited C510 when not channeling must be swallowed without firing or setting CD.
	ar.HandleInput(zy.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 180, SY: 492, DX: 300, DY: 492,
	}), now)
	if projs := ar.ActiveProjectiles(); len(projs) != 0 || zy.CooldownEnd(0) != 0 {
		t.Fatalf("expected unsolicited C510 swallowed: projectiles=%d cd0=%d", len(projs), zy.CooldownEnd(0))
	}

	// C503 Slot 0 with TargetID=0 on map 37 must fire bullet 342100 and hit enemyEast.
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, TargetID: 0, DX: 300, DY: 492,
	}), now)
	projs := ar.ActiveProjectiles()
	if len(projs) != 1 || projs[0].SkillTemplate != 342100 {
		t.Fatalf("expected 1 projectile with SkillTemplate=342100, got %+v", projs)
	}
	if zy.CooldownEnd(0) <= now {
		t.Fatalf("expected slot 0 cooldown > %d, got %d", now, zy.CooldownEnd(0))
	}
	eastHPBefore := enemyEast.HP.String()
	fc.Advance(500 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	if enemyEast.HP.String() == eastHPBefore {
		t.Fatalf("expected basic bullet 342100 to damage enemyEast on map 37, HP remained %s", eastHPBefore)
	}

	// Cast R (Slot 10) aimed east, then steer with C510 (aimPending) north and C514 (MsgCBattleAim) south.
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 300, DY: 492,
	}), now)
	ar.HandleInput(zy.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 180, SY: 492, DX: 180, DY: 392,
	}), now)
	northHPBefore := enemyNorth.HP.String()
	fc.Advance(200 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	if enemyNorth.HP.String() == northHPBefore {
		t.Fatalf("expected C510 aimPending steer to hit enemyNorth, HP remained %s", northHPBefore)
	}

	aimBuf := make([]byte, 8)
	binary.LittleEndian.PutUint32(aimBuf[0:4], ar.SceneID)
	binary.LittleEndian.PutUint16(aimBuf[4:6], uint16(int16(180)))
	binary.LittleEndian.PutUint16(aimBuf[6:8], uint16(int16(592)))
	ar.HandleInput(zy.ID, protocol.MsgCBattleAim, aimBuf, now)
	southHPBefore := enemySouth.HP.String()
	fc.Advance(200 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	if enemySouth.HP.String() == southHPBefore {
		t.Fatalf("expected C514 MsgCBattleAim steer to hit enemySouth, HP remained %s", southHPBefore)
	}
}

func TestZhaoYunPassive10PercentArmorHitTimeLifestealAndChargeOverflow(t *testing.T) {
	ar, fc, zy, enemy := setupZhaoYunArena(t, nil)
	now := fc.Now().UnixMilli()

	// Base armor before passive stacks.
	baseArmor := zy.CombatStat(ar, "iArmor", now)
	baseEgArmor := zy.CombatStat(ar, "iEgArmor", now)

	// Shielded hit (0 HPLoss) must NOT add passive stacks or rage CDR.
	_ = zy.AddShield(ar, "test-shield", pycompat.DecimalFromInt(500), combatmath.ShieldAll, 5000, now)
	_, _ = enemy.Damage(ar, zy, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School: combatmath.SchoolPhysical,
		Basic:  true,
	}, now)
	if zy.HasBuff(342102, now) || zy.HasBuff(342103, now) {
		t.Fatalf("shielded 0 HPLoss hit must not grant passive stacks")
	}

	// Clear shield, take 1 real HP hit -> +1 stack = +10% iArmor & +10% iEgArmor (not +15%).
	zy.Shields = nil
	_, _ = enemy.Damage(ar, zy, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School: combatmath.SchoolPhysical,
		Basic:  true,
	}, now)
	if !zy.HasBuff(342102, now) {
		t.Fatalf("expected buff 342102 after real HP damage")
	}
	expectedArmor := pycompat.MustDecimal("1.1")
	_ = ar.DecCtx.Mul(expectedArmor, baseArmor, expectedArmor)
	expectedEgArmor := pycompat.MustDecimal("1.1")
	_ = ar.DecCtx.Mul(expectedEgArmor, baseEgArmor, expectedEgArmor)
	if got := zy.CombatStat(ar, "iArmor", now); got.Cmp(expectedArmor) != 0 {
		t.Fatalf("1-stack iArmor = %s, want %s (+10%%)", got.String(), expectedArmor.String())
	}
	if got := zy.CombatStat(ar, "iEgArmor", now); got.Cmp(expectedEgArmor) != 0 {
		t.Fatalf("1-stack iEgArmor = %s, want %s (+10%%)", got.String(), expectedEgArmor.String())
	}

	// Hit-time lifesteal on basic attack: fire shot at 1 stack (35% lifesteal),
	// gain 2 more stacks while bullet is in flight (55% lifesteal), verify heal uses 55%.
	enemy.Position = geometry.IntPoint{X: 700, Y: 612}
	zy.HP = pycompat.DecimalFromInt(1000)
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 700, DY: 612,
	}), now)
	// Gain 2 more hits mid-flight -> 3 stacks total (25% + 30% = 55% basic lifesteal).
	for i := 0; i < 2; i++ {
		_, _ = enemy.Damage(ar, zy, pycompat.DecimalFromInt(10), arena.DamageOptions{
			School: combatmath.SchoolTrue,
			Basic:  true,
		}, now)
	}
	zyHPBeforeHit := pycompat.MustDecimal(zy.HP.String())
	enemyHPBeforeHit := pycompat.MustDecimal(enemy.HP.String())
	fc.Advance(460 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	hpLoss := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Sub(hpLoss, enemyHPBeforeHit, enemy.HP)
	if hpLoss.Sign() <= 0 {
		t.Fatalf("expected basic bullet to hit enemy")
	}
	wantHeal := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Mul(wantHeal, hpLoss, pycompat.MustDecimal("0.55"))
	wantHeal, _ = ar.Calc.Quantize(wantHeal)
	gotHeal := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Sub(gotHeal, zy.HP, zyHPBeforeHit)
	if gotHeal.Cmp(wantHeal) != 0 {
		t.Fatalf("hit-time lifesteal = %s (from hpLoss %s), want %s (55%%)", gotHeal.String(), hpLoss.String(), wantHeal.String())
	}

	// Charge overflow: spend both E charges, leave 1200ms on charge 1, deal 20% MaxHP true damage (4*500ms = 2000ms).
	// Expected: eCount immediately becomes 1 and eNextCharge carries leftover 800ms -> now + 7200ms.
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)
	fc.Advance(1600 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now)
	fc.Advance(5200 * time.Millisecond) // 1600 + 5200 = 6800ms elapsed on charge 1 -> 1200ms remaining
	now = fc.Now().UnixMilli()
	ar.Step(now)
	csBefore, _ := zy.Cooldowns.Get(1)
	if csBefore.Charges.Available != 0 {
		t.Fatalf("expected 0 E charges before rage hit, got %+v", csBefore)
	}
	// Ensure zy has plenty of HP and clear accumulated rage remainder by advancing cleanly.
	zy.HP = pycompat.MustDecimal(zy.MaxHP.String())
	beh := zy.Behavior.(*tanks.ZhaoYunBehavior)
	_ = beh
	dmg20 := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Mul(dmg20, zy.MaxHP, pycompat.MustDecimal("0.20"))
	_, _ = enemy.Damage(ar, zy, dmg20, arena.DamageOptions{School: combatmath.SchoolTrue}, now)
	csAfter, _ := zy.Cooldowns.Get(1)
	if csAfter.Charges.Available != 1 {
		t.Fatalf("expected E charge to immediately increment to 1 on overflow CDR, got %d", csAfter.Charges.Available)
	}
	if csAfter.NextCharge.AtMS > now+7500 || csAfter.NextCharge.AtMS < now+6800 {
		t.Fatalf("expected leftover CDR carried to charge 2 (~now+7200), got delta=%d", csAfter.NextCharge.AtMS-now)
	}
}

func TestZhaoYunSpaceDamageExactWidthAndSmoothPull(t *testing.T) {
	ar, fc, zy, enemyIn := setupZhaoYunArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)

	// Place enemyIn inside strip (444,612 -> 924,612): at (684, 690), lateral offset = 78 <= 96.
	enemyIn.Position = geometry.IntPoint{X: 684, Y: 690}
	// Place enemyOut outside 192px width (lateral offset = 120 > 96), which old 456px bug hit!
	enemyOut := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "EnemyOut", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 684, Y: 732},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	// Place enemyLate outside at cast time, then move it into strip before phase 2 pull.
	enemyLate := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "EnemyLate", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 684, Y: 760},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(enemyOut, now)
	ar.AddActor(enemyLate, now)

	zy.HP = pycompat.DecimalFromInt(500)
	inHPBefore := pycompat.MustDecimal(enemyIn.HP.String())
	outHPBefore := pycompat.MustDecimal(enemyOut.HP.String())

	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 924, DY: 612,
	}), now)

	// Phase 1 fires at +100ms: must deal 257% physical damage + root 342304 to enemyIn, and miss enemyOut.
	fc.Advance(100 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	if enemyIn.HP.Cmp(inHPBefore) >= 0 {
		t.Fatalf("expected Space phase 1 to deal 257%% physical damage to enemyIn, HP=%s", enemyIn.HP.String())
	}
	if !enemyIn.HasBuff(342304, now) {
		t.Fatalf("expected enemyIn to be rooted (342304) in Space phase 1")
	}
	if zy.HP.Cmp(pycompat.DecimalFromInt(500)) <= 0 {
		t.Fatalf("expected Space phase 1 damage to heal ZhaoYun via skill lifesteal, HP=%s", zy.HP.String())
	}
	if enemyOut.HP.Cmp(outHPBefore) != 0 || enemyOut.HasBuff(342304, now) {
		t.Fatalf("expected enemyOut (lateral 120 > 96) to NOT be hit by 480x192 Space strip")
	}

	// Move enemyLate inside strip before Phase 2 (+1100ms total).
	enemyLate.Position = geometry.IntPoint{X: 600, Y: 612}
	fc.Advance(1000 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)

	// Phase 2 must pull smoothly via Motion (Kind=1, Speed=1200) toward center (684,612) and apply 2nd root.
	for _, tgt := range []*arena.TankActor{enemyIn, enemyLate} {
		if tgt.Motion == nil || tgt.Motion.Kind != 1 || tgt.Motion.Speed != 1200 {
			t.Fatalf("expected %s to be smoothly pulled (Kind=1, Speed=1200), got %+v", tgt.Name, tgt.Motion)
		}
		if tgt.Motion.Dest.X != 684 || tgt.Motion.Dest.Y != 612 {
			t.Fatalf("expected %s pull dest=(684,612), got %+v", tgt.Name, tgt.Motion.Dest)
		}
		if !tgt.HasBuff(342304, now) {
			t.Fatalf("expected %s to receive phase 2 root (342304)", tgt.Name)
		}
	}
}

func TestZhaoYunDashFilterStopOnInterruptAndLiveRPower(t *testing.T) {
	ar, fc, zy, enemy := setupZhaoYunArena(t, nil)
	cat := loadCatalogForTanks(t)
	sObj, _ := cat.TankStats(10000019, 1, 0)
	mapObj := arena.NewTankActor(arena.TankActorConfig{
		ID: 50, TankID: 10000019, TankLevel: 1, Camp: 2, IsNPC: true, IsMapObject: true,
		Position: geometry.IntPoint{X: 500, Y: 612}, Stats: sObj,
		Behavior: arena.NewMapObjectBehavior(2001, geometry.Rect{Left: 480, Top: 592, Right: 520, Bottom: 632}, true),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(mapObj, now)
	objHPBefore := pycompat.MustDecimal(mapObj.HP.String())

	// Enemy at (560, 612) in front of ZhaoYun at (444, 612).
	enemy.Position = geometry.IntPoint{X: 560, Y: 612}
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 804, DY: 612,
	}), now)

	// Step until ZhaoYun contacts enemy (at 560: dist 116 @ 600px/s -> ~200ms).
	fc.Advance(240 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	if mapObj.HP.Cmp(objHPBefore) != 0 {
		t.Fatalf("expected E dash to ignore IsMapObject, HP changed from %s to %s", objHPBefore.String(), mapObj.HP.String())
	}
	if enemy.Motion == nil || enemy.Motion.Kind != 1 {
		t.Fatalf("expected enemy to be dragged by E dash, got Motion=%+v", enemy.Motion)
	}

	// Interrupt ZhaoYun mid-dash -> dragged enemy must ALSO stop immediately!
	zy.Behavior.Interrupt(ar, zy, "stun", now)
	if enemy.Motion != nil {
		t.Fatalf("expected dragged enemy motion to stop when ZhaoYun dash is interrupted, got %+v", enemy.Motion)
	}

	// Wait inter-cast CD, cast R (Slot 10), verify R stab 2 uses updated iAttack after buff 342207 (+5% ATK).
	fc.Advance(1400 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	enemy.Position = geometry.IntPoint{X: 540, Y: 612}
	enemy.Position = geometry.IntPoint{X: int(zy.Position.X) + 80, Y: int(zy.Position.Y)}
	enemy.HP = pycompat.DecimalFromInt(5000)
	enemy.MaxHP = pycompat.DecimalFromInt(5000)
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)

	hpBeforeStab1 := pycompat.MustDecimal(enemy.HP.String())
	fc.Advance(200 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	dmgStab1 := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Sub(dmgStab1, hpBeforeStab1, enemy.HP)

	// Apply +5% ATK buff (342207) before stab 2 -> stab 2 must deal strictly more damage than stab 1!
	zy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 342207, SourceID: zy.ID, DurationMS: 3000, HasDuration: true}, now)
	hpBeforeStab2 := pycompat.MustDecimal(enemy.HP.String())
	fc.Advance(200 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	dmgStab2 := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Sub(dmgStab2, hpBeforeStab2, enemy.HP)
	if dmgStab2.Cmp(dmgStab1) <= 0 {
		t.Fatalf("expected R stab 2 to use live iAttack after +5%% ATK buff: stab1=%s stab2=%s", dmgStab1.String(), dmgStab2.String())
	}
}
