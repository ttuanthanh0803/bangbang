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

func setupThorArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "thor-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1039, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sThor, err := cat.TankStats(10000039, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000039): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Thor", TankID: 10000039, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sThor, Loadout: loadout, Behavior: tanks.NewBehavior(10000039, cat),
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

func TestThorParityChargesCrystalCDRStealthAoEAndRejectedSlot0(t *testing.T) {
	ar, fc, thor, enemy := setupThorArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := thor.Behavior.(*tanks.ThorBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}
	cs1, ok := thor.Cooldowns.Get(1)
	if !ok || cs1 == nil || cs1.Charges == nil || cs1.Charges.Available != 2 {
		t.Fatalf("expected slot 1 charges=2 on spawn, got %+v", cs1)
	}

	now := fc.Now().UnixMilli()
	// Rejected slot 0 (start == dest) preserves stealth.
	thor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: thor.ID, DurationMS: 5000, HasDuration: true}, now)
	ar.HandleInput(thor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now)
	if !thor.HasBuff(358902, now) {
		t.Fatalf("expected rejected slot 0 cast to preserve stealth")
	}

	// Cast slot 10 (R): 8000ms * 0.8 = 6400ms crystal CDR, skips stealthed (non-area-targetable) enemy at 600ms.
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore, _ := enemy.HP.Float64()
	ar.HandleInput(thor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	if thor.CooldownEnd(10)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on R (6400), got %d", thor.CooldownEnd(10)-now)
	}
	for i := 0; i < 15; i++ {
		fc.Advance(50 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	hpAfter, _ := enemy.HP.Float64()
	if hpAfter != hpBefore {
		t.Fatalf("expected Thor R AoE to skip stealthed enemy (Group 1 bugfix), hpBefore=%.0f hpAfter=%.0f", hpBefore, hpAfter)
	}

	// Cast slot 2 (Space): IsReady() during 150ms windup.
	now2 := fc.Now().UnixMilli()
	ar.HandleInput(thor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now2)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during slot 2 windup")
	}
}

func stepThorArenaFor(ar *arena.Arena, fc *clock.FakeClock, totalMS, stepMS int64) []arena.Packet {
	var all []arena.Packet
	for elapsed := int64(0); elapsed < totalMS; elapsed += stepMS {
		fc.Advance(time.Duration(stepMS) * time.Millisecond)
		pkts := ar.Step(fc.Now().UnixMilli())
		all = append(all, pkts...)
	}
	return all
}

