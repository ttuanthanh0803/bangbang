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

func draculaAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupDraculaArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "dracula-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1057, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sDrac, err := cat.TankStats(10000057, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000057): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Dracula", TankID: 10000057, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sDrac, Loadout: loadout, Behavior: tanks.NewBehavior(10000057, cat),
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

func TestDraculaSlot0RejectBatStealthHitLinkLoansAndSpaceSwap(t *testing.T) {
	ar, fc, p1, p2 := setupDraculaArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(332101, now) || !p1.HasBuff(332103, now) {
		t.Fatalf("expected spawn buffs 332101..332103")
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

	// E (slot 1) initial burst uses area=True (IsAreaTargetable), so stealthed p2 is NOT hit.
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 3000, HasDuration: true}, now+15)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+20)
	if p2.HP.String() != p2HPBefore || p1.CooldownEnd(1) != now+20+6400 {
		t.Fatalf("expected E initial burst to skip stealthed p2 and set 6400ms CDR; hpBefore=%s hpAfter=%s cd=%d", p2HPBefore, p2.HP.String(), p1.CooldownEnd(1))
	}

	// Cancel lock prevents ending bat form before +500ms; once >= 500ms and p2 unstealthed, cancel burst hits p2.
	earlyCancel := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+200)
	if len(earlyCancel) != 0 || !p1.HasBuff(332205, now+200) {
		t.Fatalf("expected bat cancel to be locked before 500ms")
	}
	draculaAdvanceTo(ar, fc, now+550)
	p2.RemoveBuffByTemplate(ar, 358902, now+550)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+550)
	if p1.HasBuff(332205, now+550) || !p1.HasBuff(332221, now+550) || p2.HP.String() == p2HPBefore {
		t.Fatalf("expected E cancel after 500ms to end bat, grant 332221, and burst visible p2")
	}

	// Space (slot 2) enters 1500ms ritual (IsReady() == true) and swaps HP% on completion.
	p1.HP = pycompat.MustDecimal("1000")
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 2, DX: 520, DY: 612,
	}), now+560)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.CooldownEnd(2) != now+560+24000 {
		t.Fatalf("expected Space IsReady() and 24000ms CDR; cd=%d", p1.CooldownEnd(2))
	}
	draculaAdvanceTo(ar, fc, now+2100)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.HP.Cmp(pycompat.MustDecimal("1000")) <= 0 {
		t.Fatalf("expected Space swap to heal Dracula above 1000, got HP=%s", p1.HP.String())
	}
}

func TestDraculaBatFirstTickHitTimeLifestealAndDotNoCrystalVamp(t *testing.T) {
	ar, fc, p1, p2 := setupDraculaArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 29, ValueType: 2, Value: "0.5"}},
	})
	now := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 600, Y: 612}
	p1.HP = pycompat.MustDecimal("500")

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+20)
	// Confirm physical immunity (332205) and basic projectile block (332206) during bat form.
	outPhys, _ := p2.Damage(ar, p1, pycompat.DecimalFromInt(500), arena.DamageOptions{
		School: combatmath.SchoolPhysical,
	}, now+40)
	if outPhys.Result.HPLoss != nil && outPhys.Result.HPLoss.Sign() > 0 {
		t.Fatalf("expected 332205 physical immunity during bat form")
	}
	if !p2.ProjectileBlocked(p1, true, now+40) || p2.ProjectileBlocked(p1, false, now+40) {
		t.Fatalf("expected 332206 to block basic projectiles only")
	}

	// Move p2 adjacent to p1 right before +500ms bat shot so 332211 hits on the very first FlightStep tick.
	p2.Position = geometry.IntPoint{X: 460, Y: 612}
	hpBeforeBatShot := p1.HP
	draculaAdvanceTo(ar, fc, now+540)
	if p1.HP.Cmp(hpBeforeBatShot) <= 0 {
		t.Fatalf("expected 332211 bat projectile to lifesteal on first-tick impact: before=%s after=%s", hpBeforeBatShot.String(), p1.HP.String())
	}
	if !p2.HasBuff(332111, now+540) || !p1.HasBuff(332112, now+540) {
		t.Fatalf("expected 332211 hit to apply DoT 332111 and regen 332112")
	}

	// Cancel bat form at +600ms (with p2 moved away so cancel burst misses), then verify DoT tick has crystal_vamp=false.
	p2.Position = geometry.IntPoint{X: 700, Y: 612}
	draculaAdvanceTo(ar, fc, now+600)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+600)
	p1.HP = pycompat.MustDecimal("1000")
	p2HPBeforeDot := p2.HP
	draculaAdvanceTo(ar, fc, now+1600)
	if p2.HP.Cmp(p2HPBeforeDot) >= 0 {
		t.Fatalf("expected 332111 DoT tick to reduce p2 HP")
	}
	var onePct, sumHP, qHP apd.Decimal
	_ = ar.DecCtx.Mul(&onePct, p1.MaxHP, pycompat.MustDecimal("0.01"))
	_ = ar.DecCtx.Add(&sumHP, pycompat.MustDecimal("1000"), &onePct)
	_ = ar.DecCtx.QuantizeMilli(&qHP, &sumHP)
	if p1.HP.Cmp(&qHP) != 0 {
		t.Fatalf("expected exact 1%% regen (%s) with crystal vamp disabled on DoT, got HP=%s", qHP.String(), p1.HP.String())
	}
}

func TestDraculaLinkLoansCleanseDeathAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupDraculaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Cast R (slot 10) on p2.
	p1AtkBase := p1.CombatStat(ar, "iAttack", now+20)
	p2AtkBase := p2.CombatStat(ar, "iAttack", now+20)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 10, DX: 520, DY: 612,
	}), now+20)
	if !p1.HasBuff(332402, now+20) || !p2.HasBuff(332401, now+20) {
		t.Fatalf("expected link buffs 332401/332402 on cast")
	}

	// Space (slot 2) must be rejected while link is active.
	spaceRej := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 2, DX: 520, DY: 612,
	}), now+40)
	if len(spaceRej) != 0 || p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected Space to be blocked while R link is active")
	}

	// ShiftAll mid-link must shift tick/end deadlines cleanly.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	draculaAdvanceTo(ar, fc, now+5000+1040)
	curNow := fc.Now().UnixMilli()
	if !p1.HasBuff(332413, curNow) || !p2.HasBuff(332414, curNow) {
		t.Fatalf("expected stat loan buffs 332413..332416 after first shifted link tick")
	}
	if p1.CombatStat(ar, "iAttack", curNow).Cmp(p1AtkBase) <= 0 || p2.CombatStat(ar, "iAttack", curNow).Cmp(p2AtkBase) >= 0 {
		t.Fatalf("expected stolen attack delta on both Dracula and victim")
	}

	// Re-tick at +2020ms, then break link by moving p2 > 360px away; verify 1500ms linger + Cleanse on Dracula.
	draculaAdvanceTo(ar, fc, now+5000+2050)
	curNow = fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 900, Y: 612}
	draculaAdvanceTo(ar, fc, curNow+100)
	curNow = fc.Now().UnixMilli()
	if p1.HasBuff(332402, curNow) || !p1.HasBuff(332413, curNow) || !p2.HasBuff(332414, curNow) {
		t.Fatalf("expected link break to remove 332402 and linger 332413/332414 for 1500ms")
	}
	if p1.CooldownEnd(10) != curNow-50+6000 && p1.CooldownEnd(10) < curNow+5900 {
		t.Fatalf("expected slot 10 cooldown reset to ~6000ms on link break, got %d vs curNow=%d", p1.CooldownEnd(10), curNow)
	}

	// Cleansing Dracula (self) must clear lingering loans on BOTH Dracula and p2!
	p1.Cleanse(ar, curNow+20)
	if p1.HasBuff(332413, curNow+20) || p2.HasBuff(332414, curNow+20) || p2.CombatStat(ar, "iAttack", curNow+20).Cmp(p2AtkBase) != 0 {
		t.Fatalf("expected cleansing Dracula to clear lingering stat loans on both Dracula and p2")
	}

	// Removing loan buff on p1 removes Dracula's stat loan delta immediately and ends the link immediately on next tick.
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	draculaAdvanceTo(ar, fc, curNow+6500)
	t1b := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 10, DX: 520, DY: 612,
	}), t1b)
	draculaAdvanceTo(ar, fc, t1b+1050)
	curNow = fc.Now().UnixMilli()
	p1.RemoveBuffByTemplate(ar, 332413, curNow)
	if p1.CombatStat(ar, "iAttack", curNow).Cmp(p1AtkBase) != 0 {
		t.Fatalf("expected removing 332413 to remove Dracula attack loan immediately")
	}
	draculaAdvanceTo(ar, fc, curNow+60)
	curNow = fc.Now().UnixMilli()
	if p1.HasBuff(332402, curNow) || p2.HasBuff(332414, curNow) {
		t.Fatalf("expected removing 332413 to end link immediately on next tick")
	}

	// Now verify death during linger keeps p2's lingering debuff until expiry (matching Python interrupt).
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	draculaAdvanceTo(ar, fc, curNow+6500)
	t2 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 10, DX: 520, DY: 612,
	}), t2)
	draculaAdvanceTo(ar, fc, t2+1050)
	p2.Position = geometry.IntPoint{X: 900, Y: 612}
	draculaAdvanceTo(ar, fc, t2+1100)
	tBreak := fc.Now().UnixMilli()
	if !p2.HasBuff(332414, tBreak) {
		t.Fatalf("expected p2 to have lingering 332414 after link break")
	}
	p1.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, tBreak+50)
	if p1.Alive || !p2.HasBuff(332414, tBreak+50) {
		t.Fatalf("expected p2 to retain lingering 332414 after Dracula died post-link-break")
	}
}

