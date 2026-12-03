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

func setupTsubasaParityArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "tsubasa-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1111, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sTS, err := cat.TankStats(10000111, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000111): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Tsubasa", TankID: 10000111, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sTS, Loadout: loadout, Behavior: tanks.NewBehavior(10000111, cat),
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

func encodeTsubasaAim(sceneID uint32, x, y int16) []byte {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], sceneID)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(x))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(y))
	return buf
}

func collectTsubasaMoves(pkts []arena.Packet) []arena.MoveEvent {
	var moves []arena.MoveEvent
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		su, err := arena.DecodeSceneUpdate(p.Payload)
		if err == nil {
			moves = append(moves, su.Moves...)
		}
	}
	return moves
}

func hasTsubasaPacket(pkts []arena.Packet, msgID uint16) bool {
	for _, p := range pkts {
		if p.MsgID == msgID {
			return true
		}
	}
	return false
}

func TestTsubasaParityCapabilitiesChargesAndCrystalCDR(t *testing.T) {
	ar, fc, ts, _ := setupTsubasaParityArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := ts.Behavior.(*tanks.TsubasaBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}
	cs1, ok := ts.Cooldowns.Get(1)
	if !ok || cs1 == nil || cs1.Charges == nil || cs1.Charges.Available != 2 {
		t.Fatalf("expected slot 1 charges=2 on spawn, got %+v", cs1)
	}

	now := fc.Now().UnixMilli()
	// Cast slot 1 (E): charge regen 6000ms * 0.8 = 4800ms; inter-cast 3000ms.
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	cs1After, _ := ts.Cooldowns.Get(1)
	if cs1After.Charges.Available != 1 || cs1After.NextCharge.AtMS != now+4800 {
		t.Fatalf("expected E charge=1, nextCharge=%d, got %+v", now+4800, cs1After)
	}
	if ts.CooldownEnd(1)-now != 3000 {
		t.Fatalf("expected inter-cast CD 3000 on charge slot 1, got %d", ts.CooldownEnd(1)-now)
	}
	if pkt := beh.CooldownPacket(ar, ts, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}

	// Advance past charge regen (4800ms) and verify Update restores charges to 2.
	fc.Advance(4800 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	cs1Regen, _ := ts.Cooldowns.Get(1)
	if cs1Regen.Charges.Available != 2 || cs1Regen.NextCharge.Active {
		t.Fatalf("expected E charge=2 and cleared NextCharge after 4800ms, got %+v", cs1Regen)
	}
}

func TestTsubasaParityBasicBounceCapMPAndProjectileBlock(t *testing.T) {
	ar, fc, ts, e1 := setupTsubasaParityArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	// Place 4 enemies within 300px chain so primary hits e1 and bounces 3 times (e2->e3->e4), never e5 or revisit e1.
	e1.Position = geometry.IntPoint{X: 520, Y: 612}
	e2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "E2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 620, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	e3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "E3", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 720, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	e4 := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, AcctID: 1005, Name: "E4", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 820, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	e5 := arena.NewTankActor(arena.TankActorConfig{
		ID: 6, AcctID: 1006, Name: "E5", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 900, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	for _, ac := range []*arena.TankActor{e2, e3, e4, e5} {
		ar.AddActor(ac, now)
	}
	ar.Step(now)
	// Drain MP to 100 so we can observe +5 per hit.
	ts.MP = 100

	// Unsolicited C510 must NOT fire a basic attack for native Tsubasa (ADR-0005 / golden parity).
	pkts510 := ar.HandleInput(ts.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now)
	if len(pkts510) != 0 {
		t.Fatalf("expected unsolicited C510 on Tsubasa to emit no packets, got %d", len(pkts510))
	}

	// Basic attack via C503 slot=0.
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 520, DY: 612,
	}), now)
	for i := 0; i < 60; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}

	// Primary (e1) + 3 bounces (e2, e3, e4) = 4 hits -> +20 MP (100 -> 120), e5 untouched.
	if ts.MP != 120 {
		t.Fatalf("expected MP=120 after 4 basic hits (+5 each), got %d", ts.MP)
	}
	if e1.HP.Cmp(e1.MaxHP) >= 0 || e2.HP.Cmp(e2.MaxHP) >= 0 || e3.HP.Cmp(e3.MaxHP) >= 0 || e4.HP.Cmp(e4.MaxHP) >= 0 {
		t.Fatalf("expected e1..e4 all damaged by basic bounce chain")
	}
	if e5.HP.Cmp(e5.MaxHP) != 0 {
		t.Fatalf("expected 5th enemy e5 untouched past 3-bounce cap, got HP=%s/%s", pycompat.FormatString(e5.HP), pycompat.FormatString(e5.MaxHP))
	}

	// Verify 386110 bounce respects ProjectileBlockedInArena (buff 323401 blocks bounce without damage).
	e2Before := pycompat.FormatString(e2.HP)
	e2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 323401, SourceID: e2.ID, DurationMS: 2000, HasDuration: true}, fc.Now().UnixMilli())
	fc.Advance(1000 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 520, DY: 612,
	}), now)
	for i := 0; i < 40; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if pycompat.FormatString(e2.HP) != e2Before {
		t.Fatalf("expected 323401 to block 386110 bounce on e2: before=%s after=%s", e2Before, pycompat.FormatString(e2.HP))
	}
}

