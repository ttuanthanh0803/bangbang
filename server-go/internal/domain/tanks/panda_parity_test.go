package tanks_test

import (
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

func pandaAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func pandaSceneUpdates(pkts []arena.Packet) []arena.SceneUpdate {
	var out []arena.SceneUpdate
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if sc, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
				out = append(out, sc)
			}
		}
	}
	return out
}

func setupPandaArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "panda-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1003, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sPanda, err := cat.TankStats(10000003, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000003): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Panda", TankID: 10000003, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sPanda, Loadout: loadout, Behavior: tanks.NewBehavior(10000003, cat),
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

func TestPandaParityCapabilitiesCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, panda, enemy := setupPandaArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := panda.Behavior.(*tanks.PandaBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := panda.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}

	now := fc.Now().UnixMilli()
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()

	// Cast E (slot 1): IsReady() during windup, hits stealthed enemy
	ar.HandleInput(panda.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during E windup")
	}
	if pkt := beh.CooldownPacket(ar, panda, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
	mulanAdvanceTo(ar, fc, now+400)
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Panda E AoE to hit stealthed enemy, HP stayed %s", hpBefore)
	}
}

func TestPandaSpaceAuraReflectsEnergyDamageWithoutAttackerAP(t *testing.T) {
	ar, fc, panda, enemy := setupPandaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Activate Panda Space aura (slot 2 -> 301301) targeting enemy.
	ar.HandleInput(panda.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(enemy.ID), DX: 520, DY: 612,
	}), now)
	mulanAdvanceTo(ar, fc, now+350)
	now = fc.Now().UnixMilli()

	enemyHPBefore := enemy.HP.String()
	// Direct energy Damage without AttackerAP (e.g. Gundam 3-hit passive proc) must not panic
	// and must default AttackerAP to the attacker's iAttack for Panda's reflect projectile.
	if _, err := enemy.Damage(ar, panda, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School: combatmath.SchoolEnergy,
		Basic:  true,
	}, now); err != nil {
		t.Fatalf("enemy.Damage: %v", err)
	}
	if len(ar.ActiveProjectiles()) == 0 {
		t.Fatalf("expected Panda Space aura to spawn reflect projectile")
	}
	mulanAdvanceTo(ar, fc, now+400)
	if enemy.HP.String() == enemyHPBefore {
		t.Fatalf("expected Panda Space reflect projectile to damage enemy, HP stayed %s", enemyHPBefore)
	}
}

