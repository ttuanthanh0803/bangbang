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

func setupOxArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "ox-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1103, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sOx, err := cat.TankStats(10000103, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000103): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Ox", TankID: 10000103, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sOx, Loadout: loadout, Behavior: tanks.NewBehavior(10000103, cat),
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

func TestOxParityChargesCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, ox, enemy := setupOxArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := ox.Behavior.(*tanks.OxBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()

	// Cast R (slot 10): triggers immediate cry (hits stealthed enemy) + 4800ms regen with 20% CDR
	ar.HandleInput(ox.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during R windup")
	}
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Ox cry AoE to hit stealthed enemy, HP stayed %s", hpBefore)
	}
	cs10, ok := ox.Cooldowns.Get(10)
	if !ok || cs10.Charges == nil || cs10.Charges.Available != 1 {
		t.Fatalf("expected slot 10 Charges.Available == 1, got %+v", cs10)
	}
	if cs10.NextCharge.AtMS-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on R charge regen (4800), got %d", cs10.NextCharge.AtMS-now)
	}
	if pkt := beh.CooldownPacket(ar, ox, 10, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 10")
	}
}

func TestOxParityShieldConversionAllFiveTicksAndPassiveArmor(t *testing.T) {
	ar, fc, ox, enemy := setupOxArena(t, nil)
	enemy.Position = geometry.IntPoint{X: 1100, Y: 612}
	now := fc.Now().UnixMilli()

	// Reduce Ox HP by 40% MaxHP so all 5 conversions (5 x 5% = 25% MaxHP) heal cleanly.
	startHP := pycompat.MustDecimal("0")
	_ = ar.DecCtx.Mul(startHP, ox.MaxHP, pycompat.MustDecimal("0.6"))
	ox.CommitHP(ar, startHP, enemy, false, now)

	basePhys := ox.CombatStat(ar, "iArmor", now)
	baseEg := ox.CombatStat(ar, "iEgArmor", now)

	// Cast E (slot 1) -> triggers cry (+1 stack of 378131: +10% energy armor, +0% physical armor)
	pkts := ar.HandleInput(ox.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 852, DY: 612,
	}), now)
	if len(pkts) == 0 {
		t.Fatalf("expected packets from E cast")
	}
	if gotPhys := ox.CombatStat(ar, "iArmor", now); gotPhys.Cmp(basePhys) != 0 {
		t.Fatalf("378131 must not change iArmor: got %s, want %s", gotPhys, basePhys)
	}
	if gotEg := ox.CombatStat(ar, "iEgArmor", now); gotEg.Cmp(baseEg) <= 0 {
		t.Fatalf("expected 378131 to raise iEgArmor above %s, got %s", baseEg, gotEg)
	}

	// Windup finishes at now+300: dash starts and installs shield 378202 (25% MaxHP).
	dashAt := now + 300
	dashPkts := ar.Step(dashAt)
	if !ox.HasBuff(378202, dashAt) || !ox.HasBuff(378203, dashAt) {
		t.Fatalf("expected 378202 and 378203 active at dash start")
	}
	// Verify MoveEvent for E dash has Direction=8, Kind=3 and no duplicate Direction=0 MoveEvent.
	dashMoves := 0
	for _, p := range dashPkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		sc, err := arena.DecodeSceneUpdate(p.Payload)
		if err != nil {
			t.Fatalf("DecodeSceneUpdate: %v", err)
		}
		for _, m := range sc.Moves {
			if m.Owner == uint32(ox.ID) && m.Kind == 3 {
				dashMoves++
				if m.Direction != 8 {
					t.Fatalf("expected E dash MoveEvent Direction=8, got %+v", m)
				}
			}
		}
	}
	if dashMoves != 2 {
		t.Fatalf("expected 2 MoveEvent(Kind=3, Direction=8) on E dash start (dash + SyncSpeed resume), got %d", dashMoves)
	}

	// Step through 5 conversion ticks at +800, +1600, +2400, +3200, +4000 after dashAt.
	for i := 1; i <= 5; i++ {
		ar.Step(dashAt + int64(800*i))
	}
	endAt := dashAt + 4000
	if ox.HasBuff(378202, endAt) || ox.HasBuff(378203, endAt) {
		t.Fatalf("expected 378202 and 378203 removed after 5th conversion at +4000ms")
	}
	wantHP := pycompat.MustDecimal("0")
	tickHeal := pycompat.MustDecimal("0")
	_ = ar.DecCtx.Mul(tickHeal, ox.MaxHP, pycompat.MustDecimal("0.05"))
	totalHeal := pycompat.MustDecimal("0")
	_ = ar.DecCtx.Mul(totalHeal, tickHeal, pycompat.DecimalFromInt(5))
	_ = ar.DecCtx.Add(wantHP, startHP, totalHeal)
	if ox.HP.Cmp(wantHP) != 0 {
		t.Fatalf("expected all 5 shield conversions (25%% MaxHP = %s) to heal Ox from %s to %s, got %s",
			totalHeal, startHP, wantHP, ox.HP)
	}
}