func TestTsubasaParityReflectHumanS1590BotAutoAndWalls(t *testing.T) {
	// 1. Human Tsubasa absorbs enemy projectile -> S1590 emitted, C510 shoots 386121 with enemy attackerAP + 72px push.
	ar, fc, ts, enemy := setupTsubasaParityArena(t, nil)
	ts.Position = geometry.IntPoint{X: 444, Y: 612}
	enemy.Position = geometry.IntPoint{X: 600, Y: 612}
	now := fc.Now().UnixMilli()

	// Cast E away from enemy so Tsubasa keeps 386111 without dashing into enemy.
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 200, DY: 612,
	}), now)
	if !ts.HasBuff(386111, now) {
		t.Fatalf("expected 386111 buff after casting E")
	}

	// Enemy shoots a projectile toward Tsubasa; step until absorbed.
	enemyAP := enemy.CombatStat(ar, "iAttack", now)
	enemy.Shoot(ar, geometry.Point{X: 200, Y: 612}, arena.ShootOptions{
		SkillTemplate: 300100,
		School:        combatmath.SchoolPhysical,
		Basic:         true,
		Raw:           enemyAP,
	}, now)

	var saw1590 bool
	for i := 0; i < 20; i++ {
		fc.Advance(20 * time.Millisecond)
		pkts := ar.Step(fc.Now().UnixMilli())
		for _, p := range pkts {
			if p.MsgID == 1590 && p.ViewerID == ts.ID {
				saw1590 = true
			}
		}
		if saw1590 {
			break
		}
	}
	if !saw1590 {
		t.Fatalf("expected private S1590 packet after absorbing enemy projectile")
	}
	if ts.HasBuff(386111, fc.Now().UnixMilli()) {
		t.Fatalf("expected 386111 consumed after reflection trigger")
	}

	// Human replies with C510 aimed at enemy -> shoots 386121, damages enemy and pushes 72px.
	enemyStartX := enemy.PositionAt(fc.Now().UnixMilli()).X
	enemyHPBefore := pycompat.FormatString(enemy.HP)
	ar.HandleInput(ts.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(ts.Position.X),
		SY:      int16(ts.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), fc.Now().UnixMilli())

	for i := 0; i < 35; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if pycompat.FormatString(enemy.HP) == enemyHPBefore {
		t.Fatalf("expected reflected 386121 to damage enemy")
	}
	if enemy.PositionAt(fc.Now().UnixMilli()).X <= enemyStartX {
		t.Fatalf("expected reflected 386121 to push enemy away: startX=%v endX=%v", enemyStartX, enemy.PositionAt(fc.Now().UnixMilli()).X)
	}

	// 2. Bot Tsubasa (!Human) with C514 aim auto-fires 386121 immediately without C510.
	ar2, fc2, botTS, botEnemy := setupTsubasaParityArena(t, nil)
	botTS.Human = false
	botTS.Position = geometry.IntPoint{X: 444, Y: 612}
	botEnemy.Position = geometry.IntPoint{X: 600, Y: 612}
	now2 := fc2.Now().UnixMilli()
	ar2.HandleInput(botTS.ID, protocol.MsgCBattleAim, encodeTsubasaAim(ar2.SceneID, 600, 612), now2)
	ar2.HandleInput(botTS.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 200, DY: 612,
	}), now2)
	botEnemyHP := pycompat.FormatString(botEnemy.HP)
	botEnemyAP := botEnemy.CombatStat(ar2, "iAttack", now2)
	botEnemy.Shoot(ar2, geometry.Point{X: 200, Y: 612}, arena.ShootOptions{
		SkillTemplate: 300100,
		School:        combatmath.SchoolPhysical,
		Basic:         true,
		Raw:           botEnemyAP,
	}, now2)
	var botSaw1590 bool
	for i := 0; i < 40; i++ {
		fc2.Advance(20 * time.Millisecond)
		pkts := ar2.Step(fc2.Now().UnixMilli())
		if hasTsubasaPacket(pkts, 1590) {
			botSaw1590 = true
		}
	}
	if botSaw1590 {
		t.Fatalf("expected bot Tsubasa not to emit S1590")
	}
	if pycompat.FormatString(botEnemy.HP) == botEnemyHP {
		t.Fatalf("expected bot Tsubasa to auto-fire reflected 386121 toward botAim")
	}

	// 3. Untargetable (stealth 358902) must NOT absorb projectiles.
	ar3, fc3, ts3, enemy3 := setupTsubasaParityArena(t, nil)
	now3 := fc3.Now().UnixMilli()
	ts3.ApplyBuff(ar3, arena.BuffSpec{TemplateID: 386111, SourceID: ts3.ID, DurationMS: 1500, HasDuration: true}, now3)
	ts3.ApplyBuff(ar3, arena.BuffSpec{TemplateID: 358902, SourceID: ts3.ID, DurationMS: 1500, HasDuration: true}, now3)
	beh3 := ts3.Behavior.(*tanks.TsubasaBehavior)
	proj3 := &arena.FlightProjectile{
		ID: 9999, Kind: "bullet", OwnerID: enemy3.ID, SkillTemplate: 300100,
		AttackerAP: pycompat.DecimalFromInt(100),
	}
	if beh3.AbsorbProjectile(ar3, ts3, proj3, geometry.Point{X: 520, Y: 612}, geometry.Point{X: 420, Y: 612}, now3-20, now3) {
		t.Fatalf("expected untargetable Tsubasa not to absorb projectile")
	}
}

