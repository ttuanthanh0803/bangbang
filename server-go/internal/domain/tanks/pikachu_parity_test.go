package tanks_test

import (
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupPikachuArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "pikachu-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1047, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sPika, err := cat.TankStats(10000047, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000047): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Pikachu", TankID: 10000047, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sPika, Loadout: loadout, Behavior: tanks.NewBehavior(10000047, cat),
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

func TestPikachuParityChargesCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, pika, enemy := setupPikachuArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := pika.Behavior.(*tanks.PikachuBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Cast R (slot 10): consumes 1 charge, 6000ms regen with 20% crystal CDR -> 4800ms, IsReady() during windup
	ar.HandleInput(pika.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during R windup")
	}
	cs10, ok := pika.Cooldowns.Get(10)
	if !ok || cs10.Charges == nil || cs10.Charges.Available != 1 {
		t.Fatalf("expected slot 10 Charges.Available == 1, got %+v", cs10)
	}
	if cs10.NextCharge.AtMS-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on R charge regen (4800), got %d", cs10.NextCharge.AtMS-now)
	}

	mulanAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()
	// Cast Space (slot 2): 25000ms with 20% CDR -> 20000ms, hits stealthed enemy
	ar.HandleInput(pika.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if pika.CooldownEnd(2)-now != 20000 {
		t.Fatalf("expected 20%% crystal CDR on Space cooldown (20000), got %d", pika.CooldownEnd(2)-now)
	}
	mulanAdvanceTo(ar, fc, now+600)
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Pikachu Space discharge to hit stealthed enemy, HP stayed %s", hpBefore)
	}
}

type pikachuWaterAndAbsorbStub struct {
	arena.BaseBehavior
	rects  []geometry.Rect
	absorb bool
}

func (b *pikachuWaterAndAbsorbStub) WaterWallRects(_ int64) []geometry.Rect {
	return b.rects
}

func (b *pikachuWaterAndAbsorbStub) AbsorbProjectile(_ *arena.Arena, _ *arena.TankActor, _ *arena.FlightProjectile, _, _ geometry.Point, _, _ int64) bool {
	return b.absorb
}

func pikachuAdvance(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var all []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		fc.Advance(20 * time.Millisecond)
		now := fc.Now().UnixMilli()
		if now > targetMS {
			fc.Advance(time.Duration(targetMS-now) * time.Millisecond)
			now = targetMS
		}
		all = append(all, ar.Step(now)...)
	}
	return all
}

