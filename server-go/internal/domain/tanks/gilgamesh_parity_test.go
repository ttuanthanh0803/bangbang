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

func gilgameshAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupGilgameshArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "gilgamesh-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1088, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sGil, err := cat.TankStats(10000088, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000088): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Gilgamesh", TankID: 10000088, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sGil, Loadout: loadout, Behavior: tanks.NewBehavior(10000088, cat),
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

func TestGilgameshSlot0RejectEFieldStealthSpaceWeaponsAndRShield(t *testing.T) {
	ar, fc, p1, p2 := setupGilgameshArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(362101, now) || !p1.HasBuff(362102, now) {
		t.Fatalf("expected spawn buffs 362101/362102")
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

	// E (slot 1) uses IsAreaTargetable (enemies(area=True)): must NOT hit unrevealed stealthed (358902) p2,
	// and uses 6400ms CDR (8000*0.8).
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now+15)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+20)
	if p1.CooldownEnd(1) != now+20+6400 {
		t.Fatalf("expected E CDR = %d, got %d", now+20+6400, p1.CooldownEnd(1))
	}
	gilgameshAdvanceTo(ar, fc, now+400)
	if p2.HP.String() != p2HPBefore || p2.HasBuff(362203, now+400) {
		t.Fatalf("expected E field to miss unrevealed stealthed p2; hp=%s->%s has362203=%v", p2HPBefore, p2.HP.String(), p2.HasBuff(362203, now+400))
	}

	// Once revealed (effect 32 = 40109), subsequent E field ticks hit p2 and stack 362203 up to 2 (intentional Group 2 XML fix).
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 40109, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now+400)
	gilgameshAdvanceTo(ar, fc, now+1000)
	if p2.HP.String() == p2HPBefore || !p2.HasBuff(362203, now+1000) {
		t.Fatalf("expected E field to hit revealed p2 and apply 362203")
	}
	if inst, ok := p2.BuffByTemplate(362203, now+1000); !ok || inst.Stacks != 2 {
		t.Fatalf("expected E slow 362203 stacked to 2, got ok=%v inst=%+v", ok, inst)
	}

	// R (slot 10) grants 20% MaxHP shield 362402, 362401 (+15% atk), 362403 (+40% spd) and 6400ms CDR.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), now+1010)
	if !p1.HasBuff(362402, now+1010) || !p1.HasBuff(362401, now+1010) || !p1.HasBuff(362403, now+1010) || p1.CooldownEnd(10) != now+1010+6400 {
		t.Fatalf("expected R buffs/shield and 6400ms CDR; cd=%d", p1.CooldownEnd(10))
	}
	// Breaking R shield removes 362402 while keeping 362401/362403 (800 > 20% of 3232 = 646.4 shield, non-lethal).
	p2.Damage(ar, p1, pycompat.DecimalFromInt(800), arena.DamageOptions{School: combatmath.SchoolTrue}, now+1020)
	if !p1.Alive || p1.HasBuff(362402, now+1020) || !p1.HasBuff(362401, now+1020) || !p1.HasBuff(362403, now+1020) {
		t.Fatalf("expected broken R shield to remove 362402 while keeping p1 alive with 362401/362403")
	}

	// Space (slot 2) fires 40 weapons + 20000ms CDR, seals basic & E (not R), and boosts speed.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+1040)
	if p1.CooldownEnd(2) != now+1040+20000 {
		t.Fatalf("expected Space CDR = %d, got %d", now+1040+20000, p1.CooldownEnd(2))
	}
	if !p1.SkillSealed(ar, 0, now+1040) || !p1.SkillSealed(ar, 1, now+1040) || p1.SkillSealed(ar, 10, now+1040) {
		t.Fatalf("expected Space 362304 to seal slots 0/1 only, not 10")
	}
	// Advancing past 4300ms Space duration finishes all 40 shots and clears Space buffs.
	gilgameshAdvanceTo(ar, fc, now+5400)
	if p1.HasBuff(362302, now+5400) || p1.HasBuff(362303, now+5400) || p1.HasBuff(362304, now+5400) {
		t.Fatalf("expected Space buffs cleared after 4300ms")
	}
}

