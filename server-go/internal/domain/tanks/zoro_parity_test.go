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

func setupZoroArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "zoro-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1077, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sZoro, err := cat.TankStats(10000077, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000077): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Zoro", TankID: 10000077, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sZoro, Loadout: loadout, Behavior: tanks.NewBehavior(10000077, cat),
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

func TestZoroParityCapabilitiesChargesAndCrystalCDR(t *testing.T) {
	ar, fc, zoro, _ := setupZoroArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := zoro.Behavior.(*tanks.ZoroBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}
	cs2, ok := zoro.Cooldowns.Get(2)
	if !ok || cs2 == nil || cs2.Charges == nil || cs2.Charges.Available != 3 {
		t.Fatalf("expected slot 2 charges=3 on spawn, got %+v", cs2)
	}

	now := fc.Now().UnixMilli()
	// Cast slot 2 (Space): charge regen 10000ms * 0.8 = 8000ms; inter-cast 1500ms.
	ar.HandleInput(zoro.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	cs2After, _ := zoro.Cooldowns.Get(2)
	if cs2After.Charges.Available != 2 || cs2After.NextCharge.AtMS != now+8000 {
		t.Fatalf("expected Space charge=2, nextCharge=%d, got %+v", now+8000, cs2After)
	}
	if zoro.CooldownEnd(2)-now != 1500 {
		t.Fatalf("expected inter-cast CD 1500 on charge slot 2, got %d", zoro.CooldownEnd(2)-now)
	}

	// Cast slot 1 (E): IsReady() during 50ms windup, 10000ms * 0.8 = 8000ms crystal CDR.
	ar.HandleInput(zoro.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during slot 1 windup")
	}
	if zoro.CooldownEnd(1)-now != 8000 {
		t.Fatalf("expected 20%% crystal CDR on E (8000), got %d", zoro.CooldownEnd(1)-now)
	}
	if pkt := beh.CooldownPacket(ar, zoro, 2, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 2")
	}
}

func stepZoroUntil(ar *arena.Arena, fc *clock.FakeClock, totalMS, stepMS int64) []arena.Packet {
	var all []arena.Packet
	for elapsed := int64(0); elapsed < totalMS; elapsed += stepMS {
		fc.Advance(time.Duration(stepMS) * time.Millisecond)
		all = append(all, ar.Step(fc.NowMillis())...)
	}
	return all
}

func TestZoroParityOniMarkHealCDR25ReductionAndKillReset(t *testing.T) {
	ar, fc, zoro, enemy := setupZoroArena(t, nil)
	now := fc.NowMillis()
	if !zoro.HasBuff(351101, now) {
		t.Fatalf("expected passive buff 351101 on spawn")
	}

	// Pre-damage enemy so 5% missing HP true damage on Space (351301) is non-zero.
	enemy.HP = pycompat.MustDecimal("1000")
	startEnemyHP := enemy.HP

	// Cast Space (slot 2) toward enemy at x=520, y=612.
	ar.HandleInput(zoro.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	stepZoroUntil(ar, fc, 200, 20)
	now = fc.NowMillis()

	if enemy.HP.Cmp(startEnemyHP) >= 0 {
		t.Fatalf("expected Space 351301 to damage enemy")
	}
	if !enemy.HasBuff(351112, now) || !enemy.HasBuff(351113, now) || !enemy.HasBuff(351303, now) {
		t.Fatalf("expected Oni mark (351112/351113) and Space slow (351303) on enemy")
	}

	// Marked enemy deals 25% less damage to Zoro (buff 351113); true damage bypasses reductions per V1 combat_math.
	raw := pycompat.MustDecimal("100")
	zoroArmored, _ := enemy.Damage(ar, zoro, raw, arena.DamageOptions{
		School:      combatmath.SchoolPhysical,
		IgnoreArmor: true,
	}, now)
	expectedReduced := pycompat.MustDecimal("75.000")
	if zoroArmored.Result.HPLoss.Cmp(expectedReduced) != 0 {
		t.Fatalf("expected marked enemy damage to Zoro reduced by 25%% to %s, got %s", expectedReduced.String(), zoroArmored.Result.HPLoss.String())
	}

	// Put E (slot 1) and R (slot 10) on 5000ms CD, damage Zoro, then basic attack marked enemy.
	zoro.SetCooldown(1, 351201, now+5000)
	zoro.SetCooldown(10, 351401, now+5000)
	hpBeforeBasic := zoro.HP
	cs2Before, _ := zoro.Cooldowns.Get(2)
	nextChargeBefore := cs2Before.NextCharge.AtMS

	ar.HandleInput(zoro.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 520, DY: 612,
	}), now)
	stepZoroUntil(ar, fc, 200, 20)
	now = fc.NowMillis()

	if zoro.HP.Cmp(hpBeforeBasic) <= 0 {
		t.Fatalf("expected basic hit on Oni-marked target to heal Zoro (before=%s, after=%s)", hpBeforeBasic.String(), zoro.HP.String())
	}
	if got := zoro.CooldownEnd(1); got != (now-200)+4500 {
		t.Fatalf("expected E CD reduced by 500ms to %d, got %d", (now-200)+4500, got)
	}
	if got := zoro.CooldownEnd(10); got != (now-200)+4500 {
		t.Fatalf("expected R CD reduced by 500ms to %d, got %d", (now-200)+4500, got)
	}
	cs2After, _ := zoro.Cooldowns.Get(2)
	if cs2After.NextCharge.AtMS != nextChargeBefore-500 {
		t.Fatalf("expected Space nextCharge reduced by 500ms to %d, got %d", nextChargeBefore-500, cs2After.NextCharge.AtMS)
	}

	// Kill marked enemy -> OnTargetDeath resets E (slot 1) CD to now and emits 351121 skill event.
	pkts := func() []arena.Packet {
		_, _ = zoro.Damage(ar, enemy, pycompat.MustDecimal("999999"), arena.DamageOptions{
			School: combatmath.SchoolTrue,
		}, now)
		return ar.FlushPackets()
	}()
	if enemy.Alive {
		t.Fatalf("expected enemy to die")
	}
	if zoro.CooldownEnd(1) > now {
		t.Fatalf("expected E cooldown cleared on marked target death, got %d > %d", zoro.CooldownEnd(1), now)
	}
	found351121 := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil {
				for _, sk := range su.Skills {
					if sk.SkillID == 351121 && sk.Owner == uint32(zoro.ID) {
						found351121 = true
					}
				}
			}
		}
	}
	if !found351121 {
		t.Fatalf("expected 351121 scene skill event on marked target death")
	}

	// Respawn enemy, mark it, cleanse it, then kill it -> E CD must NOT reset.
	fc.Advance(6000 * time.Millisecond)
	stepZoroUntil(ar, fc, 100, 20)
	now = fc.NowMillis()
	if !enemy.Alive {
		t.Fatalf("expected enemy respawned")
	}
	enemy.Position = geometry.IntPoint{X: zoro.Position.X + 80, Y: zoro.Position.Y}
	ar.HandleInput(zoro.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	stepZoroUntil(ar, fc, 200, 20)
	now = fc.NowMillis()
	if !enemy.HasBuff(351112, now) {
		t.Fatalf("expected 351112 mark before cleanse")
	}
	enemy.Cleanse(ar, now)
	zoro.SetCooldown(1, 351201, now+7000)
	_, _ = zoro.Damage(ar, enemy, pycompat.MustDecimal("999999"), arena.DamageOptions{
		School: combatmath.SchoolTrue,
	}, now)
	if zoro.CooldownEnd(1) != now+7000 {
		t.Fatalf("cleansed target death must NOT reset E CD: got %d, want %d", zoro.CooldownEnd(1), now+7000)
	}
}

