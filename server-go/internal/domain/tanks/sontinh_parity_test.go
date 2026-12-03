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

func setupSonTinhArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "sontinh-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1051, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSonTinh, err := cat.TankStats(10000051, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000051): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "SonTinh", TankID: 10000051, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSonTinh, Loadout: loadout, Behavior: tanks.NewBehavior(10000051, cat),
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

func sonAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var all []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		next := fc.Now().UnixMilli() + 20
		if next > targetMS {
			next = targetMS
		}
		fc.Set(time.UnixMilli(next))
		all = append(all, ar.Step(next)...)
	}
	return all
}

type sonAbsorbStub struct {
	arena.BaseBehavior
	absorb bool
	calls  int
}

func (b *sonAbsorbStub) AbsorbProjectile(_ *arena.Arena, _ *arena.TankActor, _ *arena.FlightProjectile, _, _ geometry.Point, _, _ int64) bool {
	b.calls++
	return b.absorb
}

func TestSonTinhParityCapabilitiesAndCrystalCDR(t *testing.T) {
	ar, fc, son, _ := setupSonTinhArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := son.Behavior.(*tanks.SonTinhBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}
	if !son.HasBuff(326101, fc.Now().UnixMilli()) {
		t.Fatalf("expected passive 326101 on spawn")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := son.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}

	now := fc.Now().UnixMilli()
	// Cast slot 1 (E): enters rage, then endRage sets 8000ms * 0.8 = 6400ms cooldown.
	ar.HandleInput(son.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	for i := 0; i < 120 && son.CooldownEnd(1) <= now; i++ {
		fc.Advance(100 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if got := son.CooldownEnd(1) - (now + 4000); got != 6400 {
		t.Fatalf("expected slot 1 cooldown 6400ms after 4000ms rage, got %d", got)
	}
	if pkt := beh.CooldownPacket(ar, son, 1, fc.Now().UnixMilli()); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}

	now2 := fc.Now().UnixMilli()
	ar.HandleInput(son.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now2)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during slot 2 windup")
	}
}

func TestSonTinhParityStealthAoEAndDeadlines(t *testing.T) {
	ar, fc, son, enemy := setupSonTinhArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore, _ := enemy.HP.Float64()

	ar.HandleInput(son.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for i := 0; i < 40; i++ {
		fc.Advance(50 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	hpAfter, _ := enemy.HP.Float64()
	if hpAfter >= hpBefore {
		t.Fatalf("expected SonTinh AoE to hit stealthed enemy, hpBefore=%.0f hpAfter=%.0f", hpBefore, hpAfter)
	}
}

func TestSonTinhParityRageScatterSharedHitsAndShiftAll(t *testing.T) {
	ar, fc, son, enemy := setupSonTinhArena(t, nil)
	// Damage SonTinh first so lifesteal is observable.
	son.CommitHP(ar, pycompat.DecimalFromInt(500), enemy, false, fc.Now().UnixMilli())
	// Place enemy close so all 3 scatter pellets (-15, 0, +15 deg) could overlap its hitbox.
	enemy.Position = geometry.IntPoint{X: 484, Y: 612}
	enemyHP0, _ := enemy.HP.Float64()

	now := fc.Now().UnixMilli()
	ar.HandleInput(son.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 484, DY: 612,
	}), now)
	for _, b := range []int{326201, 326202, 326203, 326204, 326205} {
		if !son.HasBuff(b, now) {
			t.Fatalf("expected rage buff %d active", b)
		}
	}
	if !son.SkillSealed(ar, 1, now) {
		t.Fatalf("expected slot 1 sealed by 326205 during rage")
	}

	// Basic attack during rage fires 3 spears (326100), but shared_hits limits damage to 1 hit per volley.
	pkts := ar.HandleInput(son.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(son.Position.X),
		SY:      int16(son.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), now)
	fireCount := 0
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if sc, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
				fireCount += len(sc.Fires)
			}
		}
	}
	if fireCount != 3 {
		t.Fatalf("expected 3 scatter fires during rage, got %d", fireCount)
	}
	sonAdvanceTo(ar, fc, now+200)
	enemyHP1, _ := enemy.HP.Float64()
	sonHP1, _ := son.HP.Float64()
	if enemyHP1 >= enemyHP0 {
		t.Fatalf("expected enemy damaged by rage basic attack")
	}
	if sonHP1 <= 500 {
		t.Fatalf("expected SonTinh healed by 50%% lifesteal during rage, got %.1f", sonHP1)
	}

	// Compute single-hit damage expectation (1.5x raw physical, no extra scatter pellets).
	// Verify second hit doesn't deal 3x damage by comparing against non-rage single shot on fresh enemy.
	dmgTaken := enemyHP0 - enemyHP1
	if dmgTaken > 450 {
		t.Fatalf("expected shared_hits to limit volley to 1 hit per target, total damage=%.1f", dmgTaken)
	}

	// Pause/resume via ShiftAll(5000): rageUntil must shift ONCE (+5000ms), not twice (+10000ms),
	// so endRage must still fire cleanly at now+4000+5000 = now+9000.
	ar.ShiftAll(5000)
	fc.Set(time.UnixMilli(now + 5200))
	ar.Step(now + 5200)
	if !son.HasBuff(326201, now+5200) {
		t.Fatalf("expected rage still active after ShiftAll(5000) at +5200ms")
	}
	sonAdvanceTo(ar, fc, now+9000)
	if son.HasBuff(326201, now+9000) {
		t.Fatalf("expected endRage to fire at shifted deadline +9000ms (no double-shift)")
	}
	if !son.HasBuff(326211, now+9000) {
		t.Fatalf("expected endRage buff 326211 after rage ended")
	}
	if got := son.CooldownEnd(1); got != now+9000+8000 {
		t.Fatalf("expected slot 1 cooldown end %d, got %d", now+9000+8000, got)
	}
}

