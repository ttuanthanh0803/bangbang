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

type ghostWaterWallStub struct {
	arena.BaseBehavior
	rect geometry.Rect
}

func (w *ghostWaterWallStub) WaterWallRects(_ int64) []geometry.Rect {
	return []geometry.Rect{w.rect}
}

func ghostAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupGhostArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "ghost-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1038, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sGh, err := cat.TankStats(10000038, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000038): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Ghost", TankID: 10000038, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sGh, Loadout: loadout, Behavior: tanks.NewBehavior(10000038, cat),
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

func TestGhostSlot0RejectRFlameStealthSpaceChannelAndSoulForm(t *testing.T) {
	ar, fc, p1, p2 := setupGhostArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(312101, now) {
		t.Fatalf("expected spawn buff 312101")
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

	// R (slot 10) hits stealthed p2 within 192px, applies 312403, and uses 4800ms CDR minus 2000ms refund = 2800ms.
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now+15)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now+20)
	if p2.HP.String() == p2HPBefore || !p2.HasBuff(312403, now+20) || p1.CooldownEnd(10) != now+20+2800 {
		t.Fatalf("expected R to hit stealthed p2 and apply 2800ms net CDR; cd=%d", p1.CooldownEnd(10))
	}

	// Space (slot 2) channels on visible enemy -> IsReady() == true, 20000ms CDR.
	p2.RemoveBuffByTemplate(ar, 358902, now+25)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 2, DX: 520, DY: 612,
	}), now+30)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.CooldownEnd(2) != now+30+20000 {
		t.Fatalf("expected Space channel IsReady() and 20000ms CDR; cd=%d", p1.CooldownEnd(2))
	}

	// Lethal hit transforms Ghost into soul form (312111), interrupts channel, and hellfire ticks hit stealthed p2.
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now+35)
	p2.Damage(ar, p1, pycompat.MustDecimal("99999"), arena.DamageOptions{School: "true"}, now+40)
	if !p1.Alive || !p1.HasBuff(312111, now+40) || p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected soul form 312111 and interrupted channel")
	}
	ghostAdvanceTo(ar, fc, now+400)
	if !p2.HasBuff(312124, now+400) {
		t.Fatalf("expected soul form hellfire to hit stealthed p2 and apply 312124")
	}
}

func TestGhostEHooksPullSilenceAquamanAbsorbWaterWallAndMoveDirection(t *testing.T) {
	// 1. E hook (312201) pulls enemy to 72px, emits MoveEvent with Direction=8, silences (312212), and deals energy damage.
	ar, fc, p1, p2 := setupGhostArena(t, nil)
	p2.Position = geometry.IntPoint{X: 644, Y: 612} // 200px east
	now := fc.Now().UnixMilli()
	p2HPBefore := p2.HP.String()

	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 644, DY: 612,
	}), now)
	pkts = append(pkts, ghostAdvanceTo(ar, fc, now+600)...)
	cur := fc.Now().UnixMilli()
	if p2.HP.String() == p2HPBefore || !p2.HasBuff(312212, cur) {
		t.Fatalf("expected E hook to damage and silence p2; hp=%s->%s silence=%v", p2HPBefore, p2.HP.String(), p2.HasBuff(312212, cur))
	}
	if dist := geometry.Dist(ghostPt(p1.Position), ghostPt(p2.Position)); dist < 70 || dist > 74 {
		t.Fatalf("expected E hook to pull p2 to ~72px, got dist=%.2f pos=%+v", dist, p2.Position)
	}
	sawPullMoveDir8 := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, m := range su.Moves {
					if int(m.Owner) == p2.ID && m.Kind == 5 && m.Direction == 8 {
						sawPullMoveDir8 = true
					}
				}
			}
		}
	}
	if !sawPullMoveDir8 {
		t.Fatalf("expected MoveEvent(Kind=5, Direction=8) on E hook pull")
	}

	// 2. Aquaman Q dash (96px absorb) intercepts E hook passing 75px away (outside Ghost 54px contact radius).
	ar2, fc2, g2, e2 := setupGhostArena(t, nil)
	e2.Position = geometry.IntPoint{X: 100, Y: 100}
	cat := loadCatalogForTanks(t)
	sAq, err := cat.TankStats(10000110, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000110): %v", err)
	}
	aq := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Aquaman", TankID: 10000110, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 620, Y: 687}, // 75px south of line y=612
		Stats: sAq, Behavior: tanks.NewBehavior(10000110, cat),
	})
	now2 := fc2.Now().UnixMilli()
	ar2.AddActor(aq, now2)
	// Start Aquaman Q dash (slot 1) westward along y=687 so dash absorb aura crosses Ghost's hook path at 75px offset.
	ar2.HandleInput(aq.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 400, DY: 687,
	}), now2)
	// Fire Ghost E east along y=612.
	pkts2 := ar2.HandleInput(g2.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now2+20)
	pkts2 = append(pkts2, ghostAdvanceTo(ar2, fc2, now2+500)...)
	sawExpired := false
	for _, pkt := range pkts2 {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil && len(su.ExpiredBullets) > 0 {
				sawExpired = true
			}
		}
	}
	if !sawExpired {
		t.Fatalf("expected Aquaman dash aura (96px) to absorb and expire Ghost E hook at 75px offset")
	}

	// 3. ThuyTinh water wall blocks Ghost E hook before hitting enemy behind it.
	ar3, fc3, g3, e3 := setupGhostArena(t, nil)
	e3.Position = geometry.IntPoint{X: 700, Y: 612}
	now3 := fc3.Now().UnixMilli()
	wallActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Wall", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 560, Y: 612},
		Stats:    e3.Stats,
		Behavior: &ghostWaterWallStub{rect: geometry.Rect{Left: 540, Top: 560, Right: 610, Bottom: 664}},
	})
	ar3.AddActor(wallActor, now3)
	e3HPBefore := e3.HP.String()
	pkts3 := ar3.HandleInput(g3.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar3.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now3)
	pkts3 = append(pkts3, ghostAdvanceTo(ar3, fc3, now3+800)...)
	if e3.HP.String() != e3HPBefore {
		t.Fatalf("expected water wall to block Ghost E hook from hitting enemy behind wall; hp %s->%s", e3HPBefore, e3.HP.String())
	}
}

