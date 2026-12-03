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

func kanekiAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupKanekiArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "kaneki-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1076, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sKaneki, err := cat.TankStats(10000076, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000076): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Kaneki", TankID: 10000076, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sKaneki, Loadout: loadout, Behavior: tanks.NewBehavior(10000076, cat),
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

func TestKanekiBehaviorCapabilitiesChargeRegenAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupKanekiArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("KanekiBehavior must implement HandlesSlot0Cast() == true")
	}
	if keys := p1.Cooldowns.Keys(); len(keys) != 4 || keys[0] != 0 || keys[1] != 1 || keys[2] != 2 || keys[3] != 10 {
		t.Fatalf("expected deterministic Cooldowns order [0 1 2 10], got %v", keys)
	}
	if cs, ok := p1.Cooldowns.Get(10); !ok || cs.Charges == nil || cs.Charges.Available != 2 {
		t.Fatalf("expected initial R charges == 2, got %+v", cs)
	}
	cp, ok := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if !ok {
		t.Fatalf("KanekiBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 10, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 10")
	}

	// Slot 10 (R) -> charge skill inter-cast CD stays 5000ms, charge regen gets 20% CDR (10000ms -> 8000ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(10); cdEnd != now+5000 {
		t.Fatalf("expected charge-skill slot 10 inter-cast CD (%d), got %d", now+5000, cdEnd)
	}
	if cs, _ := p1.Cooldowns.Get(10); cs.Charges == nil || cs.Charges.Available != 1 || cs.NextCharge.AtMS != now+8000 {
		t.Fatalf("expected 1 charge and NextCharge %d, got charges=%v next=%d", now+8000, cs.Charges, cs.NextCharge.AtMS)
	}

	// Slot 2 (Space) -> 20% crystal CDR (20000ms -> 16000ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now+100)
	if cdEnd := p1.CooldownEnd(2); cdEnd != now+100+16000 {
		t.Fatalf("expected 20%% crystal CDR on slot 2 (%d), got %d", now+100+16000, cdEnd)
	}

	// Advance past charge regen (now+8000) and verify R regenerates to 2 charges.
	pkts := kanekiAdvanceTo(ar, fc, now+8000)
	if cs, _ := p1.Cooldowns.Get(10); cs.Charges.Available != 2 || cs.NextCharge.Active {
		t.Fatalf("expected R charge regenerated to 2 with NextCharge cleared, got charges=%+v next=%+v", cs.Charges, cs.NextCharge)
	}
	foundRCD := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			if dec, err := arena.DecodeCooldown(pkt.Payload); err == nil && dec.Slot == 10 && dec.Count == 2 && dec.NextChargeMS == 0 {
				foundRCD = true
			}
		}
	}
	if !foundRCD {
		t.Fatalf("expected S1572 cooldown packet on R charge refill")
	}
}