func TestTsubasaParityEDashBounceSteerInterruptControlAndShiftAll(t *testing.T) {
	ar, fc, ts, enemy := setupTsubasaParityArena(t, nil)
	cat := loadCatalogForTanks(t)
	sAlly, _ := cat.TankStats(10000019, 5, 0)
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Position: geometry.IntPoint{X: 540, Y: 612}, Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(ally, now)
	ts.Position = geometry.IntPoint{X: 444, Y: 612}
	enemy.Position = geometry.IntPoint{X: 800, Y: 800}

	// Cast E toward ally (540, 612). Check MoveEvents have Direction == 8 and Kind == 3 (1 from Cast, 1 from SyncSpeed; no Direction=0 duplicate from SetMotion).
	pkts := ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 540, DY: 612,
	}), now)
	moves := collectTsubasaMoves(pkts)
	if len(moves) != 2 {
		t.Fatalf("expected 2 MoveEvents (Cast + SyncSpeed) on E cast, got %d (%+v)", len(moves), moves)
	}
	for _, mv := range moves {
		if mv.Direction != 8 || mv.Kind != 3 {
			t.Fatalf("expected MoveEvent Direction=8 Kind=3, got %+v", mv)
		}
	}

	// Steer via C514 upward toward (540, 300) before colliding with ally.
	ar.HandleInput(ts.ID, protocol.MsgCBattleAim, encodeTsubasaAim(ar.SceneID, 540, 300), now)
	for i := 0; i < 15; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if ally.HasBuff(386211, fc.Now().UnixMilli()) {
		t.Fatalf("expected colliding with ally NOT to apply root 386211")
	}
	if ts.PositionAt(fc.Now().UnixMilli()).Y >= 580 {
		t.Fatalf("expected Tsubasa to bounce upward toward steered dest (y < 580), got %v", ts.PositionAt(fc.Now().UnixMilli()))
	}

	// Finish dash, test ShiftAll during second E cast into enemy (no double-shift!).
	for i := 0; i < 35; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	fc.Advance(3000 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ts.Position = geometry.IntPoint{X: 444, Y: 612}
	enemy.Position = geometry.IntPoint{X: 540, Y: 612}

	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 744, DY: 612,
	}), now)
	// Pause/shift clock by +5000ms while dash is active.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	now = fc.Now().UnixMilli()

	// Dash duration is ~417ms without bounce, or bounces on enemy around 140ms and finishes ~417ms later (< 1000ms).
	// If double-shifted by +5000ms, dash would stay stuck > 5000ms!
	for i := 0; i < 50; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if ts.Behavior.Blocked(ar, ts, "move", fc.Now().UnixMilli()) {
		t.Fatalf("expected E dash to finish within 1000ms after ShiftAll(5000), still blocked (double-shift bug)")
	}
	if !enemy.HasBuff(386211, now+200) {
		t.Fatalf("expected colliding with enemy to apply 1s root buff 386211")
	}

	// Test silence (effect 35 with mask &2) interrupts active E dash.
	fc.Advance(3000 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ts.MP = 150
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 200, DY: 612,
	}), now)
	if !ts.Behavior.Blocked(ar, ts, "attack", now) {
		t.Fatalf("expected Tsubasa blocked during E dash")
	}
	// Apply stun (226, effect=30) to interrupt dash.
	ts.ApplyBuff(ar, arena.BuffSpec{TemplateID: 226, SourceID: enemy.ID, DurationMS: 1000, HasDuration: true}, now+20)
	fc.Advance(20 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if ts.Behavior.Blocked(ar, ts, "attack", fc.Now().UnixMilli()) {
		t.Fatalf("expected control buff to interrupt E dash")
	}
}

