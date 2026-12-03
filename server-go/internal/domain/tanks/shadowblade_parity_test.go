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

func setupShadowbladeArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "shadowblade-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1108, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSB, err := cat.TankStats(10000108, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000108): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Shadowblade", TankID: 10000108, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSB, Loadout: loadout, Behavior: tanks.NewBehavior(10000108, cat),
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

func TestShadowbladeParityChargesCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, sb, enemy := setupShadowbladeArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := sb.Behavior.(*tanks.ShadowbladeBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Cast E (slot 1): consumes 1 charge, 8000ms regen with 20% crystal CDR -> 6400ms, IsReady() during 100ms windup
	ar.HandleInput(sb.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during E windup")
	}
	cs1, ok := sb.Cooldowns.Get(1)
	if !ok || cs1.Charges == nil || cs1.Charges.Available != 1 {
		t.Fatalf("expected slot 1 Charges.Available == 1, got %+v", cs1)
	}
	if cs1.NextCharge.AtMS-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on E charge regen (6400), got %d", cs1.NextCharge.AtMS-now)
	}

	mulanAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()
	enemy.Position = sb.Position
	enemy.Position.X += 80
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()
	// Cast R (slot 10): 10000ms with 20% CDR -> 8000ms, hits stealthed enemy
	ar.HandleInput(sb.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	if sb.CooldownEnd(10)-now != 8000 {
		t.Fatalf("expected 20%% crystal CDR on R cooldown (8000), got %d", sb.CooldownEnd(10)-now)
	}
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Shadowblade R AoE to hit stealthed enemy, HP stayed %s", hpBefore)
	}
	if pkt := beh.CooldownPacket(ar, sb, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}