func TestThorParityPassiveChargesStunImmunityAndBasicIsolation(t *testing.T) {
	ar, fc, thor, enemy := setupThorArena(t, nil)
	now := fc.Now().UnixMilli()

	// Give enemy high HP so multiple skill hits won't kill it.
	enemy.MaxHP = pycompat.DecimalFromInt(10000)
	enemy.HP = pycompat.DecimalFromInt(10000)

	// 1. Basic attack (slot 0 via C510) deals energy damage only — no passive marks.
	ar.HandleInput(thor.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now)
	stepThorArenaFor(ar, fc, 300, 20)
	t1 := fc.Now().UnixMilli()
	if enemy.HP.Cmp(enemy.MaxHP) >= 0 {
		t.Fatalf("expected basic attack to damage enemy, hp=%s", enemy.HP)
	}
	if enemy.HasBuff(313131, t1) || enemy.HasBuff(313132, t1) || enemy.HasBuff(313121, t1) {
		t.Fatalf("expected basic attack not to apply Thor passive charge marks")
	}

	// 2. Shield absorbing 100% of E damage (HPLoss == 0) does not apply 3% true damage or marks.
	_ = enemy.AddShield(ar, "test_shield", pycompat.DecimalFromInt(50000), combatmath.ShieldAll, 5000, t1)
	hpBeforeShield := enemy.HP.Text('f')
	ar.HandleInput(thor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(enemy.ID), DX: 520, DY: 612,
	}), t1)
	stepThorArenaFor(ar, fc, 300, 20)
	t2 := fc.Now().UnixMilli()
	if enemy.HP.Text('f') != hpBeforeShield {
		t.Fatalf("expected full-shield absorption to prevent 3%% true damage: before=%s after=%s", hpBeforeShield, enemy.HP.Text('f'))
	}
	if enemy.HasBuff(313131, t2) {
		t.Fatalf("expected zero HPLoss not to apply charge mark 313131")
	}
	enemy.Shields = nil

	// 3. Wait 3000ms E interval and apply 3 skill hits -> 313131 -> 313132 -> 313133 (1.5s stun) + 313121 (3s immunity).
	stepThorArenaFor(ar, fc, 2800, 20)
	t3 := fc.Now().UnixMilli()
	ar.HandleInput(thor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(enemy.ID), DX: 520, DY: 612,
	}), t3)
	stepThorArenaFor(ar, fc, 200, 20)
	if !enemy.HasBuff(313131, fc.Now().UnixMilli()) {
		t.Fatalf("expected 1st skill hit to apply 313131")
	}

	// 2nd skill hit: R (slot 10) at +600ms -> transitions 313131 -> 313132.
	t4 := fc.Now().UnixMilli()
	ar.HandleInput(thor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), t4)
	stepThorArenaFor(ar, fc, 700, 20)
	t5 := fc.Now().UnixMilli()
	if enemy.HasBuff(313131, t5) || !enemy.HasBuff(313132, t5) {
		t.Fatalf("expected 2nd skill hit to replace 313131 with 313132")
	}

	// 3rd skill hit: Space (slot 2) -> triggers 313133 (1.5s stun) + 313121 (3s immunity), removes 313132.
	ar.HandleInput(thor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), t5)
	stepThorArenaFor(ar, fc, 400, 20)
	t6 := fc.Now().UnixMilli()
	if enemy.HasBuff(313132, t6) {
		t.Fatalf("expected 3rd skill hit to consume 313132")
	}
	if !enemy.HasBuff(313133, t6) || !enemy.HasBuff(313121, t6) {
		t.Fatalf("expected 3rd skill hit to apply stun 313133 and immunity 313121")
	}

	// 4. Subsequent field tick while 313121 is active must NOT add 313131.
	stepThorArenaFor(ar, fc, 900, 20)
	t7 := fc.Now().UnixMilli()
	if !enemy.HasBuff(313121, t7) {
		t.Fatalf("expected 313121 immunity to still be active at +900ms")
	}
	if enemy.HasBuff(313131, t7) {
		t.Fatalf("expected 313121 immunity to block new charge mark 313131")
	}
}

