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

func fireGodAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupFireGodArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "firegod-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1105, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sFG, err := cat.TankStats(10000105, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000105): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "FireGod", TankID: 10000105, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sFG, Loadout: loadout, Behavior: tanks.NewBehavior(10000105, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestFireGodSlot0RejectEJumpBurnMarksAndRMeleeStages(t *testing.T) {
	ar, fc, p1, p2 := setupFireGodArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(380101, now) || !p1.HasBuff(380102, now) {
		t.Fatalf("expected spawn buffs 380101/380102")
	}

	// Rejected slot 0 (start == dest) must NOT fall back to generic basic or break stealth.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	ar.FlushPackets()
	rej := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now+10)
	if len(rej) != 0 || !p1.HasBuff(358902, now+10) || p1.CooldownEnd(0) != 0 {
		t.Fatalf("rejected slot 0 should be no-op")
	}

	// E (slot 1): 300ms ready (IsReady() == true), 6400ms CDR, jump + land burn (380121).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+20)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.CooldownEnd(1) != now+20+6400 {
		t.Fatalf("expected E IsReady() and 6400ms CDR; cd=%d", p1.CooldownEnd(1))
	}
	fireGodAdvanceTo(ar, fc, now+900)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p2.HasBuff(380121, now+900) {
		t.Fatalf("expected E land burn 380121 on p2")
	}

	// R (slot 10) grants melee stage 0 (380141) + shield 380413 + 6400ms CDR.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now+920)
	if !p1.HasBuff(380402, now+920) || p1.CooldownEnd(10) != now+920+6400 {
		t.Fatalf("expected R melee buff 380402 and 6400ms CDR; cd=%d", p1.CooldownEnd(10))
	}
	cd0 := p1.CooldownPacket(ar, 0, now+920)
	dec0, _ := arena.DecodeCooldown(cd0.Payload)
	if dec0.SkillID != 380141 {
		t.Fatalf("expected slot 0 swapped to 380141, got %d", dec0.SkillID)
	}
}

func TestFireGodRThreeStageMeleeRefundAndLifesteal(t *testing.T) {
	ar, fc, p1, p2 := setupFireGodArena(t, nil)
	now := fc.Now().UnixMilli()
	p1.HP = pycompat.MustDecimal("500")
	// Put E on cooldown (8000ms) so melee hits reduce remaining E cooldown by 10%.
	p1.SetCooldown(1, 380201, now+8000)

	// Cast R (slot 10).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if !p1.HasBuff(380401, now) || !p1.HasBuff(380402, now) || !p1.HasBuff(380411, now) || len(p1.Shields) == 0 {
		t.Fatalf("expected R buffs 380401/380402/380411 and shield 380413")
	}

	// Stage 0 swing toward p2 (in front, within 192px).
	p2Before := p2.HP.String()
	p1Before := p1.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now+20)
	if p2.HP.String() == p2Before {
		t.Fatalf("expected stage 0 melee to damage p2")
	}
	if p1.HP.Cmp(pycompat.MustDecimal(p1Before)) <= 0 {
		t.Fatalf("expected stage 0 melee 75%% lifesteal to heal p1; before=%s after=%s", p1Before, p1.HP.String())
	}
	if p1.CooldownEnd(1) != now+20+7182 {
		t.Fatalf("expected 10%% remaining E CD reduction to %d, got %d", now+20+7182, p1.CooldownEnd(1))
	}
	if !p1.HasBuff(380403, now+20) {
		t.Fatalf("expected stage 1 buff 380403 after stage 0")
	}

	// Stage 1 swing aimed OPPOSITE direction: semicircle check must miss p2.
	p2After0 := p2.HP.String()
	tStage1 := max(now+350, p1.CooldownEnd(0))
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 300, DY: 612,
	}), tStage1)
	if p2.HP.String() != p2After0 {
		t.Fatalf("expected stage 1 backward semicircle to miss p2")
	}
	if !p1.HasBuff(380404, tStage1) {
		t.Fatalf("expected stage 2 buff 380404 after stage 1 (cd0=%d)", p1.CooldownEnd(0))
	}

	// Stage 2 swing aimed opposite direction at 205px distance: 216px full 360° circle must hit!
	p2.Position = geometry.IntPoint{X: 649, Y: 612} // dist = 205 <= 216
	p2Before2 := p2.HP.String()
	tStage2 := max(tStage1+350, p1.CooldownEnd(0))
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 300, DY: 612,
	}), tStage2)
	if p2.HP.String() == p2Before2 {
		t.Fatalf("expected stage 2 full 216px circle to hit p2 behind caster")
	}
	if p1.HasBuff(380411, tStage2) || p1.HasBuff(380404, tStage2) {
		t.Fatalf("expected 380404 and 380411 cleared after stage 2")
	}
	dec0, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 0, tStage2).Payload)
	if dec0.SkillID != 380100 {
		t.Fatalf("expected slot 0 reverted to 380100, got %d", dec0.SkillID)
	}
}