func TestGhostSpaceChannel5TicksDefBuffsCCImmunityAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupGhostArena(t, nil)
	now := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 560, Y: 612}
	armorBefore := p1.CombatStat(ar, "iArmor", now)
	egArmorBefore := p1.CombatStat(ar, "iEgArmor", now)

	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 2, DX: 560, DY: 612,
	}), now)

	// Verify MoveEvent Direction=8, defense buffs (+200%), CC immunity while channeling.
	sawDir8 := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, m := range su.Moves {
					if int(m.Owner) == p1.ID && m.Kind == 5 && m.Direction == 8 {
						sawDir8 = true
					}
				}
			}
		}
	}
	if !sawDir8 {
		t.Fatalf("expected Space channel MoveEvent(Kind=5, Direction=8)")
	}
	if !p1.HasBuff(312331, now) || !p1.HasBuff(312341, now) || !p2.HasBuff(312311, now) || !p2.HasBuff(312321, now) {
		t.Fatalf("expected Space buffs on Ghost and target")
	}
	if !p1.CCImmune(ar, true, now) {
		t.Fatalf("expected Ghost to be CC immune (including slows) while channeling Space")
	}
	if p1.CombatStat(ar, "iArmor", now).Cmp(armorBefore) <= 0 || p1.CombatStat(ar, "iEgArmor", now).Cmp(egArmorBefore) <= 0 {
		t.Fatalf("expected +200%% armor/egArmor during Space channel")
	}

	// Pause/resume via ShiftAll after 1100ms (2 ticks done) and verify remaining 3 ticks complete + S1583 interrupt emitted.
	ghostAdvanceTo(ar, fc, now+1100)
	const shiftMS = int64(5000)
	ar.ShiftAll(shiftMS)
	fc.Advance(time.Duration(shiftMS) * time.Millisecond)
	shiftedBase := fc.Now().UnixMilli()
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected Space channel still active after ShiftAll at +1100ms")
	}
	// Advance to shifted +2400ms (still active) then +2500ms (finished).
	ghostAdvanceTo(ar, fc, now+shiftMS+2400)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected Space channel still active at shifted +2400ms")
	}
	endPkts := ghostAdvanceTo(ar, fc, now+shiftMS+2500)
	_ = shiftedBase
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected Space channel to finish at shifted +2500ms")
	}
	sawInterrupt := false
	for _, pkt := range endPkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			intr, err := arena.DecodeInterrupt(pkt.Payload)
			if err == nil && int(intr.OwnerID) == p1.ID && intr.SkillID == 312301 {
				sawInterrupt = true
			}
		}
	}
	if !sawInterrupt {
		t.Fatalf("expected S1583 interrupt packet at Space channel end")
	}
}