func TestDraculaSpaceSwapDeathFloorAndSilenceInterrupt(t *testing.T) {
	ar, fc, p1, p2 := setupDraculaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Silence (306331, nEffectType=35, fEffectValB=0) interrupts Space ritual windup with 6000ms break CD and S1583.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 2, DX: 520, DY: 612,
	}), now+10)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p1.DraculaRitualActive || !p2.DraculaRitualActive {
		t.Fatalf("expected Space ritual to lock both Dracula and target")
	}
	ar.FlushPackets()
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 306331, SourceID: p2.ID}, now+200)
	pkts := ar.FlushPackets()
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.DraculaRitualActive || p2.DraculaRitualActive {
		t.Fatalf("expected silence to interrupt Space ritual and unlock both actors")
	}
	if p1.CooldownEnd(2) != now+200+6000 {
		t.Fatalf("expected 6000ms break cooldown on Space interrupt, got %d", p1.CooldownEnd(2))
	}
	foundInterrupt := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			foundInterrupt = true
			break
		}
	}
	if !foundInterrupt {
		t.Fatalf("expected MsgSBattleInterrupt (1583) on Space interrupt")
	}

	// Clear silence, wait for CD, set DeathFloor on p2 and verify HP swap respects DeathFloor.
	p1.Cleanse(ar, now+250)
	draculaAdvanceTo(ar, fc, now+6300)
	tCast := fc.Now().UnixMilli()
	p1.HP = pycompat.MustDecimal("10")
	p2.DeathFloor = 1500
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 2, DX: 520, DY: 612,
	}), tCast)
	ar.ShiftAll(2000)
	fc.Advance(2000 * time.Millisecond)
	draculaAdvanceTo(ar, fc, tCast+2000+1500)
	if p2.HP.Cmp(pycompat.MustDecimal("1500")) < 0 {
		t.Fatalf("expected Space swap + physical follow-up to respect DeathFloor=1500, got p2 HP=%s", p2.HP.String())
	}
}

func TestDraculaCleanseTargetObserver(t *testing.T) {
	ar, fc, p1, p2 := setupDraculaArena(t, nil)
	now := fc.Now().UnixMilli()

	obs, ok := p1.Behavior.(arena.CleanseTargetObserver)
	if !ok {
		t.Fatalf("DraculaBehavior must implement arena.CleanseTargetObserver")
	}

	p2.Cleanse(ar, now+100)
	obs.OnTargetCleanse(ar, p1, p2, now+100)
}
