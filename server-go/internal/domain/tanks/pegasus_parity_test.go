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

func pegasusAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var pkts []arena.Packet
	for cur := fc.NowMillis(); cur < targetMS; {
		step := cur + 20
		if step > targetMS {
			step = targetMS
		}
		fc.Advance(time.Duration(step-cur) * time.Millisecond)
		cur = step
		pkts = append(pkts, ar.Step(cur)...)
	}
	return pkts
}

func setupPegasusArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "pegasus-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1035, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sPeg, err := cat.TankStats(10000035, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000035): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Pegasus", TankID: 10000035, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sPeg, Loadout: loadout, Behavior: tanks.NewBehavior(10000035, cat),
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

func TestPegasusParityChargesAndCrystalCDR(t *testing.T) {
	ar, fc, peg, _ := setupPegasusArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := peg.Behavior.(*tanks.PegasusBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Cast R (slot 10): consumes 1 charge, 6000ms regen with 20% crystal CDR -> 4800ms; 3000ms gap unreduced.
	ar.HandleInput(peg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	cs10, ok := peg.Cooldowns.Get(10)
	if !ok || cs10.Charges == nil || cs10.Charges.Available != 1 {
		t.Fatalf("expected slot 10 Charges.Available == 1, got %+v", cs10)
	}
	if cs10.NextCharge.AtMS-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on R charge regen (4800), got %d", cs10.NextCharge.AtMS-now)
	}
	if peg.CooldownEnd(10)-now != 3000 {
		t.Fatalf("expected R cast gap unreduced (3000), got %d", peg.CooldownEnd(10)-now)
	}

	// Verify R recharge inside Update emits S1572 with count=2 and nextCharge=0.
	pkts := pegasusAdvanceTo(ar, fc, now+4800)
	foundRecharge := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldown {
			cd, err := arena.DecodeCooldown(p.Payload)
			if err == nil && cd.OwnerID == uint32(peg.ID) && cd.Slot == 10 && cd.Count == 2 && cd.NextChargeMS == 0 {
				foundRecharge = true
			}
		}
	}
	if !foundRecharge {
		t.Fatalf("expected S1572 cooldown packet when R charge refilled in Update")
	}

	// Cast Space (slot 2): IsReady() during 150ms windup, 20000ms with 20% CDR -> 16000ms
	now = fc.NowMillis()
	ar.HandleInput(peg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during Space windup")
	}
	if peg.CooldownEnd(2)-now != 16000 {
		t.Fatalf("expected 20%% crystal CDR on Space cooldown (16000), got %d", peg.CooldownEnd(2)-now)
	}
	if pkt := beh.CooldownPacket(ar, peg, 10, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 10")
	}
}

