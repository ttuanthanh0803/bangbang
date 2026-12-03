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

func setupNezhaArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "nezha-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1082, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sNezha, err := cat.TankStats(10000082, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000082): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Nezha", TankID: 10000082, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sNezha, Loadout: loadout, Behavior: tanks.NewBehavior(10000082, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	ar.FlushPackets()
	return ar, fc, p1, p2
}

func nezhaCollectMoveEvents(pkts []arena.Packet, owner uint32) []arena.MoveEvent {
	var out []arena.MoveEvent
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		su, err := arena.DecodeSceneUpdate(p.Payload)
		if err != nil {
			continue
		}
		for _, mv := range su.Moves {
			if mv.Owner == owner {
				out = append(out, mv)
			}
		}
	}
	return out
}

func nezhaCollectCooldownChgs(pkts []arena.Packet) []arena.PropsInfo {
	var out []arena.PropsInfo
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleCooldownChg {
			continue
		}
		if ev, err := arena.DecodeCooldownChg(p.Payload); err == nil {
			out = append(out, ev)
		}
	}
	return out
}

func nezhaCollectCombatText(pkts []arena.Packet, target uint32) []arena.CombatTextEvent {
	var out []arena.CombatTextEvent
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleCombatText {
			continue
		}
		if list, err := arena.DecodeCombatTextList(p.Payload); err == nil {
			for _, ev := range list {
				if ev.TargetID == target {
					out = append(out, ev)
				}
			}
		}
	}
	return out
}

func TestNezhaParityCooldownAndStealthAoE(t *testing.T) {
	ar, fc, nezha, enemy := setupNezhaArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := nezha.Behavior.(*tanks.NezhaBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	ar.HandleInput(nezha.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during E windup")
	}
	pkt := beh.CooldownPacket(ar, nezha, 1, now)
	if pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket")
	}
	if nezha.CooldownEnd(1)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on E cooldown (6400), got %d", nezha.CooldownEnd(1)-now)
	}

	mulanAdvanceTo(ar, fc, now+3500)
	now = fc.Now().UnixMilli()
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false after windup")
	}
	// Stealth enemy (390201 = NightWing stealth)
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()
	ar.HandleInput(nezha.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	mulanAdvanceTo(ar, fc, now+1200)
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Nezha landing AoE to hit stealthed enemy, HP stayed %s", hpBefore)
	}
}

func TestNezhaParityEFollowS1579SingleMoveAndReturnCatch(t *testing.T) {
	ar, fc, nezha, enemy := setupNezhaArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.Position = geometry.IntPoint{X: 644, Y: 612}

	pkts := ar.HandleInput(nezha.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 644, DY: 612,
	}), now)

	chgs := nezhaCollectCooldownChgs(pkts)
	if len(chgs) != 1 || chgs[0].SkillID != 356211 || chgs[0].Slot != 1 || chgs[0].EndMS != 0 {
		t.Fatalf("expected S1579 swap to 356211 (end=0) on E cast, got %+v", chgs)
	}
	if !nezha.HasBuff(356111, now) || !nezha.HasBuff(356112, now) || !nezha.HasBuff(356205, now) {
		t.Fatalf("expected 356111, 356112, and 356205 buffs on E cast")
	}

	// Blocked during 50ms windup, so recast at +40ms must be rejected.
	ar.HandleInput(nezha.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 644, DY: 612,
	}), now+40)
	if nezha.Motion != nil {
		t.Fatalf("expected follow-up dash to be blocked during 50ms E windup")
	}

	// Advance so ring fires, hits enemy, returns, and is caught by Nezha.
	mulanAdvanceTo(ar, fc, now+800)
	now = fc.Now().UnixMilli()
	if !nezha.HasBuff(356501, now) {
		t.Fatalf("expected return ring catch buff 356501")
	}
	if cdRem := nezha.CooldownEnd(1) - now; cdRem <= 0 || cdRem > 1500 {
		t.Fatalf("expected caught ring to reduce slot 1 CD to <=1500ms, got %d", cdRem)
	}

	// Follow-up dash 356211 must emit S1579 back to 356201 and ONLY ONE MoveEvent (dest, 720, kind=3).
	followPkts := ar.HandleInput(nezha.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 644, DY: 612,
	}), now)

	followChgs := nezhaCollectCooldownChgs(followPkts)
	if len(followChgs) != 1 || followChgs[0].SkillID != 356201 || followChgs[0].Slot != 1 {
		t.Fatalf("expected S1579 swap back to 356201 on follow-up dash, got %+v", followChgs)
	}
	moves := nezhaCollectMoveEvents(followPkts, uint32(nezha.ID))
	if len(moves) != 1 {
		t.Fatalf("expected exactly 1 MoveEvent on follow-up dash, got %d: %+v", len(moves), moves)
	}
	if moves[0].Speed != 720 || moves[0].Kind != 3 || moves[0].X != 684 || moves[0].Y != 612 {
		t.Fatalf("unexpected follow-up MoveEvent: %+v", moves[0])
	}
}