func TestGhostSoulFormHealBlockEmberRevivalAndDeathFlame(t *testing.T) {
	ar, fc, p1, p2 := setupGhostArena(t, nil)
	now := fc.Now().UnixMilli()
	baseMaxHP := p1.MaxHP.String()

	// Lethal hit transforms Ghost into soul form: 150% HP, 200ms invuln (312111), heal blocked (312118), attack blocked.
	p2.Damage(ar, p1, pycompat.MustDecimal("99999"), arena.DamageOptions{School: combatmath.SchoolTrue}, now)
	if !p1.Alive || !p1.HasBuff(312111, now) || !p1.HasBuff(312118, now) {
		t.Fatalf("expected soul form buffs 312111 and 312118")
	}
	expectedSoulMax := ghostDecMul(ar, p1.Stats["iHp"], "1.5")
	if p1.MaxHP.Cmp(expectedSoulMax) != 0 {
		t.Fatalf("expected soul form MaxHP=%s, got %s", expectedSoulMax.String(), p1.MaxHP.String())
	}
	// Invuln for 200ms blocks damage at +100ms.
	ghostAdvanceTo(ar, fc, now+100)
	hpBeforeInvuln := p1.HP.String()
	p2.Damage(ar, p1, pycompat.MustDecimal("500"), arena.DamageOptions{School: combatmath.SchoolTrue}, now+100)
	if p1.HP.String() != hpBeforeInvuln {
		t.Fatalf("expected 312111 invuln to block damage at +100ms; hp %s->%s", hpBeforeInvuln, p1.HP.String())
	}
	// Damage works after 200ms and RestoreHP heals 0 in soul form.
	ghostAdvanceTo(ar, fc, now+250)
	p2.Damage(ar, p1, pycompat.MustDecimal("1000"), arena.DamageOptions{School: combatmath.SchoolTrue}, now+250)
	hpDamaged := p1.HP.String()
	res, err := p1.RestoreHP(ar, pycompat.MustDecimal("500"), p1, now+250)
	if err != nil || res.EffectiveHeal.Sign() != 0 || p1.HP.String() != hpDamaged {
		t.Fatalf("expected RestoreHP to heal 0 in soul form (312118), got eff=%v hp=%s->%s", res.EffectiveHeal, hpDamaged, p1.HP.String())
	}
	// Attack blocked in soul form.
	if !p1.Blocked(ar, "attack", now+250) {
		t.Fatalf("expected Ghost attack blocked in soul form")
	}

	// Keep p2 in 168px range for 10 hellfire ticks (every 300ms: +300..+3000) -> 10th hit revives Ghost with 312161 and base MaxHP.
	// Give p2 enough HP to survive 10 hellfire ticks.
	p2.MaxHP = pycompat.MustDecimal("99999")
	p2.HP = pycompat.MustDecimal("99999")
	ghostAdvanceTo(ar, fc, now+3100)
	cur := fc.Now().UnixMilli()
	if !p1.HasBuff(312161, cur) || p1.HasBuff(312121, cur) || p1.MaxHP.String() != baseMaxHP {
		t.Fatalf("expected 10 ember hits to revive Ghost (312161 active, form cleared, MaxHP=%s); got MaxHP=%s 312161=%v", baseMaxHP, p1.MaxHP.String(), p1.HasBuff(312161, cur))
	}

	// Wait for passive CD (10000ms total since transform) across ShiftAll, transform again, build 312124 stacks, then kill soul -> death_flame after 410ms.
	ar.ShiftAll(2000)
	fc.Advance(2000 * time.Millisecond)
	ghostAdvanceTo(ar, fc, now+2000+10100)
	t2 := fc.Now().UnixMilli()
	p2.Damage(ar, p1, pycompat.MustDecimal("99999"), arena.DamageOptions{School: combatmath.SchoolTrue}, t2)
	if !p1.HasBuff(312111, t2) {
		t.Fatalf("expected second passive transform after 10000ms shifted CD")
	}
	// Let 2 hellfire ticks apply 2 stacks of 312124 on p2 (+300ms, +600ms).
	ghostAdvanceTo(ar, fc, t2+650)
	if inst, ok := p2.BuffByTemplate(312124, fc.Now().UnixMilli()); !ok || inst.Stacks < 2 {
		t.Fatalf("expected >=2 stacks of 312124 on p2 before soul death, got ok=%v", ok)
	}
	// Kill soul -> death_flame object 312411 spawned, detonates +410ms later.
	tKill := fc.Now().UnixMilli()
	p2.Damage(ar, p1, pycompat.MustDecimal("99999"), arena.DamageOptions{School: combatmath.SchoolTrue}, tKill)
	if p1.Alive {
		t.Fatalf("expected soul form lethal damage to kill Ghost")
	}
	p2BeforeDeathFlame := p2.HP.String()
	ghostAdvanceTo(ar, fc, tKill+420)
	if p2.HP.String() == p2BeforeDeathFlame {
		t.Fatalf("expected death_flame 312411 to damage p2 410ms after soul death")
	}
	// Respawn at +2000ms re-applies 312101.
	ghostAdvanceTo(ar, fc, tKill+2050)
	if !p1.Alive || !p1.HasBuff(312101, fc.Now().UnixMilli()) {
		t.Fatalf("expected Ghost respawn to restore alive=true and passive buff 312101")
	}
}

func ghostPt(p geometry.IntPoint) geometry.Point {
	return geometry.Point{X: float64(p.X), Y: float64(p.Y)}
}

func ghostDecMul(ar *arena.Arena, val, mult string) *apd.Decimal {
	d := pycompat.MustDecimal(val)
	m := pycompat.MustDecimal(mult)
	var out apd.Decimal
	_ = ar.DecCtx.Mul(&out, d, m)
	return &out
}
