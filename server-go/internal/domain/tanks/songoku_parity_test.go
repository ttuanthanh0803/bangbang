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

type songokuAreaOnlyBehavior struct {
	arena.BaseBehavior
}

func (b *songokuAreaOnlyBehavior) IsUntargetable(*arena.Arena, *arena.TankActor, int64) bool {
	return true
}

func (b *songokuAreaOnlyBehavior) AreaTargetableWhileUntargetable(*arena.Arena, *arena.TankActor, int64) bool {
	return true
}

func (b *songokuAreaOnlyBehavior) IsAreaTargetable(*arena.Arena, *arena.TankActor, int64) bool {
	return true
}

func setupSongokuArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "songoku-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1042, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sGoku, err := cat.TankStats(10000042, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000042): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Songoku", TankID: 10000042, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sGoku, Loadout: loadout, Behavior: tanks.NewBehavior(10000042, cat),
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

func collectSongokuMoves(pkts []arena.Packet, ownerID uint32) []arena.MoveEvent {
	var moves []arena.MoveEvent
	for _, pkt := range pkts {
		if pkt.MsgID != protocol.MsgSBattleScene {
			continue
		}
		sc, err := arena.DecodeSceneUpdate(pkt.Payload)
		if err != nil {
			continue
		}
		for _, mv := range sc.Moves {
			if mv.Owner == ownerID {
				moves = append(moves, mv)
			}
		}
	}
	return moves
}

func TestSongokuParityCapabilitiesCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, goku, enemy := setupSongokuArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := goku.Behavior.(*tanks.SongokuBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2} {
		if _, ok := goku.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}
	if _, hasR := goku.Cooldowns.Get(10); hasR {
		t.Fatalf("expected slot 10 removed on Songoku spawn")
	}

	now := fc.Now().UnixMilli()
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()

	// Cast Space (slot 2): 20000ms with 20% crystal CDR -> 16000ms, hits target
	ar.HandleInput(goku.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if goku.CooldownEnd(2)-now != 16000 {
		t.Fatalf("expected 20%% crystal CDR on Space cooldown (16000), got %d", goku.CooldownEnd(2)-now)
	}
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Songoku Space AoE to hit enemy, HP stayed %s", hpBefore)
	}
	if pkt := beh.CooldownPacket(ar, goku, 2, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 2")
	}
}