func TestShadowbladeParityEnergyDecaySpeedAndBasicRestore(t *testing.T) {
	ar, fc, sb, enemy := setupShadowbladeArena(t, nil)
	now := fc.Now().UnixMilli()

	if sb.MP != 100 {
		t.Fatalf("expected initial MP=100, got %d", sb.MP)
	}
	for tmpl := 383101; tmpl <= 383107; tmpl++ {
		if !sb.HasBuff(tmpl, now) {
			t.Fatalf("expected passive spawn buff %d", tmpl)
		}
	}
	// At MP=100, speed = 180 + round(180 * 0.05 * 10) = 270.
	if got := sb.Speed(ar, now); got != 270 {
		t.Fatalf("expected Speed=270 at MP=100, got %v", got)
	}

	// Advance 1000ms -> -5 MP -> MP=95 -> 95//10=9 -> 180 + 81 = 261.
	mulanAdvanceTo(ar, fc, now+1000)
	now = fc.Now().UnixMilli()
	if sb.MP != 95 {
		t.Fatalf("expected MP=95 after 1000ms decay, got %d", sb.MP)
	}
	if got := sb.Speed(ar, now); got != 261 {
		t.Fatalf("expected Speed=261 at MP=95, got %v", got)
	}

	// Fire basic attack (383100) at enemy -> hit restores +5 MP back to 100.
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	hpBefore := enemy.HP
	ar.HandleInput(sb.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(sb.Position.X), SY: int16(sb.Position.Y),
		DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	mulanAdvanceTo(ar, fc, now+300)
	now = fc.Now().UnixMilli()
	if enemy.HP.Cmp(hpBefore) >= 0 {
		t.Fatalf("expected basic attack to damage enemy")
	}
	if sb.MP != 100 {
		t.Fatalf("expected basic attack hit to restore +5 MP -> 100, got %d", sb.MP)
	}
}

func TestShadowbladeParityEBounceChargeCDPacketsAndInterrupt(t *testing.T) {
	cat := loadCatalogForTanks(t)
	ar, fc, sb, enemy := setupShadowbladeArena(t, nil)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	enemy2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 680, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(enemy2, now)
	beh := sb.Behavior.(*tanks.ShadowbladeBehavior)

	// 1. Cast E (slot 1) -> silence interrupts 100ms windup and emits S1583.
	ar.HandleInput(sb.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 500, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady()==true on E cast")
	}
	if got := sb.Speed(ar, now); got != 0 {
		t.Fatalf("expected Speed==0 during E ready, got %v", got)
	}
	// Apply silence (effectType=66, fEffectValB=0 -> interrupts E ready via OnControl).
	sb.ApplyBuff(ar, arena.BuffSpec{
		TemplateID:  383342,
		SourceID:    enemy.ID,
		EffectType:  66,
		DurationMS:  500,
		HasDuration: true,
	}, now+20)
	// Wait: 383342 has fEffectValB=30 (which has bit 8 set -> receivedControl=true -> OnControl fires).
	if beh.IsReady() {
		t.Fatalf("expected E ready to be interrupted by silence buff")
	}
	pkts := mulanAdvanceTo(ar, fc, now+600)
	foundInterrupt := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(p.Payload)
			if err == nil && ev.OwnerID == uint32(sb.ID) && ev.SkillID == 383201 {
				foundInterrupt = true
			}
		}
	}
	if !foundInterrupt {
		t.Fatalf("expected S1583 interrupt packet for slot 1 (383201)")
	}

	// Wait for slot 1 3000ms recast CD to expire.
	mulanAdvanceTo(ar, fc, now+3100)
	now = fc.Now().UnixMilli()
	// Cast E again and let 100ms windup + 100ms 383205 basic-silence complete.
	pkts = ar.HandleInput(sb.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	pkts = append(pkts, mulanAdvanceTo(ar, fc, now+220)...)
	now = fc.Now().UnixMilli()
	if !sb.HasBuff(383203, now) || !sb.HasBuff(383204, now) {
		t.Fatalf("expected empowered buffs 383203 and 383204 after E blink")
	}
	foundSwap383211 := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			info, err := arena.DecodeCooldownChg(p.Payload)
			if err == nil && info.Slot == 0 && info.SkillID == 383211 {
				foundSwap383211 = true
			}
		}
	}
	if !foundSwap383211 {
		t.Fatalf("expected S1579 slot 0 swap to 383211 after E blink")
	}

	// Lower Shadowblade HP and MP to verify lifesteal (25%) and +10 MP per bounce!
	sb.HP = pycompat.DecimalFromInt(1500)
	sb.MP = 40
	enemy.Position = geometry.IntPoint{X: sb.Position.X + 80, Y: sb.Position.Y}
	enemy2.Position = geometry.IntPoint{X: enemy.Position.X + 200, Y: sb.Position.Y}
	hpBefore := sb.HP
	e1Before := enemy.HP
	e2Before := enemy2.HP

	// Empowered basic attack (slot 0 -> 383211)
	pkts = ar.HandleInput(sb.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(sb.Position.X), SY: int16(sb.Position.Y),
		DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	if sb.HasBuff(383203, now) {
		t.Fatalf("expected 383203 consumed immediately on empowered basic cast")
	}
	foundRestore383100 := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			info, err := arena.DecodeCooldownChg(p.Payload)
			if err == nil && info.Slot == 0 && info.SkillID == 383100 {
				foundRestore383100 = true
			}
		}
	}
	if !foundRestore383100 {
		t.Fatalf("expected S1579 restoring slot 0 to 383100 on RemoveBuff(383203) during Cast")
	}

	// Advance until initial hit and bounce hit complete.
	mulanAdvanceTo(ar, fc, now+700)
	now = fc.Now().UnixMilli()
	if enemy.HP.Cmp(e1Before) >= 0 {
		t.Fatalf("expected enemy1 hit by 383211")
	}
	if enemy2.HP.Cmp(e2Before) >= 0 {
		t.Fatalf("expected enemy2 hit by chained 383221 bounce")
	}
	if sb.HP.Cmp(hpBefore) <= 0 {
		t.Fatalf("expected 25%% lifesteal to heal Shadowblade, before=%s after=%s", hpBefore.String(), sb.HP.String())
	}
	if sb.MP < 55 {
		t.Fatalf("expected +10 MP per bounce (2 hits -> >=55 MP after 1s decay check), got %d", sb.MP)
	}
	if !enemy.HasBuff(383213, now) || !enemy2.HasBuff(383213, now) {
		t.Fatalf("expected 383213 slow on bounced targets")
	}

	// Advance to full E charge regeneration -> Update MUST emit S1572 for slot 1!
	regenPkts := mulanAdvanceTo(ar, fc, now+16000)
	foundEChargeCD := false
	for _, p := range regenPkts {
		if p.MsgID == protocol.MsgSBattleCooldown {
			ev, err := arena.DecodeCooldown(p.Payload)
			if err == nil && ev.OwnerID == uint32(sb.ID) && ev.Slot == 1 && ev.Count == 2 {
				foundEChargeCD = true
			}
		}
	}
	if !foundEChargeCD {
		t.Fatalf("expected Update() to emit S1572 when E charges regenerate to 2")
	}
}

