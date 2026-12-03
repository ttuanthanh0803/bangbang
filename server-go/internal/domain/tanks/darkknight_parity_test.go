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

func darkKnightAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupDarkKnightArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "darkknight-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1030, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sDK, err := cat.TankStats(10000030, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000030): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "DarkKnight", TankID: 10000030, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sDK, Loadout: loadout, Behavior: tanks.NewBehavior(10000030, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestDarkKnightSlot0RejectStealthCDRPoisonSpaceStealthAndRChannel(t *testing.T) {
	ar, fc, p1, p2 := setupDarkKnightArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()

	// Rejected slot 0 (start == dest) must NOT fall back to generic basic or break stealth.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	ar.FlushPackets()
	rej := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now+10)
	if len(rej) != 0 || !p1.HasBuff(358902, now+10) || p1.CooldownEnd(0) != 0 {
		t.Fatalf("rejected slot 0 should be no-op")
	}

	// E (slot 1) enters stealth (305202); breaking stealth via R (slot 10) starts 6400ms CDR (8000*0.8) on slot 1, and R starts 4800ms CDR (6000*0.8).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+20)
	if !p1.HasBuff(305202, now+20) || !p1.IsUntargetable(ar, now+20) {
		t.Fatalf("expected E stealth 305202 and untargetable")
	}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 564, DY: 612,
	}), now+30)
	if p1.HasBuff(305202, now+30) || p1.HasBuff(305201, now+30) || !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected R to break E stealth and enter channel (IsReady)")
	}
	if p1.CooldownEnd(1) != now+30+6400 || p1.CooldownEnd(10) != now+30+4800 {
		t.Fatalf("unexpected CDR cooldowns: slot1=%d (want %d) slot10=%d (want %d)",
			p1.CooldownEnd(1), now+30+6400, p1.CooldownEnd(10), now+30+4800)
	}
	darkKnightAdvanceTo(ar, fc, now+1100)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p2.HasBuff(305112, now+1100) || !p2.HasBuff(305102, now+1100) {
		t.Fatalf("expected R channel ended and 3-stack poison 305102/305112 applied on p2")
	}

	// Space (slot 2) cone respects IsAreaTargetable (misses 358902-stealthed enemy, matching Python enemies(area=True)).
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 3000, HasDuration: true}, now+1110)
	ar.FlushPackets()
	spacePkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), now+1120)
	if p2.HasBuff(305301, now+1120) {
		t.Fatalf("expected Space cone NOT to hit stealthed p2 (enemies(area=True))")
	}
	// Verify Space emits exactly 1 MoveEvent (Dest, kind=4).
	moveCount := 0
	for _, pkt := range spacePkts {
		if pkt.MsgID == 1564 {
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				moveCount += len(su.Moves)
			}
		}
	}
	if moveCount != 1 {
		t.Fatalf("expected Space to emit 1 MoveEvent, got %d", moveCount)
	}

	// Once p2 leaves stealth, Space cone hits and applies 305301, 305313, 305314.
	p2.RemoveBuffByTemplate(ar, 358902, now+1130)
	p1.SetCooldown(2, 305301, 0)
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p1.Motion = nil
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), now+1140)
	if !p2.HasBuff(305301, now+1140) || !p2.HasBuff(305313, now+1140) || !p2.HasBuff(305314, now+1140) {
		t.Fatalf("expected Space cone to hit visible p2 and apply 305301/305313/305314")
	}
}

