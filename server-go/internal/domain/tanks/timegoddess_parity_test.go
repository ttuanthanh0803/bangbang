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

func setupTimeGoddessArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "timegoddess-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1113, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sTG, err := cat.TankStats(10000113, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000113): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "TimeGoddess", TankID: 10000113, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sTG, Loadout: loadout, Behavior: tanks.NewBehavior(10000113, cat),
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

func TestTimeGoddessParityCrystalCDRAndRejectedSlot0(t *testing.T) {
	ar, fc, tg, _ := setupTimeGoddessArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := tg.Behavior.(*tanks.TimeGoddessBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Rejected slot 0 (start == dest) must preserve stealth 358902.
	tg.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: tg.ID, DurationMS: 5000, HasDuration: true}, now)
	ar.HandleInput(tg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now)
	if !tg.HasBuff(358902, now) {
		t.Fatalf("expected rejected slot 0 cast to preserve stealth")
	}

	// Cast slot 1 (E): 8000ms * 0.8 = 6400ms crystal CDR.
	ar.HandleInput(tg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if tg.CooldownEnd(1)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on E (6400), got %d", tg.CooldownEnd(1)-now)
	}
	if pkt := beh.CooldownPacket(ar, tg, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}

func TestTimeGoddessParityEnergyReloadCombatWindowAndExplosionHeal(t *testing.T) {
	ar, fc, tg, enemy := setupTimeGoddessArena(t, nil)
	now := fc.Now().UnixMilli()
	if tg.MaxMP != 100 || tg.MP != 100 {
		t.Fatalf("expected MaxMP=100, MP=100 on spawn, got %d/%d", tg.MP, tg.MaxMP)
	}

	// Add an injured ally near the enemy so 389100 explosion heals them and S1605 CreditID == ally.ID.
	cat := loadCatalogForTanks(t)
	sAlly, _ := cat.TankStats(10000019, 5, 0)
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 900, Y: 612},
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(ally, now)
	enemy.Position = geometry.IntPoint{X: 940, Y: 612}
	enemy.PKSafeUntil.Clear()
	// Give enemy 389305 (-25% skill damage) and test distance >= 720? Wait: 940-444=496.
	// Place enemy at x=1164 (dist 720 from 444) and ally at x=1064 (within 144px of 1164).
	enemy.Position = geometry.IntPoint{X: 1164, Y: 612}
	ally.Position = geometry.IntPoint{X: 1064, Y: 612}
	ally.CommitHP(ar, pycompat.MustDecimal("1500"), nil, false, now)
	_ = ar.FlushPackets()

	// Fire 1 basic shot (389100) via C510 at t=now -> MP 100->80, combatUntil = now+4000.
	pkts := ar.HandleInput(tg.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 1164, DY: 612,
	}), now)
	if tg.MP != 80 {
		t.Fatalf("expected MP=80 after 1st basic, got %d", tg.MP)
	}
	if len(pkts) == 0 {
		t.Fatalf("expected cast packets")
	}

	// Bullet takes ~500ms to reach x=1164 (distance 720 -> ignores reductions, OnDamageDealt pushes combatUntil to hitMS+4000!).
	var hitPkts []arena.Packet
	for step := int64(20); step <= 600; step += 20 {
		hitPkts = append(hitPkts, ar.Step(now+step)...)
	}
	// Verify ally was healed and S1605 CreditID is ally.ID (matching Python ally.restore_hp -> commit_hp).
	if ally.HP.Cmp(pycompat.MustDecimal("1500")) <= 0 {
		t.Fatalf("expected 389100 explosion to heal ally, got HP=%s", ally.HP.String())
	}
	foundAllyCredit := false
	for _, pkt := range hitPkts {
		if pkt.MsgID == protocol.MsgSBattleCombatText {
			ev, err := arena.DecodeCombatText(pkt.Payload)
			if err == nil && ev.TargetID == uint32(ally.ID) && ev.DeltaHP > 0 {
				if ev.CreditID != uint32(ally.ID) {
					t.Fatalf("expected S1605 heal CreditID=%d (ally), got %d", ally.ID, ev.CreditID)
				}
				foundAllyCredit = true
			}
		}
	}
	if !foundAllyCredit {
		t.Fatalf("expected S1605 combat text for ally heal")
	}

	// Verify OnDamageDealt pushed combatUntil past now+4000: at now+4000, MP must still be 80!
	for step := int64(620); step <= 4000; step += 20 {
		ar.Step(now + step)
	}
	if tg.MP != 80 {
		t.Fatalf("expected OnDamageDealt at ~+500ms to keep combatUntil past +4000ms (got MP=%d)", tg.MP)
	}
	// By now+4500 (500ms after +4000, i.e., >= hitMS+4000), stepEnergy ticks and restores +10 MP -> 90.
	ar.Step(now + 4500)
	if tg.MP != 90 {
		t.Fatalf("expected out-of-combat regen to restore +10 MP at +4500ms (got %d)", tg.MP)
	}

	// Drain remaining 90 MP? Start from MP=90 -> drain to 20 -> 0 triggers 389121 reload in 1000ms.
	// Reset MP to 20 by shooting 4 times (Wait: fireInterval = 1000ms, let's advance 1000ms per shot).
	cur := now + 5000
	for tg.MP > 20 {
		ar.HandleInput(tg.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
		}), cur)
		cur += 1000
	}
	if tg.MP != 20 {
		t.Fatalf("expected MP=20 before final shot, got %d", tg.MP)
	}
	ar.HandleInput(tg.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), cur)
	if tg.MP != 0 || !tg.HasBuff(389121, cur) {
		t.Fatalf("expected MP=0 and reload buff 389121, got MP=%d hasBuff=%v", tg.MP, tg.HasBuff(389121, cur))
	}
	// Slot 0 must be sealed by 389121, while slot 1 remains usable.
	if !tg.SkillSealed(ar, 0, cur+100) || tg.SkillSealed(ar, 1, cur+100) {
		t.Fatalf("expected 389121 to seal only slot 0")
	}
	// Pause 5000ms via ShiftAll before reload completes!
	ar.ShiftAll(5000)
	cur += 5000
	ar.Step(cur + 999)
	if tg.MP != 0 || !tg.HasBuff(389121, cur+999) {
		t.Fatalf("expected ShiftAll to preserve reload deadline at +999ms")
	}
	ar.Step(cur + 1000)
	if tg.MP != 100 || tg.HasBuff(389121, cur+1000) {
		t.Fatalf("expected reload to restore MP=100 and remove 389121 at +1000ms, got MP=%d", tg.MP)
	}
}