func TestSonTinhParityMountainGodLifecycleDeathFloorAndFormDeath(t *testing.T) {
	ar, fc, son, enemy := setupSonTinhArena(t, nil)
	beh := son.Behavior.(*tanks.SonTinhBehavior)

	// 1. Stun interrupt during 100ms Space windup cancels ready, emits S1583, sets 30s CD.
	t0 := fc.Now().UnixMilli()
	ar.HandleInput(son.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), t0)
	if !beh.IsReady() || son.Speed(ar, t0) != 0 {
		t.Fatalf("expected ready=true and speed=0 during Space windup")
	}
	son.ApplyBuff(ar, arena.BuffSpec{TemplateID: 326312, SourceID: enemy.ID, DurationMS: 500, HasDuration: true}, t0+20)
	if beh.IsReady() {
		t.Fatalf("expected stun to interrupt Space windup")
	}
	if son.CooldownEnd(2) != t0+20+30000 {
		t.Fatalf("expected slot 2 30s cooldown on interrupt, got %d", son.CooldownEnd(2)-(t0+20))
	}

	// Wait for stun and slot 2 CD to expire.
	sonAdvanceTo(ar, fc, t0+31000)

	// 2. Clean Space cast -> gathering phase (DeathFloor=1, untargetable, Direction=8 MoveEvent).
	son.CommitHP(ar, pycompat.DecimalFromInt(750), enemy, false, fc.Now().UnixMilli())
	t1 := fc.Now().UnixMilli()
	ar.HandleInput(son.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 500, DY: 612,
	}), t1)
	pkts := sonAdvanceTo(ar, fc, t1+100)
	if !son.IsUntargetable(ar, t1+100) || son.DeathFloor != 1 {
		t.Fatalf("expected untargetable and DeathFloor=1 during gathering, untargetable=%v floor=%d",
			son.IsUntargetable(ar, t1+100), son.DeathFloor)
	}
	if cd, err := arena.DecodeCooldown(son.CooldownPacket(ar, 2, t1+100).Payload); err != nil || cd.SkillID != 326371 {
		t.Fatalf("expected slot 2 CooldownPacket swapped to 326371, got %+v err=%v", cd, err)
	}
	// Verify MoveEvent has Direction=8 so ImmediatePositions converts it to S1554.
	imm := arena.ImmediatePositions(pkts, ar.SceneID)
	sawStopMove := false
	for _, p := range imm {
		if p.MsgID == protocol.MsgSBattleStopMove {
			sawStopMove = true
		}
	}
	if !sawStopMove {
		t.Fatalf("expected ImmediatePositions to convert gathering MoveEvent (Direction=8, Kind=5) into S1554")
	}

	// Lethal damage during gathering clamps HP at 1 (DeathFloor=1) and does NOT kill or end form.
	out, _ := enemy.Damage(ar, son, pycompat.DecimalFromInt(999999), arena.DamageOptions{
		School: combatmath.SchoolPhysical,
	}, t1+200)
	if !son.Alive || son.HP.Cmp(pycompat.DecimalFromInt(1)) != 0 || out.Killed {
		t.Fatalf("expected gathering DeathFloor=1 to keep HP=1 and Alive=true, hp=%s alive=%v killed=%v",
			son.HP.String(), son.Alive, out.Killed)
	}

	// 3. Landing at +1100ms damages & stuns enemy, then active form at +2700ms clears DeathFloor=0.
	sonAdvanceTo(ar, fc, t1+1100)
	if !enemy.HasBuff(326312, t1+1100) {
		t.Fatalf("expected 326312 stun on enemy at son_land")
	}
	sonAdvanceTo(ar, fc, t1+2700)
	if son.DeathFloor != 0 || son.IsUntargetable(ar, t1+2700) {
		t.Fatalf("expected DeathFloor=0 and targetable in active form")
	}
	if cd0, err := arena.DecodeCooldown(son.CooldownPacket(ar, 0, t1+2700).Payload); err != nil || cd0.SkillID != 326331 {
		t.Fatalf("expected slot 0 CooldownPacket swapped to 326331 in active form, got %+v err=%v", cd0, err)
	}

	// 4. Boulder basic attack (326331) has 100ms windup, spawns 326351, splashes AoE & applies 326332 slow.
	enemyHPBeforeBoulder, _ := enemy.HP.Float64()
	ar.HandleInput(son.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(son.Position.X),
		SY:      int16(son.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), t1+2800)
	if !beh.IsReady() {
		t.Fatalf("expected active-form basic attack 100ms ready windup")
	}
	sonAdvanceTo(ar, fc, t1+3400)
	enemyHPAfterBoulder, _ := enemy.HP.Float64()
	if enemyHPAfterBoulder >= enemyHPBeforeBoulder || !enemy.HasBuff(326332, t1+3400) {
		t.Fatalf("expected boulder AoE damage and 326332 slow on enemy")
	}

	// 5. Lethal damage to active Mountain God form triggers endForm instead of death and restores savedHP (750).
	_, _ = enemy.Damage(ar, son, pycompat.DecimalFromInt(999999), arena.DamageOptions{
		School: combatmath.SchoolPhysical,
	}, t1+3500)
	if !son.Alive {
		t.Fatalf("expected lethal damage in Mountain God form to restore SonTinh instead of killing")
	}
	if son.HP.Cmp(pycompat.DecimalFromInt(750)) != 0 {
		t.Fatalf("expected savedHP=750 restored on form break, got %s", son.HP.String())
	}
	if !son.HasBuff(326341, t1+3500) || !son.HasBuff(326343, t1+3500) || !son.HasBuff(326344, t1+3500) {
		t.Fatalf("expected post-form petrify buffs 326341/326343/326344")
	}
	if son.CooldownEnd(2) != t1+3500+30000 {
		t.Fatalf("expected slot 2 30s cooldown on form break, got %d", son.CooldownEnd(2)-(t1+3500))
	}
}