func TestOxParityChargeRegenPacketsRespawnPreservationAndShiftAll(t *testing.T) {
	ar, fc, ox, enemy := setupOxArena(t, nil)
	now := fc.Now().UnixMilli()

	// Spend 1 R charge at T -> rCount=1, nextCharge = T + 6000.
	ar.HandleInput(ox.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)

	// ShiftAll(+5000) during R windup and R recharge.
	ar.ShiftAll(5000)
	cs10, _ := ox.Cooldowns.Get(10)
	if cs10.NextCharge.AtMS != now+11000 {
		t.Fatalf("expected shifted NextCharge at %d, got %d", now+11000, cs10.NextCharge.AtMS)
	}

	// Finish R windup at shifted T+5300 -> enemy knocked back with Direction=8, Kind=1, stunned with 378402.
	rFireAt := now + 5300
	rPkts := ar.Step(rFireAt)
	if !enemy.HasBuff(378402, rFireAt) {
		t.Fatalf("expected enemy stunned by 378402 after R")
	}
	kbMoves := 0
	for _, p := range rPkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		sc, _ := arena.DecodeSceneUpdate(p.Payload)
		for _, m := range sc.Moves {
			if m.Owner == uint32(enemy.ID) && m.Kind == 1 {
				kbMoves++
				if m.Direction != 8 {
					t.Fatalf("expected R knockback MoveEvent Direction=8, got %+v", m)
				}
			}
		}
	}
	if kbMoves != 1 {
		t.Fatalf("expected exactly 1 knockback MoveEvent(Kind=1) for enemy, got %d", kbMoves)
	}

	// At rFireAt+500, 378402 expires and ox_after_cc applies 378411/378412/378413 for 2000ms.
	ar.Step(rFireAt + 500)
	for _, bID := range []int{378411, 378412, 378413} {
		if !enemy.HasBuff(bID, rFireAt+500) {
			t.Fatalf("expected post-stun debuff %d active at +500ms", bID)
		}
		if enemy.HasBuff(bID, rFireAt+2500) {
			t.Fatalf("expected post-stun debuff %d expired at +2500ms (2000ms duration)", bID)
		}
	}

	// Kill Ox before R recharges, then respawn -> R charges must NOT reset to 2!
	enemy.Damage(ar, ox, pycompat.DecimalFromInt(999999), arena.DamageOptions{
		School: combatmath.SchoolTrue, BypassShield: true,
	}, rFireAt+600)
	if ox.Alive {
		t.Fatalf("expected Ox dead after lethal true damage")
	}
	ox.Respawn(ar, rFireAt+1000)
	if !ox.Alive {
		t.Fatalf("expected Ox alive after Respawn")
	}
	csAfterRespawn, _ := ox.Cooldowns.Get(10)
	if csAfterRespawn.Charges.Available != 1 {
		t.Fatalf("expected R charges preserved (1) across respawn, got %d", csAfterRespawn.Charges.Available)
	}

	// Tick to shifted recharge completion (now + 11000): verify Update emits 1572 with Count=2, NextChargeMS=0.
	regenPkts := ar.Step(now + 11000)
	found1572 := false
	for _, p := range regenPkts {
		if p.MsgID != protocol.MsgSBattleCooldown {
			continue
		}
		cd, err := arena.DecodeCooldown(p.Payload)
		if err != nil {
			t.Fatalf("DecodeCooldown: %v", err)
		}
		if cd.OwnerID == uint32(ox.ID) && cd.Slot == 10 && cd.Count == 2 && cd.NextChargeMS == 0 {
			found1572 = true
		}
	}
	if !found1572 {
		t.Fatalf("expected S1572 packet on R charge regen in Update(), got packets=%d", len(regenPkts))
	}
}

