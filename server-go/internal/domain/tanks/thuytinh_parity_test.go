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

func setupThuyTinhArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "thuytinh-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1079, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sTT, err := cat.TankStats(10000079, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000079): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "ThuyTinh", TankID: 10000079, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sTT, Loadout: loadout, Behavior: tanks.NewBehavior(10000079, cat),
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

func TestThuyTinhParityCapabilitiesCrystalCDRAndRejectedSlot0(t *testing.T) {
	ar, fc, tt, _ := setupThuyTinhArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := tt.Behavior.(*tanks.ThuyTinhBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}

	now := fc.Now().UnixMilli()
	// Rejected slot 0 (start == dest) must preserve stealth 358902.
	tt.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: tt.ID, DurationMS: 5000, HasDuration: true}, now)
	ar.HandleInput(tt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now)
	if !tt.HasBuff(358902, now) {
		t.Fatalf("expected rejected slot 0 cast to preserve stealth")
	}

	// Cast slot 10 (R): 6000ms * 0.8 = 4800ms crystal CDR.
	ar.HandleInput(tt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if tt.CooldownEnd(10)-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on R (4800), got %d", tt.CooldownEnd(10)-now)
	}

	// Cast slot 2 (Space): IsReady() during 50ms windup, 25000ms * 0.8 = 20000ms crystal CDR.
	ar.HandleInput(tt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during slot 2 windup")
	}
	if tt.CooldownEnd(2)-now != 20000 {
		t.Fatalf("expected 20%% crystal CDR on Space (20000), got %d", tt.CooldownEnd(2)-now)
	}
	if pkt := beh.CooldownPacket(ar, tt, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}

func TestThuyTinhParityBasicMarksFreezeImmunityAndRBonus(t *testing.T) {
	ar, fc, tt, enemy := setupThuyTinhArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.HP = pycompat.DecimalFromInt(5000)
	enemy.MaxHP = pycompat.DecimalFromInt(5000)

	expectedStages := []int{353200, 353201, 353202, 353204}
	for shot := 0; shot < 4; shot++ {
		tShot := now + int64(shot)*1000
		ar.HandleInput(tt.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
		}), tShot)
		ar.Step(tShot + 200)
		wantMark := expectedStages[shot]
		if !enemy.HasBuff(wantMark, tShot+200) {
			t.Fatalf("shot %d: expected mark buff %d on enemy", shot+1, wantMark)
		}
	}

	// 5th basic hit triggers freeze (353205, 353401, 353403) and clears stage 4 mark.
	t5 := now + 4000
	ar.HandleInput(tt.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), t5)
	ar.Step(t5 + 200)
	for _, b := range []int{353205, 353401, 353403} {
		if !enemy.HasBuff(b, t5+200) {
			t.Fatalf("expected freeze/immunity buff %d after 5th mark", b)
		}
	}
	if enemy.HasBuff(353204, t5+200) {
		t.Fatalf("expected stage 4 mark 353204 cleared on freeze")
	}

	// 6th basic hit during 353403 immunity must NOT apply stage 1 mark.
	t6 := now + 5000
	ar.HandleInput(tt.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), t6)
	ar.Step(t6 + 200)
	if enemy.HasBuff(353200, t6+200) {
		t.Fatalf("expected freeze immunity 353403 to block mark 353200")
	}

	// Cast R (slot 10) on frozen enemy: deals base 1.75x + extra 2.25x + 15% missing HP, resets R CD.
	tR1 := t6 + 250
	hpBeforeR1 := enemy.HP.Text('f')
	ar.HandleInput(tt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), tR1)
	if tt.CooldownEnd(10) != tR1 {
		t.Fatalf("expected R cooldown cleared on frozen enemy (%d), got %d", tR1, tt.CooldownEnd(10))
	}
	if !enemy.HasBuff(353300, tR1) || !enemy.HasBuff(353601, tR1) {
		t.Fatalf("expected R buffs 353300 and 353601 on frozen enemy")
	}
	hpAfterR1 := enemy.HP.Text('f')
	if hpAfterR1 == hpBeforeR1 {
		t.Fatalf("expected R damage to reduce enemy HP")
	}

	// Cast R a second time during the SAME freeze: must NOT trigger bonus damage or reset R CD.
	tR2 := tR1 + 50
	ar.HandleInput(tt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), tR2)
	if tt.CooldownEnd(10) != tR2+6000 {
		t.Fatalf("expected 2nd R on same freeze to keep 6000ms CD (%d), got %d", tR2+6000, tt.CooldownEnd(10))
	}
	var d1, d2, b1, a1, a2 = new(apd.Decimal), new(apd.Decimal), pycompat.MustDecimal(hpBeforeR1), pycompat.MustDecimal(hpAfterR1), enemy.HP
	_ = ar.DecCtx.Sub(d1, b1, a1)
	_ = ar.DecCtx.Sub(d2, a1, a2)
	if d2.Cmp(d1) >= 0 {
		t.Fatalf("expected 2nd R damage (%s) < 1st R bonus damage (%s)", d2.Text('f'), d1.Text('f'))
	}
}

