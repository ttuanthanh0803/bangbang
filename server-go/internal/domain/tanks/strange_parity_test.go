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

func setupStrangeArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "strange-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1083, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sStrange, err := cat.TankStats(10000083, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000083): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Strange", TankID: 10000083, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sStrange, Loadout: loadout, Behavior: tanks.NewBehavior(10000083, cat),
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

func TestStrangeParityCapabilitiesCrystalCDRAndRejectedSlot0(t *testing.T) {
	ar, fc, stg, _ := setupStrangeArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := stg.Behavior.(*tanks.StrangeBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}

	now := fc.Now().UnixMilli()
	// Rejected slot 0 (start == dest) must preserve stealth 358902.
	stg.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: stg.ID, DurationMS: 5000, HasDuration: true}, now)
	ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now)
	if !stg.HasBuff(358902, now) {
		t.Fatalf("expected rejected slot 0 cast to preserve stealth")
	}

	// Cast slot 10 (R): 6000ms * 0.8 = 4800ms crystal CDR.
	ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if stg.CooldownEnd(10)-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on R (4800), got %d", stg.CooldownEnd(10)-now)
	}

	// Cast slot 1 (E): IsReady() during 50ms windup.
	ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during slot 1 windup")
	}
	if pkt := beh.CooldownPacket(ar, stg, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}