func TestNezhaParityForm356601SingleCritMultiplierAndStats(t *testing.T) {
	// Include 100% crystal crit rate (AttrType 27) to verify CriticalHandled=true suppresses a 2x crit roll on 356601.
	ar, fc, nezha, enemy := setupNezhaArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 27, ValueType: 2, Value: "1.0"}},
	})
	now := fc.Now().UnixMilli()
	baseMaxHP := pycompat.FormatString(nezha.MaxHP)
	baseAP := nezha.CombatStat(ar, "iAttack", now)
	baseEN := nezha.CombatStat(ar, "iEgAtk", now)

	// Cast Space onto enemy at (520, 612)
	ar.HandleInput(nezha.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	// During vanish (after +100ms), Nezha is untargetable, damage immune, CC immune, speed 0.
	mulanAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()
	if !nezha.IsUntargetable(ar, now) || !nezha.DamageImmune(ar, nezha, arena.DamageOptions{}, now) || !nezha.CCImmune(ar, false, now) {
		t.Fatalf("expected vanish protections during Space air time")
	}
	if nezha.Speed(ar, now) != 0 {
		t.Fatalf("expected Speed == 0 while vanished, got %v", nezha.Speed(ar, now))
	}

	// Advance past landing (+1100ms total from cast)
	mulanAdvanceTo(ar, fc, now+1000)
	now = fc.Now().UnixMilli()
	if nezha.IsUntargetable(ar, now) {
		t.Fatalf("expected Nezha to be targetable after landing")
	}
	// MaxHP should be 1.15x baseMaxHP (1 enemy tank hit), iAttack + 0.15*baseAP, iEgAtk unchanged.
	expectedMax := pycompat.MustDecimal(baseMaxHP)
	_ = ar.DecCtx.Mul(expectedMax, expectedMax, pycompat.MustDecimal("1.15"))
	if nezha.MaxHP.Cmp(expectedMax) != 0 {
		t.Fatalf("expected MaxHP %s (+15%%), got %s", pycompat.FormatString(expectedMax), pycompat.FormatString(nezha.MaxHP))
	}
	gotAP := nezha.CombatStat(ar, "iAttack", now)
	expAP, bonusAP := pycompat.DecimalFromInt(0), pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Mul(bonusAP, baseAP, pycompat.MustDecimal("0.15"))
	_ = ar.DecCtx.Add(expAP, baseAP, bonusAP)
	if gotAP.Cmp(expAP) != 0 {
		t.Fatalf("expected form iAttack %s, got %s", pycompat.FormatString(expAP), pycompat.FormatString(gotAP))
	}
	if gotEN := nezha.CombatStat(ar, "iEgAtk", now); gotEN.Cmp(baseEN) != 0 {
		t.Fatalf("expected form iEgAtk unchanged (%s), got %s", pycompat.FormatString(baseEN), pycompat.FormatString(gotEN))
	}

	// Fire transformed basic attack (356601) so only the 0-degree pellet hits enemy at (720, 612).
	enemy.Position = geometry.IntPoint{X: 720, Y: 612}
	enemyHPBefore := enemy.HP
	rawDmg, err := ar.Calc.DamageAmount(combatmath.DamageInput{
		Raw:             gotAP,
		School:          combatmath.SchoolPhysical,
		Armor:           enemy.CombatStat(ar, "iArmor", now),
		PenetrationFlat: nezha.CombatStat(ar, "iCentesis", now),
		CanCritical:     true,
		Critical:        false,
	})
	if err != nil {
		t.Fatalf("DamageAmount: %v", err)
	}
	expectedDmg, err := ar.Calc.Quantize(rawDmg)
	if err != nil {
		t.Fatalf("Quantize: %v", err)
	}
	ar.HandleInput(nezha.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(nezha.Position.X), SY: int16(nezha.Position.Y), DX: 720, DY: 612,
	}), now)
	pkts := mulanAdvanceTo(ar, fc, now+400)

	loss := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Sub(loss, enemyHPBefore, enemy.HP)
	if loss.Cmp(expectedDmg) != 0 {
		t.Fatalf("356601 pellet damage mismatch: got loss %s, want %s (Python 1x AP, no double crit)", pycompat.FormatString(loss), pycompat.FormatString(expectedDmg))
	}
	cts := nezhaCollectCombatText(pkts, uint32(enemy.ID))
	if len(cts) == 0 || cts[0].FuryFlag != 1 {
		t.Fatalf("expected 356601 to emit S1605 with FuryFlag=1 (CriticalDisplay), got %+v", cts)
	}
}