func TestKanekiPythonOracleESpaceRAndTick10SameTick(t *testing.T) {
	ar, fc, p1, p2 := setupKanekiArena(t, nil)
	now := fc.Now().UnixMilli()

	// Verify passive buff 350101 on spawn.
	if !p1.HasBuff(350101, now) {
		t.Fatalf("expected passive buff 350101 on spawn")
	}
	if p1.HP.String() != "5376" || p2.HP.String() != "2816" {
		t.Fatalf("unexpected initial HP: p1=%s p2=%s", p1.HP, p2.HP)
	}

	// Basic attack with start == dest must NOT fall back to generic shot.
	_ = ar.FlushPackets()
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now)
	if len(pkts) != 0 || p1.CooldownEnd(0) != 0 {
		t.Fatalf("expected rejected slot 0 cast (start==dest) with no fallback, got pkts=%d cd0=%d", len(pkts), p1.CooldownEnd(0))
	}

	// Cast E (slot 1) at now=1_000_000 -> 15% self HP cost -> 4569.600, CD 1006000.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if p1.HP.String() != "4569.600" || p1.CooldownEnd(1) != 1_006_000 {
		t.Fatalf("after E cast: got hp=%s cd1=%d, want 4569.600 / 1006000", p1.HP, p1.CooldownEnd(1))
	}

	_ = kanekiAdvanceTo(ar, fc, 1_000_200)
	if p1.HP.String() != "5160.960" || p2.HP.String() != "2465.112" {
		t.Fatalf("after E hit at 1000200: got p1=%s p2=%s, want 5160.960 / 2465.112", p1.HP, p2.HP)
	}
	if p1.CooldownEnd(1) != 1_001_560 {
		t.Fatalf("expected E hit refund CD to 1001560, got %d", p1.CooldownEnd(1))
	}
	if b111, ok := p1.BuffByTemplate(350111, 1_000_200); !ok || b111.Stacks != 1 {
		t.Fatalf("expected 350111 stack 1, got ok=%v %+v", ok, b111)
	}
	if b112, ok := p1.BuffByTemplate(350112, 1_000_200); !ok || b112.Stacks != 1 {
		t.Fatalf("expected 350112 stack 1, got ok=%v %+v", ok, b112)
	}
	if spd := pycompat.Round(p1.Speed(ar, 1_000_200)); spd != 163 {
		t.Fatalf("expected p1 speed 163 (+5%%), got %d", spd)
	}
	if b215, ok := p2.BuffByTemplate(350215, 1_000_200); !ok || b215.Stacks != 1 {
		t.Fatalf("expected p2 slow 350215 stack 1, got ok=%v %+v", ok, b215)
	}
	if spd := pycompat.Round(p2.Speed(ar, 1_000_200)); spd != 119 {
		t.Fatalf("expected p2 speed 119, got %d", spd)
	}

	// Cast Space (slot 2) at 1_000_200 and verify all 10 regen ticks including tick 10 at T+5000 (1_005_200).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), 1_000_200)
	wantRegenHP := []string{
		"5172.787", "5183.964", "5194.526", "5204.507", "5213.939",
		"5222.852", "5231.275", "5239.235", "5246.757", "5253.219",
	}
	for i, wantHP := range wantRegenHP {
		tMS := int64(1_000_200 + (i+1)*500)
		_ = kanekiAdvanceTo(ar, fc, tMS)
		if p1.HP.String() != wantHP {
			t.Fatalf("regen tick %d at %d: got hp=%s, want %s", i+1, tMS, p1.HP, wantHP)
		}
		if i < 9 {
			if !p1.HasBuff(350301, tMS) || !p1.HasBuff(350302, tMS) {
				t.Fatalf("expected 350301 and 350302 active at tick %d (%d)", i+1, tMS)
			}
		} else {
			if p1.HasBuff(350301, tMS) || p1.HasBuff(350302, tMS) {
				t.Fatalf("expected 350301 and 350302 expired at tick 10 (%d)", tMS)
			}
		}
	}

	// Cast R (slot 10) at 1_006_000 from 50% HP.
	_ = kanekiAdvanceTo(ar, fc, 1_006_000)
	p1.CommitHP(ar, pycompat.MustDecimal("2688"), p1, false, 1_006_000)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), 1_006_000)
	if p1.HP.String() != "2741.760" || p2.HP.String() != "1900.067" {
		t.Fatalf("after R at 1006000: got p1=%s p2=%s, want 2741.760 / 1900.067", p1.HP, p2.HP)
	}
	if cs, _ := p1.Cooldowns.Get(10); cs.Charges.Available != 1 || cs.NextCharge.AtMS != 1_016_000 {
		t.Fatalf("after R: expected 1 charge and NextCharge 1016000, got %+v", cs)
	}
	if !p2.HasBuff(350405, 1_006_000) {
		t.Fatalf("expected R slow debuff 350405 on p2")
	}
}