func TestPikachuParityBasicMarks5StackStunDamageAndReveal(t *testing.T) {
	ar, fc, pika, enemy := setupPikachuArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.Position = geometry.IntPoint{X: 540, Y: 612}
	enemy.MaxHP = pycompat.DecimalFromInt(10000)
	enemy.HP = pycompat.DecimalFromInt(10000)
	enemy.Stats["iEgArmor"] = "0"

	fireBasic := func(ts int64) {
		ar.HandleInput(pika.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID,
			SX:      int16(pika.Position.X),
			SY:      int16(pika.Position.Y),
			DX:      int16(enemy.Position.X),
			DY:      int16(enemy.Position.Y),
		}), ts)
	}

	// Hit 1: applies 321121 + 321102 (true sight prevents stealth 358902 from making enemy untargetable).
	fireBasic(now)
	pikachuAdvance(ar, fc, now+400)
	t1 := fc.Now().UnixMilli()
	if !enemy.HasBuff(321121, t1) || !enemy.HasBuff(321102, t1) {
		t.Fatalf("expected 1-stack mark 321121 and reveal 321102 after 1st basic hit")
	}
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: enemy.ID, DurationMS: 6000, HasDuration: true}, t1)
	if enemy.IsUntargetable(ar, t1) {
		t.Fatalf("expected 321102 true sight to prevent enemy stealth 358902 from making it untargetable")
	}

	// Hits 2..4 -> stages 321122, 321123, 321124
	for step, expected := range []int{321122, 321123, 321124} {
		ts := fc.Now().UnixMilli() + pika.FireIntervalMS(ar, fc.Now().UnixMilli())
		pikachuAdvance(ar, fc, ts)
		fireBasic(ts)
		pikachuAdvance(ar, fc, ts+400)
		cur := fc.Now().UnixMilli()
		if !enemy.HasBuff(expected, cur) {
			t.Fatalf("expected mark %d after hit %d", expected, step+2)
		}
	}

	// 5th hit: triggers 321111 stun (750ms), 10% MaxHP energy dmg (1000 raw), 321113 (+25% dmg taken), 321114 (-50% heal/shield), 321115
	hpBefore5 := enemy.HP.String()
	ts5 := fc.Now().UnixMilli() + pika.FireIntervalMS(ar, fc.Now().UnixMilli())
	pikachuAdvance(ar, fc, ts5)
	fireBasic(ts5)
	pikachuAdvance(ar, fc, ts5+400)
	cur5 := fc.Now().UnixMilli()
	if enemy.HasBuff(321124, cur5) {
		t.Fatalf("expected 321124 to be cleared on 5th mark")
	}
	for _, b := range []int{321111, 321113, 321114, 321115, 321102} {
		if !enemy.HasBuff(b, cur5) {
			t.Fatalf("expected 5-stack buff %d active at %d", b, cur5)
		}
	}
	if !enemy.Blocked(ar, "attack", cur5) {
		t.Fatalf("expected enemy to be stunned by 321111")
	}
	if enemy.HP.String() == hpBefore5 {
		t.Fatalf("expected 5-stack detonation damage")
	}

	// Verify 321114 halves both healing and shields.
	hpPreHeal := new(apd.Decimal)
	*hpPreHeal = *enemy.HP
	res, err := enemy.RestoreHP(ar, pycompat.DecimalFromInt(200), enemy, cur5)
	if err != nil {
		t.Fatalf("RestoreHP error: %v", err)
	}
	if res.EffectiveHeal.Cmp(pycompat.DecimalFromInt(100)) != 0 {
		t.Fatalf("expected 321114 to halve 200 heal to 100, got %s", res.EffectiveHeal.String())
	}
	if !enemy.AddBuffShield(ar, 999999, pycompat.DecimalFromInt(200), enemy, 2000, true, cur5) {
		t.Fatalf("expected AddBuffShield to succeed")
	}
	if len(enemy.Shields) == 0 || enemy.Shields[len(enemy.Shields)-1].Remaining.Cmp(pycompat.DecimalFromInt(100)) != 0 {
		t.Fatalf("expected 321114 to halve 200 shield to 100, got %+v", enemy.Shields)
	}
}

