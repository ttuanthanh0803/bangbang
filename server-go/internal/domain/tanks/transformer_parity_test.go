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

func setupTransformerArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "transformer-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1049, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sTR, err := cat.TankStats(10000049, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000049): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Transformer", TankID: 10000049, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sTR, Loadout: loadout, Behavior: tanks.NewBehavior(10000049, cat),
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

func TestTransformerParityChargesCrystalCDRAndIsReady(t *testing.T) {
	ar, fc, tr, _ := setupTransformerArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := tr.Behavior.(*tanks.TransformerBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}
	cs10, ok := tr.Cooldowns.Get(10)
	if !ok || cs10 == nil || cs10.Charges == nil || cs10.Charges.Available != 2 {
		t.Fatalf("expected slot 10 charges=2 on spawn, got %+v", cs10)
	}

	now := fc.Now().UnixMilli()
	// Cast slot 10 (R): charge regen 6000ms * 0.8 = 4800ms; inter-cast 3000ms; IsReady() during 100ms windup.
	ar.HandleInput(tr.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during slot 10 windup")
	}
	cs10After, _ := tr.Cooldowns.Get(10)
	if cs10After.Charges.Available != 1 || cs10After.NextCharge.AtMS != now+4800 {
		t.Fatalf("expected R charge=1, nextCharge=%d, got %+v", now+4800, cs10After)
	}
	if tr.CooldownEnd(10)-now != 3000 {
		t.Fatalf("expected inter-cast CD 3000 on charge slot 10, got %d", tr.CooldownEnd(10)-now)
	}
	if pkt := beh.CooldownPacket(ar, tr, 10, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 10")
	}
}

func setupTransformerArenaWithEnemy(t *testing.T, enemyTankID int, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "transformer-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1049, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sTR, err := cat.TankStats(10000049, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000049): %v", err)
	}
	sEnemy, err := cat.TankStats(enemyTankID, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(%d): %v", enemyTankID, err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Transformer", TankID: 10000049, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sTR, Loadout: loadout, Behavior: tanks.NewBehavior(10000049, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: enemyTankID, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(enemyTankID, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func stepArena20ms(ar *arena.Arena, startMS, endMS int64) []arena.Packet {
	var all []arena.Packet
	for ms := startMS; ms < endMS; ms += 20 {
		all = append(all, ar.Step(ms)...)
	}
	return all
}

func TestTransformerParityFullComboVsPythonOracle(t *testing.T) {
	ar, fc, tr, enemy := setupTransformerArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !tr.HasBuff(324101, now) {
		t.Fatalf("expected passive buff 324101 on spawn")
	}
	_ = ar.FlushPackets()

	// Rejected slot 0 with start == dest must not fall back to generic physical attack.
	rejBasic := ar.HandleInput(tr.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 444, DY: 612,
	}), now)
	if len(rejBasic) != 0 || tr.CooldownEnd(0) != 0 {
		t.Fatalf("expected start==dest slot 0 cast rejected with no packets/CD, got %d pkts cd=%d", len(rejBasic), tr.CooldownEnd(0))
	}

	// 1. Basic attack (slot 0 via C510) at t=1000000 -> Python oracle: enemy HP = 2569.883, cd0 = 1001000.
	ar.HandleInput(tr.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now)
	stepArena20ms(ar, 1_000_020, 1_000_500)
	if got := pycompat.FormatString(enemy.HP); got != "2569.883" {
		t.Fatalf("after basic enemy HP = %s, want 2569.883", got)
	}
	if tr.CooldownEnd(0) != 1_001_000 {
		t.Fatalf("after basic cd0 = %d, want 1001000", tr.CooldownEnd(0))
	}

	// 2. Cast E (slot 1 via C503) at t=1000500 -> windup locks speed=0 and blocks attacks; hits -> enemy HP = 2048.116.
	ar.HandleInput(tr.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), 1_000_500)
	if tr.Speed(ar, 1_000_500) != 0 || !tr.Blocked(ar, "attack", 1_000_500) {
		t.Fatalf("expected speed=0 and attack blocked during E ready windup")
	}
	stepArena20ms(ar, 1_000_520, 1_001_000)
	if got := pycompat.FormatString(enemy.HP); got != "2048.116" {
		t.Fatalf("after E enemy HP = %s, want 2048.116", got)
	}
	b111, ok111 := tr.BuffByTemplate(324111, 1_000_980)
	b112, ok112 := tr.BuffByTemplate(324112, 1_000_980)
	if !ok111 || b111.Stacks != 1 || b111.End.AtMS != 1_005_640 {
		t.Fatalf("expected 324111 stack=1 end=1005640, got %+v (ok=%v)", b111, ok111)
	}
	if !ok112 || b112.Stacks != 1 || b112.End.AtMS != 1_005_640 {
		t.Fatalf("expected 324112 stack=1 end=1005640, got %+v (ok=%v)", b112, ok112)
	}
	if !enemy.HasBuff(324202, 1_000_980) || !enemy.HasBuff(324203, 1_000_980) {
		t.Fatalf("expected enemy slow 324202 and mark 324203 after E")
	}

	// 3. Cast R (slot 10 via C503) at t=1001000 -> R-on-E reaction -> enemy HP = 1240.355, E CD=1005700, rNextCharge=1004900.
	ar.HandleInput(tr.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), 1_001_000)
	stepArena20ms(ar, 1_001_020, 1_001_300)
	if got := pycompat.FormatString(enemy.HP); got != "1240.355" {
		t.Fatalf("after R+reaction enemy HP = %s, want 1240.355", got)
	}
	if tr.CooldownEnd(1) != 1_005_700 {
		t.Fatalf("after R hit cd1 = %d, want 1005700", tr.CooldownEnd(1))
	}
	cs10, _ := tr.Cooldowns.Get(10)
	if cs10.Charges.Available != 1 || cs10.NextCharge.AtMS != 1_004_900 {
		t.Fatalf("after R hit slot 10 = %+v, want avail=1 next=1004900", cs10)
	}
	b111, _ = tr.BuffByTemplate(324111, 1_001_280)
	if b111.Stacks != 2 || b111.End.AtMS != 1_006_120 {
		t.Fatalf("expected 324111 stack=2 end=1006120, got %+v", b111)
	}
	if !enemy.HasBuff(324411, 1_001_280) || !enemy.HasBuff(324413, 1_001_280) {
		t.Fatalf("expected reaction stun 324411 and Space amp 324413 on enemy")
	}

	// 4. Cast Space (slot 2 via C503) at t=1001300 -> 1.5x amp kills enemy (HP=0), passive reaches 3 stacks.
	ar.HandleInput(tr.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), 1_001_300)
	stepArena20ms(ar, 1_001_320, 1_002_600)
	if enemy.Alive || !enemy.HP.IsZero() {
		t.Fatalf("expected enemy killed by amped Space, alive=%v hp=%s", enemy.Alive, pycompat.FormatString(enemy.HP))
	}
	if tr.CooldownEnd(2) != 1_017_300 {
		t.Fatalf("after Space cd2 = %d, want 1017300", tr.CooldownEnd(2))
	}
	b111, _ = tr.BuffByTemplate(324111, 1_002_580)
	if b111.Stacks != 3 || b111.End.AtMS != 1_007_400 {
		t.Fatalf("expected 324111 stack=3 end=1007400, got %+v", b111)
	}
}