func TestShadowbladeParitySpaceDashFieldShieldAndShiftAll(t *testing.T) {
	ar, fc, sb, enemy := setupShadowbladeArena(t, nil)
	now := fc.Now().UnixMilli()

	enemy.Position = geometry.IntPoint{X: 600, Y: 612}
	// Cast Space (slot 2) toward enemy.
	ar.HandleInput(sb.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	if !sb.IsUntargetable(ar, now) || !sb.DamageImmune(ar, enemy, arena.DamageOptions{School: combatmath.SchoolPhysical}, now) || !sb.CCImmune(ar, false, now) {
		t.Fatalf("expected untargetable, damage_immune, cc_immune during Space ready")
	}
	// Enemy buff must be rejected during Space ready.
	if _, applied := sb.ApplyBuff(ar, arena.BuffSpec{TemplateID: 383213, SourceID: enemy.ID, DurationMS: 1000, HasDuration: true}, now); applied {
		t.Fatalf("expected RejectBuff to block enemy debuff during Space ready")
	}

	// Pause/resume ShiftAll(10000) mid-ready (at +200ms).
	mulanAdvanceTo(ar, fc, now+200)
	ar.ShiftAll(10_000)
	fc.Advance(10_000 * time.Millisecond)
	now = fc.Now().UnixMilli()

	// Ready should NOT have fired early; fires at +300ms from now.
	if !sb.Behavior.(*tanks.ShadowbladeBehavior).IsReady() {
		t.Fatalf("expected Space ready still active after ShiftAll")
	}
	mulanAdvanceTo(ar, fc, now+300)
	now = fc.Now().UnixMilli()
	if sb.Behavior.(*tanks.ShadowbladeBehavior).IsReady() {
		t.Fatalf("expected Space dash to start after shifted ready end")
	}
	if !sb.HasBuff(383302, now) || !sb.HasBuff(383303, now) {
		t.Fatalf("expected dash buffs 383302/383303 during Space dash")
	}

	// Advance through dash (~163ms for ~156px at 960 px/s) -> arrival + field active.
	eHPBefore := enemy.HP
	mulanAdvanceTo(ar, fc, now+250)
	now = fc.Now().UnixMilli()
	if enemy.HP.Cmp(eHPBefore) >= 0 {
		t.Fatalf("expected Space arrival to deal 3.19*power AoE damage")
	}
	if !sb.HasBuff(383323, now) || !sb.HasBuff(383345, now) {
		t.Fatalf("expected 383323 damage reduction and 383345 basic-absorb shield on Shadowblade")
	}
	if !enemy.HasBuff(383342, now) || !enemy.HasBuff(383343, now) {
		t.Fatalf("expected 383342 silence and 383343 heal-reduction on enemy in field")
	}
	if !enemy.SkillSealed(ar, 1, now) || enemy.SkillSealed(ar, 0, now) {
		t.Fatalf("expected 383342 to silence skills (slot 1) but allow basic attacks (slot 0)")
	}

	// Test 383345 basic-attack absorb-to-HP shield!
	sb.HP = pycompat.DecimalFromInt(1500)
	sbBefore := sb.HP
	// Separate enemy from sb.Position so attack start != dest.
	enemy.Position = geometry.IntPoint{X: sb.Position.X + 80, Y: sb.Position.Y}
	ar.HandleInput(enemy.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(enemy.Position.X), SY: int16(enemy.Position.Y),
		DX: int16(sb.Position.X), DY: int16(sb.Position.Y),
	}), now)
	mulanAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()
	if sb.HP.Cmp(sbBefore) <= 0 {
		t.Fatalf("expected 383345 to absorb enemy basic attack and heal Shadowblade, before=%s after=%s", sbBefore.String(), sb.HP.String())
	}

	// Test 383343 (-50% heal reduction) on enemy.
	enemy.HP = pycompat.DecimalFromInt(1000)
	_, _ = enemy.RestoreHP(ar, pycompat.DecimalFromInt(200), enemy, now)
	if enemy.HP.Cmp(pycompat.DecimalFromInt(1100)) != 0 {
		t.Fatalf("expected 50%% heal reduction from 383343 (1000 + 100 = 1100), got %s", enemy.HP.String())
	}

	// ShiftAll during field and advance past 3s field end -> 383345/383342 expire cleanly.
	ar.ShiftAll(5_000)
	fc.Advance(5_000 * time.Millisecond)
	now = fc.Now().UnixMilli()
	mulanAdvanceTo(ar, fc, now+3100)
	now = fc.Now().UnixMilli()
	if sb.HasBuff(383345, now) || enemy.HasBuff(383342, now) {
		t.Fatalf("expected Space field buffs to expire after shifted 3000ms duration")
	}
}