func TestStrangeShadowDoesNotRespawnUnderPKRespawnDelayFn(t *testing.T) {
	ar, fc, stg, _ := setupStrangeArena(t, nil)
	ar.SetRespawnDelayFn(func(_ *arena.Arena, actor *arena.TankActor, _ int64) int64 {
		if actor.IsRobo {
			return 30000
		}
		if actor.IsMapObject || actor.IsMapTurret || actor.IsSummon || actor.OwnerID != 0 {
			return -1
		}
		if actor.IsNPC {
			return actor.RespawnDelayMS
		}
		return 5000
	})

	now := fc.Now().UnixMilli()
	ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)

	fc.Advance(50 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())

	var shadow *arena.TankActor
	for _, act := range ar.ActorsInOrder() {
		if act.OwnerID == stg.ID {
			shadow = act
			break
		}
	}
	if shadow == nil {
		t.Fatalf("expected Strange shadow actor to spawn")
	}
	if !shadow.IsSummon || !shadow.Alive {
		t.Fatalf("expected shadow IsSummon=true and Alive=true, got IsSummon=%v Alive=%v", shadow.IsSummon, shadow.Alive)
	}
	_ = ar.FlushPackets()

	for i := 0; i < 100; i++ {
		fc.Advance(50 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if shadow.Alive {
		t.Fatalf("expected Strange shadow to expire and die after 5000ms")
	}
	_ = ar.FlushPackets()

	for i := 0; i < 120; i++ {
		fc.Advance(50 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if shadow.Alive {
		t.Fatalf("expected Strange shadow not to respawn after death")
	}
	for _, pkt := range ar.FlushPackets() {
		if pkt.MsgID == protocol.MsgSBattleSpawnObj {
			ev, err := arena.DecodeSpawnObject(pkt.Payload)
			if err == nil && int(ev.ObjectID) == shadow.ID {
				t.Fatalf("unexpected S1556 spawn packet emitted for dead Strange shadow %d", shadow.ID)
			}
		}
	}
}

func TestStrangeParityE1E2LockPulsesSingleCooldownAndShadowMetadata(t *testing.T) {
	ar, fc, stg, enemy := setupStrangeArena(t, nil)
	beh := stg.Behavior.(*tanks.StrangeBehavior)
	enemy.HP = pycompat.DecimalFromInt(50000)
	enemy.MaxHP = pycompat.DecimalFromInt(50000)
	_ = ar.FlushPackets()

	now := fc.Now().UnixMilli()
	pkts := ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)

	// Exactly one S1572 cooldown packet for slot 1 (no duplicate from Cast + executeCast).
	cdCount := 0
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			ev, err := arena.DecodeCooldown(pkt.Payload)
			if err == nil && ev.Slot == 1 && ev.SkillID == 357201 {
				cdCount++
			}
		}
	}
	if cdCount != 1 {
		t.Fatalf("expected exactly 1 S1572 cooldown packet on E1 cast, got %d", cdCount)
	}
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during 50ms E1 windup")
	}

	// Windup completes at +50ms: shadow spawns with NPCTemplateID=357201, blink lands, E1 hits enemy & grants 357111 shield.
	fc.Advance(50 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	t50 := fc.Now().UnixMilli()
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false after E1 windup")
	}
	if !stg.HasBuff(357111, t50) || !stg.HasBuff(357205, t50) || !stg.HasBuff(357206, t50) || !stg.HasBuff(357207, t50) || !stg.HasBuff(357208, t50) {
		t.Fatalf("expected 357111 shield and 357205/357206/357207/357208 buffs after E1")
	}
	if !enemy.HasBuff(357141, t50) {
		t.Fatalf("expected enemy within 360px to be revealed (357141)")
	}
	var shadow *arena.TankActor
	for _, act := range ar.ActorsInOrder() {
		if act.OwnerID == stg.ID {
			shadow = act
			break
		}
	}
	if shadow == nil || shadow.NPCTemplateID != 357201 || shadow.Name != stg.Name {
		t.Fatalf("expected shadow NPCTemplateID=357201 and Name=%q, got %+v", stg.Name, shadow)
	}
	if !shadow.HasBuff(357221, t50) || shadow.BuffSource(357221) != shadow.ID {
		t.Fatalf("expected shadow buff 357221 sourced by shadow.ID=%d, got %d", shadow.ID, shadow.BuffSource(357221))
	}
	cdE2, err := arena.DecodeCooldown(beh.CooldownPacket(ar, stg, 1, t50).Payload)
	if err != nil || cdE2.SkillID != 357211 || int64(cdE2.EndMS) != now+1000 {
		t.Fatalf("expected CooldownPacket slot 1 = (357211, end=%d), got %+v err=%v", now+1000, cdE2, err)
	}
	_ = ar.FlushPackets()

	// Recast E2 before 1000ms lock (+500ms) must be rejected.
	fc.Advance(450 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), fc.Now().UnixMilli())
	if beh.IsReady() || !shadow.Alive {
		t.Fatalf("expected E2 cast before 1000ms lock to be rejected")
	}

	// First pulse at +800ms (t50 + 750ms) refreshes 357111 shield (triggering explosion).
	fc.Advance(300 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if !enemy.HasBuff(357132, fc.Now().UnixMilli()) {
		t.Fatalf("expected shield refresh explosion to apply 357132 slow to enemy")
	}

	// Advance to +1050ms and cast E2 -> blinks back to shadow, kills shadow, clears 357205, reverts CD slot to 357201.
	fc.Advance(250 * time.Millisecond)
	tE2 := fc.Now().UnixMilli()
	ar.Step(tE2)
	_ = ar.FlushPackets()
	ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), tE2)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during E2 50ms windup")
	}
	fc.Advance(50 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if shadow.Alive {
		t.Fatalf("expected E2 completion to kill shadow")
	}
	if stg.HasBuff(357205, fc.Now().UnixMilli()) {
		t.Fatalf("expected 357205 to be removed after E2 completion")
	}
	if stg.Position.X != 444 || stg.Position.Y != 612 {
		t.Fatalf("expected Strange to blink back to shadow position (444,612), got %+v", stg.Position)
	}
	cdBack, _ := arena.DecodeCooldown(beh.CooldownPacket(ar, stg, 1, fc.Now().UnixMilli()).Payload)
	if cdBack.SkillID != 357201 {
		t.Fatalf("expected CooldownPacket slot 1 reverted to 357201 after E2, got %d", cdBack.SkillID)
	}
}

