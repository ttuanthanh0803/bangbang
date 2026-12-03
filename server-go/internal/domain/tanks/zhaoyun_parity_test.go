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

func TestZhaoYunPassive15PercentArmorHitTimeLifestealAndChargeClamp(t *testing.T) {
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

	// Clear shield, take 1 real HP hit -> +1 stack = +15% iArmor & +15% iEgArmor (Python: 10% XML + 5% attr_bonus).
	zy.Shields = nil
	_, _ = enemy.Damage(ar, zy, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School: combatmath.SchoolPhysical,
		Basic:  true,
	}, now)
	if !zy.HasBuff(342102, now) {
		t.Fatalf("expected buff 342102 after real HP damage")
	}
	expectedArmor := pycompat.MustDecimal("1.15")
	_ = ar.DecCtx.Mul(expectedArmor, baseArmor, expectedArmor)
	expectedEgArmor := pycompat.MustDecimal("1.15")
	_ = ar.DecCtx.Mul(expectedEgArmor, baseEgArmor, expectedEgArmor)
	if got := zy.CombatStat(ar, "iArmor", now); got.Cmp(expectedArmor) != 0 {
		t.Fatalf("1-stack iArmor = %s, want %s (+15%%)", got.String(), expectedArmor.String())
	}
	if got := zy.CombatStat(ar, "iEgArmor", now); got.Cmp(expectedEgArmor) != 0 {
		t.Fatalf("1-stack iEgArmor = %s, want %s (+15%%)", got.String(), expectedEgArmor.String())
	}

	// Hit-time lifesteal on basic attack: fire shot at 1 stack (40% lifesteal),
	// gain 2 more stacks while bullet is in flight (25% + 3*15% = 70% lifesteal), verify heal uses 70%.
	enemy.Position = geometry.IntPoint{X: 700, Y: 612}
	zy.HP = pycompat.DecimalFromInt(1000)
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 700, DY: 612,
	}), now)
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
	_ = ar.DecCtx.Mul(wantHeal, hpLoss, pycompat.MustDecimal("0.70"))
	wantHeal, _ = ar.Calc.Quantize(wantHeal)
	gotHeal := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Sub(gotHeal, zy.HP, zyHPBeforeHit)
	if gotHeal.Cmp(wantHeal) != 0 {
		t.Fatalf("hit-time lifesteal = %s (from hpLoss %s), want %s (70%%)", gotHeal.String(), hpLoss.String(), wantHeal.String())
	}

	// Charge CDR clamping (known Python behavior): spend both E charges, leave 1200ms on charge 1,
	// deal 20% MaxHP true damage (4*500ms = 2000ms).
	// Python clamps e_next_charge = max(now, e_next_charge - 2000) = now; then Update(now) grants 1 charge
	// and starts full 8000ms timer for charge 2 (no leftover carried).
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
	zy.HP = pycompat.MustDecimal(zy.MaxHP.String())
	dmg20 := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Mul(dmg20, zy.MaxHP, pycompat.MustDecimal("0.20"))
	_, _ = enemy.Damage(ar, zy, dmg20, arena.DamageOptions{School: combatmath.SchoolTrue}, now)
	csMid, _ := zy.Cooldowns.Get(1)
	if csMid.Charges.Available != 0 || csMid.NextCharge.AtMS != now {
		t.Fatalf("expected on_damage to clamp eNextCharge to now (%d) with charges=0, got %+v", now, csMid)
	}
	ar.Step(now)
	csAfter, _ := zy.Cooldowns.Get(1)
	if csAfter.Charges.Available != 1 || csAfter.NextCharge.AtMS != now+8000 {
		t.Fatalf("expected Update(now) to grant 1 E charge and set nextCharge=now+8000 (%d), got %+v", now+8000, csAfter)
	}
}

