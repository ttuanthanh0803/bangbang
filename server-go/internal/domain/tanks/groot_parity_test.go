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

func grootAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupGrootArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "groot-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1002, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sGroot, err := cat.TankStats(10000002, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000002): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Groot", TankID: 10000002, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sGroot, Loadout: loadout, Behavior: tanks.NewBehavior(10000002, cat),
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

type grootTestAbsorber struct {
	arena.BaseBehavior
	hits int
}

func (g *grootTestAbsorber) AbsorbProjectile(_ *arena.Arena, _ *arena.TankActor, proj *arena.FlightProjectile, _, _ geometry.Point, _, _ int64) bool {
	if proj.Kind == "bullet" && proj.SkillTemplate == 416201 {
		g.hits++
		return true
	}
	return false
}

func TestGrootBehaviorCapabilitiesCrystalCDRAndStealthAoE(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupGrootArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("GrootBehavior must implement HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := p1.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}

	cp, ok := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if !ok {
		t.Fatalf("GrootBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Stealth enemy to verify E explosion hits stealthed targets like Python actors.values().
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := p2.HP.String()

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+4800 {
		t.Fatalf("expected 20%% crystal CDR on slot 1 (%d), got %d", now+4800, cdEnd)
	}

	_ = grootAdvanceTo(ar, fc, now+600)
	if p2.HP.String() == hpBefore {
		t.Fatalf("expected Groot E explosion to damage stealthed enemy, HP stayed %s", hpBefore)
	}

	// Verify R (slot 10) initial lock-out CD is fixed 5000ms (not scaled by CDR),
	// drain ticks hit stealthed enemy, and post-drain CD is 8000 * 0.8 = 6400ms.
	hpBeforeDrain := p2.HP.String()
	now2 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now2)
	if cdEnd := p1.CooldownEnd(10); cdEnd != now2+5000 {
		t.Fatalf("expected unscaled 5000ms initial slot 10 CD (%d), got %d", now2+5000, cdEnd)
	}
	_ = grootAdvanceTo(ar, fc, now2+5000)
	if p2.HP.String() == hpBeforeDrain {
		t.Fatalf("expected Groot R drain to damage stealthed enemy, HP stayed %s", hpBeforeDrain)
	}
	if cdEnd := p1.CooldownEnd(10); cdEnd != now2+5000+6400 {
		t.Fatalf("expected 20%% crystal CDR on post-drain slot 10 (%d), got %d", now2+5000+6400, cdEnd)
	}
}

func TestGrootBasicAttackAndPassiveLifecycle(t *testing.T) {
	ar, fc, p1, p2 := setupGrootArena(t, nil)
	now := fc.Now().UnixMilli()

	if !p1.HasBuff(416101, now) {
		t.Fatalf("expected passive buff 416101 on spawn")
	}

	// Slot 0 basic attack deals energy damage (416100).
	hpEnemyBefore := new(apd.Decimal)
	hpEnemyBefore.Set(p2.HP)
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(p1.Position.X),
		SY:      int16(p1.Position.Y),
		DX:      int16(p2.Position.X),
		DY:      int16(p2.Position.Y),
	}), now)
	_ = grootAdvanceTo(ar, fc, now+600)
	if p2.HP.Cmp(hpEnemyBefore) >= 0 {
		t.Fatalf("expected Groot basic attack to deal damage: before=%s after=%s", hpEnemyBefore, p2.HP)
	}

	// Apply cleansable debuff (416202 silence) on Groot; hitting below 80% HP triggers passive.
	tNow := fc.Now().UnixMilli()
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 416202, SourceID: p2.ID}, tNow)
	var eightyPct apd.Decimal
	_ = ar.DecCtx.Mul(&eightyPct, p1.MaxHP, pycompat.MustDecimal("0.8"))
	p1.HP.Set(&eightyPct)

	// Zero-HP-loss hit should not trigger passive; real HP loss below 80% should.
	_, err := p2.Damage(ar, p1, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School: combatmath.SchoolTrue,
	}, tNow)
	if err != nil {
		t.Fatalf("Damage: %v", err)
	}
	if p1.HasBuff(416202, tNow) {
		t.Fatalf("expected Groot passive Cleanse to remove 416202")
	}
	if !p1.HasBuff(416102, tNow) || !p1.HasBuff(416105, tNow) || !p1.HasBuff(416104, tNow) {
		t.Fatalf("expected passive buffs 416102/416104/416105 active after trigger")
	}
	// Regrowth + speed buffs last 3000ms (overriding XML 5000ms).
	if !p1.HasBuff(416102, tNow+2999) || p1.HasBuff(416102, tNow+3000) {
		t.Fatalf("expected 416102 duration=3000ms")
	}
	if !p1.HasBuff(416105, tNow+2999) || p1.HasBuff(416105, tNow+3000) {
		t.Fatalf("expected 416105 duration=3000ms")
	}

	// Check 3 regrowth ticks at +1000, +2000, +3000ms and ShiftAll on passiveReadyAt.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	hpAfterTrigger := p1.HP.String()
	_ = grootAdvanceTo(ar, fc, tNow+5000+3000)
	if p1.HP.String() == hpAfterTrigger {
		t.Fatalf("expected passive regrowth ticks to restore HP after ShiftAll")
	}
	// Second hit before shifted 10s passiveReadyAt must NOT re-trigger.
	tMid := fc.Now().UnixMilli()
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 416202, SourceID: p2.ID}, tMid)
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(50), arena.DamageOptions{School: combatmath.SchoolTrue}, tMid)
	if !p1.HasBuff(416202, tMid) {
		t.Fatalf("expected passive still on 10s cooldown at +3s after ShiftAll")
	}
}