func TestTimeGoddessParitySleepRewindAndTimeGuardianLifecycle(t *testing.T) {
	ar, fc, tg, enemy := setupTimeGoddessArena(t, nil)
	cat := loadCatalogForTanks(t)
	now := fc.Now().UnixMilli()

	// Add 2 allies: TimeGoddess-compatible resource tank (Ichigo 10000064) and excluded Falcon (10000104).
	sIchigo, _ := cat.TankStats(10000064, 5, 0)
	ichigo := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ichigo", TankID: 10000064, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 480, Y: 612},
		Stats: sIchigo, Behavior: tanks.NewBehavior(10000064, cat),
	})
	sFalcon, _ := cat.TankStats(10000104, 5, 0)
	falcon := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Falcon", TankID: 10000104, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 490, Y: 612},
		Stats: sFalcon, Behavior: tanks.NewBehavior(10000104, cat),
	})
	ar.AddActor(ichigo, now)
	ar.AddActor(falcon, now)
	ichigo.Behavior.(arena.ResourceProvider).AddResource(ar, ichigo, -100, now)
	falcon.Behavior.(arena.ResourceProvider).AddResource(ar, falcon, -4, now)
	ichigoMPBefore := ichigo.MP
	falconMPBefore := falcon.MP

	// 1. E (389201): sleep 4000ms, 1000ms grace period before damage breaks sleep.
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	enemy.PKSafeUntil.Clear()
	ar.HandleInput(tg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	var sleepAt int64
	for step := int64(20); step <= 300; step += 20 {
		ar.Step(now + step)
		if enemy.HasBuff(389202, now+step) && sleepAt == 0 {
			sleepAt = now + step
			break
		}
	}
	if sleepAt == 0 {
		t.Fatalf("expected E (389201) to apply sleep 389202")
	}
	// Hit within 1000ms grace period must NOT wake enemy.
	_, _ = tg.Damage(ar, enemy, pycompat.MustDecimal("50"), arena.DamageOptions{School: combatmath.SchoolPhysical}, sleepAt+500)
	if !enemy.HasBuff(389202, sleepAt+500) {
		t.Fatalf("expected sleep 389202 to stay during 1000ms grace period")
	}
	// Hit at >= 1000ms MUST remove both 389202 and 389203.
	_, _ = tg.Damage(ar, enemy, pycompat.MustDecimal("50"), arena.DamageOptions{School: combatmath.SchoolPhysical}, sleepAt+1000)
	if enemy.HasBuff(389202, sleepAt+1000) || enemy.HasBuff(389203, sleepAt+1000) {
		t.Fatalf("expected damage at >=1000ms to wake sleeping target")
	}

	// 2. Space (389301): rewind mark + 25% skill dmg reduction (389305) + 150% atk speed (389304) + resource restore.
	tSpace := sleepAt + 1200
	ichigoSnapHP := ichigo.HP.Text('f')
	ar.HandleInput(tg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 480, DY: 612,
	}), tSpace)
	if !ichigo.HasBuff(389301, tSpace) || !ichigo.HasBuff(389305, tSpace) || !tg.HasBuff(389304, tSpace) {
		t.Fatalf("expected 389301/389305 on ally and 389304 on TimeGoddess")
	}
	if tg.FireIntervalMS(ar, tSpace) != 400 {
		t.Fatalf("expected 389304 (+150%% atk speed) to reduce fire interval 1000 -> 400, got %d", tg.FireIntervalMS(ar, tSpace))
	}
	if ichigo.MP != ichigoMPBefore+100 {
		t.Fatalf("expected Ichigo MP restored by +100 (%d -> %d), got %d", ichigoMPBefore, ichigoMPBefore+100, ichigo.MP)
	}
	if falcon.MP != falconMPBefore {
		t.Fatalf("expected Falcon (10000104) excluded from Space MP restore, got %d != %d", falcon.MP, falconMPBefore)
	}
	// Damage Ichigo during 2s mark, then ShiftAll +3000ms, and advance to +2000ms to verify rewind!
	_, _ = enemy.Damage(ar, ichigo, pycompat.MustDecimal("500"), arena.DamageOptions{School: combatmath.SchoolEnergy}, tSpace+500)
	if ichigo.HP.Text('f') == ichigoSnapHP {
		t.Fatalf("expected Ichigo HP to drop before rewind")
	}
	ar.ShiftAll(3000)
	tSpace += 3000
	ar.Step(tSpace + 2000)
	if ichigo.HP.Text('f') != ichigoSnapHP {
		t.Fatalf("expected Space rewind at +2000ms to restore Ichigo HP=%s, got %s", ichigoSnapHP, ichigo.HP.Text('f'))
	}
	if !ichigo.HasBuff(389302, tSpace+2000) || ichigo.HasBuff(389301, tSpace+2000) || ichigo.HasBuff(389305, tSpace+2000) {
		t.Fatalf("expected 389302 applied and 389301/389305 removed at rewind")
	}

	// 3. R (389401): TimeGuardian summon order (S1556 before S1558), NPCTemplateID=389401, PositionOverride, 8% decay, 75% iEgAtk heal.
	tR := tSpace + 2200
	_ = ar.FlushPackets()
	rPkts := ar.HandleInput(tg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 470, DY: 612,
	}), tR)
	var guardian *arena.TankActor
	for _, ac := range ar.ActorsInOrder() {
		if ac.IsSummon && ac.OwnerID == tg.ID {
			guardian = ac
			break
		}
	}
	if guardian == nil {
		t.Fatalf("expected TimeGuardian summon to exist")
	}
	if guardian.NPCTemplateID != 389401 {
		t.Fatalf("expected TimeGuardian NPCTemplateID=389401, got %d", guardian.NPCTemplateID)
	}
	spawnIdx, buffIdx := -1, -1
	for i, pkt := range rPkts {
		if pkt.MsgID == protocol.MsgSBattleStopMove || pkt.MsgID == protocol.MsgSBattleAttrSync {
			t.Fatalf("unexpected spurious S1554/S1560 packet during TimeGuardian spawn: msgID=%d", pkt.MsgID)
		}
		if pkt.MsgID == protocol.MsgSBattleSpawnObj && spawnIdx == -1 {
			spawnIdx = i
		}
		if pkt.MsgID == protocol.MsgSBattleBuffAdd && buffIdx == -1 {
			buffIdx = i
		}
	}
	if spawnIdx == -1 || buffIdx == -1 || spawnIdx >= buffIdx {
		t.Fatalf("expected S1556 (%d) before S1558 (%d) for TimeGuardian", spawnIdx, buffIdx)
	}
	// Immovability check via PositionOverride even if Position/Motion is tampered.
	guardian.Position = geometry.IntPoint{X: 999, Y: 999}
	if gp := guardian.PositionAt(tR); gp.X != 470 || gp.Y != 612 {
		t.Fatalf("expected TimeGuardian PositionOverride to lock position at (470,612), got %v", gp)
	}
	// Injure ally Ichigo and tick +1000ms -> guardian loses 8% MaxHP and heals Ichigo by 75% iEgAtk with CreditID == ichigo.ID.
	ichigo.CommitHP(ar, pycompat.MustDecimal("1000"), nil, false, tR)
	_ = ar.FlushPackets()
	tickPkts := ar.Step(tR + 1000)
	if ichigo.HP.Cmp(pycompat.MustDecimal("1000")) <= 0 {
		t.Fatalf("expected TimeGuardian to heal Ichigo, got HP=%s", ichigo.HP.String())
	}
	expectedGHP := pycompat.DecimalFromInt(0)
	loss := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Mul(loss, guardian.MaxHP, pycompat.MustDecimal("0.08"))
	_ = ar.DecCtx.Sub(expectedGHP, guardian.MaxHP, loss)
	qExp, _ := ar.Calc.Quantize(expectedGHP)
	if guardian.HP.Cmp(qExp) != 0 {
		t.Fatalf("expected TimeGuardian HP=%s after 8%% decay, got %s", qExp.String(), guardian.HP.String())
	}
	foundIchigoCredit := false
	for _, pkt := range tickPkts {
		if pkt.MsgID == protocol.MsgSBattleCombatText {
			ev, err := arena.DecodeCombatText(pkt.Payload)
			if err == nil && ev.TargetID == uint32(ichigo.ID) && ev.DeltaHP > 0 {
				if ev.CreditID != uint32(ichigo.ID) {
					t.Fatalf("expected guardian heal CreditID=%d, got %d", ichigo.ID, ev.CreditID)
				}
				foundIchigoCredit = true
			}
		}
	}
	if !foundIchigoCredit {
		t.Fatalf("expected S1605 combat text for guardian heal on Ichigo")
	}

	// Owner death/respawn generation bump must prevent old TimeGuardian from healing respawned owner.
	tg.CommitHP(ar, pycompat.MustDecimal("0"), enemy, false, tR+1100)
	tg.Respawn(ar, tR+1200)
	tg.CommitHP(ar, pycompat.MustDecimal("1000"), nil, false, tR+1300)
	ar.Step(tR + 2000)
	if tg.HP.Cmp(pycompat.MustDecimal("1000")) != 0 {
		t.Fatalf("expected old TimeGuardian NOT to heal respawned owner, got HP=%s", tg.HP.String())
	}
}