func TestDarkKnightStealthBreakOnDamageAndWarningTicks(t *testing.T) {
	ar, fc, p1, p2 := setupDarkKnightArena(t, nil)
	now := fc.Now().UnixMilli()

	// E (slot 1) stealths DarkKnight; shield-only hit must NOT break stealth.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+20)
	if !p1.HasBuff(305202, now+20) {
		t.Fatalf("expected stealth 305202")
	}
	p1.AddShield(ar, "test-shield", pycompat.DecimalFromInt(500), combatmath.ShieldPhysical, 5000, now+20)
	_, err := p2.Damage(ar, p1, pycompat.DecimalFromInt(100), arena.DamageOptions{School: combatmath.SchoolPhysical}, now+40)
	if err != nil {
		t.Fatalf("shield damage: %v", err)
	}
	if !p1.HasBuff(305202, now+40) {
		t.Fatalf("shield-only hit must not break 305202 stealth")
	}

	// Warning tick fires at +1000ms (now+1020) and applies 305221 to p2 within 480px.
	darkKnightAdvanceTo(ar, fc, now+1020)
	if !p2.HasBuff(305221, now+1020) {
		t.Fatalf("expected warning buff 305221 on nearby enemy at +1000ms")
	}

	// Real HP loss breaks stealth, clears 305201..305205, and puts slot 1 on 8000ms cooldown.
	_, err = p2.Damage(ar, p1, pycompat.DecimalFromInt(2000), arena.DamageOptions{School: combatmath.SchoolPhysical}, now+1100)
	if err != nil {
		t.Fatalf("hp loss damage: %v", err)
	}
	if p1.HasBuff(305202, now+1100) || p1.HasBuff(305201, now+1100) || p1.HasBuff(305203, now+1100) ||
		p1.HasBuff(305204, now+1100) || p1.HasBuff(305205, now+1100) {
		t.Fatalf("HP loss must clear 305201..305205 stealth buffs")
	}
	if p1.CooldownEnd(1) != now+1100+8000 {
		t.Fatalf("slot 1 CD = %d, want %d", p1.CooldownEnd(1), now+1100+8000)
	}

	// Warning tick must NOT fire after stealth ended.
	darkKnightAdvanceTo(ar, fc, now+2020)
	if p2.HasBuff(305221, now+2020) {
		t.Fatalf("warning buff 305221 must not reapply after stealth broke")
	}
}

func TestDarkKnightRPierceDecayInterruptDeathAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupDarkKnightArena(t, nil)
	cat := ar.Catalog
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	now := fc.Now().UnixMilli()
	// Add a second enemy lined up behind p2 so R dart pierces p2 -> p3.
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 700, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(p3, now)

	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields(init): %v", err)
	}

	// Cast R (slot 10); first dart fires at +50ms (now+70) and hits p2 then p3.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 700, DY: 612,
	}), now+20)
	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields(mid-R): %v", err)
	}
	darkKnightAdvanceTo(ar, fc, now+300)
	d2, d3 := new(apd.Decimal), new(apd.Decimal)
	_ = ar.DecCtx.Sub(d2, p2.MaxHP, p2.HP)
	_ = ar.DecCtx.Sub(d3, p3.MaxHP, p3.HP)
	// First dart hits p2 at 100% raw and p3 at 50% raw (equal armor -> p3 takes strictly less than 75% of p2 HP loss).
	var ratio apd.Decimal
	_ = ar.DecCtx.Quo(&ratio, d3, d2)
	if ratio.Cmp(pycompat.MustDecimal("0.75")) >= 0 {
		t.Fatalf("expected pierced p3 damage to decay by 50%%: d2=%s d3=%s ratio=%s", d2.Text('f'), d3.Text('f'), ratio.Text('f'))
	}

	// ShiftAll mid-channel & mid-poison (+10,000ms) must preserve active R channel & poison ticks.
	ar.ShiftAll(10_000)
	fc.Advance(10_000 * time.Millisecond)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("R channel ended prematurely after ShiftAll")
	}
	// Stun interrupts remaining R channel and removes 305401..305404.
	ar.FlushPackets()
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 999901, EffectType: 30, SourceID: p2.ID, DurationMS: 500, HasDuration: true}, now+10_300)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("stun must interrupt DarkKnight R channel")
	}
	if p1.HasBuff(305401, now+10_300) || p1.HasBuff(305402, now+10_300) || p1.HasBuff(305404, now+10_300) {
		t.Fatalf("interrupt must clear 305401..305404")
	}

	// Advance past shifted poison end (+3000ms from first hit) -> poison finishes cleanly.
	darkKnightAdvanceTo(ar, fc, now+13_500)
	if p2.HasBuff(305100, now+13_500) || p2.HasBuff(305101, now+13_500) || p2.HasBuff(305102, now+13_500) {
		t.Fatalf("expected poison to expire after shifted duration")
	}

	// Dying while stealthed (305202) triggers Interrupt -> removes 305202 and starts slot 1 CD.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+13_520)
	_, err = p2.Damage(ar, p1, pycompat.DecimalFromInt(999999), arena.DamageOptions{School: combatmath.SchoolTrue}, now+13_540)
	if err != nil {
		t.Fatalf("lethal damage: %v", err)
	}
	if p1.Alive || p1.HasBuff(305202, now+13_540) || p1.CooldownEnd(1) != now+13_540+8000 {
		t.Fatalf("death must clear 305202 and start slot 1 CD: alive=%v cd=%d", p1.Alive, p1.CooldownEnd(1))
	}
}