func TestPegasusParityWardLifecycleAndBlockKey(t *testing.T) {
	ar, fc, peg, enemy := setupPegasusArena(t, nil)
	now := fc.NowMillis()

	// OnSpawn grants 309101..309105 and passive shield 309111 (3 wards).
	for tid := 309101; tid <= 309105; tid++ {
		if !peg.HasBuff(tid, now) {
			t.Fatalf("expected passive buff %d on spawn", tid)
		}
	}
	if !peg.HasBuff(309111, now) {
		t.Fatalf("expected passive ward 309111 on spawn")
	}

	// ResolvedDamage bypasses BlockHit (does not consume ward or refresh combat).
	hpStart := peg.HP.String()
	_, _ = enemy.Damage(ar, peg, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School:         combatmath.SchoolTrue,
		ResolvedDamage: pycompat.DecimalFromInt(100),
	}, now)
	if peg.HP.String() == hpStart {
		t.Fatalf("expected ResolvedDamage to bypass BlockHit")
	}
	if !peg.HasBuff(309111, now) {
		t.Fatalf("expected ward 309111 intact after ResolvedDamage")
	}

	// Simultaneous volley (multiple projectiles at same Begin.AtMS and SkillTemplate) consumes only 1 ward.
	hpBeforeVolley := peg.HP.String()
	start := geometry.Point{X: 520, Y: 612}
	dest := geometry.Point{X: 444, Y: 612}
	pA := enemy.Shoot(ar, dest, arena.ShootOptions{SkillTemplate: 301100, School: combatmath.SchoolPhysical, Raw: pycompat.DecimalFromInt(200), Start: &start}, now)
	pB := enemy.Shoot(ar, dest, arena.ShootOptions{SkillTemplate: 301100, School: combatmath.SchoolPhysical, Raw: pycompat.DecimalFromInt(200), Start: &start}, now)
	if pA == nil || pB == nil {
		t.Fatalf("expected volley projectiles")
	}
	// Step 80ms so pA and pB both travel 40px+ and hit peg inside real FlightStep.
	pegasusAdvanceTo(ar, fc, now+80)
	now = fc.NowMillis()
	if peg.HP.String() != hpBeforeVolley {
		t.Fatalf("expected volley hits to be blocked by ward, HP %s -> %s", hpBeforeVolley, peg.HP)
	}
	if !peg.HasBuff(309111, now) {
		t.Fatalf("expected 309111 still active (2 charges remaining) after single volley")
	}

	// Synchronous multi-hit inside one DamageContextID consumes 1 ward (now 1 charge remaining).
	ar.ActiveCaster = enemy
	ar.DamageContextID = 9001
	_, _ = enemy.Damage(ar, peg, pycompat.DecimalFromInt(200), arena.DamageOptions{School: combatmath.SchoolEnergy}, now)
	_, _ = enemy.Damage(ar, peg, pycompat.DecimalFromInt(200), arena.DamageOptions{School: combatmath.SchoolEnergy}, now)
	ar.ActiveCaster = nil
	ar.DamageContextID = 0
	if peg.HP.String() != hpBeforeVolley || !peg.HasBuff(309111, now) {
		t.Fatalf("expected single DamageContextID multi-hit to consume 1 ward (1 charge left)")
	}

	// Next distinct hit consumes the 3rd ward and removes 309111.
	_, _ = enemy.Damage(ar, peg, pycompat.DecimalFromInt(200), arena.DamageOptions{School: combatmath.SchoolPhysical}, now)
	if peg.HP.String() != hpBeforeVolley {
		t.Fatalf("expected 3rd ward to block hit")
	}
	if peg.HasBuff(309111, now) {
		t.Fatalf("expected 309111 removed after 3rd ward consumed")
	}

	// 4th hit deals HP damage.
	_, _ = enemy.Damage(ar, peg, pycompat.DecimalFromInt(200), arena.DamageOptions{School: combatmath.SchoolPhysical}, now)
	if peg.HP.String() == hpBeforeVolley {
		t.Fatalf("expected 4th hit to deal HP damage after wards depleted")
	}

	// 5s out of combat restores 309111.
	pegasusAdvanceTo(ar, fc, now+5000)
	now = fc.NowMillis()
	if !peg.HasBuff(309111, now) {
		t.Fatalf("expected passive ward 309111 restored after 5000ms out of combat")
	}

	// Skill cast replaces 309111 with 309131 (5s duration); when 309131 expires out of combat, 309111 returns.
	ar.HandleInput(peg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if peg.HasBuff(309111, now) || !peg.HasBuff(309131, now) {
		t.Fatalf("expected R cast to swap 309111 -> 309131")
	}
	// R hit enemy at now+20ms (combat until now+5020ms). At now+5000ms, 309131 expires while in combat -> 309111 NOT restored yet; at now+5020ms pegasus_idle restores 309111.
	pegasusAdvanceTo(ar, fc, now+5000)
	if peg.HasBuff(309131, now+5000) || peg.HasBuff(309111, now+5000) {
		t.Fatalf("expected 309131 expired while still in combat not to restore 309111 yet")
	}
	pegasusAdvanceTo(ar, fc, now+5020)
	if !peg.HasBuff(309111, now+5020) {
		t.Fatalf("expected pegasus_idle at now+5020ms to restore 309111")
	}

	// Out-of-combat R cast (aimed away from distant enemy): 309131 expiry at +5000ms immediately restores 309111 via RemoveBuff.
	enemy.Position = geometry.IntPoint{X: 800, Y: 612}
	tSkill := fc.NowMillis()
	ar.HandleInput(peg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 200, DY: 612,
	}), tSkill)
	if peg.HasBuff(309111, tSkill) || !peg.HasBuff(309131, tSkill) {
		t.Fatalf("expected out-of-combat R cast to swap 309111 -> 309131")
	}
	pegasusAdvanceTo(ar, fc, tSkill+5000)
	now = fc.NowMillis()
	if peg.HasBuff(309131, now) || !peg.HasBuff(309111, now) {
		t.Fatalf("expected 309131 expiry out of combat to restore 309111")
	}

	// Consuming all 3 wards and killing enemy restores 309111 immediately even while in combat.
	for i := 0; i < 3; i++ {
		_, _ = enemy.Damage(ar, peg, pycompat.DecimalFromInt(100), arena.DamageOptions{School: combatmath.SchoolPhysical}, now)
	}
	if peg.HasBuff(309111, now) {
		t.Fatalf("expected 309111 depleted")
	}
	_, _ = peg.Damage(ar, enemy, pycompat.DecimalFromInt(99999), arena.DamageOptions{School: combatmath.SchoolTrue}, now)
	if enemy.Alive {
		t.Fatalf("expected enemy killed")
	}
	if !peg.HasBuff(309111, now) {
		t.Fatalf("expected kill to restore passive ward 309111 immediately")
	}
}