func TestTransformerParityEReactionOnRAndSpaceSurvivalVsPythonOracle(t *testing.T) {
	ar, fc, tr, hulk := setupTransformerArenaWithEnemy(t, 10000034, nil)
	now := fc.Now().UnixMilli()

	// R first at t=1000000 -> Hulk HP = 5353.600
	ar.HandleInput(tr.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	stepArena20ms(ar, 1_000_020, 1_000_200)
	if got := pycompat.FormatString(hulk.HP); got != "5353.600" {
		t.Fatalf("after R only Hulk HP = %s, want 5353.600", got)
	}

	// E within 1000ms at t=1000200 -> E-on-R reaction -> Hulk HP = 4398.787
	ar.HandleInput(tr.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), 1_000_200)
	stepArena20ms(ar, 1_000_220, 1_000_500)
	if got := pycompat.FormatString(hulk.HP); got != "4398.787" {
		t.Fatalf("after E-on-R reaction Hulk HP = %s, want 4398.787", got)
	}
	if !hulk.HasBuff(324411, 1_000_480) || !hulk.HasBuff(324413, 1_000_480) {
		t.Fatalf("expected E-on-R reaction buffs 324411 and 324413 on Hulk")
	}

	// Space at t=1000500 (50% amp from 324413, Hulk survives) -> Hulk HP = 2767.800
	ar.HandleInput(tr.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), 1_000_500)
	stepArena20ms(ar, 1_000_520, 1_001_700)
	if got := pycompat.FormatString(hulk.HP); got != "2767.800" {
		t.Fatalf("after amped Space Hulk HP = %s, want 2767.800", got)
	}
	if !hulk.HasBuff(324313, 1_001_680) {
		t.Fatalf("expected Space stun 324313 on Hulk")
	}
	b111, ok := tr.BuffByTemplate(324111, 1_001_680)
	if !ok || b111.Stacks != 3 || b111.End.AtMS != 1_006_600 {
		t.Fatalf("expected 324111 stack=3 end=1006600, got %+v", b111)
	}
}