func TestGilgameshPassive7HitsConstantSlowAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupGilgameshArena(t, nil)
	now := fc.Now().UnixMilli()

	// Basic attack (362100) must NOT apply passive mark 362103.
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now+20)
	gilgameshAdvanceTo(ar, fc, now+200)
	if p2.HasBuff(362103, now+200) {
		t.Fatalf("basic attack 362100 must not apply passive mark 362103")
	}

	// Cast E at now+200: ticks at +500, +800, +1100, +1400, +1700, +2000 (6 skill hits).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+200)
	gilgameshAdvanceTo(ar, fc, now+2020)
	if !p2.HasBuff(362103, now+2020) || p2.HasBuff(362107, now+2020) {
		t.Fatalf("expected 6 hits to hold 362103 without triggering 362107 yet")
	}

	// Pause/resume via ShiftAll(+5000ms): mark hit timestamps must shift so the 7th hit at shifted +2300 triggers 362107!
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	shiftedNow := fc.Now().UnixMilli() // now + 7020
	if !p2.HasBuff(362103, shiftedNow) {
		t.Fatalf("expected 362103 still active after ShiftAll(5000)")
	}
	gilgameshAdvanceTo(ar, fc, now+7320)
	if p2.HasBuff(362103, now+7320) {
		t.Fatalf("expected 7th E tick after ShiftAll to consume 362103")
	}
	if !p2.HasBuff(362107, now+7320) {
		t.Fatalf("expected 7th E tick after ShiftAll to apply 362107 (2000ms)")
	}

	// 362107 must remain a constant -50% slow for the full 2000ms (check at +600ms after 5-stack 362203 expires, and at +1600ms past XML 1500ms).
	baseSpd := p2.Stats["iSpeed"]
	spdAfterE := p2.Speed(ar, now+7320+600)
	spdLate := p2.Speed(ar, now+7320+1600)
	if baseSpd == "" || spdAfterE != spdLate {
		t.Fatalf("expected constant -50%% slow for 362107 across 2000ms: t600=%v t1600=%v", spdAfterE, spdLate)
	}
	gilgameshAdvanceTo(ar, fc, now+7320+2000)
	if p2.HasBuff(362107, now+7320+2000) {
		t.Fatalf("expected 362107 to expire at +2000ms")
	}
	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields(p1): %v", err)
	}
}

func TestGilgameshSpaceWindupCCImmunityInterruptSilenceDeathRespawn(t *testing.T) {
	ar, fc, p1, p2 := setupGilgameshArena(t, nil)
	now := fc.Now().UnixMilli()

	// Cast Space (slot 2) at now+20: windup [now+20, now+320).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+20)

	// During windup (now+100), Gilgamesh is CC immune to both stun (511205) and slow (362203).
	if _, ok := p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 511205, SourceID: p2.ID}, now+100); ok {
		t.Fatalf("expected Space windup to resist stun")
	}
	if _, ok := p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 362203, SourceID: p2.ID}, now+100); ok {
		t.Fatalf("expected Space windup to resist slow")
	}

	// After windup (now+340 >= sweep.begin=now+320), stun interrupts and cancels Space buffs.
	gilgameshAdvanceTo(ar, fc, now+340)
	if _, ok := p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 511205, SourceID: p2.ID}, now+340); !ok {
		t.Fatalf("expected stun to land after Space windup")
	}
	if p1.HasBuff(362302, now+340) || p1.HasBuff(362303, now+340) || p1.HasBuff(362304, now+340) {
		t.Fatalf("expected post-windup stun interrupt to clear Space buffs")
	}
	p1.RemoveBuffByTemplate(ar, 511205, now+340)

	// Reset Space CD and test silence (301306, mask=4) cancelling Space on Update after windup.
	p1.SetCooldown(2, 362301, 0)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+360)
	gilgameshAdvanceTo(ar, fc, now+700)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 301306, SourceID: p2.ID}, now+700)
	gilgameshAdvanceTo(ar, fc, now+720)
	if p1.HasBuff(362302, now+720) || p1.HasBuff(362304, now+720) {
		t.Fatalf("expected silence on slot 2 after windup to cancel Space via Update")
	}
	p1.RemoveBuffByTemplate(ar, 301306, now+720)

	// Death during Space windup clears sweep, and Respawn clears marks and restores 362101/362102.
	p1.SetCooldown(2, 362301, 0)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+740)
	p2.Damage(ar, p1, pycompat.DecimalFromInt(999999), arena.DamageOptions{School: combatmath.SchoolTrue}, now+760)
	if p1.Alive {
		t.Fatalf("expected lethal damage to kill p1")
	}
	gilgameshAdvanceTo(ar, fc, now+760+p1.RespawnDelayMS+20)
	if !p1.Alive || !p1.HasBuff(362101, fc.Now().UnixMilli()) || !p1.HasBuff(362102, fc.Now().UnixMilli()) {
		t.Fatalf("expected p1 respawned with 362101/362102")
	}
	if p1.HasBuff(362302, fc.Now().UnixMilli()) || p1.HasBuff(362305, fc.Now().UnixMilli()) {
		t.Fatalf("expected no stale Space buffs after death/respawn")
	}
	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields(p1) after lifecycle: %v", err)
	}
}