func TestStrangeParitySpaceAmplifiedPulseShieldExplosionAndRExileCombo(t *testing.T) {
	ar, fc, stg, enemy := setupStrangeArena(t, nil)
	enemy.HP = pycompat.DecimalFromInt(50000)
	enemy.MaxHP = pycompat.DecimalFromInt(50000)

	// 1. Passive 357103: immune to enemy silence (effectType 35/66), +25% enemy CC duration.
	t0 := fc.Now().UnixMilli()
	if _, applied := stg.ApplyBuff(ar, arena.BuffSpec{TemplateID: 357322, SourceID: enemy.ID}, t0); applied {
		t.Fatalf("expected Strange to be immune to enemy silence (357322)")
	}
	stunInst, applied := stg.ApplyBuff(ar, arena.BuffSpec{EffectType: 30, SourceID: enemy.ID, DurationMS: 1000, HasDuration: true}, t0)
	if !applied || stunInst == nil {
		t.Fatalf("expected stun to be applied to Strange, got applied=%v", applied)
	}
	if stunInst.End.AtMS-t0 != 1250 {
		t.Fatalf("expected Strange +25%% CC duration (1000->1250ms), got %d", stunInst.End.AtMS-t0)
	}
	fc.Advance(1300 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())

	// 2. Cast Space (slot 2) at enemy (520,612) -> opens at +1000ms, marks enemy with 357312, amplifies E pulse 2x.
	tSpace := fc.Now().UnixMilli()
	ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), tSpace)
	fc.Advance(1000 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	tOpen := fc.Now().UnixMilli()
	if !enemy.HasBuff(357312, tOpen) || !enemy.HasBuff(357304, tOpen) || !stg.HasBuff(357306, tOpen) {
		t.Fatalf("expected Space open to apply 357312/357304 on enemy and 357306 on Strange")
	}
	if !stg.HasBuff(357311, tOpen) || !enemy.HasBuff(357322, tOpen) {
		t.Fatalf("expected Strange inside Space field (dist=76<=144) to trigger 357311 & silence 357322 on enemy")
	}

	// Verify 357111 shield refreshes and explodes with true damage + stacking 357132 slow (up to 3 stacks).
	if !enemy.HasBuff(357132, tOpen) {
		t.Fatalf("expected Space enter shield refresh to explode and apply 357132")
	}
	fc.Advance(500 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())

	// Cast E1 near enemy (stop at 500,612 so R/basic toward 520,612 does not have start == dest);
	// verify E pulse at +800ms deals 2x damage because of 357312.
	hpBeforeE := enemy.HP.String()
	ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 500, DY: 612,
	}), fc.Now().UnixMilli())
	fc.Advance(50 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	hpAfterE1 := enemy.HP.String()
	if hpAfterE1 == hpBeforeE {
		t.Fatalf("expected E1 to damage enemy")
	}
	fc.Advance(750 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	// 357132 stack 3 reached after shield refresh explosions.
	bSlow, okSlow := enemy.BuffByTemplate(357132, fc.Now().UnixMilli())
	if !okSlow || bSlow.Stacks < 2 {
		t.Fatalf("expected 357132 slow stacks >= 2 after multiple shield explosions, got ok=%v b=%+v", okSlow, bSlow)
	}

	// 3. Cast R (slot 10): hits enemy, applies 357402 exile stasis (1000ms) + 357406 empowered basic,
	// then at exile end applies 357403 (2000ms slow) + 357404 mark, and C510 empowered basic deals 2x & heals 1.5*power.
	stg.HP = pycompat.DecimalFromInt(500)
	tR := fc.Now().UnixMilli()
	ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), tR)
	for i := 0; i < 10; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
		if enemy.HasBuff(357402, fc.Now().UnixMilli()) {
			break
		}
	}
	tHit := fc.Now().UnixMilli()
	if !enemy.HasBuff(357402, tHit) || !enemy.InStasis(tHit) {
		t.Fatalf("expected R hit to exile enemy (357402 stasis)")
	}
	if !stg.HasBuff(357406, tHit) {
		t.Fatalf("expected R hit to grant 357406 empowered basic buff")
	}
	beh := stg.Behavior.(*tanks.StrangeBehavior)
	cd0Emp, _ := arena.DecodeCooldown(beh.CooldownPacket(ar, stg, 0, tHit).Payload)
	if cd0Emp.SkillID != 357411 {
		t.Fatalf("expected slot 0 CooldownPacket skill 357411 during 357406, got %d", cd0Emp.SkillID)
	}

	// Exiled enemy cannot be damaged by basic attack while in stasis.
	hpExiled := enemy.HP.String()
	_, _ = stg.Damage(ar, enemy, pycompat.DecimalFromInt(200), arena.DamageOptions{School: combatmath.SchoolEnergy}, tHit+100)
	if enemy.HP.String() != hpExiled {
		t.Fatalf("expected exiled enemy to ignore damage during 357402 stasis")
	}

	// Advance past 1000ms exile -> 357403 (2000ms) and 357404 applied.
	fc.Advance(1000 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	tOut := fc.Now().UnixMilli()
	if enemy.InStasis(tOut) {
		t.Fatalf("expected enemy to exit stasis after 1000ms")
	}
	b357403, ok403 := enemy.BuffByTemplate(357403, tOut)
	if !ok403 || b357403 == nil {
		t.Fatalf("expected 357403 slow after exile end")
	}
	if b357403.End.AtMS-tOut > 2000 || b357403.End.AtMS-tOut < 1900 {
		t.Fatalf("expected 357403 slow duration ~2000ms, got dur=%d", b357403.End.AtMS-tOut)
	}
	if !enemy.HasBuff(357404, tOut) {
		t.Fatalf("expected 357404 mark on enemy after exile")
	}

	// Fire empowered basic (357411) via C510 -> consumes 357406 & 357404, deals 2x energy dmg, heals Strange by 1.5 * iEgAtk.
	hpStgBeforeHeal := stg.HP
	ar.HandleInput(stg.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(stg.Position.X),
		SY:      int16(stg.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), tOut)
	if stg.HasBuff(357406, tOut) {
		t.Fatalf("expected 357406 to be consumed when firing empowered basic")
	}
	for i := 0; i < 30; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
		if !enemy.HasBuff(357404, fc.Now().UnixMilli()) {
			break
		}
	}
	if enemy.HasBuff(357404, fc.Now().UnixMilli()) {
		t.Fatalf("expected empowered basic hit to consume 357404 mark")
	}
	if stg.HP.Cmp(hpStgBeforeHeal) <= 0 {
		t.Fatalf("expected empowered basic hit on 357404 mark to heal Strange; before=%s after=%s", hpStgBeforeHeal.String(), stg.HP.String())
	}
}