func TestPikachuParityEDashContactAuraAndInterrupt(t *testing.T) {
	ar, fc, pika, enemy := setupPikachuArena(t, nil)
	now := fc.Now().UnixMilli()
	beh := pika.Behavior.(*tanks.PikachuBehavior)

	// Place enemy along dash ray within 73px contact radius.
	enemy.Position = geometry.IntPoint{X: 620, Y: 612}
	enemy.MaxHP = pycompat.DecimalFromInt(5000)
	enemy.HP = pycompat.DecimalFromInt(5000)
	enemy.Stats["iEgArmor"] = "0"

	// Cast E (slot 1): 150ms windup blocks move & cast.
	pkts := ar.HandleInput(pika.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 800, DY: 612,
	}), now)
	if !beh.IsReady() || !pika.Blocked(ar, "move", now) || !pika.Blocked(ar, "attack", now) {
		t.Fatalf("expected Pikachu blocked during 150ms E windup")
	}
	// Move packet during windup must be ignored.
	posBeforeMove := pika.Position
	ar.HandleInput(pika.ID, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
		X: uint16(pika.Position.X), Y: uint16(pika.Position.Y), Direction: 3, SceneID: ar.SceneID,
	}), now+20)
	if pika.Motion != nil || pika.Position != posBeforeMove {
		t.Fatalf("expected C501 move rejected during E windup")
	}

	// Verify Ready=1 scene event emitted on cast.
	foundReady := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			sc, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, sk := range sc.Skills {
					if sk.SkillID == 321201 && sk.Ready == 1 {
						foundReady = true
					}
				}
			}
		}
	}
	if !foundReady {
		t.Fatalf("expected Ready=1 SkillEvent(321201) on E cast")
	}

	// Advance past 150ms windup: exactly 1 MoveEvent (Direction=8, Kind=3, Speed=720) at X=804, Y=612.
	dashPkts := pikachuAdvance(ar, fc, now+160)
	moveCount := 0
	var moveEv arena.MoveEvent
	for _, pkt := range dashPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			sc, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, m := range sc.Moves {
					if int(m.Owner) == pika.ID && m.Kind == 3 {
						moveCount++
						moveEv = m
					}
				}
			}
		}
	}
	if moveCount != 1 {
		t.Fatalf("expected exactly 1 dash MoveEvent(Kind=3), got %d", moveCount)
	}
	if moveEv.Direction != 8 || moveEv.Speed != 720 || moveEv.X != 804 || moveEv.Y != 612 {
		t.Fatalf("unexpected E dash MoveEvent: %+v", moveEv)
	}

	// Check buffs 321202..321205, 321221 active and speed decay (+100% at +150ms -> +50% at +2650ms).
	tDash := now + 150
	for _, b := range []int{321202, 321203, 321204, 321205, 321221} {
		if !pika.HasBuff(b, tDash+10) {
			t.Fatalf("expected E buff %d active after dash start", b)
		}
	}
	spdInitial := pika.Speed(ar, tDash+10)
	pikachuAdvance(ar, fc, tDash+400)
	if !enemy.HasBuff(321122, tDash+400) || !enemy.HasBuff(321213, tDash+400) {
		t.Fatalf("expected 2-stack mark 321122 and damage reduction debuff 321213 on enemy right after contact")
	}
	pikachuAdvance(ar, fc, tDash+2520)
	spdLater := pika.Speed(ar, tDash+2520)
	if spdLater >= spdInitial {
		t.Fatalf("expected speed boost to decay over 2.5s: initial=%.1f later=%.1f", spdInitial, spdLater)
	}

	// Complete the rest of the 4s contact aura and verify enemy was hit once.
	pikachuAdvance(ar, fc, tDash+4020)
	// Expected damage: 1.85 * iEgAtk (since armor=0)
	egAtk := pika.CombatStat(ar, "iEgAtk", tDash)
	expectedDmg := new(apd.Decimal)
	_ = ar.DecCtx.Mul(expectedDmg, egAtk, pycompat.MustDecimal("1.85"))
	expectedHP := new(apd.Decimal)
	_ = ar.DecCtx.Sub(expectedHP, pycompat.DecimalFromInt(5000), expectedDmg)
	if enemy.HP.Cmp(expectedHP) != 0 {
		t.Fatalf("expected enemy HP %s after single E contact, got %s", expectedHP.String(), enemy.HP.String())
	}

	// Test E windup interrupt by stun -> emits S1583, clears IsReady(), does not dash.
	pikachuAdvance(ar, fc, now+9000)
	tCast2 := fc.Now().UnixMilli()
	ar.HandleInput(pika.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 500, DY: 612,
	}), tCast2)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true before interrupt")
	}
	posBeforeIntr := pika.Position
	pika.ApplyBuff(ar, arena.BuffSpec{TemplateID: 321111, SourceID: enemy.ID, DurationMS: 500, HasDuration: true}, tCast2+40)
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false after stun interrupt")
	}
	intrPkts := pikachuAdvance(ar, fc, tCast2+250)
	sawIntr := false
	for _, pkt := range intrPkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(pkt.Payload)
			if err == nil && int(ev.OwnerID) == pika.ID && ev.SkillID == 321201 {
				sawIntr = true
			}
		}
	}
	if !sawIntr || pika.Position != posBeforeIntr {
		t.Fatalf("expected S1583(321201) interrupt and no dash after stun; sawIntr=%v pos=%v vs %v", sawIntr, pika.Position, posBeforeIntr)
	}
}