func TestThuyTinhParityEWallPushMotionClipMoveEventAndRecast(t *testing.T) {
	ar, fc, tt, enemy := setupThuyTinhArena(t, nil)
	cat := loadCatalogForTanks(t)
	sWalk, _ := cat.TankStats(10000019, 5, 0)
	walker := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Walker", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 490, Y: 612},
		Stats: sWalk, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(walker, now)

	// Start walker dashing east across x=600 (where the wall will spawn).
	walker.SetMotion(ar, geometry.Point{X: 490, Y: 612}, geometry.Point{X: 700, Y: 612}, 200, 3, 1, now)
	// Place enemy directly at wall center (600, 612) to test damage + 2 marks + push.
	enemy.Position = geometry.IntPoint{X: 600, Y: 612}
	enemyHPBefore := enemy.HP.Text('f')

	_ = ar.FlushPackets()
	ePkts := ar.HandleInput(tt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now+20)

	if enemy.HP.Text('f') == enemyHPBefore {
		t.Fatalf("expected E wall formation to damage enemy at wall center")
	}
	if !enemy.HasBuff(353201, now+20) {
		t.Fatalf("expected E wall formation to apply 2 marks (353201)")
	}
	if enemy.Position == (geometry.IntPoint{X: 600, Y: 612}) {
		t.Fatalf("expected enemy at wall center to be pushed out")
	}
	if !tt.HasBuff(353501, now+20) {
		t.Fatalf("expected 353501 recast buff on ThuyTinh")
	}
	beh := tt.Behavior.(*tanks.ThuyTinhBehavior)
	if len(beh.WaterWallRects(now+20)) == 0 {
		t.Fatalf("expected active WaterWallRects")
	}

	// Verify MoveEvent emitted for both pushed enemy (Kind=5) and clipped walker (Direction=8, Kind=1).
	var sawPushMove, sawClippedWalker bool
	for _, pkt := range ePkts {
		if pkt.MsgID != protocol.MsgSBattleScene {
			continue
		}
		sc, err := arena.DecodeSceneUpdate(pkt.Payload)
		if err != nil {
			continue
		}
		for _, mv := range sc.Moves {
			if mv.Owner == uint32(enemy.ID) && mv.Kind == 5 {
				sawPushMove = true
			}
			if mv.Owner == uint32(walker.ID) && mv.Direction == 8 && mv.Kind == 1 && mv.X < 700 {
				sawClippedWalker = true
			}
		}
	}
	if !sawPushMove {
		t.Fatalf("expected Kind=5 MoveEvent for pushed enemy")
	}
	if !sawClippedWalker {
		t.Fatalf("expected Direction=8 Kind=1 MoveEvent for clipped walker motion across new water wall")
	}

	// ShiftAll +5000ms while water wall is active: wall must still exist at now+5020+3000.
	ar.ShiftAll(5000)
	if err := arena.ValidateNoUnregisteredTimeFields(tt); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields: %v", err)
	}
	if len(beh.WaterWallRects(now+7000)) == 0 {
		t.Fatalf("expected ShiftAll(5000) to preserve water wall at now+7000")
	}

	// Recast E (slot 1) to cancel wall.
	cdBefore := beh.CooldownPacket(ar, tt, 1, now+7000)
	evBefore, _ := arena.DecodeCooldown(cdBefore.Payload)
	if evBefore.SkillID != 353501 || evBefore.EndMS != 0 {
		t.Fatalf("expected slot 1 cooldown override 353501 end=0 while wall active, got %+v", evBefore)
	}

	ar.HandleInput(tt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now+7100)
	if len(beh.WaterWallRects(now+7100)) != 0 {
		t.Fatalf("expected recast E to remove water wall")
	}
	if tt.HasBuff(353501, now+7100) {
		t.Fatalf("expected 353501 buff removed after wall cancel")
	}
	cdAfter := beh.CooldownPacket(ar, tt, 1, now+7100)
	evAfter, _ := arena.DecodeCooldown(cdAfter.Payload)
	if evAfter.SkillID != 353201 {
		t.Fatalf("expected slot 1 skill restored to 353201 after cancel, got %d", evAfter.SkillID)
	}
}