func TestKanekiSpaceStunCastLimitHitDamageContextStripDefensesAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupKanekiArena(t, nil)
	now := fc.Now().UnixMilli()

	// Stun Kaneki (EffectType 30): slots 0, 1, 10 are blocked, but Space (slot 2) works (iUseInStun).
	p1.ApplyBuff(ar, arena.BuffSpec{
		TemplateID: 999030, SourceID: p2.ID, EffectType: 30, DurationMS: 2000, HasDuration: true, Harmful: true, IsCC: true,
	}, now)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if p1.CooldownEnd(1) != 0 {
		t.Fatalf("expected E blocked while stunned, got cd1=%d", p1.CooldownEnd(1))
	}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now)
	if p1.CooldownEnd(2) != now+20000 || !p1.HasBuff(350302, now) || !p1.HasBuff(350303, now) {
		t.Fatalf("expected Space usable while stunned")
	}

	// LimitHit: 5% of 5376 = 268.800 per logical hit.
	// 1) Shared DamageContextID within one cast (two true-damage hits of 200 each -> total capped to 268.800).
	hpBefore := p1.HP
	ar.ActiveCaster = p2
	ar.DamageContextID = 777
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(200), arena.DamageOptions{School: combatmath.SchoolTrue}, now)
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(200), arena.DamageOptions{School: combatmath.SchoolTrue}, now)
	ar.ActiveCaster = nil
	ar.DamageContextID = 0
	// Expected HP: 5376 - 268.800 = 5107.200
	if p1.HP.String() != "5107.200" {
		t.Fatalf("expected two hits in same DamageContextID capped at 268.800 total (hp=5107.200 from %s), got %s", hpBefore, p1.HP)
	}

	// 2) BulletID hit capped at 268.800.
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(900), arena.DamageOptions{School: combatmath.SchoolTrue, BulletID: 9001}, now)
	if p1.HP.String() != "4838.400" {
		t.Fatalf("expected BulletID hit capped at 268.800 (hp=4838.400), got %s", p1.HP)
	}

	// 3) ShiftAll (+4000ms) pauses simulation cleanly: regen tick 1 at 1_000_500 shifts to 1_004_500.
	p1.CommitHP(ar, pycompat.DecimalFromInt(4000), p1, false, now)
	ar.ShiftAll(4000)
	fc.Advance(4000 * time.Millisecond)
	_ = kanekiAdvanceTo(ar, fc, now+4400)
	if p1.HP.String() != "4000.000" {
		t.Fatalf("expected no premature regen before shifted T+4500, got hp=%s", p1.HP)
	}
	_ = kanekiAdvanceTo(ar, fc, now+4500)
	// 5% of (5376 - 4000) = 68.800 -> 4068.800
	if p1.HP.String() != "4068.800" {
		t.Fatalf("expected shifted regen tick 1 at T+4500 to heal 68.800 -> 4068.800, got %s", p1.HP)
	}

	// 4) StripDefenses removes 350302 (LimitHit stops) without stopping 350301 regen.
	p1.StripDefenses(ar, now+4500)
	if p1.HasBuff(350302, now+4500) || !p1.HasBuff(350301, now+4500) {
		t.Fatalf("expected StripDefenses to remove 350302 while keeping 350301")
	}
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(500), arena.DamageOptions{School: combatmath.SchoolTrue}, now+4500)
	if p1.HP.String() != "3568.800" {
		t.Fatalf("expected un-capped 500 damage after 350302 stripped -> 3568.800, got %s", p1.HP)
	}
	_ = kanekiAdvanceTo(ar, fc, now+5000)
	// Tick 2 heals 5% of (5376 - 3568.800) = 90.360 -> 3659.160
	if p1.HP.String() != "3659.160" {
		t.Fatalf("expected 350301 regen tick 2 to continue after 350302 stripped -> 3659.160, got %s", p1.HP)
	}
}

func TestKanekiEThroughWallsDeadExpiryAndBorrowedMode(t *testing.T) {
	cat := loadCatalogForTanks(t)
	ar, fc, p1, p2 := setupKanekiArena(t, nil)
	now := fc.Now().UnixMilli()

	// Dead caster expires active 350211 projectile without hitting.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	p1.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, now+20)
	pkts := kanekiAdvanceTo(ar, fc, now+200)
	if p2.HP.String() != "2816" {
		t.Fatalf("expected dead caster 350211 to expire without damaging p2, got p2 hp=%s", p2.HP)
	}
	hasExpired := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil && len(su.ExpiredBullets) > 0 {
				hasExpired = true
			}
		}
	}
	if !hasExpired {
		t.Fatalf("expected ExpiredBullets when Kaneki dies mid-350211 flight")
	}

	// Borrowed mode (SetBorrowedMode(true)) suppresses _proc and Kaneki S1572 CD emission.
	donor := tanks.NewBehavior(10000076, cat)
	bb, ok := donor.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("KanekiBehavior must implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)
	donor.OnSpawn(ar, p2, now+200)
	if p2.HasBuff(350101, now+200) {
		t.Fatalf("borrowed OnSpawn must not apply 350101")
	}
	if pkt := donor.CooldownPacket(ar, p2, 1, now+200); pkt != nil {
		t.Fatalf("borrowed CooldownPacket must return nil")
	}
}