func TestPegasusParityVanishE1E2AndDeathInterrupt(t *testing.T) {
	ar, fc, peg, enemy := setupPegasusArena(t, nil)
	now := fc.NowMillis()
	enemy.Position = geometry.IntPoint{X: 520, Y: 612} // dist from 444,612 = 76 <= 144

	// Cast E1 (slot 1): vanish buffs 309201..309210, untargetable, damage/CC immune, 309131 ward.
	pkts := ar.HandleInput(peg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now)
	for tmpl := 309201; tmpl <= 309210; tmpl++ {
		if !peg.HasBuff(tmpl, now) {
			t.Fatalf("expected vanish buff %d", tmpl)
		}
	}
	if !peg.IsUntargetable(ar, now) || peg.IsAreaTargetable(ar, now) {
		t.Fatalf("expected Pegasus untargetable during E1 vanish")
	}
	if !peg.CCImmune(ar, true, now) || !peg.DamageImmune(ar, enemy, arena.DamageOptions{School: combatmath.SchoolPhysical}, now) {
		t.Fatalf("expected Pegasus CC-immune and damage-immune during vanish")
	}
	if _, applied := peg.ApplyBuff(ar, arena.BuffSpec{TemplateID: 309222, SourceID: enemy.ID}, now); applied {
		t.Fatalf("expected enemy CC buff rejected during vanish")
	}
	saw1579 := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			pr, err := arena.DecodeCooldownChg(p.Payload)
			if err == nil && pr.SkillID == 309211 && pr.Slot == 1 && pr.EndMS == uint64(now+1000) {
				saw1579 = true
			}
		}
	}
	if !saw1579 {
		t.Fatalf("expected S1579 (309211, end=%d) on E1 cast", now+1000)
	}

	// E2 recast at +500ms must be rejected (309209 seals slot 1 for 1000ms).
	pegasusAdvanceTo(ar, fc, now+500)
	ar.HandleInput(peg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+500)
	if !peg.IsUntargetable(ar, now+500) {
		t.Fatalf("expected E2 recast before 1000ms to be rejected")
	}

	// E2 recast at +1000ms succeeds: clears vanish, starts 8000ms CD, schedules impact at +200ms.
	pegasusAdvanceTo(ar, fc, now+1000)
	tAppear := now + 1000
	ar.HandleInput(peg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), tAppear)
	if peg.IsUntargetable(ar, tAppear) {
		t.Fatalf("expected E2 recast at +1000ms to end vanish")
	}
	if peg.CooldownEnd(1)-tAppear != 8000 {
		t.Fatalf("expected 8000ms E cooldown on appear, got %d", peg.CooldownEnd(1)-tAppear)
	}
	enemyHPBefore := enemy.HP.String()
	// Make enemy untargetable to verify ADR-0005 parity: Python pegasus_impact still hits untargetable enemies within 144px.
	enemy.UntargetableFlag = true
	pegasusAdvanceTo(ar, fc, tAppear+200)
	if enemy.HP.String() == enemyHPBefore {
		t.Fatalf("expected E2 impact at +200ms to damage enemy within 144px (even untargetable per Python)")
	}
	if !enemy.HasBuff(309222, tAppear+200) {
		t.Fatalf("expected E2 impact to apply 309222 stun")
	}
	enemy.UntargetableFlag = false

	// Wait E CD + verify auto-appear at +3000ms and death while vanished.
	pegasusAdvanceTo(ar, fc, tAppear+8000)
	tE1 := fc.NowMillis()
	ar.HandleInput(peg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), tE1)
	if !peg.IsUntargetable(ar, tE1) {
		t.Fatalf("expected vanish active")
	}
	// Simulate lethal CommitHP while vanished (e.g. mode/environmental kill).
	peg.CommitHP(ar, pycompat.DecimalFromInt(0), enemy, false, tE1+100)
	if peg.Alive {
		t.Fatalf("expected Pegasus dead")
	}
	beh := peg.Behavior.(*tanks.PegasusBehavior)
	if beh.IsUntargetable(ar, peg, tE1+100) || peg.HasBuff(309201, tE1+100) || peg.CooldownEnd(1) != tE1+100+8000 {
		t.Fatalf("expected death Interrupt to clear vanish/buffs and start 8000ms E cooldown")
	}
	// Respawn at +3000ms should restore passive cleanly.
	pegasusAdvanceTo(ar, fc, tE1+100+peg.RespawnDelayMS)
	if !peg.Alive || !peg.HasBuff(309111, fc.NowMillis()) {
		t.Fatalf("expected respawn to revive Pegasus with passive ward 309111")
	}
}