func TestFireGodSpaceBurnConfuseDeathBlastAndShiftAllLava(t *testing.T) {
	ar, fc, p1, p2 := setupFireGodArena(t, nil)
	cat := loadCatalogForTanks(t)
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "EnemyFar", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 594, Y: 612}, // dist=150 from p1 (>96, <=192)
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p3, now)
	ar.FlushPackets()

	// Cast Space (slot 2): triggers 2000ms windup + 2000ms lava trail (380111).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now)
	if !p1.HasBuff(380301, now) || !p1.HasBuff(380302, now) || !p1.HasBuff(380111, now) {
		t.Fatalf("expected Space buffs 380301/380302 and trail 380111")
	}

	// Move FireGod during trail so at +300ms a lava object (380144) is spawned.
	p1.Position = geometry.IntPoint{X: 468, Y: 612}
	pkts300 := fireGodAdvanceTo(ar, fc, now+300)
	var lavaSpawned bool
	for _, pkt := range pkts300 {
		if pkt.MsgID == protocol.MsgSBattleSpawnObj {
			lavaSpawned = true
		}
	}
	if !lavaSpawned {
		t.Fatalf("expected lava object 380144 spawned at +300ms after moving")
	}

	// ShiftAll (+5000ms pause/resume) must shift lavaEnd deadline so lava doesn't expire early!
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	shiftedNow := fc.Now().UnixMilli()

	// Advance +1000ms in active time: lava tick at shiftedNow+1000 must NOT expire (lava lasts 6000ms).
	pktsLava := fireGodAdvanceTo(ar, fc, shiftedNow+1000)
	for _, pkt := range pktsLava {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil && len(su.ExpiredBullets) > 0 {
				t.Fatalf("lava object expired prematurely after ShiftAll!")
			}
		}
	}

	// Advance to Space detonation (+1700ms more active time -> total 2000ms active since cast).
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	fireGodAdvanceTo(ar, fc, shiftedNow+1700)
	detNow := fc.Now().UnixMilli()
	if !p2.HasBuff(380312, detNow) {
		t.Fatalf("expected p2 (dist=76 <= 96) stunned by Space 380312")
	}
	if p3.HasBuff(380312, detNow) {
		t.Fatalf("expected p3 (dist=150 > 96) NOT stunned by Space")
	}
	fg := p1.Behavior.(*tanks.FireGodBehavior)
	if fg.BurningCount(ar, p1, detNow) != 2 {
		t.Fatalf("expected BurningCount == 2 (p2 and p3), got %d", fg.BurningCount(ar, p1, detNow))
	}
	if p1.AttrBonus(ar, []int{5}, detNow).Sign() != 0 {
		t.Fatalf("expected 380146 +0.1 attr 5 offset to 0 by AttrBonus, got %s", p1.AttrBonus(ar, []int{5}, detNow).String())
	}

	// Verify 5-stack burn -> confuse 380126 -> confuse immunity 380127 on p2, then OnTargetDeath blast on p3.
	// Stack burn 4 more times spaced >=100ms apart.
	p2.HP = pycompat.MustDecimal("50000")
	p2.MaxHP = pycompat.MustDecimal("50000")
	p3.HP = pycompat.MustDecimal("50000")
	p3.MaxHP = pycompat.MustDecimal("50000")
	for i := 1; i <= 4; i++ {
		tApply := detNow + int64(i)*120
		fireGodAdvanceTo(ar, fc, tApply)
		// Trigger E land or direct damage? Use E cast + jump? Simpler: check E takeoff MoveEvent Direction==8 & Interrupt!
		// Apply burn via Space/E: wait until E is ready or reset E cooldown in test.
		p1.SetCooldown(1, 380201, 0)
		ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: ar.SceneID, Slot: 1, DX: 500, DY: 612,
		}), tApply)
		pktsJump := fireGodAdvanceTo(ar, fc, tApply+860)
		if i == 1 {
			// Verify takeoff emitted exactly 1 MoveEvent (Kind=4, Direction=8), no spurious start MoveEvent.
			var move4 []arena.MoveEvent
			for _, pkt := range pktsJump {
				if pkt.MsgID == protocol.MsgSBattleScene {
					if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
						for _, m := range su.Moves {
							if m.Owner == uint32(p1.ID) && m.Kind == 4 {
								move4 = append(move4, m)
							}
						}
					}
				}
			}
			if len(move4) != 1 || move4[0].Direction != 8 {
				t.Fatalf("expected 1 takeoff MoveEvent(Kind=4, Direction=8), got %+v", move4)
			}
		}
		p1.Position = geometry.IntPoint{X: 444, Y: 612}
	}
	after5 := fc.Now().UnixMilli()
	if !p2.HasBuff(380125, after5) || !p2.HasBuff(380126, after5) {
		t.Fatalf("expected 5-stack burn 380125 and confuse 380126 on p2")
	}
	fireGodAdvanceTo(ar, fc, after5+1050)
	if !p2.HasBuff(380127, fc.Now().UnixMilli()) {
		t.Fatalf("expected confuse immunity 380127 after 380126 expired")
	}

	// Kill p2 while burning to trigger OnTargetDeath -> 300ms fire_death_blast hitting p3.
	p3.Position = geometry.IntPoint{X: 560, Y: 612} // dist=40 from p2(520,612) <= 168
	p3BeforeBlast := p3.HP.String()
	_, _ = p1.Damage(ar, p2, pycompat.MustDecimal("99999"), arena.DamageOptions{School: combatmath.SchoolTrue}, fc.Now().UnixMilli())
	if p2.Alive {
		t.Fatalf("expected p2 dead")
	}
	fireGodAdvanceTo(ar, fc, fc.Now().UnixMilli()+320)
	if p3.HP.String() == p3BeforeBlast {
		t.Fatalf("expected OnTargetDeath fire_death_blast to damage nearby p3")
	}

	// Also verify Interrupt during active E jump emits MoveEvent(Kind=5, Direction=8, Speed=0).
	p1.SetCooldown(1, 380201, 0)
	tE := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), tE)
	fireGodAdvanceTo(ar, fc, tE+320) // inside jump
	ar.FlushPackets()
	p1.Behavior.Interrupt(ar, p1, "test", tE+320)
	intPkts := ar.FlushPackets()
	var stopMoveOK bool
	for _, pkt := range intPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				for _, m := range su.Moves {
					if m.Owner == uint32(p1.ID) && m.Kind == 5 && m.Direction == 8 && m.Speed == 0 {
						stopMoveOK = true
					}
				}
			}
		}
	}
	if !stopMoveOK {
		t.Fatalf("expected Interrupt during jump to emit MoveEvent(Kind=5, Direction=8, Speed=0)")
	}
}