func TestPandaBasicAttackQ09AndCCCastGuards(t *testing.T) {
	ar, fc, panda, enemy := setupPandaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Lower Panda HP to verify Q09 1% MaxHP heal on basic hit (including non-tank/NPC targets).
	panda.HP = pycompat.DecimalFromInt(500)
	hpBefore := panda.HP.String()
	// C510 with start == dest must be rejected (HandlesSlot0Cast prevents fallback).
	pkts := ar.HandleInput(panda.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 444, DY: 612,
	}), now)
	if len(pkts) != 0 || panda.CooldownEnd(0) != 0 {
		t.Fatalf("expected C510 start==dest to be rejected without CD, got pkts=%d cd=%d", len(pkts), panda.CooldownEnd(0))
	}

	// Valid C510 basic attack hits enemy and heals 1% MaxHP.
	pkts = ar.HandleInput(panda.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now)
	if len(pkts) == 0 || panda.CooldownEnd(0) <= now {
		t.Fatalf("expected valid C510 attack to fire and set slot 0 CD")
	}
	pandaAdvanceTo(ar, fc, now+300)
	if panda.HP.Cmp(pycompat.MustDecimal(hpBefore)) <= 0 {
		t.Fatalf("expected basic hit Q09 heal > %s, got %s", hpBefore, panda.HP.String())
	}

	// While stunned (301204, iAspect=1 stun), Space (slot 2) and R (slot 10) must be blocked,
	// while E (slot 1, iUseInStun=1) succeeds and cleanses the stun.
	now = fc.Now().UnixMilli()
	panda.ApplyBuff(ar, arena.BuffSpec{TemplateID: 301204, SourceID: enemy.ID, DurationMS: 2000, HasDuration: true}, now)
	_ = ar.FlushPackets()
	if !panda.Blocked(ar, "attack", now) {
		t.Fatalf("expected Panda to be blocked under stun 301204")
	}

	spacePkts := ar.HandleInput(panda.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(enemy.ID), DX: 520, DY: 612,
	}), now)
	if len(spacePkts) != 0 || panda.CooldownEnd(2) != 0 || panda.Behavior.(*tanks.PandaBehavior).IsReady() {
		t.Fatalf("expected Space (slot 2) to be blocked while stunned, got pkts=%d cd=%d", len(spacePkts), panda.CooldownEnd(2))
	}

	rollPkts := ar.HandleInput(panda.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), now)
	if len(rollPkts) != 0 || panda.CooldownEnd(10) != 0 {
		t.Fatalf("expected R (slot 10) to be blocked while stunned, got pkts=%d cd=%d", len(rollPkts), panda.CooldownEnd(10))
	}

	ePkts := ar.HandleInput(panda.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if len(ePkts) == 0 || !panda.Behavior.(*tanks.PandaBehavior).IsReady() {
		t.Fatalf("expected E (slot 1) to cast while stunned (iUseInStun=1)")
	}
	// Verify windup MoveEvent uses Direction=8.
	foundReadyDir8 := false
	for _, sc := range pandaSceneUpdates(ePkts) {
		for _, mv := range sc.Moves {
			if mv.Owner == uint32(panda.ID) && mv.Kind == 5 && mv.Direction == 8 {
				foundReadyDir8 = true
			}
		}
	}
	if !foundReadyDir8 {
		t.Fatalf("expected ready windup MoveEvent with Direction=8")
	}
	// Additional stun during E windup does not interrupt E.
	panda.ApplyBuff(ar, arena.BuffSpec{TemplateID: 216, SourceID: enemy.ID, DurationMS: 2000, HasDuration: true}, now+20)
	if !panda.Behavior.(*tanks.PandaBehavior).IsReady() {
		t.Fatalf("expected E windup not to be interrupted by stun")
	}

	// Place enemy at dist 150 so E pulls enemy to 72px and stuns/damages.
	enemy.Position = geometry.IntPoint{X: 594, Y: 612}
	enemy.Motion = nil
	out := pandaAdvanceTo(ar, fc, now+150)
	if panda.HasBuff(301204, now+150) || panda.HasBuff(216, now+150) {
		t.Fatalf("expected Panda E cleanse to remove both iAspect=1 stun (301204) and iAspect=-1 stun (216)")
	}
	if len(panda.Shields) == 0 {
		t.Fatalf("expected Panda E to grant 301201 shield")
	}
	if d := geometry.Dist(pandaPt(panda.Position), pandaPt(enemy.Position)); d > 73 {
		t.Fatalf("expected Panda E pull to bring enemy within 72px, got %.2f", d)
	}
	// Pull MoveEvent must have Direction=8 so ImmediatePositions converts it to S1554.
	converted := arena.ImmediatePositions(out, ar.SceneID)
	foundStopMove := false
	for _, p := range converted {
		if p.MsgID == protocol.MsgSBattleStopMove {
			if sm, err := arena.DecodeStopMove(p.Payload); err == nil && sm.Owner == uint32(enemy.ID) {
				foundStopMove = true
			}
		}
	}
	if !foundStopMove {
		t.Fatalf("expected ImmediatePositions to convert pull MoveEvent to S1554 StopMove for enemy")
	}
}