func TestTsubasaParitySpaceAirborneImmunityInterruptAndRReturnCatch(t *testing.T) {
	ar, fc, ts, enemy := setupTsubasaParityArena(t, nil)
	ts.Position = geometry.IntPoint{X: 444, Y: 612}
	enemy.Position = geometry.IntPoint{X: 600, Y: 612}
	now := fc.Now().UnixMilli()

	// Cast Space (slot=2): 500ms windup with 386311 + 386312 (damage immune).
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now)
	if !ts.HasBuff(386311, now) || !ts.HasBuff(386312, now) {
		t.Fatalf("expected 386311 and 386312 during Space windup")
	}
	hpBefore := pycompat.FormatString(ts.HP)
	enemy.Damage(ar, ts, pycompat.DecimalFromInt(500), arena.DamageOptions{School: combatmath.SchoolTrue}, now+100)
	if pycompat.FormatString(ts.HP) != hpBefore {
		t.Fatalf("expected Space 386312 to grant damage immunity, HP changed %s -> %s", hpBefore, pycompat.FormatString(ts.HP))
	}

	// Step past 500ms windup + projectile flight -> hits enemy (+25 MP, 240px push).
	ts.MP = 50
	for i := 0; i < 45; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if ts.MP != 75 {
		t.Fatalf("expected +25 MP on Space hit (50 -> 75), got %d", ts.MP)
	}
	if enemy.PositionAt(fc.Now().UnixMilli()).X <= 750 {
		t.Fatalf("expected Space 240px push on enemy, got pos=%v", enemy.PositionAt(fc.Now().UnixMilli()))
	}

	// Interrupt during Space windup emits S1583(386301) and clears ready/buffs.
	fc.Advance(30000 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ts.MP = 150
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now)
	beh := ts.Behavior.(*tanks.TsubasaBehavior)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during Space windup")
	}
	fc.Advance(100 * time.Millisecond)
	beh.Interrupt(ar, ts, "test", fc.Now().UnixMilli())
	if beh.IsReady() || ts.HasBuff(386311, fc.Now().UnixMilli()) || ts.HasBuff(386312, fc.Now().UnixMilli()) {
		t.Fatalf("expected Space interrupt to clear ready and 386311/386312")
	}

	// Test R (slot=10): hits enemy, applies 386402 slow, 386403 self speed, launches 386411 return;
	// catching 386411 reduces remaining R CD by 25%, grants 386413 shield, +50 MP, and 386111.
	ts.Position = geometry.IntPoint{X: 444, Y: 612}
	ts.Motion = nil
	enemy.Position = geometry.IntPoint{X: 560, Y: 612}
	enemy.Motion = nil
	ts.MP = 100
	now = fc.Now().UnixMilli()
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 560, DY: 612,
	}), now)
	// Cost 25 -> 75 MP.
	if ts.MP != 75 {
		t.Fatalf("expected MP=75 after R cast cost 25, got %d", ts.MP)
	}
	rEndInitial := ts.CooldownEnd(10)
	for i := 0; i < 40; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if !enemy.HasBuff(386402, fc.Now().UnixMilli()) {
		t.Fatalf("expected enemy slow buff 386402 after R hit")
	}
	if !ts.HasBuff(386403, fc.Now().UnixMilli()) {
		t.Fatalf("expected Tsubasa speed buff 386403 after R HP loss")
	}
	if !ts.HasBuff(386413, fc.Now().UnixMilli()) || len(ts.Shields) == 0 {
		t.Fatalf("expected shield 386413 after catching 386411 (enemyHP=%s tsMP=%d rEnd=%d->%d)", pycompat.FormatString(enemy.HP), ts.MP, rEndInitial, ts.CooldownEnd(10))
	}
	if !ts.HasBuff(386111, fc.Now().UnixMilli()) {
		t.Fatalf("expected reflect buff 386111 after catching 386411")
	}
	if ts.MP != 125 {
		t.Fatalf("expected +50 MP on catching 386411 (75 -> 125), got %d", ts.MP)
	}
	if ts.CooldownEnd(10) >= rEndInitial {
		t.Fatalf("expected catching 386411 to reduce remaining R CD: initialEnd=%d newEnd=%d", rEndInitial, ts.CooldownEnd(10))
	}
}