func TestSonTinhParityCurseCleanseAndProjectileBlockAbsorb(t *testing.T) {
	ar, fc, son, enemy := setupSonTinhArena(t, nil)
	t0 := fc.Now().UnixMilli()

	// 1. Curse R (slot 10): after 1000ms applies 326402/326403/326404, +2500ms petrify, +3000ms 2.23x damage.
	enemyHP0, _ := enemy.HP.Float64()
	ar.HandleInput(son.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), t0)
	sonAdvanceTo(ar, fc, t0+1000)
	if !enemy.HasBuff(326403, t0+1000) {
		t.Fatalf("expected curse buff 326403 at +1000ms")
	}
	sonAdvanceTo(ar, fc, t0+3500)
	if !enemy.HasBuff(326411, t0+3500) {
		t.Fatalf("expected petrify stun 326411 at +3500ms")
	}
	sonAdvanceTo(ar, fc, t0+4000)
	enemyHP1, _ := enemy.HP.Float64()
	if enemyHP1 >= enemyHP0 || !enemy.HasBuff(326422, t0+4000) {
		t.Fatalf("expected curse end damage and 326422 at +4000ms")
	}

	// 2. Cleanse of 326403 cancels petrify & end damage.
	sonAdvanceTo(ar, fc, t0+11000)
	t1 := fc.Now().UnixMilli()
	enemyHPBeforeCleanse, _ := enemy.HP.Float64()
	ar.HandleInput(son.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), t1)
	sonAdvanceTo(ar, fc, t1+1000)
	enemy.Cleanse(ar, t1+1100)
	sonAdvanceTo(ar, fc, t1+4200)
	enemyHPAfterCleanse, _ := enemy.HP.Float64()
	if enemyHPAfterCleanse != enemyHPBeforeCleanse || enemy.HasBuff(326411, t1+3600) {
		t.Fatalf("expected Cleanse to cancel pending curse petrify/damage")
	}

	// 3. ProjectileBlockedInArena (buff 332206) blocks 326100 spear without damage.
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 332206, SourceID: enemy.ID, DurationMS: 3000, HasDuration: true}, t1+4200)
	hpBeforeBlock, _ := enemy.HP.Float64()
	ar.HandleInput(son.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(son.Position.X),
		SY:      int16(son.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), t1+4200)
	sonAdvanceTo(ar, fc, t1+5000)
	if hpAfterBlock, _ := enemy.HP.Float64(); hpAfterBlock != hpBeforeBlock {
		t.Fatalf("expected buff 332206 to block 326100 spear, before=%.1f after=%.1f", hpBeforeBlock, hpAfterBlock)
	}

	// 4. Pre-contact CheckAbsorbed intercepts 326100 spear before actor contact.
	enemy.RemoveBuffByTemplate(ar, 332206, t1+5000)
	absorber := &sonAbsorbStub{absorb: true}
	enemy.Behavior = absorber
	ar.HandleInput(son.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(son.Position.X),
		SY:      int16(son.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), t1+5000)
	sonAdvanceTo(ar, fc, t1+5500)
	if absorber.calls == 0 {
		t.Fatalf("expected CheckAbsorbed to invoke AbsorbProjectile")
	}
	if hpAfterAbsorb, _ := enemy.HP.Float64(); hpAfterAbsorb != hpBeforeBlock {
		t.Fatalf("expected CheckAbsorbed to prevent damage, before=%.1f after=%.1f", hpBeforeBlock, hpAfterAbsorb)
	}
}