func TestPandaSpaceLifecycleInterruptInvalidTargetShiftAllAndDeath(t *testing.T) {
	// 1. Windup stun interrupts Space (slot 2) and sets 20000ms CD.
	ar, fc, panda, enemy := setupPandaArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.HandleInput(panda.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(enemy.ID), DX: 520, DY: 612,
	}), now)
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 301204, SourceID: enemy.ID}, now+20) // harmless, just check panda stun:
	// Apply stun to panda during Space windup -> must interrupt slot 2.
	pktsBefore := len(ar.FlushPackets())
	_ = pktsBefore
	panda.ApplyBuff(ar, arena.BuffSpec{TemplateID: 216, SourceID: enemy.ID, DurationMS: 500, HasDuration: true}, now+20)
	intrPkts := ar.FlushPackets()
	if panda.Behavior.(*tanks.PandaBehavior).IsReady() {
		t.Fatalf("expected stun during Space windup to clear ready")
	}
	if panda.CooldownEnd(2) != now+20+20000 {
		t.Fatalf("expected Space interrupt CD=%d, got %d", now+20+20000, panda.CooldownEnd(2))
	}
	hasIntr := false
	for _, p := range intrPkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			hasIntr = true
		}
	}
	if !hasIntr {
		t.Fatalf("expected S1583 interrupt packet when Space windup stunned")
	}

	// 2. Invalid target when prepared fires -> emits S1583 before S1572 and sets 20000ms CD.
	ar2, fc2, panda2, enemy2 := setupPandaArena(t, nil)
	now2 := fc2.Now().UnixMilli()
	ar2.HandleInput(panda2.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 2, TargetID: uint32(enemy2.ID), DX: 520, DY: 612,
	}), now2)
	enemy2.UntargetableFlag = true
	out2 := pandaAdvanceTo(ar2, fc2, now2+120)
	intrIdx, cdIdx := -1, -1
	for i, p := range out2 {
		if p.MsgID == protocol.MsgSBattleInterrupt && intrIdx == -1 {
			intrIdx = i
		}
		if p.MsgID == protocol.MsgSBattleCooldown && cdIdx == -1 {
			cdIdx = i
		}
	}
	if intrIdx < 0 || cdIdx < 0 || intrIdx > cdIdx {
		t.Fatalf("expected S1583 before S1572 on Space invalid target, got intrIdx=%d cdIdx=%d", intrIdx, cdIdx)
	}
	if panda2.CooldownEnd(2) != now2+100+20000 {
		t.Fatalf("expected Space invalid target CD=%d, got %d", now2+100+20000, panda2.CooldownEnd(2))
	}

	// 3. Full Space aura lifecycle + stun survival + ShiftAll + aura_end CD reset + death cleanup.
	ar3, fc3, panda3, enemy3 := setupPandaArena(t, nil)
	now3 := fc3.Now().UnixMilli()
	ar3.HandleInput(panda3.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar3.SceneID, Slot: 2, TargetID: uint32(enemy3.ID), DX: 520, DY: 612,
	}), now3)
	prepOut := pandaAdvanceTo(ar3, fc3, now3+120)
	// Verify Space teleport MoveEvent has Direction=8.
	foundTeleportDir8 := false
	for _, sc := range pandaSceneUpdates(prepOut) {
		for _, mv := range sc.Moves {
			if mv.Owner == uint32(panda3.ID) && mv.Kind == 5 && mv.Direction == 8 && int(mv.X) == enemy3.Position.X {
				foundTeleportDir8 = true
			}
		}
	}
	if !foundTeleportDir8 {
		t.Fatalf("expected Space teleport MoveEvent with Direction=8 at target position")
	}
	if !panda3.HasBuff(301303, now3+120) || !panda3.HasBuff(301305, now3+120) || !panda3.HasBuff(301306, now3+120) {
		t.Fatalf("expected Space aura buffs 301303/301305/301306 active")
	}
	// Stun during active aura must NOT interrupt aura.
	panda3.ApplyBuff(ar3, arena.BuffSpec{TemplateID: 216, SourceID: enemy3.ID, DurationMS: 300, HasDuration: true}, now3+200)
	// ShiftAll +5000ms (simulating pause/resume) and advance to shifted aura_end.
	const shiftMS = int64(5000)
	ar3.ShiftAll(shiftMS)
	fc3.Advance(time.Duration(shiftMS) * time.Millisecond)
	enemyHPBeforeTicks := enemy3.HP.String()
	endOut := pandaAdvanceTo(ar3, fc3, now3+100+shiftMS+5050)
	if enemy3.HP.Cmp(pycompat.MustDecimal(enemyHPBeforeTicks)) >= 0 {
		t.Fatalf("expected Space aura ticks after ShiftAll to damage enemy")
	}
	expectedCDEnd := now3 + 100 + shiftMS + 5000 + 20000
	if panda3.CooldownEnd(2) != expectedCDEnd {
		t.Fatalf("expected Space aura_end CD=%d after ShiftAll, got %d", expectedCDEnd, panda3.CooldownEnd(2))
	}
	hasEndCD := false
	for _, p := range endOut {
		if p.MsgID == protocol.MsgSBattleCooldown {
			if cd, err := arena.DecodeCooldown(p.Payload); err == nil && cd.Slot == 2 && cd.EndMS == uint64(expectedCDEnd) {
				hasEndCD = true
			}
		}
	}
	if !hasEndCD {
		t.Fatalf("expected aura_end S1572 packet with shifted CD=%d", expectedCDEnd)
	}

	// 4. Death while Space aura active -> clears aura, sets 20000ms CD, and respawn works cleanly.
	panda3.SetCooldown(2, 301301, 0)
	tDeath := fc3.Now().UnixMilli()
	ar3.HandleInput(panda3.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar3.SceneID, Slot: 2, TargetID: uint32(enemy3.ID), DX: 520, DY: 612,
	}), tDeath)
	pandaAdvanceTo(ar3, fc3, tDeath+150)
	tKill := fc3.Now().UnixMilli()
	panda3.CommitHP(ar3, pycompat.DecimalFromInt(0), enemy3, false, tKill)
	if panda3.Alive || panda3.CooldownEnd(2) != tKill+20000 {
		t.Fatalf("expected death during aura to kill Panda and set slot 2 CD=%d, got alive=%v cd=%d", tKill+20000, panda3.Alive, panda3.CooldownEnd(2))
	}
	panda3.Respawn(ar3, tKill+5000)
	if !panda3.Alive || panda3.Position != panda3.Spawn {
		t.Fatalf("expected clean Panda respawn")
	}
}