func TestZhaoYunSpaceDamageFreeExactWidthAndSnapPull(t *testing.T) {
	ar, fc, zy, enemyIn := setupZhaoYunArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)

	// Place enemyIn inside strip (444,612 -> 924,612): at (684, 690), lateral offset = 78 <= 96.
	enemyIn.Position = geometry.IntPoint{X: 684, Y: 690}
	// Place enemyOut outside 192px width (lateral offset = 120 > 96).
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

	// Phase 1 fires at +100ms: damage-free in Python, roots enemyIn (342304), misses enemyOut.
	fc.Advance(100 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	if enemyIn.HP.Cmp(inHPBefore) != 0 {
		t.Fatalf("expected damage-free Space in Python, enemyIn HP changed from %s to %s", inHPBefore.String(), enemyIn.HP.String())
	}
	if !enemyIn.HasBuff(342304, now) {
		t.Fatalf("expected enemyIn to be rooted (342304) in Space phase 1")
	}
	if zy.HP.Cmp(pycompat.DecimalFromInt(500)) != 0 {
		t.Fatalf("expected damage-free Space not to heal ZhaoYun, HP=%s", zy.HP.String())
	}
	if enemyOut.HP.Cmp(outHPBefore) != 0 || enemyOut.HasBuff(342304, now) {
		t.Fatalf("expected enemyOut (lateral 120 > 96) to NOT be hit by 480x192 Space strip")
	}

	// Move enemyLate inside strip before Phase 2 (+1100ms total); Python pulls only cast['targets'].
	enemyLate.Position = geometry.IntPoint{X: 600, Y: 612}
	fc.Advance(1000 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)

	// Phase 2 must snap only enemyIn to center (684,612) with Motion == nil and 1000ms root 342304.
	if enemyIn.Motion != nil || enemyIn.Position.X != 684 || enemyIn.Position.Y != 612 {
		t.Fatalf("expected enemyIn snapped to (684,612) with Motion=nil, got pos=%+v motion=%+v", enemyIn.Position, enemyIn.Motion)
	}
	if inst, ok := enemyIn.BuffByTemplate(342304, now); !ok || inst.End.AtMS != now+1000 {
		t.Fatalf("expected enemyIn 342304 refreshed for 1000ms to %d, got %+v (ok=%v)", now+1000, inst, ok)
	}
	if enemyLate.Position.X != 600 || enemyLate.Position.Y != 612 || enemyLate.HasBuff(342304, now) {
		t.Fatalf("expected enemyLate not pulled or rooted by phase 2, got pos=%+v root=%v", enemyLate.Position, enemyLate.HasBuff(342304, now))
	}
}