func TestOxParitySpaceAfterCCSealedInterruptAndDamageCryThreshold(t *testing.T) {
	ar, fc, ox, enemy := setupOxArena(t, nil)
	now := fc.Now().UnixMilli()

	// Cast Space (slot 2) at T, then silence Ox during 1000ms windup -> Update interrupts with S1583 + S1572 (5000ms CD).
	ar.HandleInput(ox.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 620, DY: 612,
	}), now)
	ox.ApplyBuff(ar, arena.BuffSpec{
		TemplateID: 365503, SourceID: enemy.ID, EffectType: 66, DurationMS: 500, HasDuration: true,
	}, now+100)
	intPkts := ar.Step(now + 100)
	saw1583, saw1572 := false, false
	for _, p := range intPkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			ev, _ := arena.DecodeInterrupt(p.Payload)
			if ev.OwnerID == uint32(ox.ID) && ev.SkillID == 378301 {
				saw1583 = true
			}
		}
		if p.MsgID == protocol.MsgSBattleCooldown {
			cd, _ := arena.DecodeCooldown(p.Payload)
			if cd.OwnerID == uint32(ox.ID) && cd.Slot == 2 && cd.EndMS == uint64(now+100+5000) {
				saw1572 = true
			}
		}
	}
	if !saw1583 || !saw1572 {
		t.Fatalf("expected S1583 (%v) and S1572 5s CD (%v) on sealed Space windup interrupt", saw1583, saw1572)
	}

	// Cast Space again after cooldown, let it complete at +1000ms -> 378304 (1500ms) -> 378302 & 378303 (2500ms).
	cast2At := now + 5200
	ar.HandleInput(ox.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 620, DY: 612,
	}), cast2At)
	ar.Step(cast2At + 1000)
	if !enemy.HasBuff(378304, cast2At+1000) {
		t.Fatalf("expected enemy knocked up (378304) by Space")
	}
	ar.Step(cast2At + 2500)
	if !enemy.HasBuff(378302, cast2At+2500) || !enemy.HasBuff(378303, cast2At+2500) {
		t.Fatalf("expected 378302 and 378303 applied for 2500ms after 378304 expires")
	}
	if enemy.HasBuff(378302, cast2At+5000) || enemy.HasBuff(378303, cast2At+5000) {
		t.Fatalf("expected 378302 and 378303 expired after 2500ms")
	}

	// Verify 10% MaxHP threshold excludes shield-absorbed damage and triggers cry on HP loss.
	shieldAmt := pycompat.MustDecimal("500")
	ox.AddShield(ar, "999999", shieldAmt, combatmath.ShieldAll, 5000, cast2At+5100)
	enemyHPBefore := enemy.HP.String()
	// Hit purely absorbed by shield -> no cry.
	enemy.Damage(ar, ox, pycompat.MustDecimal("400"), arena.DamageOptions{School: combatmath.SchoolTrue}, cast2At+5100)
	if enemy.HP.String() != enemyHPBefore {
		t.Fatalf("shield-absorbed damage must not count toward Ox 10%% MaxHP cry threshold")
	}
	// Hit dealing >= 10% MaxHP loss -> triggers cry damage on enemy.
	lossAmt := pycompat.MustDecimal("0")
	_ = ar.DecCtx.Mul(lossAmt, ox.MaxHP, pycompat.MustDecimal("0.11"))
	enemy.Damage(ar, ox, lossAmt, arena.DamageOptions{School: combatmath.SchoolTrue, BypassShield: true}, cast2At+5200)
	if enemy.HP.String() == enemyHPBefore {
		t.Fatalf("expected >=10%% MaxHP loss to trigger passive cry on nearby enemy")
	}
}