func TestTransformerParityInterruptsDeathBeamAndShiftAll(t *testing.T) {
	ar, fc, tr, enemy := setupTransformerArena(t, nil)
	now := fc.Now().UnixMilli()
	_ = ar.FlushPackets()

	// 1. Space range guard (>960 rejected, start==dest allowed).
	outOfRange := ar.HandleInput(tr.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 1500, DY: 612,
	}), now)
	if len(outOfRange) != 0 {
		t.Fatalf("expected out-of-range Space (>960) rejected, got %d packets", len(outOfRange))
	}

	// 2. Silence during E windup interrupts ready state and emits S1583.
	ar.HandleInput(tr.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	beh := tr.Behavior.(*tanks.TransformerBehavior)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true after E cast")
	}
	// Apply silence (EffectType 35, seal all skills) at t+20 and step -> Update interrupts ready.
	tr.ApplyBuff(ar, arena.BuffSpec{TemplateID: 99935, SourceID: enemy.ID, EffectType: 35, DurationMS: 500, HasDuration: true}, now+20)
	pkts := ar.Step(now + 40)
	if beh.IsReady() {
		t.Fatalf("expected silence to clear IsReady() on Update")
	}
	sawInterrupt := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(p.Payload)
			if err == nil && ev.OwnerID == uint32(tr.ID) && ev.SkillID == 324201 {
				sawInterrupt = true
			}
		}
	}
	if !sawInterrupt {
		t.Fatalf("expected S1583 interrupt packet for 324201")
	}

	// Cleanse silence and advance past E CD, then test ShiftAll across Space windup + beam + R charge.
	tr.RemoveBuffByTemplate(ar, 99935, now+50)
	tShift := now + 10_000
	ar.Step(tShift)

	// Cast R (consumes 1 charge, sets rNextCharge = tShift + 6000) and let it fire at tShift+100.
	ar.HandleInput(tr.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), tShift)
	stepArena20ms(ar, tShift+20, tShift+200)
	enemy.HP = pycompat.DecimalFromInt(2816) // reset enemy HP to isolate Space beam after ShiftAll

	// Cast Space (start == dest allowed!) at tShift+3100 (after R 3000ms inter-cast/ready settled).
	tSpace := tShift + 3100
	ar.HandleInput(tr.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), tSpace)
	if !beh.IsReady() {
		t.Fatalf("expected Space self-cast accepted (start==dest allowed)")
	}

	// Pause/resume ShiftAll(+5000ms) during Space ready windup.
	ar.ShiftAll(5000)
	// Ready must NOT fire at tSpace+100 (before shifted tSpace+5100).
	ar.Step(tSpace + 200)
	if !beh.IsReady() {
		t.Fatalf("expected Space ready delayed by ShiftAll(5000)")
	}
	// Ready fires at tSpace+5100, placing beam object 324301; kill caster at tSpace+5500 before beam detonates.
	ar.Step(tSpace + 5100)
	if beh.IsReady() {
		t.Fatalf("expected Space ready cleared at shifted windup deadline")
	}
	_, _ = enemy.Damage(ar, tr, pycompat.DecimalFromInt(999999), arena.DamageOptions{School: combatmath.SchoolTrue}, tSpace+5500)
	if tr.Alive {
		t.Fatalf("expected Transformer dead")
	}
	// Move enemy within 192px of (444, 612) -> Space beam detonates at tSpace+6100 even though caster is dead,
	// dealing damage without granting passive stacks to the dead caster.
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	enemy.Motion = nil
	ar.Step(tSpace + 6100)
	if enemy.HP.Cmp(pycompat.DecimalFromInt(2816)) >= 0 {
		t.Fatalf("expected Space beam to still damage enemy after caster death, hp=%s", pycompat.FormatString(enemy.HP))
	}
	if tr.HasBuff(324111, tSpace+6100) {
		t.Fatalf("expected dead caster not to gain passive 324111 on beam detonation")
	}
	// Advance past shifted rNextCharge (was tShift+6000-900 = tShift+5100, shifted +5000 -> tShift+10100) -> charge refills to 2 even while dead.
	ar.Step(tShift + 10_200)
	cs10, _ := tr.Cooldowns.Get(10)
	if cs10.Charges.Available != 2 || cs10.NextCharge.Active {
		t.Fatalf("expected shifted R charge to refill to 2, got %+v", cs10)
	}
}