func TestZhaoYunDashMapObjectInterruptAndSnapshottedRPower(t *testing.T) {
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

	// Step until ZhaoYun contacts mapObj and enemy (~240ms).
	fc.Advance(240 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	if mapObj.HP.Cmp(objHPBefore) >= 0 {
		t.Fatalf("expected E dash (enemies(self)) to damage IsMapObject, HP remained %s", objHPBefore.String())
	}
	if enemy.Motion == nil || enemy.Motion.Kind != 1 {
		t.Fatalf("expected enemy to be dragged by E dash, got Motion=%+v", enemy.Motion)
	}

	// Interrupt ZhaoYun mid-dash -> Python leaves dragged enemy motion untouched.
	zy.Behavior.Interrupt(ar, zy, "stun", now)
	if enemy.Motion == nil || enemy.Motion.Kind != 1 {
		t.Fatalf("expected dragged enemy motion preserved on ZhaoYun interrupt per Python oracle, got %+v", enemy.Motion)
	}

	// Wait inter-cast CD and let enemy motion finish, cast R (Slot 10), verify R stab 2 uses snapshotted iAttack.
	fc.Advance(1400 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	enemy.Motion = nil
	enemy.ForcedUntil.Clear()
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

	// Apply +5% ATK buff (342207) before stab 2 -> stab 2 must still use cast-time snapshotted power.
	zy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 342207, SourceID: zy.ID, DurationMS: 3000, HasDuration: true}, now)
	hpBeforeStab2 := pycompat.MustDecimal(enemy.HP.String())
	fc.Advance(200 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	dmgStab2 := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Sub(dmgStab2, hpBeforeStab2, enemy.HP)
	if dmgStab2.Cmp(dmgStab1) != 0 {
		t.Fatalf("expected R stab 2 to use cast-time snapshotted power: stab1=%s stab2=%s", dmgStab1.String(), dmgStab2.String())
	}
}

func TestZhaoYunLifecycleGoldenVectorAndShiftAll(t *testing.T) {
	// 1. Verify exact Python M6 golden scenario sequence (basic, E, Space, R).
	ar, fc, zy, enemy := setupZhaoYunArena(t, nil)
	enemy.Position = geometry.IntPoint{X: 564, Y: 612}
	startMS := fc.Now().UnixMilli() // 1_000_000

	// 1000040: M6 basic input (C510) is swallowed by ZhaoYun (basic uses C503 slot 0).
	fc.Set(time.UnixMilli(startMS + 40))
	ar.Step(startMS + 40)
	ar.HandleInput(zy.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), startMS+40)
	if enemy.HP.String() != "2816" {
		t.Fatalf("at 1000040ms enemy HP = %s, want 2816", enemy.HP.String())
	}

	// 1000200: E dash (slot 1)
	fc.Set(time.UnixMilli(startMS + 200))
	ar.Step(startMS + 200)
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(enemy.ID), DX: 564, DY: 612,
	}), startMS+200)

	// 1000800: Space (slot 2)
	fc.Set(time.UnixMilli(startMS + 800))
	ar.Step(startMS + 800)
	if pos := zy.PositionAt(startMS + 800); pos.X != 804 || pos.Y != 612 {
		t.Fatalf("at 1000800ms zy pos = %+v, want (804,612)", pos)
	}
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(enemy.ID), DX: 564, DY: 612,
	}), startMS+800)

	// 1000900: Space phase 1 -> enemy HP unchanged at 2320.977, rooted with 342304
	fc.Set(time.UnixMilli(startMS + 900))
	ar.Step(startMS + 900)
	if enemy.HP.String() != "2320.977" {
		t.Fatalf("at 1000900ms enemy HP = %s, want 2320.977", enemy.HP.String())
	}
	if !enemy.HasBuff(342304, startMS+900) {
		t.Fatalf("expected enemy rooted 342304 at 1000900ms")
	}

	// 1001400: R channel (slot 10)
	fc.Set(time.UnixMilli(startMS + 1400))
	ar.Step(startMS + 1400)
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, TargetID: uint32(enemy.ID), DX: 564, DY: 612,
	}), startMS+1400)
	if !zy.HasBuff(342402, startMS+1400) || !zy.HasBuff(342403, startMS+1400) {
		t.Fatalf("expected 342402 and 342403 active during R channel")
	}

	// 1001900: Space pull snaps enemy to (564,612)
	fc.Set(time.UnixMilli(startMS + 1900))
	ar.Step(startMS + 1900)
	if enemy.Position.X != 564 || enemy.Position.Y != 612 {
		t.Fatalf("at 1001900ms enemy pos = %+v, want (564,612)", enemy.Position)
	}

	// Pause/ShiftAll by +5000ms mid-R-channel and verify remaining stabs complete cleanly.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)

	// 1002800 + 5000 = 1007800: final HP must match Python golden trace 1942.500.
	fc.Set(time.UnixMilli(startMS + 5000 + 2800))
	ar.Step(startMS + 5000 + 2800)
	if enemy.HP.String() != "1942.500" {
		t.Fatalf("at end of M6 trace (with ShiftAll) enemy HP = %s, want 1942.500", enemy.HP.String())
	}
	if zy.HasBuff(342402, startMS+7800) || zy.HasBuff(342403, startMS+7800) {
		t.Fatalf("expected 342402/342403 removed after R channel end")
	}

	// 1b. Verify 342403 reduces non-basic skill damage by 50% (while basic damage is not reduced by 342403).
	now := startMS + 5000 + 10000
	fc.Set(time.UnixMilli(now))
	ar.Step(now)
	zy.HP = pycompat.MustDecimal("4064")
	_, _ = enemy.Damage(ar, zy, pycompat.DecimalFromInt(200), arena.DamageOptions{
		School: combatmath.SchoolPhysical, IgnoreArmor: true, Basic: false,
	}, now)
	noRSkillLoss := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Sub(noRSkillLoss, pycompat.MustDecimal("4064"), zy.HP)

	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 664, DY: 612,
	}), now)
	zy.HP = pycompat.MustDecimal("4064")
	_, _ = enemy.Damage(ar, zy, pycompat.DecimalFromInt(200), arena.DamageOptions{
		School: combatmath.SchoolPhysical, IgnoreArmor: true, Basic: false,
	}, now)
	withRSkillLoss := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Sub(withRSkillLoss, pycompat.MustDecimal("4064"), zy.HP)
	if withRSkillLoss.Cmp(pycompat.MustDecimal("100")) != 0 || noRSkillLoss.Cmp(pycompat.MustDecimal("200")) != 0 {
		t.Fatalf("expected 342403 50%% skill dmg reduction (200 -> 100), got without=%s with=%s", noRSkillLoss.String(), withRSkillLoss.String())
	}
	// Finish that R channel cleanly.
	fc.Set(time.UnixMilli(now + 1300))
	ar.Step(now + 1300)

	// 2. Interrupt during Space windup emits S1583(342301) and cancels zhao_field.
	now += 30000
	fc.Set(time.UnixMilli(now))
	ar.Step(now)
	enemy.Position = geometry.IntPoint{X: 900, Y: 612}
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 900, DY: 612,
	}), now)
	pkts := func() []arena.Packet {
		zy.Behavior.Interrupt(ar, zy, "stun", now+20)
		return ar.FlushPackets()
	}()
	foundSpaceInterrupt := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleInterrupt && len(p.Payload) == 8 && binary.LittleEndian.Uint32(p.Payload[4:8]) == 342301 {
			foundSpaceInterrupt = true
		}
	}
	if !foundSpaceInterrupt {
		t.Fatalf("expected S1583(342301) when Space windup interrupted")
	}
	fc.Set(time.UnixMilli(now + 120))
	ar.Step(now + 120)
	if enemy.HasBuff(342304, now+120) {
		t.Fatalf("expected cancelled Space windup not to root enemy")
	}

	// 3. Death during R channel cancels remaining stabs, cleans buffs, and Respawn resets rageDamage & applies 342101.
	now += 2000
	fc.Set(time.UnixMilli(now))
	ar.Step(now)
	enemy.Position = geometry.IntPoint{X: int(zy.Position.X) + 80, Y: int(zy.Position.Y)}
	ar.HandleInput(zy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	enemyHPAtCast := pycompat.MustDecimal(enemy.HP.String())
	_, _ = enemy.Damage(ar, zy, pycompat.DecimalFromInt(999999), arena.DamageOptions{School: combatmath.SchoolTrue}, now+100)
	if zy.Alive {
		t.Fatalf("expected ZhaoYun dead after lethal true damage")
	}
	if zy.HasBuff(342402, now+100) || zy.HasBuff(342403, now+100) {
		t.Fatalf("expected R channel buffs cleared on death")
	}
	fc.Set(time.UnixMilli(now + 1200))
	ar.Step(now + 1200)
	if enemy.HP.Cmp(enemyHPAtCast) != 0 {
		t.Fatalf("expected dead ZhaoYun R stabs cancelled, enemy HP changed to %s", enemy.HP.String())
	}
	fc.Set(time.UnixMilli(now + 2500))
	ar.Step(now + 2500)
	if !zy.Alive || !zy.HasBuff(342101, now+2500) {
		t.Fatalf("expected ZhaoYun respawned with passive 342101")
	}
}