func TestPandaRollSingleMoveEventShiftAllAndEInterrupt(t *testing.T) {
	ar, fc, panda, enemy := setupPandaArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.Position = geometry.IntPoint{X: 550, Y: 612}
	enemy.Motion = nil

	pkts := ar.HandleInput(panda.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 780, DY: 612,
	}), now)

	moveCount := 0
	for _, sc := range pandaSceneUpdates(pkts) {
		for _, mv := range sc.Moves {
			if mv.Owner == uint32(panda.ID) {
				moveCount++
				if mv.Direction != 8 || mv.Kind != 4 || mv.Speed != 720 {
					t.Fatalf("unexpected roll MoveEvent: %+v", mv)
				}
			}
		}
	}
	if moveCount != 1 {
		t.Fatalf("expected exactly 1 MoveEvent for Panda R roll, got %d", moveCount)
	}
	if !panda.HasBuff(301403, now) {
		t.Fatalf("expected 301403 buff during roll")
	}

	// ShiftAll during roll must keep roll ticking cleanly and hit enemy.
	ar.ShiftAll(3000)
	fc.Advance(3000 * time.Millisecond)
	hpBefore := enemy.HP.String()
	pandaAdvanceTo(ar, fc, now+3000+600)
	if enemy.HP.Cmp(pycompat.MustDecimal(hpBefore)) >= 0 {
		t.Fatalf("expected roll after ShiftAll to collide and damage enemy")
	}
	if panda.HasBuff(301403, now+3000+600) {
		t.Fatalf("expected 301403 buff removed when roll finishes")
	}

	// Casting E during active roll must interrupt roll and clear 301403.
	ar2, fc2, panda2, _ := setupPandaArena(t, nil)
	now2 := fc2.Now().UnixMilli()
	ar2.HandleInput(panda2.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 10, DX: 780, DY: 612,
	}), now2)
	pandaAdvanceTo(ar2, fc2, now2+40)
	ar2.HandleInput(panda2.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now2+40)
	if panda2.HasBuff(301403, now2+40) {
		t.Fatalf("expected casting E during roll to interrupt roll and remove 301403")
	}
}

func pandaPt(p geometry.IntPoint) geometry.Point {
	return geometry.Point{X: float64(p.X), Y: float64(p.Y)}
}