func TestFireGodOracleBasicEnergyRShieldReductionMeleeSpaceWoundAndSameTickDot(t *testing.T) {
	ar, fc, p1, p2 := setupFireGodArena(t, nil)
	now := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	p2HP0 := p2.HP.String()

	// 1. Normal basic attack 380100 deals Energy damage (no burn), matching Python 2576.880.
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now)
	fireGodAdvanceTo(ar, fc, now+300)
	if p2.HP.String() != "2576.880" {
		t.Fatalf("basic 380100 HP = %s, want 2576.880 (Python oracle)", p2.HP.String())
	}
	for b := 380121; b <= 380125; b++ {
		if p2.HasBuff(b, fc.Now().UnixMilli()) {
			t.Fatalf("basic 380100 must not apply burn %d", b)
		}
	}

	// 2. R (slot 10): shield 380413 == 489.000, 380401 halves incoming basic damage.
	fireGodAdvanceTo(ar, fc, max(fc.Now().UnixMilli(), p1.CooldownEnd(0)))
	now = fc.Now().UnixMilli()
	p2.HP = pycompat.MustDecimal(p2HP0)
	p1.HP = pycompat.MustDecimal("1000")
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if len(p1.Shields) == 0 || p1.Shields[0].Remaining.String() != "489.000" {
		t.Fatalf("R shield 380413 = %+v, want 489.000", p1.Shields)
	}
	ar.HandleInput(p2.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 520, SY: 612, DX: 444, DY: 612,
	}), now)
	fireGodAdvanceTo(ar, fc, now+200)
	if len(p1.Shields) == 0 || p1.Shields[0].Remaining.String() != "310.354" || p1.HP.String() != "1000.000" {
		t.Fatalf("after enemy basic vs 380401+shield: shields=%+v hp=%s, want 310.354 / 1000.000", p1.Shields, p1.HP.String())
	}

	// 3. R stage-0 melee: 358.680 dmg on p2 and 269.010 heal on p1 (75% lifesteal).
	now = fc.Now().UnixMilli()
	p2Before := p2.HP
	p1Before := p1.HP
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now)
	var p2Lost, p1Healed = pycompat.DecimalFromInt(0), pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Sub(p2Lost, p2Before, p2.HP)
	_ = ar.DecCtx.Sub(p1Healed, p1.HP, p1Before)
	if p2Lost.String() != "358.680" || p1Healed.String() != "269.010" {
		t.Fatalf("R stage-0 melee lost=%s healed=%s, want 358.680 / 269.010", p2Lost.String(), p1Healed.String())
	}

	// 4. Space radial falloff (1390.507 at dist=76), 30% wound (700.000), and 3 fire_dot ticks (89.650, 89.650, 81.500).
	// Keep p1 stationary so fire_trail spawns no lava pools on p2.
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p2.HP = pycompat.MustDecimal("10000")
	p2.MaxHP = pycompat.MustDecimal("10000")
	// Clear prior trail from R before Space so trail starts cleanly at Space cast.
	fireGodAdvanceTo(ar, fc, now+2100)
	now = fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now)
	fireGodAdvanceTo(ar, fc, now+2000)
	detNow := fc.Now().UnixMilli()
	var spaceLost = pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Sub(spaceLost, pycompat.MustDecimal("10000"), p2.HP)
	if spaceLost.String() != "1390.507" {
		t.Fatalf("Space det (dist=76) lost=%s, want 1390.507", spaceLost.String())
	}
	healRes, err := p2.RestoreHP(ar, pycompat.MustDecimal("1000"), p2, detNow)
	if err != nil || healRes.EffectiveHeal.String() != "700.000" {
		t.Fatalf("burned p2 heal 1000 = %+v (err=%v), want 700.000 (30%% wound)", healRes, err)
	}
	wantDots := []string{"89.650", "89.650", "81.500"}
	for i, want := range wantDots {
		hpBefore := p2.HP
		fireGodAdvanceTo(ar, fc, detNow+int64(i+1)*1000)
		var dotLost = pycompat.DecimalFromInt(0)
		_ = ar.DecCtx.Sub(dotLost, hpBefore, p2.HP)
		if dotLost.String() != want {
			t.Fatalf("fire_dot tick %d lost=%s, want %s", i+1, dotLost.String(), want)
		}
	}
	fg := p1.Behavior.(*tanks.FireGodBehavior)
	if p2.HasBuff(380121, fc.Now().UnixMilli()) || fg.BurningCount(ar, p1, fc.Now().UnixMilli()) != 0 {
		t.Fatalf("expected 380121 expired and BurningCount==0 after +3000ms")
	}

	// 5. Lethal fire_dot at same-tick +3000ms expiry still triggers OnTargetDeath blast!
	cat := loadCatalogForTanks(t)
	sGun, _ := cat.TankStats(10000019, 5, 0)
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Bystander", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 560, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now = fc.Now().UnixMilli()
	ar.AddActor(p3, now)
	p1.SetCooldown(2, 380301, 0)
	p2.HP = pycompat.MustDecimal("1500")
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now)
	fireGodAdvanceTo(ar, fc, now+2000)
	// Set p2 HP so tick 1 & 2 leave <= 81.500 HP and tick 3 (same-tick as 380121 expiry) kills p2.
	p2.HP = pycompat.MustDecimal("240")
	p3BeforeBlast := p3.HP
	fireGodAdvanceTo(ar, fc, fc.Now().UnixMilli()+3350)
	if p2.Alive {
		t.Fatalf("expected p2 killed by fire_dot tick 3")
	}
	if p3.HP.Cmp(p3BeforeBlast) >= 0 {
		t.Fatalf("expected lethal fire_dot at +3000ms to trigger OnTargetDeath blast on p3")
	}
}