func TestGrootSlot1AbsorberAndExplosion(t *testing.T) {
	ar, fc, p1, p2 := setupGrootArena(t, nil)
	now := fc.Now().UnixMilli()

	// Replace enemy behavior with ProjectileAbsorber stub to verify Kind == "bullet" works.
	abs := &grootTestAbsorber{}
	p2.Behavior = abs
	p2.Position = geometry.IntPoint{X: 560, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 620, DY: 612,
	}), now)
	_ = grootAdvanceTo(ar, fc, now+600)
	if abs.hits != 1 {
		t.Fatalf("expected ProjectileAbsorber to intercept 416201 bullet, hits=%d", abs.hits)
	}

	// Without absorber, 416201 explodes on arrival, applies 416202/416203, spawns 416204 for 800ms.
	p2.Behavior = tanks.NewBehavior(10000019, ar.Catalog)
	t2 := now + 6000
	_ = grootAdvanceTo(ar, fc, t2)
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), t2)
	_ = pkts
	stepPkts := grootAdvanceTo(ar, fc, t2+500)
	if !p2.HasBuff(416202, t2+500) || !p2.HasBuff(416203, t2+500) {
		t.Fatalf("expected 416202 (silence) and 416203 (slow) after 416201 explosion")
	}
	found416204 := false
	for _, p := range stepPkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			found416204 = true
			break
		}
	}
	if !found416204 {
		t.Fatalf("expected S1556 spawn packet for object 416204 on 416201 explosion")
	}
}

func TestGrootSlot2FieldMarkShiftAllAndSkillAbsorb(t *testing.T) {
	ar, fc, p1, p2 := setupGrootArena(t, nil)
	now := fc.Now().UnixMilli()

	// Give enemy a defensive buff (416412 or 350302) to verify StripDefenses + 416315 rejection.
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 350302, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now)
	if !p2.HasBuff(350302, now) {
		t.Fatalf("precondition: expected 350302 on enemy")
	}

	// Cast Space centered at Groot's position (covers both Groot and Enemy at dist 76 <= 264).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now)

	// Lower Groot HP slightly to observe 1.95x heal and 416313 skill-damage absorb-to-heal.
	var halfHP apd.Decimal
	_ = ar.DecCtx.Mul(&halfHP, p1.MaxHP, pycompat.MustDecimal("0.5"))
	p1.HP.Set(&halfHP)

	// Advance past field_open (now+1000) and first field_tick.
	_ = grootAdvanceTo(ar, fc, now+1040)
	tOpen := fc.Now().UnixMilli()
	if !p1.HasBuff(416313, tOpen) {
		t.Fatalf("expected ally Groot to receive 416313 on field_open")
	}
	if p1.HP.Cmp(&halfHP) <= 0 {
		t.Fatalf("expected field_open 1.95x heal to raise Groot HP")
	}
	if p2.HasBuff(350302, tOpen) {
		t.Fatalf("expected field_open StripDefenses to remove 350302 from enemy")
	}
	if !p2.HasBuff(416315, tOpen) || !p2.HasBuff(416323, tOpen) || !p2.HasBuff(416324, tOpen) {
		t.Fatalf("expected 416315/416323/416324 on enemy inside field")
	}
	if _, applied := p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 350302, SourceID: p2.ID, DurationMS: 3000, HasDuration: true}, tOpen); applied {
		t.Fatalf("expected 416315/416323 to reject new defense buff")
	}

	// Verify 416313 absorbs non-basic skill damage and converts it to heal.
	hpBeforeSkill := new(apd.Decimal)
	hpBeforeSkill.Set(p1.HP)
	out, err := p2.Damage(ar, p1, pycompat.DecimalFromInt(200), arena.DamageOptions{
		School: combatmath.SchoolEnergy,
		Basic:  false,
	}, tOpen)
	if err != nil {
		t.Fatalf("Damage: %v", err)
	}
	if out.Applied || p1.HP.Cmp(hpBeforeSkill) <= 0 {
		t.Fatalf("expected 416313 to absorb skill damage into heal: applied=%v before=%s after=%s", out.Applied, hpBeforeSkill, p1.HP)
	}

	// Move enemy partway inside the field (e.g. 200px), validate deadline fields, ShiftAll(5000),
	// then move remaining >=160px to reach 360px threshold and trigger 25% current HP true damage.
	p2.Position = geometry.IntPoint{X: 720, Y: 612} // 200px step
	_ = grootAdvanceTo(ar, fc, tOpen+40)
	if !p2.HasBuff(416342, fc.Now().UnixMilli()) {
		t.Fatalf("expected movement_mark stage 2 buff (416342) at 200px")
	}
	if err := arena.ValidateNoUnregisteredTimeFields(p1.Behavior); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields failed during active mark: %v", err)
	}

	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)

	hpBeforePunish := new(apd.Decimal)
	hpBeforePunish.Set(p2.HP)
	p2.Position = geometry.IntPoint{X: 540, Y: 612} // +180px -> total 380px >= 360px
	_ = grootAdvanceTo(ar, fc, fc.Now().UnixMilli()+40)
	tPunish := fc.Now().UnixMilli()
	if !p2.HasBuff(416351, tPunish) || !p2.HasBuff(416352, tPunish) {
		t.Fatalf("expected 416351 (silence) and 416352 (slow) after 360px total movement post-ShiftAll")
	}
	var rawDmg, quantDmg, expectedHP apd.Decimal
	_ = ar.DecCtx.Mul(&rawDmg, hpBeforePunish, pycompat.MustDecimal("0.25"))
	_ = ar.DecCtx.QuantizeMilli(&quantDmg, &rawDmg)
	_ = ar.DecCtx.Sub(&expectedHP, hpBeforePunish, &quantDmg)
	if p2.HP.Cmp(&expectedHP) != 0 {
		t.Fatalf("expected 25%% current HP true damage: got HP=%s want=%s", p2.HP, &expectedHP)
	}
}