func TestOxParityEDashCarrySlowDecayBasicAndDeadlineValidation(t *testing.T) {
	ar, fc, ox, enemy := setupOxArena(t, nil)
	now := fc.Now().UnixMilli()

	// Validate no unregistered time fields on OxBehavior.
	if err := arena.ValidateNoUnregisteredTimeFields(ox.Behavior); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields(ox.Behavior): %v", err)
	}

	// Slot 0 basic attack via C510 emits FireEvent for 378100.
	basicPkts := ar.HandleInput(ox.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now)
	fired := false
	for _, p := range basicPkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		sc, _ := arena.DecodeSceneUpdate(p.Payload)
		for _, f := range sc.Fires {
			if f.Owner == uint32(ox.ID) && f.SkillTemplate == 378100 {
				fired = true
			}
		}
	}
	if !fired {
		t.Fatalf("expected C510 basic attack to fire 378100")
	}

	// Cast E (slot 1) carrying enemy at (520, 612) toward (852, 612).
	castAt := now + 100
	ar.HandleInput(ox.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 852, DY: 612,
	}), castAt)
	dashStart := castAt + 300
	ar.Step(dashStart)

	// Step to dashStart+220 so Ox contacts and carries enemy, record initial -75% slow speed s0, then ShiftAll(+2000) mid-dash.
	carryPkts := ar.Step(dashStart + 220)
	if !enemy.HasBuff(378213, dashStart+220) {
		t.Fatalf("expected carried enemy debuffed with 378213")
	}
	s0 := enemy.Speed(ar, dashStart+220)
	carryMoves := 0
	for _, p := range carryPkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		sc, _ := arena.DecodeSceneUpdate(p.Payload)
		for _, m := range sc.Moves {
			if m.Owner == uint32(enemy.ID) && m.Kind == 1 {
				carryMoves++
				if m.Direction != 8 {
					t.Fatalf("expected E carry MoveEvent Direction=8, got %+v", m)
				}
			}
		}
	}
	if carryMoves != 1 {
		t.Fatalf("expected exactly 1 carry MoveEvent(Kind=1) for enemy, got %d", carryMoves)
	}

	ar.ShiftAll(2000)
	// Finish dash after shifted duration (408/360*1000 = 1133ms -> dashStart+2000+1200).
	endPkts := ar.Step(dashStart + 3200)
	if enemy.Motion != nil || ox.Motion != nil {
		t.Fatalf("expected both Ox and carried enemy motion cleared after dash end")
	}
	released := false
	for _, p := range endPkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		sc, _ := arena.DecodeSceneUpdate(p.Payload)
		for _, m := range sc.Moves {
			if m.Owner == uint32(enemy.ID) && m.Kind == 5 && m.Direction == 8 {
				released = true
			}
		}
	}
	if !released {
		t.Fatalf("expected MoveEvent(Kind=5, Direction=8) releasing carried enemy at dash end")
	}

	// Verify 378213 decaying slow: -75% initially (s0), -65% after 1000ms (s1 at shifted dashStart+3200), restored after +4000ms expiry.
	s1 := enemy.Speed(ar, dashStart+3200)
	ar.Step(dashStart + 6200)
	baseSpd := enemy.Speed(ar, dashStart+6200)
	if s0 >= baseSpd {
		t.Fatalf("expected 378213 slow active immediately after carry (s0=%v < base=%v)", s0, baseSpd)
	}
	if s1 <= s0 {
		t.Fatalf("expected 378213 slow to decay after 1000ms (s1=%v > s0=%v)", s1, s0)
	}
}
