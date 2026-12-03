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

func chopperAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupChopperArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "chopper-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1029, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sCho, err := cat.TankStats(10000029, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000029): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Chopper", TankID: 10000029, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sCho, Loadout: loadout, Behavior: tanks.NewBehavior(10000029, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 480, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	ar.AddActor(p3, now)
	return ar, fc, p1, p2, p3
}

func TestChopperSpawnShieldSlot0RejectHealAuraAndRWave(t *testing.T) {
	ar, fc, p1, p2, p3 := setupChopperArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(304111, now) || len(p1.Shields) != 1 {
		t.Fatalf("expected spawn shield 304111")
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

	// E (slot 1) heals wounded ally + applies CDR (6000 * 0.8 = 4800ms).
	p3.HP = pycompat.MustDecimal("1000")
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p3.ID), Slot: 1, DX: 480, DY: 612,
	}), now+20)
	if p3.HP.Cmp(pycompat.MustDecimal("1000")) <= 0 || p1.CooldownEnd(1) != now+20+4800 {
		t.Fatalf("expected E heal and 4800ms CDR; hp=%s cd=%d", p3.HP.String(), p1.CooldownEnd(1))
	}

	// R (slot 10) wave pushes enemy, deals energy damage, and charge regen uses CDR (6400ms).
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), now+30)
	cd := p1.CooldownPacket(ar, 10, now+30)
	dec, err := arena.DecodeCooldown(cd.Payload)
	if err != nil || dec.Count != 1 || dec.NextChargeMS != uint64(now+30+6400) {
		t.Fatalf("unexpected R cooldown: err=%v dec=%+v", err, dec)
	}
	chopperAdvanceTo(ar, fc, now+400)
	if p2.HP.String() == p2HPBefore || !p2.HasBuff(304401, now+400) {
		t.Fatalf("expected R wave to hit and debuff p2")
	}

	// ShiftAll (+10000ms) shifts rNextCharge cleanly.
	ar.ShiftAll(10_000)
	fc.Advance(10_000 * time.Millisecond)
	chopperAdvanceTo(ar, fc, fc.Now().UnixMilli()+7000)
	cdAfter := p1.CooldownPacket(ar, 10, fc.Now().UnixMilli())
	decAfter, _ := arena.DecodeCooldown(cdAfter.Payload)
	if decAfter.Count != 2 {
		t.Fatalf("expected R charges restored to 2 after ShiftAll, got %+v", decAfter)
	}
}

func TestChopperRWaveSingleMoveEventAndBasicShot(t *testing.T) {
	ar, fc, p1, p2, _ := setupChopperArena(t, nil)
	now := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 540, Y: 612}
	ar.FlushPackets()

	// Valid C510 basic attack shoots 304100 energy shot and hits enemy.
	pkts0 := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 540, DY: 612,
	}), now+10)
	var fired304100 bool
	for _, pkt := range pkts0 {
		if pkt.MsgID == protocol.MsgSBattleScene {
			sc, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, f := range sc.Fires {
					if f.SkillTemplate == 304100 && f.Owner == uint32(p1.ID) {
						fired304100 = true
					}
				}
			}
		}
	}
	if !fired304100 {
		t.Fatalf("expected C510 to fire 304100 basic shot")
	}
	p2HPBefore := p2.HP.String()
	chopperAdvanceTo(ar, fc, now+300)
	if p2.HP.String() == p2HPBefore {
		t.Fatalf("expected 304100 basic shot to damage p2")
	}

	// Cast R wave (slot 10) at p2 and verify EXACTLY ONE MoveEvent at knockback dest (not origin+dest).
	now2 := fc.Now().UnixMilli()
	ar.FlushPackets()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), now2+10)
	stepPkts := chopperAdvanceTo(ar, fc, now2+100)
	var knockMoves []arena.MoveEvent
	for _, pkt := range stepPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			sc, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, mv := range sc.Moves {
					if mv.Owner == uint32(p2.ID) && mv.Kind == 3 {
						knockMoves = append(knockMoves, mv)
					}
				}
			}
		}
	}
	if len(knockMoves) != 1 {
		t.Fatalf("expected exactly 1 knockback MoveEvent for p2, got %d: %+v", len(knockMoves), knockMoves)
	}
	if knockMoves[0].X <= 540 || knockMoves[0].Speed != 480 || knockMoves[0].Direction != 8 {
		t.Fatalf("unexpected knockback MoveEvent: %+v", knockMoves[0])
	}
}