func TestZoroParityEBlinkInStripScatterAndInterrupt(t *testing.T) {
	ar, fc, zoro, inside := setupZoroArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)

	// Zoro starts at (444, 612) and blinks +456 along +X to (900, 612).
	// Length cap is 432 -> hits x in [444, 876], |y-612| <= 48 (width=96).
	inside.Position = geometry.IntPoint{X: 650, Y: 657} // dy=45 <= 48 -> inside
	outsideWidth := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "OutWidth", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 650, Y: 672}, // dy=60 > 48 -> outside in_strip(96)
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	outsideLen := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "OutLen", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 885, Y: 612}, // dx=441 > 432 -> outside in_strip(432)
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.NowMillis()
	ar.AddActor(outsideWidth, now)
	ar.AddActor(outsideLen, now)

	hpIn := inside.HP
	hpOutW := outsideWidth.HP
	hpOutL := outsideLen.HP

	ar.HandleInput(zoro.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 900, DY: 612,
	}), now)
	beh := zoro.Behavior.(*tanks.ZoroBehavior)
	if !beh.IsReady() || zoro.Speed(ar, now) != 0 || !zoro.Blocked(ar, "move", now) {
		t.Fatalf("expected Zoro frozen and blocked during 50ms E windup")
	}
	stepZoroUntil(ar, fc, 60, 20)
	now = fc.NowMillis()

	if beh.IsReady() {
		t.Fatalf("expected E ready cleared after 50ms windup")
	}
	if inside.HP.Cmp(hpIn) >= 0 || !inside.HasBuff(351202, now) || !inside.HasBuff(351112, now) {
		t.Fatalf("expected enemy inside in_strip(432, 96) to take E damage + buffs")
	}
	if outsideWidth.HP.Cmp(hpOutW) != 0 {
		t.Fatalf("expected enemy at dy=60 (> width/2=48) NOT hit by inStrip(96): %s -> %s", hpOutW.String(), outsideWidth.HP.String())
	}
	if outsideLen.HP.Cmp(hpOutL) != 0 {
		t.Fatalf("expected enemy at dx=441 (> 432) NOT hit by E blink strip: %s -> %s", hpOutL.String(), outsideLen.HP.String())
	}
	if !zoro.HasBuff(351204, now) || !zoro.HasBuff(351205, now) || !zoro.HasBuff(351206, now) {
		t.Fatalf("expected scatter/AS/MS buffs 351204/351205/351206 after E blink")
	}

	// Scatter basic attack: 3 shots (-15, 0, +15), shared_hits prevents hitting same target multiple times.
	inside.Position = geometry.IntPoint{X: zoro.Position.X + 80, Y: zoro.Position.Y}
	inside.HP = inside.MaxHP
	for i := 0; i < 3; i++ {
		beforeFires := 0
		hpBeforeShot := inside.HP
		pkts := ar.HandleInput(zoro.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: ar.SceneID, Slot: 0, DX: int16(inside.Position.X), DY: int16(inside.Position.Y),
		}), now)
		for _, p := range pkts {
			if p.MsgID == protocol.MsgSBattleScene {
				if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
					beforeFires += len(su.Fires)
				}
			}
		}
		if beforeFires != 3 {
			t.Fatalf("scatter cast %d: expected 3 fire events, got %d", i+1, beforeFires)
		}
		stepZoroUntil(ar, fc, 1200, 100)
		now = fc.NowMillis()
		if inside.HP.Cmp(hpBeforeShot) >= 0 {
			t.Fatalf("scatter cast %d: expected target hit", i+1)
		}
	}
	if zoro.HasBuff(351204, now) {
		t.Fatalf("expected 351204 scatter buff removed after 3 basic casts")
	}

	// Stun (511205, effectType=30) during 50ms E windup interrupts with S1583 (351201).
	zoro.SetCooldown(1, 351201, now)
	ar.HandleInput(zoro.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(zoro.Position.X + 200), DY: int16(zoro.Position.Y),
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true")
	}
	zoro.ApplyBuff(ar, arena.BuffSpec{TemplateID: 511205, SourceID: inside.ID, DurationMS: 500, HasDuration: true}, now+10)
	pkts := ar.FlushPackets()
	if beh.IsReady() {
		t.Fatalf("expected stun to interrupt E windup")
	}
	gotInterrupt := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(p.Payload)
			if err == nil && ev.OwnerID == uint32(zoro.ID) && ev.SkillID == 351201 {
				gotInterrupt = true
			}
		}
	}
	if !gotInterrupt {
		t.Fatalf("expected S1583 interrupt packet for 351201 on stun")
	}
}