type tsubasaWaterWallStub struct {
	arena.BaseBehavior
	rects []geometry.Rect
}

func (w *tsubasaWaterWallStub) WaterWallRects(int64) []geometry.Rect {
	return w.rects
}

func TestTsubasaParityWaterWallBlocksReturnAndBounce(t *testing.T) {
	ar, fc, ts, enemy := setupTsubasaParityArena(t, nil)
	cat := loadCatalogForTanks(t)
	sWall, _ := cat.TankStats(10000019, 5, 0)
	wallActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "WaterWall", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 200, Y: 200}, Stats: sWall,
		Behavior: &tsubasaWaterWallStub{rects: []geometry.Rect{{Left: 500, Top: 560, Right: 530, Bottom: 660}}},
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(wallActor, now)
	ts.Position = geometry.IntPoint{X: 444, Y: 612}
	enemy.Position = geometry.IntPoint{X: 560, Y: 612}
	ts.MP = 100
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 560, DY: 612,
	}), now)
	for i := 0; i < 40; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if ts.HasBuff(386413, fc.Now().UnixMilli()) || ts.MP != 75 {
		t.Fatalf("expected water wall between (560,612) and (444,612) to block 386411 catch, got MP=%d has386413=%v", ts.MP, ts.HasBuff(386413, fc.Now().UnixMilli()))
	}
}