func TestThuyTinhParitySpaceWindupSealInterruptAndWhirlpool(t *testing.T) {
	ar, fc, tt, enemy := setupThuyTinhArena(t, nil)
	now := fc.Now().UnixMilli()
	beh := tt.Behavior.(*tanks.ThuyTinhBehavior)

	// 1. Windup interrupted by silence (353... or generic silence) emits 1583 (353301) and aborts shot.
	ar.FlushPackets()
	ar.HandleInput(tt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() || !tt.Blocked(ar, "attack", now) || tt.Speed(ar, now) != 0 {
		t.Fatalf("expected ready state blocking attack and setting speed=0")
	}
	tt.ApplyBuff(ar, arena.BuffSpec{TemplateID: 20001, SourceID: enemy.ID, EffectType: 66, Harmful: true, DurationMS: 500, HasDuration: true}, now+20)
	stepPkts := ar.Step(now + 20)
	if beh.IsReady() {
		t.Fatalf("expected silence during Update to interrupt ready state")
	}
	var sawInterrupt bool
	for _, pkt := range stepPkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			iv, err := arena.DecodeInterrupt(pkt.Payload)
			if err == nil && iv.OwnerID == uint32(tt.ID) && iv.SkillID == 353301 {
				sawInterrupt = true
			}
		}
	}
	if !sawInterrupt {
		t.Fatalf("expected S1583 interrupt packet for 353301")
	}

	// Step past silence + cooldown, cast Space cleanly.
	tCast := now + 26000
	tt.HP = pycompat.DecimalFromInt(1000)
	enemy.HP = pycompat.DecimalFromInt(5000)
	enemy.MaxHP = pycompat.DecimalFromInt(5000)
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	ar.Step(tCast)
	ar.HandleInput(tt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), tCast)
	// Step 50ms windup -> fires 353301; +700ms -> lands and creates whirlpool.
	ar.Step(tCast + 750)
	if beh.IsReady() {
		t.Fatalf("expected ready cleared after 50ms windup")
	}

	// ShiftAll +2000ms mid-whirlpool before first 500ms tick (at tCast+750+500 = tCast+1250).
	ar.ShiftAll(2000)
	if err := arena.ValidateNoUnregisteredTimeFields(tt); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields after Space ShiftAll: %v", err)
	}
	// Run through all 8 ticks (shifted to +3250 .. +6750).
	ar.Step(tCast + 7000)
	if enemy.HP.Cmp(pycompat.DecimalFromInt(5000)) >= 0 {
		t.Fatalf("expected whirlpool ticks to damage enemy")
	}
	if tt.HP.Cmp(pycompat.DecimalFromInt(1000)) <= 0 {
		t.Fatalf("expected whirlpool ticks to heal ThuyTinh inside 288px")
	}
	if !enemy.HasBuff(353304, tCast+7000) {
		t.Fatalf("expected stacking slow buff 353304 on enemy during whirlpool")
	}
}

