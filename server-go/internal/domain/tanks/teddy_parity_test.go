package tanks_test

import (
	"math"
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

func setupTeddyArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "teddy-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1032, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sTeddy, err := cat.TankStats(10000032, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000032): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Teddy", TankID: 10000032, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sTeddy, Loadout: loadout, Behavior: tanks.NewBehavior(10000032, cat),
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

func TestTeddyParitySlot10DeletedCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, ted, enemy := setupTeddyArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := ted.Behavior.(*tanks.TeddyBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if _, ok := ted.Cooldowns.Get(10); ok {
		t.Fatalf("expected slot 10 deleted on spawn for Teddy")
	}

	now := fc.Now().UnixMilli()
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore, _ := enemy.HP.Float64()

	// Cast slot 2 (Space): 25000ms * 0.8 = 20000ms crystal CDR; detonates at 1000ms hitting stealthed enemy.
	ar.HandleInput(ted.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	if ted.CooldownEnd(2)-now != 20000 {
		t.Fatalf("expected 20%% crystal CDR on slot 2 (20000), got %d", ted.CooldownEnd(2)-now)
	}
	for i := 0; i < 25; i++ {
		fc.Advance(50 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	hpAfter, _ := enemy.HP.Float64()
	if hpAfter >= hpBefore {
		t.Fatalf("expected Teddy Space AoE to hit stealthed enemy, hpBefore=%.0f hpAfter=%.0f", hpBefore, hpAfter)
	}
	if pkt := beh.CooldownPacket(ar, ted, 2, fc.Now().UnixMilli()); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 2")
	}
}

func TestTeddyParityBasicEnergyArmorShredSlowAndSingleCooldownPacket(t *testing.T) {
	ar, fc, ted, enemy := setupTeddyArena(t, nil)
	now := fc.Now().UnixMilli()

	// Ensure slots 0, 1, 2 have SkillIDs populated and slot 10 does not exist.
	for _, want := range []struct {
		slot int
		sid  int
	}{{0, 306100}, {1, 306201}, {2, 306301}} {
		cs, ok := ted.Cooldowns.Get(want.slot)
		if !ok || cs.SkillID != want.sid {
			t.Fatalf("slot %d = (%v, %+v), want SkillID %d", want.slot, ok, cs, want.sid)
		}
	}

	// Send C510 basic attack: must emit exactly 1 S1572 cooldown packet (no S1579, no duplicate S1572).
	pkts := ar.HandleInput(ted.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(ted.Position.X),
		SY:      int16(ted.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), now)
	var cdCount, chgCount int
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldown {
			cdCount++
			cd, err := arena.DecodeCooldown(p.Payload)
			if err != nil {
				t.Fatalf("DecodeCooldown: %v", err)
			}
			if cd.SkillID != 306100 || cd.Slot != 0 || cd.OwnerID != uint32(ted.ID) {
				t.Fatalf("unexpected S1572 payload: %+v", cd)
			}
		} else if p.MsgID == protocol.MsgSBattleCooldownChg {
			chgCount++
		}
	}
	if cdCount != 1 || chgCount != 0 {
		t.Fatalf("expected 1 S1572 and 0 S1579 on C510 basic attack, got S1572=%d S1579=%d", cdCount, chgCount)
	}

	hpBefore, _ := enemy.HP.Float64()
	baseSpeed := enemy.Speed(ar, now)
	for i := 0; i < 20; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	hitMS := fc.Now().UnixMilli()
	hpAfter, _ := enemy.HP.Float64()
	if hpAfter >= hpBefore {
		t.Fatalf("expected basic 306100 to damage enemy, before=%.3f after=%.3f", hpBefore, hpAfter)
	}
	for _, tmpl := range []int{306101, 306102, 306103} {
		if !enemy.HasBuff(tmpl, hitMS) {
			t.Fatalf("expected enemy to have basic debuff %d at %d", tmpl, hitMS)
		}
	}
	slowedSpeed := enemy.Speed(ar, hitMS)
	if math.Abs(slowedSpeed-baseSpeed*0.8) > 1e-6 {
		t.Fatalf("expected 20%% speed slow from 306103: base=%.2f slowed=%.2f", baseSpeed, slowedSpeed)
	}
}

func TestTeddyParitySlot1StunCastAllyFilterAndCleanseRules(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "teddy-slot1", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
		RNG: pycompat.NewPythonRandom(1033, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sTeddy, _ := cat.TankStats(10000032, 5, 0)
	sAlly, _ := cat.TankStats(10000019, 5, 0)

	ted := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Teddy", TankID: 10000032, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sTeddy, Behavior: tanks.NewBehavior(10000032, cat),
	})
	// Closest object is an allied MapObject (must be excluded by !IsMapObject).
	mapObj := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, TankID: 402, Camp: 1, IsNPC: true, IsMapObject: true,
		Position: geometry.IntPoint{X: 454, Y: 612}, Stats: sAlly,
	})
	// Next closest at dist=60: allied summon (IsNPC=true, IsSummon=true, IsMapObject=false -> MUST be healed).
	allySummon := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, TankID: 10000019, Camp: 1, IsNPC: true, IsSummon: true, OwnerID: 1,
		Position: geometry.IntPoint{X: 504, Y: 612}, Stats: sAlly,
	})
	// Two equal-distance allies at dist=100; lower ID (4) must win tiebreaker over ID (6).
	allyLowID := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, TankID: 10000019, Camp: 1, Position: geometry.IntPoint{X: 344, Y: 612}, Stats: sAlly,
	})
	allyHighID := arena.NewTankActor(arena.TankActorConfig{
		ID: 6, TankID: 10000019, Camp: 1, Position: geometry.IntPoint{X: 544, Y: 612}, Stats: sAlly,
	})
	// Enemy Naruto (10000044) to verify OnTargetCleanse is NOT triggered by Teddy slot 1.
	sNaruto, _ := cat.TankStats(10000044, 5, 0)
	enemy := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000044, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 700, Y: 612}, Stats: sNaruto,
		Behavior: tanks.NewBehavior(10000044, cat),
	})

	now := fc.Now().UnixMilli()
	for _, act := range []*arena.TankActor{ted, mapObj, allySummon, allyLowID, allyHighID, enemy} {
		ar.AddActor(act, now)
	}
	for _, act := range []*arena.TankActor{ted, mapObj, allySummon, allyLowID, allyHighID} {
		act.HP = pycompat.MustDecimal("1000")
	}

	// Apply stun (385223, iAspect=-1), poison wound (364102, iAspect=-1), and iAspect=1 buff (344207).
	ted.ApplyBuff(ar, arena.BuffSpec{TemplateID: 385223, SourceID: enemy.ID}, now)
	ted.ApplyBuff(ar, arena.BuffSpec{TemplateID: 364102, SourceID: enemy.ID}, now)
	ted.ApplyBuff(ar, arena.BuffSpec{TemplateID: 344207, SourceID: enemy.ID}, now)
	ar.Step(now)
	if !ted.Blocked(ar, "attack", now) {
		t.Fatalf("expected Teddy stunned by 385223")
	}

	// Cast slot 1 via C503 while stunned -> allowed!
	pkts := ar.HandleInput(ted.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(ted.ID), DX: int16(ted.Position.X), DY: int16(ted.Position.Y),
	}), now)
	var cdCount, chgCount int
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldown {
			cdCount++
			cd, err := arena.DecodeCooldown(p.Payload)
			if err != nil {
				t.Fatalf("DecodeCooldown: %v", err)
			}
			if cd.SkillID != 306201 || cd.Slot != 1 || cd.OwnerID != uint32(ted.ID) {
				t.Fatalf("unexpected S1572 payload on slot 1: %+v", cd)
			}
		} else if p.MsgID == protocol.MsgSBattleCooldownChg {
			chgCount++
		}
	}
	if cdCount != 1 || chgCount != 0 {
		t.Fatalf("expected 1 S1572 and 0 S1579 on slot 1 cast, got S1572=%d S1579=%d", cdCount, chgCount)
	}
	if ted.CooldownEnd(1)-now != 8000 {
		t.Fatalf("expected slot 1 cooldown 8000ms, got %d", ted.CooldownEnd(1)-now)
	}

	// Self-heal happened BEFORE cleansing wound 364102 (30% wound reduces 20% MaxHP heal to 14% MaxHP).
	maxHPFloat, _ := ted.MaxHP.Float64()
	wantSelfHP := 1000.0 + maxHPFloat*0.2*0.7
	gotSelfHP, _ := ted.HP.Float64()
	if math.Abs(gotSelfHP-wantSelfHP) > 0.01 {
		t.Fatalf("expected self heal reduced by wound before cleanse (%.3f), got %.3f", wantSelfHP, gotSelfHP)
	}

	// Both iAspect=-1 buffs removed; iAspect=1 buff 344207 preserved (Python does not call cleanse()).
	if ted.HasBuff(385223, now) || ted.HasBuff(364102, now) {
		t.Fatalf("expected iAspect=-1 buffs (385223, 364102) cleansed by slot 1")
	}
	if !ted.HasBuff(344207, now) {
		t.Fatalf("expected iAspect=1 buff 344207 NOT removed by Teddy slot 1")
	}

	// Ally heal checks: mapObj untouched, allySummon & allyLowID healed, allyHighID untouched.
	allyMaxHP, _ := allySummon.MaxHP.Float64()
	wantAllyHP := 1000.0 + allyMaxHP*0.2
	if got, _ := mapObj.HP.Float64(); got != 1000 {
		t.Fatalf("expected MapObject ally untouched (1000), got %.3f", got)
	}
	if got, _ := allySummon.HP.Float64(); math.Abs(got-wantAllyHP) > 0.01 {
		t.Fatalf("expected non-map-object summon ally healed to %.3f, got %.3f", wantAllyHP, got)
	}
	if got, _ := allyLowID.HP.Float64(); math.Abs(got-wantAllyHP) > 0.01 {
		t.Fatalf("expected closer-ID tied ally healed to %.3f, got %.3f", wantAllyHP, got)
	}
	if got, _ := allyHighID.HP.Float64(); got != 1000 {
		t.Fatalf("expected 3rd ally untouched (1000), got %.3f", got)
	}

	// Silence (306331) MUST block slot 1 cast.
	fc.Advance(8500 * time.Millisecond)
	tSil := fc.Now().UnixMilli()
	ar.Step(tSil)
	ted.ApplyBuff(ar, arena.BuffSpec{TemplateID: 306331, SourceID: enemy.ID}, tSil)
	ar.HandleInput(ted.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(ted.ID), DX: int16(ted.Position.X), DY: int16(ted.Position.Y),
	}), tSil)
	if ted.CooldownEnd(1) > tSil {
		t.Fatalf("expected silence 306331 to block slot 1 cast")
	}
}