func TestSongokuParityAuraNPCSummonExclusionStripAndShiftAll(t *testing.T) {
	ar, fc, goku, enemy := setupSongokuArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	now := fc.Now().UnixMilli()
	// Add non-tank enemies inside 432px: summon, map object, NPC, NPCTemplateID!=0 -> MUST NOT count.
	ar.AddActor(arena.NewTankActor(arena.TankActorConfig{
		ID: 10, Name: "Summon", TankID: 10000019, TankLevel: 5, Camp: 2, IsSummon: true,
		Position: geometry.IntPoint{X: 500, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	}), now)
	ar.AddActor(arena.NewTankActor(arena.TankActorConfig{
		ID: 11, Name: "Turret", TankID: 10000019, TankLevel: 5, Camp: 2, IsMapObject: true,
		Position: geometry.IntPoint{X: 510, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	}), now)
	ar.AddActor(arena.NewTankActor(arena.TankActorConfig{
		ID: 12, Name: "NPC", TankID: 10000019, TankLevel: 5, Camp: 2, IsNPC: true,
		Position: geometry.IntPoint{X: 515, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	}), now)
	ar.AddActor(arena.NewTankActor(arena.TankActorConfig{
		ID: 13, Name: "FakeNPC", TankID: 10000019, TankLevel: 5, Camp: 2, NPCTemplateID: 9001,
		Position: geometry.IntPoint{X: 525, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	}), now)
	// Add 1 real enemy tank outside 432px (at 900, 612).
	farEnemy := arena.NewTankActor(arena.TankActorConfig{
		ID: 14, Name: "Enemy2", TankID: 10000019, TankLevel: 5, Camp: 2, Human: true,
		Position: geometry.IntPoint{X: 900, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(farEnemy, now)

	ar.Step(now)
	if !goku.HasBuff(316141, now) {
		t.Fatalf("expected passive aura buff 316141 on Songoku")
	}
	if !goku.HasBuff(316131, now) || goku.HasBuff(316132, now) || goku.HasBuff(316133, now) {
		t.Fatalf("expected exactly 1 stack of 愤怒之魂 (316131), ignoring summons/NPCs/map objects and far enemy")
	}
	if got := goku.FireIntervalMS(ar, now); got != 750 {
		t.Fatalf("expected FireIntervalMS=750 with 1 stack (+20%% ASPD), got %d", got)
	}

	// Move second real enemy within 432px and advance 1000ms -> 2 stacks (+40% ASPD -> round(900/1.4)=643).
	farEnemy.Position = geometry.IntPoint{X: 600, Y: 612}
	fc.Advance(1000 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	if !goku.HasBuff(316132, now) || goku.HasBuff(316131, now) {
		t.Fatalf("expected 316132 (2 stacks) replacing 316131")
	}
	if got := goku.FireIntervalMS(ar, now); got != 643 {
		t.Fatalf("expected FireIntervalMS=643 with 2 stacks (+40%% ASPD), got %d", got)
	}

	// Cast Space while enemy is out of 144px AoE (move enemy to 700 -> still within 432px):
	// Should grant Super Saiyan 3 (316313, 316323, 316333) and clear 316132.
	enemy.Position = geometry.IntPoint{X: 700, Y: 612}
	ar.HandleInput(goku.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now)
	for _, tid := range []int{316313, 316323, 316333} {
		if !goku.HasBuff(tid, now) {
			t.Fatalf("expected Super Saiyan 3 buff %d", tid)
		}
	}
	if goku.HasBuff(316132, now) {
		t.Fatalf("expected 愤怒之魂 buff cleared while in Super Saiyan form")
	}

	// Pause/ShiftAll by +5000ms must preserve form buffs and 1000ms stepAura cadence.
	fc.Advance(5000 * time.Millisecond)
	ar.ShiftAll(5000)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	if !goku.HasBuff(316313, now) {
		t.Fatalf("expected 316313 to survive +5000ms ShiftAll")
	}

	// StripDefenses removes 316313/316323/316333 and restores 316132 immediately.
	goku.StripDefenses(ar, now)
	for _, tid := range []int{316313, 316323, 316333} {
		if goku.HasBuff(tid, now) {
			t.Fatalf("expected StripDefenses to remove %d", tid)
		}
	}
	if !goku.HasBuff(316132, now) {
		t.Fatalf("expected StripDefenses to restore 316132 immediately")
	}
}

func TestSongokuParityETeleportAllyEnemyStunSurvivalDeathAndMoveEvent(t *testing.T) {
	ar, fc, goku, enemy := setupSongokuArena(t, nil)
	cat := loadCatalogForTanks(t)
	sAlly, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	now := fc.Now().UnixMilli()
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5, Camp: 1, Human: true,
		Position: geometry.IntPoint{X: 700, Y: 612}, Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(ally, now)

	// Enemy beyond 432px -> E rejected.
	enemy.Position = geometry.IntPoint{X: 900, Y: 612}
	ar.HandleInput(goku.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(enemy.ID), DX: 900, DY: 612,
	}), now)
	if goku.CooldownEnd(1) > now {
		t.Fatalf("expected E out-of-range (>432px) to be rejected")
	}

	// Move enemy to 600px, cast E -> 6000ms CD, buff 316201 on target, stun on Goku must NOT cancel E.
	enemy.Position = geometry.IntPoint{X: 600, Y: 612}
	ar.HandleInput(goku.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(enemy.ID), DX: 600, DY: 612,
	}), now)
	if goku.CooldownEnd(1) != now+6000 {
		t.Fatalf("expected E cooldown %d, got %d", now+6000, goku.CooldownEnd(1))
	}
	if !enemy.HasBuff(316201, now) {
		t.Fatalf("expected E marker buff 316201 on target")
	}

	// Stun Songoku via enemy buff (316213 has EffectType 30 stun for 1000ms) during windup.
	goku.ApplyBuff(ar, arena.BuffSpec{TemplateID: 316213, SourceID: enemy.ID, DurationMS: 300, HasDuration: true}, now+200)
	// ShiftAll(+500ms) during windup.
	fc.Advance(500 * time.Millisecond)
	ar.ShiftAll(500)
	// Advance remaining 1000ms to reach shifted teleport deadline (now + 500 + 1000).
	fc.Advance(1000 * time.Millisecond)
	ar.FlushPackets()
	due := fc.Now().UnixMilli()
	pkts := ar.Step(due)

	if goku.Position != (geometry.IntPoint{X: 600, Y: 612}) {
		t.Fatalf("expected Songoku to complete E teleport to (600,612) despite stun & ShiftAll, got %+v", goku.Position)
	}
	if enemy.HP.String() != "2347.017" { // 2816 - 468.983 = 2347.017
		t.Fatalf("expected E damage 468.983 (HP 2347.017), got HP %s", enemy.HP.String())
	}
	if !enemy.HasBuff(316213, due) {
		t.Fatalf("expected E stun buff 316213 on enemy at %d", due)
	}
	moves := collectSongokuMoves(pkts, uint32(goku.ID))
	if len(moves) != 1 || moves[0].Kind != 5 || moves[0].Direction != 8 || moves[0].Speed != 0 {
		t.Fatalf("expected single MOVE_SERVER (kind=5, dir=8, speed=0) on E teleport, got %+v", moves)
	}
	// Verify ImmediatePositions converts E teleport MoveEvent into StopMove (1554).
	imm := arena.ImmediatePositions(pkts, ar.SceneID)
	foundStop := false
	for _, p := range imm {
		if p.MsgID == protocol.MsgSBattleStopMove {
			foundStop = true
		}
	}
	if !foundStop {
		t.Fatalf("expected ImmediatePositions to emit S1554 StopMove for Songoku E teleport")
	}

	// Cast E on ally -> teleports after 1000ms, no damage/stun on ally.
	fc.Advance(6000 * time.Millisecond)
	tAllyCast := fc.Now().UnixMilli()
	ar.HandleInput(goku.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(ally.ID), DX: 700, DY: 612,
	}), tAllyCast)
	allyHP := ally.HP.String()
	fc.Advance(1000 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if goku.Position != ally.Position || ally.HP.String() != allyHP {
		t.Fatalf("expected ally E teleport to %+v without damaging ally (hp %s -> %s), got pos %+v",
			ally.Position, allyHP, ally.HP.String(), goku.Position)
	}

	// Death during E windup must cancel pending teleport even if Songoku respawns within 1000ms.
	fc.Advance(6000 * time.Millisecond)
	tDeathCast := fc.Now().UnixMilli()
	goku.Position = geometry.IntPoint{X: 444, Y: 612}
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	ar.HandleInput(goku.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(enemy.ID), DX: 520, DY: 612,
	}), tDeathCast)
	goku.CommitHP(ar, pycompat.DecimalFromInt(0), enemy, false, tDeathCast+200)
	enemyHPBeforeCancel := enemy.HP.String()
	fc.Advance(1000 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if enemy.HP.String() != enemyHPBeforeCancel {
		t.Fatalf("expected death during E windup to cancel teleport damage, HP %s -> %s", enemyHPBeforeCancel, enemy.HP.String())
	}
}

func TestSongokuParitySpaceAreaTargetableKnockbackFormMultiplierAndReduction(t *testing.T) {
	// Loadout with +20% EN crystal (AttrType=5, ValueType=2, Value="0.2")
	ar, fc, goku, enemy := setupSongokuArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 5, ValueType: 2, Value: "0.2"}},
	})
	cat := loadCatalogForTanks(t)
	sArea, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	now := fc.Now().UnixMilli()
	// Area-only target (IsUntargetable=true, IsAreaTargetable=true) inside 144px.
	areaTarget := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "AreaOnly", TankID: 10000019, TankLevel: 5, Camp: 2, Human: true,
		Position: geometry.IntPoint{X: 540, Y: 612}, Stats: sArea, Behavior: &songokuAreaOnlyBehavior{},
	})
	ar.AddActor(areaTarget, now)
	// Place enemy outside 144px (at 640, 612 -> 196px) so countNearby == 2 before Space,
	// Wait: let's keep enemy at 700 (still <= 432px) and areaTarget at 540 (<= 144px): countNearby == 2 -> Form 2 (316313),
	// OR move enemy to 1000 (> 432px) so countNearby == 1 -> Form 1 (316312: 2.1x dmg, 20% dmg red, +20% spd).
	enemy.Position = geometry.IntPoint{X: 1000, Y: 612}
	areaHPBefore := areaTarget.HP.String()
	ar.FlushPackets()

	pkts := ar.HandleInput(goku.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 540, DY: 612,
	}), now)

	if areaTarget.HP.String() == areaHPBefore {
		t.Fatalf("expected Space AoE to hit IsAreaTargetable target even when IsUntargetable==true")
	}
	if !areaTarget.HasBuff(316302, now) {
		t.Fatalf("expected 316302 slow debuff on Space hit target")
	}
	// Verify knockback emits exactly 1 MoveEvent with Direction=8, Kind=1, Speed=720, Dest=(684, 612).
	areaMoves := collectSongokuMoves(pkts, uint32(areaTarget.ID))
	if len(areaMoves) != 1 {
		t.Fatalf("expected exactly 1 MoveEvent for Space knockback, got %d (%+v)", len(areaMoves), areaMoves)
	}
	if areaMoves[0].Kind != 1 || areaMoves[0].Direction != 8 || areaMoves[0].Speed != 720 || areaMoves[0].X != 684 || areaMoves[0].Y != 612 {
		t.Fatalf("unexpected Space knockback MoveEvent: %+v (want X=684, Y=612, Speed=720, Dir=8, Kind=1)", areaMoves[0])
	}

	// Verify Super Saiyan 2 (count=1 -> 316312/316322/316332) active.
	for _, tid := range []int{316312, 316322, 316332} {
		if !goku.HasBuff(tid, now) {
			t.Fatalf("expected Super Saiyan 2 buff %d", tid)
		}
	}
	// Speed boost +20%: round(165 * 1.2) = 198.
	if spd := goku.Speed(ar, now); spd != 198 {
		t.Fatalf("expected speed=198 with +20%% Super Saiyan 2 boost, got %v", spd)
	}

	// Basic attack (316100 via MsgCBattleAttack) while in Super Saiyan 2 with +20% EN crystal:
	// Python oracle: 315 * 1.2 * 2.1 = 793.8 raw energy damage -> 590.918 vs enemy (iEgArmor=141, iEgCtsis=38).
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	enemyHPBeforeBasic := enemy.HP
	ar.HandleInput(goku.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now)
	// Flight takes ~140ms (76px at 560px/s). Step until hit.
	for i := 0; i < 15; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	diff, _ := pycompat.ParseDecimal("0")
	_ = ar.DecCtx.Sub(diff, enemyHPBeforeBasic, enemy.HP)
	if diff.String() != "590.918" {
		t.Fatalf("expected basic attack damage 590.918 in Form 1 with +20%% EN crystal (Python parity), got %s", diff.String())
	}

	// Incoming damage reduction 20% from 316322:
	// Enemy deals 100 true damage? No, true damage bypasses reductions in combatmath; use energy 100 with IgnoreArmor=true.
	gokuHPBefore := goku.HP
	_, err = enemy.Damage(ar, goku, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School:      "energy",
		IgnoreArmor: true,
	}, fc.Now().UnixMilli())
	if err != nil {
		t.Fatalf("Damage: %v", err)
	}
	_ = ar.DecCtx.Sub(diff, gokuHPBefore, goku.HP)
	if diff.String() != "80.000" {
		t.Fatalf("expected 20%% damage reduction from 316322 (100 -> 80.000), got %s", diff.String())
	}
}