func TestThuyTinhParityIceHeartCommitHPLethalSaveShieldBreakLifestealAndVoluntaryBreak(t *testing.T) {
	ar, fc, tt, enemy := setupThuyTinhArena(t, nil)
	now := fc.Now().UnixMilli()
	beh := tt.Behavior.(*tanks.ThuyTinhBehavior)

	// Give ThuyTinh a shield of 50 HP (so lethal 5000 HP hit breaks shield AND triggers Ice Heart).
	tt.RespawnDelayMS = 1000
	tt.HP = pycompat.DecimalFromInt(100)
	tt.AddBuffShield(ar, 363102, pycompat.DecimalFromInt(50), tt, 5000, true, now)
	enemy.HP = pycompat.DecimalFromInt(1000)
	enemy.MaxHP = pycompat.DecimalFromInt(3000)
	ar.FlushPackets()

	// Enemy deals 5000 lethal damage with 20% lifesteal and critical=true.
	// Using OnBeforeCommitHP (instead of PreventLethalHit) ensures shield break, lifesteal, and S1605 credit run.
	_, err := enemy.Damage(ar, tt, pycompat.DecimalFromInt(5000), arena.DamageOptions{
		School:    combatmath.SchoolPhysical,
		Lifesteal: pycompat.MustDecimal("0.2"),
		Critical:  true,
	}, now)
	if err != nil {
		t.Fatalf("Damage: %v", err)
	}

	if !tt.Alive || tt.HP.Cmp(pycompat.DecimalFromInt(1)) != 0 {
		t.Fatalf("expected Ice Heart to keep ThuyTinh alive at 1 HP, got alive=%v hp=%s", tt.Alive, tt.HP.Text('f'))
	}
	if len(tt.Shields) != 0 || tt.HasBuff(363102, now) {
		t.Fatalf("expected shield 363102 to be broken/consumed on lethal hit")
	}
	if enemy.HP.Cmp(pycompat.DecimalFromInt(1000)) <= 0 {
		t.Fatalf("expected attacker lifesteal to heal enemy on lethal hit (hp=%s)", enemy.HP.Text('f'))
	}
	for _, b := range []int{353121, 353122, 353123, 353125, 353124} {
		if !tt.HasBuff(b, now) {
			t.Fatalf("expected Ice Heart buff %d active", b)
		}
	}
	if !beh.CCImmune(ar, tt, true, now) || tt.Speed(ar, now) != 0 {
		t.Fatalf("expected CC immunity and speed=0 during ice")
	}
	if !beh.RejectBuff(ar, tt, arena.BuffSpec{SourceID: enemy.ID}, now) {
		t.Fatalf("expected enemy buff rejected during ice")
	}
	// Verify S1605 combat text carries enemy creditID.
	var sawCredit bool
	for _, pkt := range ar.FlushPackets() {
		if pkt.MsgID == protocol.MsgSBattleCombatText {
			evs, err := arena.DecodeCombatTextList(pkt.Payload)
			if err == nil {
				for _, ev := range evs {
					if ev.TargetID == uint32(tt.ID) && ev.CreditID == uint32(enemy.ID) && ev.DeltaHP < 0 {
						sawCredit = true
					}
				}
			}
		}
	}
	if !sawCredit {
		t.Fatalf("expected S1605 combat text with enemy credit")
	}

	// Step 2000ms -> 4 heal ticks (4 * 3.75% = 15% MaxHP) + ice ends + 353131 applied.
	ar.Step(now + 2000)
	if tt.HasBuff(353121, now+2000) || !tt.HasBuff(353131, now+2000) {
		t.Fatalf("expected ice 353121 removed and 353131 applied at +2000ms")
	}
	if tt.HP.Cmp(pycompat.DecimalFromInt(100)) <= 0 {
		t.Fatalf("expected 4x 3.75%% heals during 2s ice, hp=%s", tt.HP.Text('f'))
	}

	// Second lethal hit while 15s passive CD active -> ThuyTinh dies.
	_, _ = enemy.Damage(ar, tt, pycompat.DecimalFromInt(99999), arena.DamageOptions{School: combatmath.SchoolTrue}, now+3000)
	if tt.Alive {
		t.Fatalf("expected lethal hit during 15s Ice Heart CD to kill ThuyTinh")
	}

	// Respawn, advance past 15s passive CD, trigger Ice Heart again, and voluntarily cancel by casting R (slot 10).
	ar.Step(now + 20000)
	if !tt.Alive {
		t.Fatalf("expected ThuyTinh respawned by +20000ms")
	}
	tIce2 := now + 20000
	_, _ = enemy.Damage(ar, tt, pycompat.DecimalFromInt(99999), arena.DamageOptions{School: combatmath.SchoolPhysical}, tIce2)
	if !tt.Alive || !tt.HasBuff(353121, tIce2) {
		t.Fatalf("expected Ice Heart to trigger again after 15s CD")
	}
	// Slot 0 must be sealed by 353125, while slot 10 (R) is allowed and breaks ice early!
	if !tt.SkillSealed(ar, 0, tIce2+100) || tt.SkillSealed(ar, 10, tIce2+100) {
		t.Fatalf("expected slot 0 sealed and slot 10 unsealed during Ice Heart")
	}
	ar.HandleInput(tt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), tIce2+100)
	if tt.HasBuff(353121, tIce2+100) || !tt.HasBuff(353131, tIce2+100) {
		t.Fatalf("expected casting R during Ice Heart to break ice early and apply 353131")
	}
}

func TestThuyTinhParityKakashiBorrowedESuppressesMark(t *testing.T) {
	ar, p1, p2, _ := setupKakashiDuelArena(t, 10000079)
	p2.Position = geometry.IntPoint{X: 600, Y: 612}
	p2HPBefore := p2.HP.Text('f')

	// Copy ThuyTinh E.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: uint32(p2.ID), Slot: 1, DX: 600, DY: 612,
	}), 1_000_020)

	// Cast borrowed ThuyTinh E onto p2: must deal damage and create wall, but NEVER apply ThuyTinh passive marks.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: uint32(p2.ID), Slot: 1, DX: 600, DY: 612,
	}), 1_000_040)
	ar.Step(1_000_100)

	if p2.HP.Text('f') == p2HPBefore {
		t.Fatalf("expected borrowed ThuyTinh E to deal formation damage")
	}
	for _, m := range []int{353200, 353201, 353202, 353204, 353205} {
		if p2.HasBuff(m, 1_000_100) {
			t.Fatalf("borrowed ThuyTinh E must suppress passive _mark (found buff %d)", m)
		}
	}
}