func TestTsubasaParityDeathRespawnAndKakashiBorrowC510(t *testing.T) {
	ar, fc, ts, enemy := setupTsubasaParityArena(t, nil)
	now := fc.Now().UnixMilli()
	ts.MP = 100
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 200, DY: 612,
	}), now)
	// Lethal damage kills Tsubasa mid-dash.
	enemy.Damage(ar, ts, pycompat.DecimalFromInt(999999), arena.DamageOptions{
		School: combatmath.SchoolTrue, BypassShield: true,
	}, now+40)
	if ts.Alive {
		t.Fatalf("expected Tsubasa dead after lethal damage")
	}
	if ts.Behavior.Blocked(ar, ts, "attack", now+40) {
		t.Fatalf("expected death to interrupt Tsubasa dash")
	}
	// Respawn restores MP=150 and 386101.
	fc.Advance(5500 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if !ts.Alive {
		t.Fatalf("expected Tsubasa respawned")
	}
	if ts.MP != 150 || !ts.HasBuff(386101, fc.Now().UnixMilli()) {
		t.Fatalf("expected MP=150 and 386101 on respawn, got MP=%d has386101=%v", ts.MP, ts.HasBuff(386101, fc.Now().UnixMilli()))
	}

	// Kakashi borrowing Tsubasa E must still be able to fire normal C510 basic attacks when reflections is empty.
	cat := loadCatalogForTanks(t)
	sKak, _ := cat.TankStats(10000055, 5, 0)
	sEn, _ := cat.TankStats(10000019, 5, 0)
	fcK := clock.NewFake(time.UnixMilli(2_000_000))
	bm, _ := geometry.LoadBattleMap(cat, 101)
	arK, _ := arena.NewArena(arena.ArenaConfig{
		MatchID: "kak-tsubasa", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fcK,
		RNG: pycompat.NewPythonRandom(1, nil),
	})
	kak := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Kakashi", TankID: 10000055, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 400, Y: 612},
		Stats: sKak, Behavior: tanks.NewBehavior(10000055, cat),
	})
	tsDonor := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "TsubasaDonor", TankID: 10000111, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: ts.Stats, Behavior: tanks.NewBehavior(10000111, cat),
	})
	dummy := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Dummy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 540, Y: 612},
		Stats: sEn, Behavior: tanks.NewBehavior(10000019, cat),
	})
	kNow := fcK.Now().UnixMilli()
	arK.AddActor(kak, kNow)
	arK.AddActor(tsDonor, kNow)
	arK.AddActor(dummy, kNow)

	// Kakashi copies Tsubasa E (slot=10 -> R Sharingan copy), then casts borrowed E (slot=1).
	arK.HandleInput(kak.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arK.SceneID, Slot: 10, TargetID: uint32(tsDonor.ID), DX: 520, DY: 612,
	}), kNow)
	for i := 0; i < 15; i++ {
		fcK.Advance(20 * time.Millisecond)
		arK.Step(fcK.Now().UnixMilli())
	}
	kNow = fcK.Now().UnixMilli()
	arK.HandleInput(kak.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arK.SceneID, Slot: 1, DX: 250, DY: 612,
	}), kNow)
	for i := 0; i < 30; i++ {
		fcK.Advance(20 * time.Millisecond)
		arK.Step(fcK.Now().UnixMilli())
	}
	kak.Position = geometry.IntPoint{X: 400, Y: 612}
	kNow = fcK.Now().UnixMilli()
	dummyHPBefore := pycompat.FormatString(dummy.HP)
	arK.HandleInput(kak.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: arK.SceneID,
		SX:      int16(kak.Position.X),
		SY:      int16(kak.Position.Y),
		DX:      int16(dummy.Position.X),
		DY:      int16(dummy.Position.Y),
	}), kNow)
	for i := 0; i < 30; i++ {
		fcK.Advance(20 * time.Millisecond)
		arK.Step(fcK.Now().UnixMilli())
	}
	if pycompat.FormatString(dummy.HP) == dummyHPBefore {
		t.Fatalf("expected Kakashi after borrowing Tsubasa E to still execute C510 basic attacks")
	}
}