func TestShadowbladeParityRLinkPullCleanseAndKillAssistShiftAll(t *testing.T) {
	cat := loadCatalogForTanks(t)
	ar, fc, sb, enemy := setupShadowbladeArena(t, nil)
	sAlly, _ := cat.TankStats(10000019, 5, 0)
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Position: geometry.IntPoint{X: 444, Y: 700},
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(ally, now)

	// Position enemy within 216px, cast R (slot 10).
	enemy.Position = geometry.IntPoint{X: 550, Y: 612}
	ar.HandleInput(sb.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	if !sb.HasBuff(383402, now) || !sb.HasBuff(383406, now) {
		t.Fatalf("expected 383402 shield and 383406 on Shadowblade after R hit")
	}
	if !enemy.HasBuff(383403, now) || !enemy.HasBuff(383404, now) || !enemy.HasBuff(383405, now) {
		t.Fatalf("expected link buffs 383403/383404/383405 on linked enemy")
	}

	// Test 383402 basic-attack absorb-to-HP shield!
	sb.HP = pycompat.DecimalFromInt(1500)
	sbBefore := sb.HP
	ar.HandleInput(enemy.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(enemy.Position.X), SY: int16(enemy.Position.Y),
		DX: int16(sb.Position.X), DY: int16(sb.Position.Y),
	}), now)
	mulanAdvanceTo(ar, fc, now+250)
	now = fc.Now().UnixMilli()
	if sb.HP.Cmp(sbBefore) <= 0 {
		t.Fatalf("expected 383402 to absorb enemy basic attack and heal Shadowblade")
	}

	// Periodic tick at +1000ms
	eBeforeTick := enemy.HP
	mulanAdvanceTo(ar, fc, now+800)
	now = fc.Now().UnixMilli()
	if enemy.HP.Cmp(eBeforeTick) >= 0 {
		t.Fatalf("expected periodic link tick at 1000ms")
	}

	// Snap link by moving enemy > 300px away -> pull + 383461 slow!
	enemy.Position = geometry.IntPoint{X: 800, Y: 612}
	mulanAdvanceTo(ar, fc, now+120)
	now = fc.Now().UnixMilli()
	if enemy.HasBuff(383403, now) || enemy.HasBuff(383404, now) {
		t.Fatalf("expected link buffs removed when snapped by distance > 300")
	}
	if enemy.Position.X >= 800 {
		t.Fatalf("expected enemy pulled toward Shadowblade, got X=%d", enemy.Position.X)
	}
	// Advance past pull duration (~100ms) -> 383461 slow applied.
	mulanAdvanceTo(ar, fc, now+150)
	now = fc.Now().UnixMilli()
	if !enemy.HasBuff(383461, now) {
		t.Fatalf("expected 383461 slow after link snap pull")
	}

	// Test Assist + ShiftAll: enemy has assist mark from R, pause 10000ms via ShiftAll, then ally kills enemy!
	ar.ShiftAll(10_000)
	fc.Advance(10_000 * time.Millisecond)
	now = fc.Now().UnixMilli()

	// Put E on 1 charge & Space on CD so we can observe 5% assist CD reduction + S1572!
	ar.HandleInput(sb.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 500, DY: 612,
	}), now)
	mulanAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()
	sb.SetCooldown(2, 383301, now+10000)
	sb.HP = pycompat.DecimalFromInt(1000)
	sb.MP = 50
	enemy.HP = pycompat.DecimalFromInt(10)
	ally.Damage(ar, enemy, pycompat.DecimalFromInt(500), arena.DamageOptions{School: combatmath.SchoolTrue}, now)
	if enemy.Alive {
		t.Fatalf("expected enemy to die to ally")
	}
	// 5% assist: +5% maxHP (~159.6 -> 1159.6), +5 MP (55), Space CD reduced by 5% (9500 remaining).
	if sb.MP != 55 {
		t.Fatalf("expected 5%% assist MP (+5 -> 55) after ShiftAll, got %d", sb.MP)
	}
	if sb.CooldownEnd(2)-now != 9500 {
		t.Fatalf("expected 5%% assist CD reduction on slot 2 (9500ms left), got %d", sb.CooldownEnd(2)-now)
	}

	// Wait for enemy respawn (5000ms) and test KILL inside R Cast emitting S1572 for slots 2, 10, 1!
	mulanAdvanceTo(ar, fc, now+5500)
	now = fc.Now().UnixMilli()
	// Ensure R is off CD.
	mulanAdvanceTo(ar, fc, now+5000)
	now = fc.Now().UnixMilli()
	enemy.Position = geometry.IntPoint{X: sb.Position.X + 80, Y: sb.Position.Y}
	enemy.HP = pycompat.DecimalFromInt(10)
	enemy.PKSafeUntil.Clear()
	enemy.RemoveBuffByTemplate(ar, 1, now)
	sb.SetCooldown(2, 383301, now+10000)
	sb.HP = pycompat.DecimalFromInt(1000)
	sb.MP = 40
	killPkts := ar.HandleInput(sb.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	if enemy.Alive {
		t.Fatalf("expected enemy killed by R cast")
	}
	if sb.MP != 55 {
		t.Fatalf("expected +15 MP on kill (40 -> 55), got %d", sb.MP)
	}
	if sb.CooldownEnd(2)-now != 8500 {
		t.Fatalf("expected 15%% kill CD reduction on slot 2 (8500ms left), got %d", sb.CooldownEnd(2)-now)
	}
	foundSlot2CD := false
	for _, p := range killPkts {
		if p.MsgID == protocol.MsgSBattleCooldown {
			ev, err := arena.DecodeCooldown(p.Payload)
			if err == nil && ev.OwnerID == uint32(sb.ID) && ev.Slot == 2 {
				foundSlot2CD = true
			}
		}
	}
	if !foundSlot2CD {
		t.Fatalf("expected S1572 for slot 2 emitted when kill happened inside R Cast")
	}
}