func TestChopperShieldLifecycleSpaceAuraInterruptAndERange(t *testing.T) {
	ar, fc, p1, p2, p3 := setupChopperArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	ar.FlushPackets()

	// E rejects enemy target and out-of-range ally (>480).
	if len(ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 1, DX: 564, DY: 612,
	}), now+10)) != 0 {
		t.Fatalf("E must reject enemy target")
	}
	p3.Position = geometry.IntPoint{X: 1000, Y: 612}
	if len(ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p3.ID), Slot: 1, DX: 1000, DY: 612,
	}), now+20)) != 0 {
		t.Fatalf("E must reject out-of-range ally (>480)")
	}

	// Move p3 within 300px and cast Space (slot 2): buffs 304301..304304, seals slot 2, heals 12 ticks + 304312.
	p3.Position = geometry.IntPoint{X: 520, Y: 612}
	p3.HP = pycompat.MustDecimal("500")
	tSpace := now + 30
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), tSpace)
	for _, b := range []int{304301, 304302, 304303, 304304} {
		if !p1.HasBuff(b, tSpace) {
			t.Fatalf("expected Space buff %d on Chopper", b)
		}
	}
	if !p1.SkillSealed(ar, 2, tSpace+100) || p1.CooldownEnd(2) != tSpace+6000 {
		t.Fatalf("expected Space sealed and 6000ms cast window CD")
	}
	// Non-lethal displacement does NOT interrupt mobile Space aura.
	p1.PrepareDisplacement(ar, tSpace+400, true, false)
	// ShiftAll (+5000ms) mid-aura keeps all 12 heal ticks intact.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	chopperAdvanceTo(ar, fc, tSpace+5000+6000)
	nowAfterAura := fc.Now().UnixMilli()
	if p3.HP.Cmp(pycompat.MustDecimal("500")) <= 0 || !p3.HasBuff(304312, nowAfterAura) {
		t.Fatalf("expected Space aura to heal ally and apply 304312")
	}
	// Post-aura cooldown uses CDR: 25000 * 0.8 = 20000ms.
	if p1.CooldownEnd(2) != nowAfterAura+20000 {
		t.Fatalf("expected post-aura Space CDR 20000ms, got end=%d want=%d", p1.CooldownEnd(2), nowAfterAura+20000)
	}

	// Passive shield 304111 break -> buff 304121 + 15000ms return (shifted by ShiftAll).
	shieldAmt := p1.Shields[0].Remaining
	p2.Damage(ar, p1, shieldAmt, arena.DamageOptions{School: combatmath.SchoolTrue, IgnoreArmor: true, IgnoreReductions: true}, nowAfterAura)
	if len(p1.Shields) != 0 || !p1.HasBuff(304121, nowAfterAura) {
		t.Fatalf("expected 304111 broken and 304121 cooldown buff active")
	}
	ar.ShiftAll(3000)
	fc.Advance(3000 * time.Millisecond)
	chopperAdvanceTo(ar, fc, fc.Now().UnixMilli()+15000)
	if !p1.HasBuff(304111, fc.Now().UnixMilli()) || len(p1.Shields) != 1 {
		t.Fatalf("expected 304111 passive shield to return after 15000ms + ShiftAll")
	}

	// Wait out Space CD, recast Space, then kill Chopper mid-aura -> Interrupt sets Space CD = 20000ms.
	chopperAdvanceTo(ar, fc, p1.CooldownEnd(2)+100)
	tRecast := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), tRecast)
	chopperAdvanceTo(ar, fc, tRecast+1000)
	tKill := fc.Now().UnixMilli()
	p2.Damage(ar, p1, pycompat.MustDecimal("999999"), arena.DamageOptions{School: combatmath.SchoolTrue, IgnoreArmor: true, IgnoreReductions: true}, tKill)
	if p1.Alive {
		t.Fatalf("expected Chopper to die")
	}
	if p1.CooldownEnd(2) != tKill+20000 {
		t.Fatalf("expected death mid-aura to trigger Space CDR cooldown %d, got %d", tKill+20000, p1.CooldownEnd(2))
	}
}