func TestPikachuParitySpaceDischargeMitigationAndDeathCleanup(t *testing.T) {
	ar, fc, pika, enemy := setupPikachuArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.Position = geometry.IntPoint{X: 540, Y: 612}
	enemy.MaxHP = pycompat.DecimalFromInt(50000)
	enemy.HP = pycompat.DecimalFromInt(50000)
	enemy.Stats["iEgArmor"] = "0"

	// Lower Pikachu HP so 30% lifesteal is observable.
	pika.HP = pycompat.DecimalFromInt(500)

	ar.HandleInput(pika.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now)

	// Buffs 321301..321304 must persist for 5000ms (overriding XML 3000ms).
	for _, b := range []int{321301, 321302, 321303, 321304} {
		if !pika.HasBuff(b, now+4500) {
			t.Fatalf("expected Space buff %d active at +4500ms", b)
		}
	}
	// Verify 321304 halves incoming CC duration (e.g., 1000ms -> 500ms).
	inst, ok := pika.ApplyBuff(ar, arena.BuffSpec{
		TemplateID: 321111, SourceID: enemy.ID, DurationMS: 1000, HasDuration: true,
	}, now+100)
	if !ok || inst == nil || inst.End.AtMS-(now+100) != 500 {
		t.Fatalf("expected 321304 to halve 1000ms stun to 500ms, got %+v", inst)
	}
	// Verify 321302 halves incoming damage (physical/energy; true damage bypasses reductions).
	pika.Stats["iArmor"] = "0"
	hpPreHit := new(apd.Decimal)
	*hpPreHit = *pika.HP
	_, _ = enemy.Damage(ar, pika, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School: combatmath.SchoolPhysical,
	}, now+200)
	dmgTaken := new(apd.Decimal)
	_ = ar.DecCtx.Sub(dmgTaken, hpPreHit, pika.HP)
	if dmgTaken.Cmp(pycompat.DecimalFromInt(50)) != 0 {
		t.Fatalf("expected 321302 to halve 100 true dmg to 50, got %s", dmgTaken.String())
	}

	// Advance past stun and through first Space tick (+500ms) -> verify lifesteal heals Pikachu.
	pikachuAdvance(ar, fc, now+620)
	if pika.HP.Cmp(pycompat.DecimalFromInt(450)) <= 0 {
		t.Fatalf("expected Space 30%% lifesteal to heal Pikachu above 450, got %s", pika.HP.String())
	}

	// Kill Pikachu mid-Space and verify discharge is cleared and does not damage after death/respawn.
	_, _ = enemy.Damage(ar, pika, pycompat.DecimalFromInt(999999), arena.DamageOptions{
		School: combatmath.SchoolTrue,
	}, fc.Now().UnixMilli())
	if pika.Alive {
		t.Fatalf("expected Pikachu to be dead")
	}
	pika.Respawn(ar, fc.Now().UnixMilli()+200)
	enemyHPAtRespawn := enemy.HP.String()
	pikachuAdvance(ar, fc, now+2000)
	if enemy.HP.String() != enemyHPAtRespawn {
		t.Fatalf("expected old Space discharge to stop on death, enemy HP changed from %s to %s", enemyHPAtRespawn, enemy.HP.String())
	}
}