func TestThorParityChainBounceLimitUntargetableAndGuild3300(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "thor-chain",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1039, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sThor, _ := cat.TankStats(10000039, 5, 0)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	thor := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Thor", TankID: 10000039, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sThor, Behavior: tanks.NewBehavior(10000039, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(thor, now)

	// Spawn 6 enemies spaced 100px apart + 1 stealthed enemy closest to enemy #1.
	var enemies []*arena.TankActor
	for i := 0; i < 6; i++ {
		e := arena.NewTankActor(arena.TankActorConfig{
			ID: 2 + i, AcctID: uint32(1002 + i), Name: "E", TankID: 10000019, TankLevel: 5,
			Camp: 2, Position: geometry.IntPoint{X: 520 + i*100, Y: 612},
			Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
		})
		e.MaxHP = pycompat.DecimalFromInt(5000)
		e.HP = pycompat.DecimalFromInt(5000)
		ar.AddActor(e, now)
		enemies = append(enemies, e)
	}
	stealth := arena.NewTankActor(arena.TankActorConfig{
		ID: 9, AcctID: 1009, Name: "Stealth", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 540, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	stealth.MaxHP = pycompat.DecimalFromInt(5000)
	stealth.HP = pycompat.DecimalFromInt(5000)
	ar.AddActor(stealth, now)
	stealth.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: stealth.ID, DurationMS: 5000, HasDuration: true}, now)

	// Cast E at enemy #1 (ID=2): max 5 hits (IDs 2,3,4,5,6); skips stealthed ID=9 and stops before ID=7.
	ar.HandleInput(thor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: 2, DX: 520, DY: 612,
	}), now)
	stepThorArenaFor(ar, fc, 1400, 20)

	for i := 0; i < 5; i++ {
		if enemies[i].HP.Cmp(enemies[i].MaxHP) >= 0 {
			t.Fatalf("expected bounce hit #%d on actor %d, hp=%s", i+1, enemies[i].ID, enemies[i].HP)
		}
	}
	if stealth.HP.Cmp(stealth.MaxHP) != 0 {
		t.Fatalf("expected E chain to skip untargetable stealthed actor, hp=%s", stealth.HP)
	}
	if enemies[5].HP.Cmp(enemies[5].MaxHP) != 0 {
		t.Fatalf("expected E chain to cap at 5 hits (actor %d untouched), hp=%s", enemies[5].ID, enemies[5].HP)
	}

	// Verify monotonic decay: damage(i) > damage(i+1) across identical targets.
	for i := 0; i < 4; i++ {
		lossA, _ := enemies[i].MaxHP.Float64()
		hpA, _ := enemies[i].HP.Float64()
		lossB, _ := enemies[i+1].MaxHP.Float64()
		hpB, _ := enemies[i+1].HP.Float64()
		if (lossA - hpA) <= (lossB - hpB) {
			t.Fatalf("expected 25%% per-bounce decay: hit %d loss=%.3f <= hit %d loss=%.3f", i+1, lossA-hpA, i+2, lossB-hpB)
		}
	}

	// Verify ShiftAll + Guild 3300 ENextChargeReducer.
	beh := thor.Behavior.(arena.ENextChargeReducer)
	cs1, _ := thor.Cooldowns.Get(1)
	if cs1.Charges.Available != 1 {
		t.Fatalf("expected 1 charge remaining, got %d", cs1.Charges.Available)
	}
	prevChargeAt := cs1.NextCharge.AtMS
	ar.ShiftAll(2000)
	if cs1.NextCharge.AtMS != prevChargeAt+2000 {
		t.Fatalf("expected ShiftAll(2000) to shift NextCharge from %d to %d, got %d", prevChargeAt, prevChargeAt+2000, cs1.NextCharge.AtMS)
	}
	fc.Advance(2000 * time.Millisecond)
	tShifted := fc.Now().UnixMilli()
	if !beh.ReduceENextCharge(ar, thor, 10000, tShifted) {
		t.Fatalf("expected ReduceENextCharge to return true")
	}
	thor.Update(ar, tShifted)
	cs1After, _ := thor.Cooldowns.Get(1)
	if cs1After.Charges.Available != 2 {
		t.Fatalf("expected Guild 3300 ENextChargeReducer to refill E charge to 2, got %d", cs1After.Charges.Available)
	}
}

func TestThorParitySpaceInterruptDeathFieldPersistenceAndRespawn(t *testing.T) {
	ar, fc, thor, enemy := setupThorArena(t, nil)
	enemy.MaxHP = pycompat.DecimalFromInt(10000)
	enemy.HP = pycompat.DecimalFromInt(10000)
	now := fc.Now().UnixMilli()

	// 1. Cast Space (slot 2), then interrupt via stun 313412 during 150ms windup -> 10s CD + S1583.
	ar.HandleInput(thor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	fc.Advance(60 * time.Millisecond)
	tInt := fc.Now().UnixMilli()
	ar.Step(tInt)
	thor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 313412, SourceID: enemy.ID}, tInt)
	beh := thor.Behavior.(*tanks.ThorBehavior)
	if beh.IsReady() {
		t.Fatalf("expected stun to interrupt Thor Space ready windup")
	}
	if got := thor.CooldownEnd(2) - tInt; got != 10000 {
		t.Fatalf("expected interrupted Space CD = 10000ms, got %d", got)
	}
	// Step past original +150ms windup and 1000ms stun -> hammer must NOT fire.
	stepThorArenaFor(ar, fc, 1100, 20)
	if enemy.HP.Cmp(enemy.MaxHP) != 0 {
		t.Fatalf("expected interrupted Space hammer not to fire, enemy hp=%s", enemy.HP)
	}

	// 2. Reset Space CD, cast Space, let hammer hit & spawn field, then kill Thor; field must keep ticking.
	thor.SetCooldown(2, 313301, 0)
	tCast := fc.Now().UnixMilli()
	ar.HandleInput(thor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), tCast)
	// 150ms windup + 120ms flight -> hammer explodes on enemy and spawns field 313302.
	stepThorArenaFor(ar, fc, 320, 20)
	hpAfterHammer := enemy.HP.Text('f')
	if enemy.HP.Cmp(enemy.MaxHP) >= 0 {
		t.Fatalf("expected Space hammer to damage enemy")
	}

	// Kill Thor right after field spawns (while field ticks at +900/+1800/+2700/+3600ms are pending).
	_, _ = enemy.Damage(ar, thor, pycompat.DecimalFromInt(99999), arena.DamageOptions{School: combatmath.SchoolTrue}, fc.Now().UnixMilli())
	if thor.Alive {
		t.Fatalf("expected lethal damage to kill Thor")
	}

	// ShiftAll 500ms (pause/resume) and step through the field lifetime (4000ms).
	ar.ShiftAll(500)
	fc.Advance(500 * time.Millisecond)
	stepThorArenaFor(ar, fc, 4200, 20)
	if enemy.HP.Text('f') == hpAfterHammer {
		t.Fatalf("expected thunder field to keep ticking after Thor's death")
	}
	tEnd := fc.Now().UnixMilli()
	if !enemy.HasBuff(313312, tEnd) {
		t.Fatalf("expected thunder field slow 313312 to still be active after 3600ms field tick")
	}
	if !thor.Alive || !thor.HasBuff(313101, tEnd) {
		t.Fatalf("expected Thor to respawn and re-apply passive buff 313101")
	}
}