func TestFireGodEInterruptSilenceCleanseDurationsRespawnAndDeadlineValidation(t *testing.T) {
	ar, fc, p1, p2 := setupFireGodArena(t, nil)
	now := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	fg := p1.Behavior.(*tanks.FireGodBehavior)

	// 1. E (slot 1) interrupted by stun (380312) during 300ms ready emits EncodeInterrupt(380201) & restores speed.
	ar.FlushPackets()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)
	if !p1.Blocked(ar, "move", now) || !p1.Blocked(ar, "attack", now) {
		t.Fatalf("expected Blocked(move/attack) == true during E ready")
	}
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 380312, SourceID: p2.ID}, now+100)
	pkts := ar.FlushPackets()
	var gotInterrupt bool
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			gotInterrupt = true
		}
	}
	if !gotInterrupt || fg.IsReady() {
		t.Fatalf("expected stun during E ready to emit EncodeInterrupt and clear ready")
	}
	fireGodAdvanceTo(ar, fc, now+1700) // stun expires

	// 2. E interrupted by silence (229, EffectType=35) during 300ms ready via Update().
	p1.SetCooldown(1, 380201, 0)
	now = fc.Now().UnixMilli()
	ar.FlushPackets()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 229, SourceID: p2.ID}, now+50)
	pkts = fireGodAdvanceTo(ar, fc, now+100)
	gotInterrupt = false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			gotInterrupt = true
		}
	}
	if !gotInterrupt || fg.IsReady() {
		t.Fatalf("expected silence during E ready to interrupt via Update")
	}
	fireGodAdvanceTo(ar, fc, now+1200) // silence expires

	// 3. Silence during 550ms jump does NOT interrupt jump; ValidateNoUnregisteredTimeFields passes with active state.
	p1.SetCooldown(1, 380201, 0)
	now = fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if err := arena.ValidateNoUnregisteredTimeFields(fg); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields during ready: %v", err)
	}
	fireGodAdvanceTo(ar, fc, now+320) // in jump
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 229, SourceID: p2.ID}, now+320)
	if !fg.IsReady() {
		t.Fatalf("silence during E jump must NOT interrupt jump")
	}
	fireGodAdvanceTo(ar, fc, now+850) // land!
	landNow := fc.Now().UnixMilli()
	if err := arena.ValidateNoUnregisteredTimeFields(fg); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields after land (active marks/trail): %v", err)
	}
	if !p1.HasBuff(380214, landNow) || !p1.HasBuff(380215, landNow) {
		t.Fatalf("expected 380214/380215 after E land")
	}
	// Check 380214/380215 expire at +2000ms (not BuffTemplate 3000ms), and 380213 expires at +1500ms after +500ms knockup (not BuffTemplate 2000ms).
	fireGodAdvanceTo(ar, fc, landNow+500)
	if !p2.HasBuff(380213, fc.Now().UnixMilli()) {
		t.Fatalf("expected 380213 slow after 500ms knockup 380212")
	}
	fireGodAdvanceTo(ar, fc, landNow+1980)
	if !p2.HasBuff(380213, fc.Now().UnixMilli()) || !p1.HasBuff(380214, fc.Now().UnixMilli()) {
		t.Fatalf("expected 380213 (until +2000ms) and 380214 (until +2000ms) still active at +1980ms")
	}
	fireGodAdvanceTo(ar, fc, landNow+2000)
	if p2.HasBuff(380213, fc.Now().UnixMilli()) || p1.HasBuff(380214, fc.Now().UnixMilli()) || p1.HasBuff(380215, fc.Now().UnixMilli()) {
		t.Fatalf("expected 380213/380214/380215 expired at +2000ms")
	}

	// 4. Cleansing 380212 cancels delayed 380213 slow.
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p1.SetCooldown(1, 380201, 0)
	p2.HP = pycompat.MustDecimal("10000")
	p2.MaxHP = pycompat.MustDecimal("10000")
	now = fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	fireGodAdvanceTo(ar, fc, now+850)
	if !p2.HasBuff(380212, fc.Now().UnixMilli()) {
		t.Fatalf("expected 380212 knockup on p2")
	}
	p2.Cleanse(ar, fc.Now().UnixMilli())
	fireGodAdvanceTo(ar, fc, now+1400)
	if p2.HasBuff(380213, fc.Now().UnixMilli()) {
		t.Fatalf("cleansing 380212 must suppress delayed 380213 slow")
	}

	// 5. Death + Respawn: clears trail/ready/jump, increments Generation, and invalidates prior-gen marks from BurningCount.
	if fg.BurningCount(ar, p1, fc.Now().UnixMilli()) == 0 {
		t.Fatalf("expected BurningCount > 0 before FireGod death")
	}
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("99999"), arena.DamageOptions{School: combatmath.SchoolTrue}, fc.Now().UnixMilli())
	if p1.Alive || fg.BurningCount(ar, p1, fc.Now().UnixMilli()) != 0 {
		t.Fatalf("expected p1 dead and BurningCount==0")
	}
	fireGodAdvanceTo(ar, fc, fc.Now().UnixMilli()+2100) // respawn (default 2000ms in test arena)
	if !p1.Alive {
		t.Fatalf("expected p1 respawned")
	}
	if fg.BurningCount(ar, p1, fc.Now().UnixMilli()) != 0 {
		t.Fatalf("prior-generation burn marks must not count toward BurningCount after Respawn")
	}

	// 6. ShiftAll during active E ready & jump preserves exact timing.
	p1.SetCooldown(1, 380201, 0)
	now = fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	ar.ShiftAll(4000)
	fc.Advance(4000 * time.Millisecond)
	fireGodAdvanceTo(ar, fc, fc.Now().UnixMilli()+320)
	if !fg.IsReady() {
		t.Fatalf("expected E in jump after ShiftAll + 320ms")
	}
	fireGodAdvanceTo(ar, fc, fc.Now().UnixMilli()+540)
	if fg.IsReady() || !p1.HasBuff(380214, fc.Now().UnixMilli()) {
		t.Fatalf("expected E landed cleanly after ShiftAll")
	}
}