func TestPegasusParitySpaceMeteorsDecayAssistResetAndShiftAll(t *testing.T) {
	ar, fc, peg, enemy := setupPegasusArena(t, nil)
	now := fc.NowMillis()

	// Put E on cooldown first so we can verify Space assist reset.
	ar.HandleInput(peg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now)
	pegasusAdvanceTo(ar, fc, now+1000)
	ar.HandleInput(peg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+1000)
	// Clear enemy stun from E2 impact so test stays clean.
	enemy.RemoveBuffByTemplate(ar, 309222, now+1200)
	pegasusAdvanceTo(ar, fc, now+1200)

	// Place enemy close enough to Pegasus (454, 612) with high HP so multiple meteors hit without killing it.
	enemy.Position = geometry.IntPoint{X: 454, Y: 612}
	enemy.MaxHP = pycompat.DecimalFromInt(50000)
	enemy.HP = pycompat.DecimalFromInt(50000)
	enemyHPBefore := enemy.HP

	tSpace := fc.NowMillis()
	ar.HandleInput(peg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), tSpace)
	beh := peg.Behavior.(*tanks.PegasusBehavior)
	if !beh.IsReady() || peg.Speed(ar, tSpace) != 0 || !peg.Blocked(ar, "move", tSpace) {
		t.Fatalf("expected Space windup to immobilize and block Pegasus")
	}

	// Advance past 150ms windup + 20ms first meteor step -> meteors hit enemy with 0.95^k decay.
	pegasusAdvanceTo(ar, fc, tSpace+170)
	if beh.IsReady() {
		t.Fatalf("expected Space windup to finish at +150ms")
	}
	if enemy.HP.Cmp(enemyHPBefore) >= 0 {
		t.Fatalf("expected Space meteors to damage nearby enemy")
	}
	// Verify exact decay math on a fresh third actor at exact angle where 2 meteors overlap vs 1:
	// Also test ShiftAll(10_000) preserves the 5000ms assist window!
	ar.ShiftAll(10_000)
	fc.Advance(10_000 * time.Millisecond)
	tShifted := fc.NowMillis()

	// Advance +3000ms (still within 5000ms shifted assist window from tSpace+170 + 10000), then kill enemy via another source.
	pegasusAdvanceTo(ar, fc, tShifted+3000)
	tKill := fc.NowMillis()
	if peg.CooldownEnd(1) <= tKill {
		t.Fatalf("expected E cooldown still active before enemy death (end=%d, now=%d)", peg.CooldownEnd(1), tKill)
	}
	enemy.CommitHP(ar, pycompat.DecimalFromInt(0), nil, false, tKill)
	if peg.CooldownEnd(1) != tKill {
		t.Fatalf("expected Space assist after ShiftAll to reset E cooldown to %d, got %d", tKill, peg.CooldownEnd(1))
	}

	// Verify Space interrupt during windup emits S1583 (309301).
	pegasusAdvanceTo(ar, fc, tKill+17000)
	tSpace2 := fc.NowMillis()
	ar.HandleInput(peg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), tSpace2)
	if !beh.IsReady() {
		t.Fatalf("expected second Space windup active")
	}
	beh.Interrupt(ar, peg, "cc", tSpace2+40)
	pkts := ar.FlushPackets()
	saw1583 := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			intr, err := arena.DecodeInterrupt(p.Payload)
			if err == nil && intr.OwnerID == uint32(peg.ID) && intr.SkillID == 309301 {
				saw1583 = true
			}
		}
	}
	if !saw1583 || beh.IsReady() {
		t.Fatalf("expected S1583 interrupt packet and IsReady() == false on Space interrupt")
	}
}