type nezhaAreaTargetableStub struct {
	arena.BaseBehavior
}

func (s *nezhaAreaTargetableStub) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return true
}

func (s *nezhaAreaTargetableStub) IsAreaTargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return true
}

func (s *nezhaAreaTargetableStub) AreaTargetableWhileUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return true
}

func TestNezhaParityMultiRingDecayRibbonSpreadAndAreaTargetable(t *testing.T) {
	ar, fc, nezha, enemy := setupNezhaArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	enemy2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 900, Y: 612},
		Stats: sEnemy, Behavior: &nezhaAreaTargetableStub{},
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(enemy2, now)

	// Transform first; enemy2 is untargetable-to-bullets yet area-targetable (like burrowed Stone God) at 520,612.
	enemy.Position = geometry.IntPoint{X: 460, Y: 612}
	enemy2.Position = geometry.IntPoint{X: 520, Y: 612}
	e2HPBefore := enemy2.HP
	ar.HandleInput(nezha.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 460, DY: 612,
	}), now)
	mulanAdvanceTo(ar, fc, now+1200)
	now = fc.Now().UnixMilli()
	if enemy2.HP.Cmp(e2HPBefore) >= 0 {
		t.Fatalf("expected nezha_land to hit area-targetable enemy2 even when IsUntargetable=true")
	}

	// Place enemy inside all 3 rings of 356221 -> 1st ring 100%, 2nd & 3rd rings 20% each.
	enemy2.Position = geometry.IntPoint{X: 900, Y: 612}
	enemy.Position = geometry.IntPoint{X: 454, Y: 612}
	hpBefore := enemy.HP
	ar.HandleInput(nezha.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)
	mulanAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()

	ap := nezha.CombatStat(ar, "iAttack", now)
	armor := enemy.CombatStat(ar, "iArmor", now)
	pen := nezha.CombatStat(ar, "iCentesis", now)
	r1, r2 := pycompat.DecimalFromInt(0), pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Mul(r1, ap, pycompat.MustDecimal("2.12"))
	_ = ar.DecCtx.Mul(r2, r1, pycompat.MustDecimal("0.2"))
	d1Raw, _ := ar.Calc.DamageAmount(combatmath.DamageInput{Raw: r1, School: combatmath.SchoolPhysical, Armor: armor, PenetrationFlat: pen})
	d2Raw, _ := ar.Calc.DamageAmount(combatmath.DamageInput{Raw: r2, School: combatmath.SchoolPhysical, Armor: armor, PenetrationFlat: pen})
	d1, _ := ar.Calc.Quantize(d1Raw)
	d2, _ := ar.Calc.Quantize(d2Raw)
	wantLoss, gotLoss := pycompat.DecimalFromInt(0), pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Add(wantLoss, d1, d2)
	_ = ar.DecCtx.Add(wantLoss, wantLoss, d2)
	_ = ar.DecCtx.Sub(gotLoss, hpBefore, enemy.HP)
	if gotLoss.Cmp(wantLoss) != 0 {
		t.Fatalf("multi-ring 356221 damage mismatch: got %s, want %s (1.0 + 0.2 + 0.2)", pycompat.FormatString(gotLoss), pycompat.FormatString(wantLoss))
	}

	// Test R ribbon root + 1s spread onto area-targetable enemy2 + 5s immunity
	enemy.Position = geometry.IntPoint{X: 540, Y: 612}
	enemy2.Position = geometry.IntPoint{X: 640, Y: 612}
	ar.HandleInput(nezha.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), now)
	mulanAdvanceTo(ar, fc, now+200)
	if !enemy.HasBuff(356402, now+200) || !enemy.HasBuff(356403, now+200) {
		t.Fatalf("expected enemy to be rooted (356402) and marked immune (356403)")
	}
	if enemy2.HasBuff(356402, now+200) {
		t.Fatalf("expected enemy2 NOT to be rooted before 1000ms spread")
	}
	mulanAdvanceTo(ar, fc, now+1200)
	if !enemy2.HasBuff(356402, now+1200) || !enemy2.HasBuff(356403, now+1200) {
		t.Fatalf("expected area-targetable enemy2 to be rooted by 1000ms spread")
	}
}

type nezhaReflectStub struct {
	arena.BaseBehavior
	reflectDmg string
	cced       bool
}