func TestTeddyParitySpaceSplitRadiiProjectileBlock10400233AndShiftAll(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "teddy-space", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
		RNG: pycompat.NewPythonRandom(1034, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sTeddy, _ := cat.TankStats(10000032, 5, 0)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	ted := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Teddy", TankID: 10000032, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 300, Y: 612},
		Stats: sTeddy, Behavior: tanks.NewBehavior(10000032, cat),
	})
	// Blocker in flight path with 323401 projectile-block buff.
	blocker := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, TankID: 10000019, Camp: 2, Position: geometry.IntPoint{X: 460, Y: 612}, Stats: sEnemy,
	})
	ar.AddActor(ted, fc.Now().UnixMilli())
	ar.AddActor(blocker, fc.Now().UnixMilli())

	t0 := fc.Now().UnixMilli()
	// Out-of-range (>528) cast rejected.
	ar.HandleInput(ted.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 829, DY: 612,
	}), t0)
	if ted.CooldownEnd(2) > t0 {
		t.Fatalf("expected Space cast beyond 528px rejected")
	}

	// ProjectileBlockedInArena (323401) expires 306301 in flight without detonation.
	blocker.ApplyBuff(ar, arena.BuffSpec{TemplateID: 323401, SourceID: blocker.ID, DurationMS: 3000, HasDuration: true}, t0)
	hpBlockBefore, _ := blocker.HP.Float64()
	ar.HandleInput(ted.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), t0)
	for i := 0; i < 60; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if hpAfter, _ := blocker.HP.Float64(); hpAfter != hpBlockBefore {
		t.Fatalf("expected 323401 to block 306301 flight before detonation, hp %.3f -> %.3f", hpBlockBefore, hpAfter)
	}

	// Second arena: test 10400233 speed buff (870ms), ShiftAll(+500ms -> 1370ms), split radii (144 vs 216), and caster death mid-flight.
	fc2 := clock.NewFake(time.UnixMilli(2_000_000))
	ar2, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "teddy-space-2", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc2,
		RNG: pycompat.NewPythonRandom(1035, nil),
	})
	if err != nil {
		t.Fatalf("NewArena 2: %v", err)
	}
	ted2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Teddy", TankID: 10000032, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 300, Y: 612},
		Stats: sTeddy, Behavior: tanks.NewBehavior(10000032, cat),
	})
	// Target destination = (700, 612):
	// eInner at (700, 752) -> dist=140 <= 144 (damage + all 4 debuffs)
	// eOuter at (700, 432) -> dist=180 (144 < 180 <= 216: damage only, NO debuffs)
	// eFar at (700, 832)   -> dist=220 > 216 (neither damage nor debuffs)
	eInner := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, TankID: 10000019, Camp: 2, Position: geometry.IntPoint{X: 700, Y: 752}, Stats: sEnemy,
	})
	eOuter := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, TankID: 10000019, Camp: 2, Position: geometry.IntPoint{X: 700, Y: 432}, Stats: sEnemy,
	})
	eFar := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, TankID: 10000019, Camp: 2, Position: geometry.IntPoint{X: 700, Y: 832}, Stats: sEnemy,
	})
	t2 := fc2.Now().UnixMilli()
	for _, act := range []*arena.TankActor{ted2, eInner, eOuter, eFar} {
		ar2.AddActor(act, t2)
	}
	// Give eInner a 50% damage reduction buff (304302) -> 306341 suppresses reductions on subsequent hits.
	eInner.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 304302, SourceID: eInner.ID, DurationMS: 5000, HasDuration: true}, t2)
	ted2.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 10400233, SourceID: ted2.ID, DurationMS: 10000, HasDuration: true}, t2)

	ar2.HandleInput(ted2.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 2, DX: 700, DY: 612,
	}), t2)

	// Step 400ms, then pause/shift 500ms, and kill Teddy mid-flight.
	for i := 0; i < 20; i++ {
		fc2.Advance(20 * time.Millisecond)
		ar2.Step(fc2.Now().UnixMilli())
	}
	ar2.ShiftAll(500)
	fc2.Advance(500 * time.Millisecond)
	ted2.CommitHP(ar2, pycompat.DecimalFromInt(0), eInner, false, fc2.Now().UnixMilli())
	if ted2.Alive {
		t.Fatalf("expected Teddy killed mid-flight")
	}

	// Must NOT detonate before t2 + 1370ms (870ms flight + 500ms shift).
	for fc2.Now().UnixMilli() < t2+1360 {
		fc2.Advance(20 * time.Millisecond)
		ar2.Step(fc2.Now().UnixMilli())
	}
	if hp, _ := eInner.HP.Float64(); hp != 2816 {
		t.Fatalf("expected Space not yet detonated at +1360ms, eInner hp=%.3f", hp)
	}

	// Step past +1370ms -> must detonate cleanly despite caster death & ShiftAll.
	fc2.Advance(20 * time.Millisecond)
	detMS := fc2.Now().UnixMilli()
	ar2.Step(detMS)

	if hp, _ := eInner.HP.Float64(); hp >= 2816 {
		t.Fatalf("expected eInner (dist=140) damaged on detonation, hp=%.3f", hp)
	}
	for _, tmpl := range []int{306311, 306321, 306331, 306341} {
		if !eInner.HasBuff(tmpl, detMS) {
			t.Fatalf("expected eInner (dist=140) to have debuff %d", tmpl)
		}
	}
	if hp, _ := eOuter.HP.Float64(); hp >= 2816 {
		t.Fatalf("expected eOuter (dist=180 <= 216) damaged on detonation, hp=%.3f", hp)
	}
	for _, tmpl := range []int{306311, 306321, 306331, 306341} {
		if eOuter.HasBuff(tmpl, detMS) {
			t.Fatalf("expected eOuter (dist=180 > 144) NOT to receive debuff %d", tmpl)
		}
	}
	if hp, _ := eFar.HP.Float64(); hp != 2816 {
		t.Fatalf("expected eFar (dist=220 > 216) undamaged, hp=%.3f", hp)
	}

	// Verify 306341 suppresses target damage reductions (eInner's 304302 50% reduction) on follow-up damage.
	hpBeforeSuppressed, _ := eInner.HP.Float64()
	eInner.RemoveBuffByTemplate(ar2, 306321, detMS) // remove -40% energy armor so armor matches eOuter
	eOuter.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 304302, SourceID: eOuter.ID, DurationMS: 5000, HasDuration: true}, detMS)
	hpOuterBefore, _ := eOuter.HP.Float64()
	_, _ = ted2.Damage(ar2, eInner, pycompat.DecimalFromInt(500), arena.DamageOptions{School: combatmath.SchoolEnergy}, detMS)
	_, _ = ted2.Damage(ar2, eOuter, pycompat.DecimalFromInt(500), arena.DamageOptions{School: combatmath.SchoolEnergy}, detMS)
	lossInner := hpBeforeSuppressed - func() float64 { v, _ := eInner.HP.Float64(); return v }()
	lossOuter := hpOuterBefore - func() float64 { v, _ := eOuter.HP.Float64(); return v }()
	if math.Abs(lossInner-lossOuter*2) > 0.1 {
		t.Fatalf("expected 306341 on eInner to suppress 304302 50%% reduction (lossInner=%.3f vs 2*lossOuter=%.3f)", lossInner, lossOuter*2)
	}
}