func TestGrootDrainBorrowRespawnAndDeathInterrupt(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupGrootArena(t, loadout)
	now := fc.Now().UnixMilli()

	baseEnemyAtk := new(apd.Decimal)
	baseEnemyAtk.Set(p2.CombatStat(ar, "iAttack", now))
	baseGrootAtk := new(apd.Decimal)
	baseGrootAtk.Set(p1.CombatStat(ar, "iAttack", now))

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now)
	_ = grootAdvanceTo(ar, fc, now+1000) // 2 drain ticks -> 2 stacks

	tMid := fc.Now().UnixMilli()
	if !p1.HasBuff(416412, tMid) || !p1.HasBuff(416413, tMid) || !p2.HasBuff(416415, tMid) || !p2.HasBuff(416416, tMid) {
		t.Fatalf("expected borrow buffs on Groot and enemy after drain ticks")
	}
	if p1.CombatStat(ar, "iAttack", tMid).Cmp(baseGrootAtk) <= 0 {
		t.Fatalf("expected Groot iAttack to increase from stat loan")
	}
	loanedEnemyAtk := new(apd.Decimal)
	loanedEnemyAtk.Set(p2.CombatStat(ar, "iAttack", tMid))
	if loanedEnemyAtk.Cmp(baseEnemyAtk) >= 0 {
		t.Fatalf("expected enemy iAttack to decrease from stat loan: base=%s loaned=%s", baseEnemyAtk, loanedEnemyAtk)
	}

	// Simulate Groot death (with active field too) and fast respawn within 2000ms loan window.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), tMid)
	p1.RespawnDelayMS = 500
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(999999), arena.DamageOptions{School: combatmath.SchoolTrue}, tMid)
	if p1.Alive {
		t.Fatalf("expected Groot to die from lethal damage")
	}
	if cdEnd := p1.CooldownEnd(10); cdEnd != tMid+6400 {
		t.Fatalf("expected Interrupt to set slot 10 CDR (%d), got %d", tMid+6400, cdEnd)
	}
	_ = grootAdvanceTo(ar, fc, tMid+600)
	if !p1.Alive {
		t.Fatalf("expected Groot to respawn after 500ms")
	}
	tResp := fc.Now().UnixMilli()
	if !p2.HasBuff(416416, tResp) {
		t.Fatalf("precondition: enemy should still have 416416 after Groot respawn")
	}
	// Target's stat loan debuff must persist until 2000ms expiry even if Groot respawned!
	if got := p2.CombatStat(ar, "iAttack", tResp); got.Cmp(loanedEnemyAtk) != 0 {
		t.Fatalf("expected enemy iAttack loan debuff to persist across Groot respawn: got=%s want=%s", got, loanedEnemyAtk)
	}
	// Groot's own positive loan buffs were cleared on death so Groot is back at base attack.
	if got := p1.CombatStat(ar, "iAttack", tResp); got.Cmp(baseGrootAtk) != 0 {
		t.Fatalf("expected Groot iAttack back to base after respawn: got=%s want=%s", got, baseGrootAtk)
	}
}