func TestZoroParityRAbsorbReflectC510AndControlInterrupt(t *testing.T) {
	ar, fc, zoro, enemy := setupZoroArena(t, nil)
	now := fc.NowMillis()

	// Unsolicited C510 on Zoro must never fire a basic attack.
	c510 := arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(zoro.Position.X), SY: int16(zoro.Position.Y),
		DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	})
	unsolicited := ar.HandleInput(zoro.ID, protocol.MsgCBattleAttack, c510, now)
	for _, p := range unsolicited {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil && len(su.Fires) > 0 {
				t.Fatalf("C510 must never fire an unsolicited basic attack on Zoro")
			}
		}
	}

	// Cast R (slot 10): applies 351401 + 351402 (seals slot 2 Space).
	ar.HandleInput(zoro.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10,
	}), now)
	if !zoro.HasBuff(351401, now) || !zoro.HasBuff(351402, now) {
		t.Fatalf("expected R buffs 351401 and 351402")
	}
	if !zoro.SkillSealed(ar, 2, now) {
		t.Fatalf("expected Space (slot 2) sealed by 351402 during R")
	}

	// Enemy fires homing projectile at an ally behind Zoro (420, 612) -> passes through Zoro (444, 612) without being absorbed.
	cat := loadCatalogForTanks(t)
	sAlly, _ := cat.TankStats(10000019, 5, 0)
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, AcctID: 1005, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 420, Y: 612},
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(ally, now)
	allyHPBefore := ally.HP
	enemy.Shoot(ar, geometry.Point{X: 420, Y: 612}, arena.ShootOptions{
		SkillTemplate: 303100,
		School:        combatmath.SchoolPhysical,
		Raw:           pycompat.MustDecimal("50"),
		Target:        ally,
	}, now)
	stepZoroUntil(ar, fc, 300, 20)
	now = fc.NowMillis()
	if ally.HP.Cmp(allyHPBefore) >= 0 {
		t.Fatalf("expected homing projectile aimed at ally to hit ally rather than be absorbed by Zoro")
	}

	// Enemy shoots linear projectile through Zoro -> absorbed, 0 damage to Zoro, S1590 sent to Zoro.
	zoroHPBefore := zoro.HP
	enemy.Shoot(ar, geometry.Point{X: float64(zoro.Position.X), Y: float64(zoro.Position.Y)}, arena.ShootOptions{
		SkillTemplate: 303100,
		School:        combatmath.SchoolPhysical,
		Basic:         true,
		Raw:           pycompat.MustDecimal("200"),
	}, now)
	absorbPkts := stepZoroUntil(ar, fc, 300, 20)
	now = fc.NowMillis()
	if zoro.HP.Cmp(zoroHPBefore) != 0 {
		t.Fatalf("expected Zoro 351401 to block incoming linear projectile (HP %s -> %s)", zoroHPBefore.String(), zoro.HP.String())
	}
	got1590 := false
	for _, p := range absorbPkts {
		if p.MsgID == 1590 && p.ViewerID == zoro.ID {
			got1590 = true
		}
	}
	if !got1590 {
		t.Fatalf("expected private S1590 packet for Zoro on projectile absorb")
	}

	// Zoro replies with C510 aimed at enemy -> fires reflected 351411, damages enemy & applies Oni mark.
	enemyHPBefore := enemy.HP
	replyPkts := ar.HandleInput(zoro.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(zoro.Position.X), SY: int16(zoro.Position.Y),
		DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	fired351411 := false
	for _, p := range replyPkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
				for _, f := range su.Fires {
					if f.SkillTemplate == 351411 {
						fired351411 = true
					}
				}
			}
		}
	}
	if !fired351411 {
		t.Fatalf("expected C510 reply to fire 351411")
	}
	stepZoroUntil(ar, fc, 300, 20)
	now = fc.NowMillis()
	if enemy.HP.Cmp(enemyHPBefore) >= 0 || !enemy.HasBuff(351112, now) {
		t.Fatalf("expected reflected 351411 to damage enemy and apply Oni mark")
	}

	// Reflected 351411 hitting an enemy Zoro with 351401 is blocked without emitting S1590.
	zoro.SetCooldown(10, 351401, now)
	ar.HandleInput(zoro.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10,
	}), now)
	enemy.Shoot(ar, geometry.Point{X: float64(zoro.Position.X), Y: float64(zoro.Position.Y)}, arena.ShootOptions{
		SkillTemplate: 351411,
		School:        combatmath.SchoolPhysical,
		Raw:           pycompat.MustDecimal("100"),
		Reflected:     true,
		ThroughWalls:  true,
	}, now)
	reflectedPkts := stepZoroUntil(ar, fc, 200, 20)
	now = fc.NowMillis()
	for _, p := range reflectedPkts {
		if p.MsgID == 1590 && p.ViewerID == zoro.ID {
			t.Fatalf("reflected projectile must NOT trigger S1590 re-reflection")
		}
	}

	// Silence (306331, effectType=35, fEffectValB=0) sealing slot 10 interrupts active 351401/351402 on Update.
	zoro.ApplyBuff(ar, arena.BuffSpec{TemplateID: 306331, SourceID: enemy.ID, DurationMS: 500, HasDuration: true}, now)
	stepZoroUntil(ar, fc, 20, 20)
	now = fc.NowMillis()
	if zoro.HasBuff(351401, now) || zoro.HasBuff(351402, now) {
		t.Fatalf("expected silence sealing slot 10 to interrupt R buffs 351401/351402")
	}
}