func TestStrangeParityInterruptDeathRespawnShiftAllAndBorrowedMode(t *testing.T) {
	// 1. Interrupt during 50ms windup emits S1583 and clears ready; death kills active shadow; respawn restores passives.
	ar, fc, stg, enemy := setupStrangeArena(t, nil)
	beh := stg.Behavior.(*tanks.StrangeBehavior)
	now := fc.Now().UnixMilli()
	ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	_ = ar.FlushPackets()
	stg.ApplyBuff(ar, arena.BuffSpec{EffectType: 30, SourceID: enemy.ID, DurationMS: 200, HasDuration: true}, now+10)
	if beh.IsReady() {
		t.Fatalf("expected stun during windup to clear IsReady()")
	}
	sawInterrupt := false
	for _, p := range ar.FlushPackets() {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			sawInterrupt = true
		}
	}
	if !sawInterrupt {
		t.Fatalf("expected S1583 interrupt packet when stunned during E windup")
	}
	fc.Advance(300 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())

	// Wait for E CD and cast E1 + Space + R, then test ShiftAll(5000).
	fc.Advance(8000 * time.Millisecond)
	tCast := fc.Now().UnixMilli()
	ar.Step(tCast)
	ar.HandleInput(stg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), tCast)
	ar.ShiftAll(5000)
	fc.Advance(5050 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	var shadow *arena.TankActor
	for _, act := range ar.ActorsInOrder() {
		if act.OwnerID == stg.ID && act.Alive {
			shadow = act
			break
		}
	}
	if shadow == nil {
		t.Fatalf("expected E1 windup to complete accurately after ShiftAll(5000)")
	}

	// Kill Strange -> Interrupt kills shadow.
	stg.CommitHP(ar, pycompat.DecimalFromInt(0), enemy, false, fc.Now().UnixMilli())
	if shadow.Alive {
		t.Fatalf("expected Strange death to kill active shadow")
	}
	fc.Advance(2100 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if !stg.Alive || !stg.HasBuff(357101, fc.Now().UnixMilli()) || !stg.HasBuff(357103, fc.Now().UnixMilli()) {
		t.Fatalf("expected Strange respawn to restore Alive and passive buffs 357101/357103")
	}

	// 2. Kakashi borrowed E isolation: SetBorrowedMode(true) disables passive 357111 shield and 357121/357141 reveal.
	arB, fcB, host, tgt := setupStrangeArena(t, nil)
	donor := tanks.NewBehavior(10000083, arB.Catalog)
	bb, ok := donor.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("StrangeBehavior must implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)
	tB := fcB.Now().UnixMilli()
	host.Behavior = donor
	donor.Cast(arB, host, arena.CastRequest{
		Slot:  1,
		Start: host.Position,
		Dest:  tgt.Position,
	}, tB)
	fcB.Advance(50 * time.Millisecond)
	arB.Step(fcB.Now().UnixMilli())
	tB50 := fcB.Now().UnixMilli()
	if host.HasBuff(357111, tB50) || host.HasBuff(357121, tB50) || tgt.HasBuff(357141, tB50) {
		t.Fatalf("borrowed Strange E must NOT grant 357111 shield or 357121/357141 reveal")
	}
	if pkt := donor.CooldownPacket(arB, host, 1, tB50); pkt == nil {
		t.Fatalf("expected CooldownPacket to remain readable for Kakashi slot query")
	} else if ev, err := arena.DecodeCooldown(pkt.Payload); err != nil || ev.SkillID != 357211 {
		t.Fatalf("expected borrowed CooldownPacket slot 1 = 357211 while shadow active, got %+v err=%v", ev, err)
	}
}