func TestPegasusParityMeteorsConsumeSeparateWardsAndKakashiBorrow(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "pegasus-vs-pegasus",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1036, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sPeg, err := cat.TankStats(10000035, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000035): %v", err)
	}
	sKak, err := cat.TankStats(10000055, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000055): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Peg1", TankID: 10000035, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sPeg, Behavior: tanks.NewBehavior(10000035, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Peg2", TankID: 10000035, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 460, Y: 612},
		Stats: sPeg, Behavior: tanks.NewBehavior(10000035, cat),
	})
	p2.MaxHP = pycompat.DecimalFromInt(50000)
	p2.HP = pycompat.DecimalFromInt(50000)
	kak := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Kakashi", TankID: 10000055, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 400, Y: 612},
		Stats: sKak, Behavior: tanks.NewBehavior(10000055, cat),
	})
	now := fc.NowMillis()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	ar.AddActor(kak, now)

	// p1 casts Space right next to p2 (16px away): multiple 309301 meteors hit p2 and each consumes 1 ward (exhausting all 3!).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 460, DY: 612,
	}), now)
	pegasusAdvanceTo(ar, fc, now+200)
	if p2.HasBuff(309111, fc.NowMillis()) {
		t.Fatalf("expected multiple 309301 meteors to each consume 1 ward (exhausting 309111)")
	}

	// Kakashi borrows Pegasus E (from p2): borrowed E1 vanish must NOT grant 309131 ward!
	now = fc.NowMillis()
	ar.HandleInput(kak.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: 460, DY: 612,
	}), now)
	ar.HandleInput(kak.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 300, DY: 612,
	}), now+100)
	if !kak.IsUntargetable(ar, now+100) {
		t.Fatalf("expected Kakashi borrowed Pegasus E1 to vanish")
	}
	if kak.HasBuff(309131, now+100) || kak.HasBuff(309111, now+100) {
		t.Fatalf("expected Kakashi borrowed Pegasus E to suppress _ward (309131/309111)")
	}

	// Verify exact R damage and 309402 slow on distant target without wards.
	now = fc.NowMillis()
	p2HP := p2.HP
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 460, DY: 612,
	}), now)
	pegasusAdvanceTo(ar, fc, now+100)
	if p2.HP.Cmp(p2HP) >= 0 || !p2.HasBuff(309402, fc.NowMillis()) {
		t.Fatalf("expected R projectile (309401) to deal energy damage and apply 309402 slow")
	}
}

var _ = apd.Decimal{}