func TestShadowbladeParityBorrowedModeIsolation(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap: %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, _ := arena.NewArena(arena.ArenaConfig{
		MatchID: "sb-borrowed", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	sKak, _ := cat.TankStats(10000055, 5, 0)
	sEn, _ := cat.TankStats(10000019, 5, 0)
	host := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Kakashi", TankID: 10000055, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sKak, Behavior: &arena.BaseBehavior{},
	})
	enemy := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sEn, Behavior: &arena.BaseBehavior{},
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(host, now)
	ar.AddActor(enemy, now)

	donor := tanks.NewBehavior(10000108, cat).(*tanks.ShadowbladeBehavior)
	donor.SetBorrowedMode(true)
	host.MP = 100 // Must NOT scale borrowed Shadowblade factor (factor=1 in borrowed_e_rules.py).

	// Cast borrowed E (slot 1) -> must NOT install Charges on host slot 1.
	ok := donor.Cast(ar, host, arena.CastRequest{Slot: 1, Start: host.Position, Dest: enemy.Position}, now)
	if !ok {
		t.Fatalf("expected borrowed Shadowblade E Cast to succeed")
	}
	if cs, has := host.Cooldowns.Get(1); has && cs.Charges != nil {
		t.Fatalf("expected borrowed mode NOT to overwrite host slot 1 Charges")
	}
	// Advance 220ms for blink + 100ms 383205 basic-silence expiry -> 383203 applied, then cast slot 0 empowered basic.
	mulanAdvanceTo(ar, fc, now+220)
	now = fc.Now().UnixMilli()
	if !host.HasBuff(383203, now) {
		t.Fatalf("expected 383203 on host after borrowed blink")
	}
	host.Behavior = donor // allow FlightStep to route 383211 through donor HandleFlight
	host.HP = pycompat.DecimalFromInt(1000)
	host.SetCooldown(2, 330301, now+10000)
	enemy.Position = geometry.IntPoint{X: host.Position.X + 80, Y: host.Position.Y}
	enemy.HP = pycompat.DecimalFromInt(10)
	donor.Cast(ar, host, arena.CastRequest{Slot: 0, Start: host.Position, Dest: enemy.Position}, now)
	mulanAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()
	if enemy.Alive {
		t.Fatalf("expected borrowed empowered basic to kill low-HP enemy")
	}
	// Host must NOT receive Shadowblade's 15% kill heal/CD reduction or >100 MP in borrowed mode.
	if host.MP != 100 {
		t.Fatalf("expected host MP unchanged at 100 (capped) with no kill reward, got %d", host.MP)
	}
	if host.CooldownEnd(2) != now-200+10000 {
		t.Fatalf("expected host slot 2 CD unreduced in borrowed mode (%d), got %d", now-200+10000, host.CooldownEnd(2))
	}
	if host.HP.Cmp(pycompat.DecimalFromInt(1020)) > 0 {
		t.Fatalf("expected no 15%% kill heal in borrowed mode (only <=2.5 lifesteal), got HP=%s", host.HP.String())
	}
}