func TestPikachuParityRPierceUpdateCooldownWaterAbsorbAndShiftAll(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap: %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "pikachu-r-parity", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
		RNG: pycompat.NewPythonRandom(1047, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sPika, _ := cat.TankStats(10000047, 5, 0)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	pika := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Pikachu", TankID: 10000047, TankLevel: 5, Camp: 1, Human: true,
		Position: geometry.IntPoint{X: 400, Y: 612}, Stats: sPika, Behavior: tanks.NewBehavior(10000047, cat),
	})
	e1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "E1", TankID: 10000019, TankLevel: 5, Camp: 2, Human: true,
		Position: geometry.IntPoint{X: 520, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	e2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "E2", TankID: 10000019, TankLevel: 5, Camp: 2, Human: true,
		Position: geometry.IntPoint{X: 700, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(pika, now)
	ar.AddActor(e1, now)
	ar.AddActor(e2, now)

	// 1. Cast R -> pierces both e1 & e2, reduces nextCharge by 2000ms (6000 -> 4000), slows both, marks both.
	ar.HandleInput(pika.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 800, DY: 612,
	}), now)
	pikachuAdvance(ar, fc, now+600)
	if !e1.HasBuff(321402, now+600) || !e2.HasBuff(321402, now+600) {
		t.Fatalf("expected R to pierce and slow both e1 and e2")
	}
	if !e1.HasBuff(321121, now+600) || !e2.HasBuff(321121, now+600) {
		t.Fatalf("expected R to apply 1 mark to both e1 and e2")
	}
	cs10, _ := pika.Cooldowns.Get(10)
	if cs10.Charges.Available != 1 || cs10.NextCharge.AtMS != now+4000 {
		t.Fatalf("expected R charge reduced by 2000ms to %d, got avail=%d next=%d", now+4000, cs10.Charges.Available, cs10.NextCharge.AtMS)
	}

	// 2. ShiftAll(+5000ms) before recharge completes -> charge must NOT trigger early, then triggers at +4000ms after shift and emits S1572!
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	shiftPkts := pikachuAdvance(ar, fc, now+5000+3900)
	if cs10.Charges.Available != 1 {
		t.Fatalf("expected ShiftAll to preserve remaining R recharge time, got avail=%d", cs10.Charges.Available)
	}
	_ = shiftPkts
	refillPkts := pikachuAdvance(ar, fc, now+5000+4020)
	if cs10.Charges.Available != 2 || cs10.NextCharge.Active {
		t.Fatalf("expected R to refill to 2 charges at shifted deadline, got avail=%d active=%v", cs10.Charges.Available, cs10.NextCharge.Active)
	}
	sawRefillCD := false
	for _, pkt := range refillPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			ev, err := arena.DecodeCooldown(pkt.Payload)
			if err == nil && ev.Slot == 10 && ev.Count == 2 && ev.NextChargeMS == 0 {
				sawRefillCD = true
			}
		}
	}
	if !sawRefillCD {
		t.Fatalf("expected S1572 cooldown packet when R passively recharged in Arena.Step Update")
	}

	// 3. Water wall blocks 321401: e1 (x=520) before wall [580..600] is hit, e2 (x=660) behind wall is NOT hit, ExpiredBullets emitted.
	e1HPBefore := e1.HP.String()
	e2HPBefore := e2.HP.String()
	waterWall := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Wall", TankID: 10000019, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 1100, Y: 200}, Stats: sEnemy,
		Behavior: &pikachuWaterAndAbsorbStub{rects: []geometry.Rect{{Left: 580, Top: 500, Right: 600, Bottom: 720}}},
	})
	ar.AddActor(waterWall, fc.Now().UnixMilli())
	tWaterCast := fc.Now().UnixMilli()
	ar.HandleInput(pika.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 800, DY: 612,
	}), tWaterCast)
	waterPkts := pikachuAdvance(ar, fc, tWaterCast+900)
	if e1.HP.String() == e1HPBefore {
		t.Fatalf("expected e1 before water wall to take R damage")
	}
	if e2.HP.String() != e2HPBefore {
		t.Fatalf("expected e2 behind water wall NOT to take R damage, HP changed %s -> %s", e2HPBefore, e2.HP.String())
	}
	sawExpired := false
	for _, pkt := range waterPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			sc, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil && len(sc.ExpiredBullets) > 0 {
				sawExpired = true
			}
		}
	}
	if !sawExpired {
		t.Fatalf("expected ExpiredBullets when 321401 hit water wall")
	}

	// 4. ProjectileAbsorber (96px off-line, outside 84px contact) absorbs 321401 even when contacts slice is empty.
	waterWall.Behavior.(*pikachuWaterAndAbsorbStub).rects = nil
	waterWall.Behavior.(*pikachuWaterAndAbsorbStub).absorb = true
	e1.Alive = false
	e2.Alive = false
	tAbsCast := fc.Now().UnixMilli() + 1200
	pikachuAdvance(ar, fc, tAbsCast)
	ar.HandleInput(pika.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 800, DY: 612,
	}), tAbsCast)
	absPkts := pikachuAdvance(ar, fc, tAbsCast+500)
	sawAbsExpired := false
	for _, pkt := range absPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			sc, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil && len(sc.ExpiredBullets) > 0 {
				sawAbsExpired = true
			}
		}
	}
	if !sawAbsExpired {
		t.Fatalf("expected ExpiredBullets when ProjectileAbsorber absorbed 321401 with empty contacts")
	}
}