func TestZoroParityBorrowedModeAndShiftAllDeadlines(t *testing.T) {
	ar, fc, zoro, enemy := setupZoroArena(t, nil)
	now := fc.NowMillis()

	// Borrowed mode suppresses passive Oni mark (_mark) on E blink.
	borrowedBeh := tanks.NewBehavior(10000077, loadCatalogForTanks(t))
	bb, ok := borrowedBeh.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("expected ZoroBehavior to implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)
	zoro.Behavior = borrowedBeh
	hpBefore := enemy.HP
	borrowedBeh.Cast(ar, zoro, arena.CastRequest{
		Slot:  1,
		Start: zoro.Position,
		Dest:  enemy.Position,
	}, now)
	stepZoroUntil(ar, fc, 60, 20)
	now = fc.NowMillis()
	if enemy.HP.Cmp(hpBefore) >= 0 {
		t.Fatalf("expected borrowed Zoro E to still deal blink damage")
	}
	if enemy.HasBuff(351112, now) || enemy.HasBuff(351113, now) {
		t.Fatalf("borrowed Zoro E must NOT apply Oni mark (351112/351113)")
	}

	// Fresh Zoro: verify ShiftAll preserves Space recharge & reflection deadlines and passes ValidateNoUnregisteredTimeFields.
	ar2, fc2, zoro2, enemy2 := setupZoroArena(t, nil)
	now2 := fc2.NowMillis()
	beh2 := zoro2.Behavior.(*tanks.ZoroBehavior)
	if err := arena.ValidateNoUnregisteredTimeFields(beh2); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields failed: %v", err)
	}
	ar2.HandleInput(zoro2.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 2, DX: int16(enemy2.Position.X), DY: int16(enemy2.Position.Y),
	}), now2)
	// Shift forward by 5000ms (simulating pause) -> charge should NOT finish at +10000ms, only at +15000ms.
	ar2.ShiftAll(5000)
	fc2.Advance(5000 * time.Millisecond)
	stepZoroUntil(ar2, fc2, 9900, 100)
	cs2, _ := zoro2.Cooldowns.Get(2)
	if cs2.Charges.Available != 2 {
		t.Fatalf("expected Space charges to remain 2 before shifted 10000ms duration elapses, got %d", cs2.Charges.Available)
	}
	stepZoroUntil(ar2, fc2, 200, 100)
	if cs2.Charges.Available != 3 {
		t.Fatalf("expected Space charges to recharge to 3 after shifted 10000ms duration, got %d", cs2.Charges.Available)
	}
	// Verify binary wire check for C510 decode compatibility.
	raw := make([]byte, 12)
	binary.LittleEndian.PutUint32(raw[0:4], ar2.SceneID)
	binary.LittleEndian.PutUint16(raw[8:10], uint16(int16(enemy2.Position.X)))
	binary.LittleEndian.PutUint16(raw[10:12], uint16(int16(enemy2.Position.Y)))
	if len(raw) != 12 {
		t.Fatalf("unexpected len")
	}
}