func (s *nezhaReflectStub) OnDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if source != nil && !opts.Reflected {
		_, _ = self.Damage(a, source, pycompat.MustDecimal(s.reflectDmg), arena.DamageOptions{
			School:    combatmath.SchoolTrue,
			Reflected: true,
		}, nowMS)
		if _, ok := source.ApplyBuff(a, arena.BuffSpec{TemplateID: 216, SourceID: self.ID, DurationMS: 1000, HasDuration: true}, nowMS); ok {
			s.cced = true
		}
	}
}

func TestNezhaParityOnControlShiftAllLandReflectAndDeathCleanup(t *testing.T) {
	ar, fc, nezha, enemy := setupNezhaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Put slots 1, 10, 2 on cooldown first
	nezha.SetCooldown(1, 356201, now+6000)
	nezha.SetCooldown(10, 356401, now+6000)
	nezha.SetCooldown(2, 356301, now+10000)
	nezha.CommitHP(ar, pycompat.MustDecimal("1000"), nezha, false, now)

	// Trigger OnControl (harmful CC stun 216 from enemy)
	nezha.ApplyBuff(ar, arena.BuffSpec{TemplateID: 216, SourceID: enemy.ID, DurationMS: 500, HasDuration: true}, now)
	if nezha.CooldownEnd(1) != now+5200 || nezha.CooldownEnd(10) != now+5200 || nezha.CooldownEnd(2) != now+7000 {
		t.Fatalf("unexpected OnControl CD reductions: E=%d R=%d Space=%d", nezha.CooldownEnd(1)-now, nezha.CooldownEnd(10)-now, nezha.CooldownEnd(2)-now)
	}
	hpAfterFirst := nezha.HP

	// Second CC within 3000ms must NOT trigger OnControl
	nezha.ApplyBuff(ar, arena.BuffSpec{TemplateID: 216, SourceID: enemy.ID, DurationMS: 500, HasDuration: true}, now+1000)
	if nezha.HP.Cmp(hpAfterFirst) != 0 {
		t.Fatalf("expected OnControl 3s internal CD to block re-trigger at +1000ms")
	}

	// ShiftAll(+5000) must shift passiveReadyAt too
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	now = fc.Now().UnixMilli()
	nezha.ApplyBuff(ar, arena.BuffSpec{TemplateID: 216, SourceID: enemy.ID, DurationMS: 500, HasDuration: true}, now+1000)
	if nezha.HP.Cmp(hpAfterFirst) != 0 {
		t.Fatalf("expected ShiftAll to keep passiveReadyAt active until shifted deadline")
	}
	mulanAdvanceTo(ar, fc, now+3500)
	now = fc.Now().UnixMilli()
	nezha.ApplyBuff(ar, arena.BuffSpec{TemplateID: 216, SourceID: enemy.ID, DurationMS: 500, HasDuration: true}, now)
	if nezha.HP.Cmp(hpAfterFirst) <= 0 {
		t.Fatalf("expected OnControl to re-trigger after shifted 3s CD expired")
	}

	// Advance past the 500ms stun before casting Space.
	mulanAdvanceTo(ar, fc, now+600)
	now = fc.Now().UnixMilli()
	// Verify nezha_land clears DamageImmune/IsUntargetable before AoE damage loop while keeping CCImmune.
	nezha.SetCooldown(2, 356301, now)
	nezha.CommitHP(ar, nezha.MaxHP, nezha, false, now)
	reflectStub := &nezhaReflectStub{reflectDmg: "250"}
	enemy.Behavior = reflectStub
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	ar.HandleInput(nezha.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	mulanAdvanceTo(ar, fc, now+1200)
	now = fc.Now().UnixMilli()
	if nezha.HP.Cmp(nezha.MaxHP) >= 0 {
		t.Fatalf("expected reflected damage during nezha_land to reduce HP below MaxHP (%s vs %s)", pycompat.FormatString(nezha.HP), pycompat.FormatString(nezha.MaxHP))
	}
	if reflectStub.cced {
		t.Fatalf("expected Nezha to remain CCImmune during nezha_land damage loop")
	}

	// Pause via ShiftAll(+10000) while form is active; form must expire only after full 12000ms landed duration.
	ar.ShiftAll(10000)
	fc.Advance(10000 * time.Millisecond)
	now = fc.Now().UnixMilli()
	mulanAdvanceTo(ar, fc, now+5000)
	if !nezha.HasBuff(356325, now+5000) {
		t.Fatalf("expected Nezha form to remain active after ShiftAll")
	}

	// Kill Nezha while in form -> must restore MaxHP and clean up buffs.
	enemy.Behavior = &arena.BaseBehavior{}
	nezha.CommitHP(ar, pycompat.DecimalFromInt(0), enemy, false, now+5000)
	if nezha.Alive {
		t.Fatalf("expected Nezha dead")
	}
	if nezha.HasBuff(356325, now+5000) {
		t.Fatalf("expected form buffs cleared on death")
	}
}