func TestThorParityKakashiBorrowedEIsolation(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "thor-borrowed",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1055, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sKakashi, _ := cat.TankStats(10000055, 5, 0)
	sThor, _ := cat.TankStats(10000039, 5, 0)
	kakashi := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Kakashi", TankID: 10000055, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sKakashi, Behavior: tanks.NewBehavior(10000055, cat),
	})
	enemy := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "ThorEnemy", TankID: 10000039, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sThor, Behavior: tanks.NewBehavior(10000039, cat),
	})
	enemy.MaxHP = pycompat.DecimalFromInt(10000)
	enemy.HP = pycompat.DecimalFromInt(10000)
	now := fc.Now().UnixMilli()
	ar.AddActor(kakashi, now)
	ar.AddActor(enemy, now)

	// Verify ThorBehavior implements BorrowableBehavior and DeadlineShifter.
	thorBeh := enemy.Behavior.(*tanks.ThorBehavior)
	var _ arena.BorrowableBehavior = thorBeh
	var _ arena.DeadlineShifter = thorBeh

	// Kakashi borrows Thor's E via C503 slot 1 -> target enemy.
	ar.HandleInput(kakashi.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(enemy.ID), DX: 520, DY: 612,
	}), now)
	stepThorArenaFor(ar, fc, 40, 20)

	// Cast borrowed Thor E via C503 slot 1.
	tCast := fc.Now().UnixMilli()
	ar.HandleInput(kakashi.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(enemy.ID), DX: 520, DY: 612,
	}), tCast)
	stepThorArenaFor(ar, fc, 300, 20)
	tAfter := fc.Now().UnixMilli()

	// Borrowed Thor E deals energy damage (1.93x) WITHOUT Thor's passive 3% true damage or 313131 charge mark.
	if enemy.HP.Cmp(enemy.MaxHP) >= 0 {
		t.Fatalf("expected borrowed Thor E to damage enemy, hp=%s", enemy.HP)
	}
	if enemy.HasBuff(313131, tAfter) {
		t.Fatalf("expected borrowed Thor E (energy_hit) NOT to apply passive mark 313131")
	}
	cs1, _ := kakashi.Cooldowns.Get(1)
	if cs1.Charges != nil {
		t.Fatalf("expected borrowed Thor E NOT to attach Charges onto Kakashi's host slot 1, got %+v", cs1.Charges)
	}

	// Verify Borrowed CooldownPacket returns 313201 skill ID for Kakashi inspection.
	pkt := thorBeh.CooldownPacket(ar, enemy, 1, tAfter)
	if pkt == nil || binary.LittleEndian.Uint32(pkt.Payload[0:4]) != 313201 {
		t.Fatalf("expected CooldownPacket slot 1 skill 313201, got %+v", pkt)
	}
}