func TestKanekiEdgeCasesPassiveCapsThroughWallsDeathRespawnAndLimitHit(t *testing.T) {
	cat := loadCatalogForTanks(t)
	ar, fc, p1, p2 := setupKanekiArena(t, nil)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 540, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p3, now)

	// 1) Multi-target R hits p2 and p3 in the same cast:
	//    - Passive 100ms ICD limits proc to 1 stack (not 2)
	//    - Both hits heal 10% MaxHP each (+10% from 1 stack of 350111 = 591.360 * 2 = 1182.720)
	//    - Both enemies receive 350405 slow
	p1.CommitHP(ar, pycompat.MustDecimal("2000"), p1, false, now)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	// 2000 * 0.8 = 1600 -> + 2 * (537.6 * 1.1) = 1600 + 1182.720 = 2782.720
	if p1.HP.String() != "2782.720" {
		t.Fatalf("multi-target R heal mismatch: got %s want 2782.720", p1.HP)
	}
	if b111, ok := p1.BuffByTemplate(350111, now); !ok || b111.Stacks != 1 {
		t.Fatalf("expected 1 stack of 350111 due to 100ms ICD on multi-target R, got ok=%v %+v", ok, b111)
	}
	if !p2.HasBuff(350405, now) || !p3.HasBuff(350405, now) {
		t.Fatalf("expected 350405 slow on both cone targets")
	}

	// 2) Passive stacks cap at 5 (via E hits >= 1.56s apart) -> speed 194 (+25%), heal +50%.
	// Also verifies E slow 350215 stacks 1 -> 2 -> 3 and caps at 3 (p2 speed == 68).
	_ = kanekiAdvanceTo(ar, fc, now+6000)
	for i := 0; i < 5; i++ {
		tE := fc.Now().UnixMilli()
		p1.CommitHP(ar, pycompat.MustDecimal("4000"), p1, false, tE)
		p2.CommitHP(ar, pycompat.MustDecimal("2816"), p2, false, tE)
		ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
		}), tE)
		_ = kanekiAdvanceTo(ar, fc, tE+200)
		// Space 1750ms between casts (>1500ms refunded E CD, <2500ms slow duration, <5000ms passive duration).
		_ = kanekiAdvanceTo(ar, fc, tE+1750)
	}
	curT := fc.Now().UnixMilli()
	if b111, ok := p1.BuffByTemplate(350111, curT); !ok || b111.Stacks != 5 {
		t.Fatalf("expected 350111 capped at 5 stacks, got ok=%v %+v", ok, b111)
	}
	if b112, ok := p1.BuffByTemplate(350112, curT); !ok || b112.Stacks != 5 {
		t.Fatalf("expected 350112 capped at 5 stacks, got ok=%v %+v", ok, b112)
	}
	if spd := pycompat.Round(p1.Speed(ar, curT)); spd != 194 {
		t.Fatalf("expected Kaneki speed 194 at 5 passive stacks, got %d", spd)
	}
	if b215, ok := p2.BuffByTemplate(350215, curT); !ok || b215.Stacks != 3 {
		t.Fatalf("expected 350215 slow capped at 3 stacks, got ok=%v %+v", ok, b215)
	}
	if spd := pycompat.Round(p2.Speed(ar, curT)); spd != 68 {
		t.Fatalf("expected p2 speed 68 at 3 slow stacks, got %d", spd)
	}
	p1.CommitHP(ar, pycompat.MustDecimal("2000"), p1, false, curT)
	_, _ = p1.RestoreHP(ar, pycompat.MustDecimal("537.6"), p1, curT)
	if p1.HP.String() != "2806.400" {
		t.Fatalf("expected 5-stack +50%% heal (2000 + 806.400 = 2806.400), got %s", p1.HP)
	}

	// 3) E (350211) passes through static Map 101 inner wall (504,432)-(936,504).
	p1.Position = geometry.IntPoint{X: 720, Y: 360}
	p2.Position = geometry.IntPoint{X: 720, Y: 560}
	p2.CommitHP(ar, pycompat.MustDecimal("2816"), p2, false, curT)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 720, DY: 560,
	}), curT)
	_ = kanekiAdvanceTo(ar, fc, curT+400)
	if p2.HP.String() == "2816" {
		t.Fatalf("expected E (350211) to pass through static wall and hit p2")
	}

	// 4) LimitHit: CurrentFlight fallback (BulletID == 0) shares 5% cap, while ResolvedDamage bypasses LimitHit.
	curT = fc.Now().UnixMilli()
	p1.CommitHP(ar, pycompat.MustDecimal("5376"), p1, false, curT)
	_ = kanekiAdvanceTo(ar, fc, curT+20000)
	curT = fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), curT)
	fakeProj := &arena.FlightProjectile{ID: 88888, OwnerID: p2.ID}
	ar.CurrentFlight = fakeProj
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(200), arena.DamageOptions{School: combatmath.SchoolTrue}, curT)
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(200), arena.DamageOptions{School: combatmath.SchoolTrue}, curT)
	ar.CurrentFlight = nil
	if p1.HP.String() != "5107.200" {
		t.Fatalf("expected CurrentFlight fallback to cap two hits to 268.800 total -> 5107.200, got %s", p1.HP)
	}
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(500), arena.DamageOptions{
		School:         combatmath.SchoolTrue,
		ResolvedDamage: pycompat.DecimalFromInt(500),
	}, curT)
	if p1.HP.String() != "4607.200" {
		t.Fatalf("expected ResolvedDamage to bypass LimitHit -> 4607.200, got %s", p1.HP)
	}

	// 5) Low-HP self-cost floor: min(hp, max(1, hp*0.85)).
	p1.CommitHP(ar, pycompat.MustDecimal("1.100"), p1, false, curT)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), curT)
	if p1.HP.String() != "1.000" {
		t.Fatalf("expected low-HP E cost to clamp at 1.000, got %s", p1.HP)
	}

	// 6) Death + Respawn + ShiftAll on R charge timer:
	//    - Consume 1 R charge (starting 10s refill timer), ShiftAll(+3000ms), then kill Kaneki.
	//    - Space regen stops on death; Respawn restores 350101; R charge refills at shifted deadline!
	_ = kanekiAdvanceTo(ar, fc, curT+10000)
	curT = fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), curT)
	if cs, _ := p1.Cooldowns.Get(10); cs.Charges.Available != 1 {
		t.Fatalf("expected 1 R charge before ShiftAll, got %d", cs.Charges.Available)
	}
	expectedRefill := curT + 10000 + 3000
	ar.ShiftAll(3000)
	fc.Advance(3000 * time.Millisecond)
	_ = kanekiAdvanceTo(ar, fc, curT+3100)
	p1.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, curT+3100)
	if p1.Alive {
		t.Fatalf("expected Kaneki dead")
	}
	// Advance past 2000ms respawn delay, before shifted R refill.
	_ = kanekiAdvanceTo(ar, fc, expectedRefill-500)
	if !p1.Alive || !p1.HasBuff(350101, expectedRefill-500) {
		t.Fatalf("expected Kaneki respawned with 350101 passive")
	}
	if cs, _ := p1.Cooldowns.Get(10); cs.Charges.Available != 1 {
		t.Fatalf("expected R charge still 1 before shifted refill %d, got %d", expectedRefill, cs.Charges.Available)
	}
	_ = kanekiAdvanceTo(ar, fc, expectedRefill)
	if cs, _ := p1.Cooldowns.Get(10); cs.Charges.Available != 2 {
		t.Fatalf("expected R charge refilled to 2 at shifted deadline %d, got %d", expectedRefill, cs.Charges.Available)
	}
}
