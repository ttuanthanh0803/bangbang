package tanks_test

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func erlangAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupErlangArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "erlang-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1087, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sErl, err := cat.TankStats(10000087, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000087): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Erlang", TankID: 10000087, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sErl, Loadout: loadout, Behavior: tanks.NewBehavior(10000087, cat),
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

func decodeErlangInterrupts(pkts []arena.Packet) []uint32 {
	var out []uint32
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleInterrupt && len(p.Payload) >= 8 {
			out = append(out, binary.LittleEndian.Uint32(p.Payload[4:8]))
		}
	}
	return out
}

func TestErlangSlot0RejectStealthSkipDogBlinkSpacePhasesAndR(t *testing.T) {
	ar, fc, p1, p2 := setupErlangArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(361101, now) || !p1.HasBuff(361102, now) {
		t.Fatalf("expected spawn buffs 361101/361102")
	}

	// Rejected slot 0 (start == dest) via C503 and C510 must NOT fall back to generic basic or break stealth.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	ar.FlushPackets()
	rej := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now+10)
	if len(rej) != 0 || !p1.HasBuff(358902, now+10) || p1.CooldownEnd(0) != 0 {
		t.Fatalf("rejected C503 slot 0 should be no-op")
	}
	rejAtk := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 444, DY: 612,
	}), now+12)
	if len(rejAtk) != 0 || !p1.HasBuff(358902, now+12) || p1.CooldownEnd(0) != 0 {
		t.Fatalf("rejected C510 slot 0 should be no-op")
	}
	p1.RemoveBuffByTemplate(ar, 358902, now+12)

	// R (slot 10) must NOT hit stealthed p2 (matches Python enemies(self, area=True)).
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now+15)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now+20)
	if p2.HP.String() != p2HPBefore || p2.HasBuff(361403, now+20) || p1.CooldownEnd(10) != now+20+4800 {
		t.Fatalf("expected R to skip stealthed p2 and apply 4800ms CDR; hp=%s mark=%v cd=%d",
			p2.HP.String(), p2.HasBuff(361403, now+20), p1.CooldownEnd(10))
	}

	// Unstealthed p2 IS hit by R: applies 361402 (1s knockup), 361403 (5s mark), self 361404/361405 (5s), and 361406 on landing.
	p2.RemoveBuffByTemplate(ar, 358902, now+4900)
	erlangAdvanceTo(ar, fc, now+4900)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now+4900)
	if !p2.HasBuff(361402, now+4900) || !p2.HasBuff(361403, now+4900) || !p1.HasBuff(361404, now+4900) || !p1.HasBuff(361405, now+4900) {
		t.Fatalf("expected R buffs on unstealthed p2 and p1")
	}
	erlangAdvanceTo(ar, fc, now+5900)
	if p2.HasBuff(361402, now+5900) || !p2.HasBuff(361406, now+5900) {
		t.Fatalf("expected 361406 landing slow after 361402 expiry; 402=%v 406=%v",
			p2.HasBuff(361402, now+5900), p2.HasBuff(361406, now+5900))
	}

	// E (slot 1) throws dog (6400ms CDR), swaps CooldownPacket to 361801 end=0; second cast skips stealthed enemy, hits visible enemy after 50ms.
	p1.HP = pycompat.MustDecimal("3724")
	p2.HP = pycompat.MustDecimal("2816")
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 3000, HasDuration: true}, now+5920)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now+5920)
	if !p1.HasBuff(361201, now+5920) || p1.CooldownEnd(1) != now+5920+6400 {
		t.Fatalf("expected E dog buff 361201 and 6400ms CDR; cd=%d", p1.CooldownEnd(1))
	}
	cdPkt, err := arena.DecodeCooldown(p1.CooldownPacket(ar, 1, now+5920).Payload)
	if err != nil || cdPkt.SkillID != 361801 || cdPkt.EndMS != 0 {
		t.Fatalf("expected CooldownPacket slot 1 swapped to 361801 end=0, got %+v err=%v", cdPkt, err)
	}
	// Basic hit while p2 is marked (361403): deals 0.45*AP bonus, applies 361901, heals 1.5% MaxHP, reduces remaining E CD by 10%.
	p2.RemoveBuffByTemplate(ar, 358902, now+5930)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 520, DY: 612,
	}), now+5930)
	erlangAdvanceTo(ar, fc, now+6130)
	if !p2.HasBuff(361901, now+6130) || !p2.HasBuff(361111, now+6130) || !p2.HasBuff(361112, now+6130) ||
		!p1.HasBuff(361113, now+6130) || !p1.HasBuff(361114, now+6130) {
		t.Fatalf("expected mark proc and passive hit buffs on basic hit")
	}
	// At hit time (~now+6030), remaining E CD was reduced by 10% (so < now+5920+6400).
	if p1.CooldownEnd(1) >= now+5920+6400 {
		t.Fatalf("expected marked hit to reduce E cooldown by 10%%; cd=%d", p1.CooldownEnd(1))
	}

	// E2 blink while p2 is stealthed -> skips stealthed p2; E2 blink while visible -> hits p2 for 2.29*AP.
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 3000, HasDuration: true}, now+6140)
	p2HPStealth := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now+6140)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during 50ms E blink")
	}
	erlangAdvanceTo(ar, fc, now+6200)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p1.HasBuff(361803, now+6200) || p2.HP.String() != p2HPStealth {
		t.Fatalf("expected E blink resolved at +6200 without hitting stealthed p2; hp=%s/%s", p2.HP.String(), p2HPStealth)
	}
	// Dog finishes at +5920+1000 = +6920 -> slot 1 CooldownPacket reverts to 361201.
	erlangAdvanceTo(ar, fc, now+7000)
	cdPktAfter, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 1, now+7000).Payload)
	if cdPktAfter.SkillID != 361201 {
		t.Fatalf("expected slot 1 CooldownPacket reverted to 361201 after dog finish, got %d", cdPktAfter.SkillID)
	}
	// Second E1 -> E2 blink against visible enemy within 192px deals 2.29*AP damage.
	erlangAdvanceTo(ar, fc, now+14000)
	p2.RemoveBuffByTemplate(ar, 358902, now+14000)
	p2.Position = geometry.IntPoint{X: p1.Position.X + 100, Y: p1.Position.Y}
	p2HPVis := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X + 200), DY: int16(p2.Position.Y),
	}), now+14000)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X + 200), DY: int16(p2.Position.Y),
	}), now+14020)
	erlangAdvanceTo(ar, fc, now+14100)
	if p2.HP.String() == p2HPVis {
		t.Fatalf("expected visible E2 blink to damage p2; hp=%s", p2.HP.String())
	}
	erlangAdvanceTo(ar, fc, now+15100)

	// Space (slot 2) phase 1 -> 100ms ready -> phase 2 (361303 + 361304 500ms gap) -> phase 3 -> triple ray.
	p2.RemoveBuffByTemplate(ar, 358902, now+15100)
	p2.Position = geometry.IntPoint{X: p1.Position.X + 46, Y: p1.Position.Y}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+15120)
	if p1.CooldownEnd(2) != now+15120+12000 {
		t.Fatalf("expected Space phase 1 CDR = %d, got %d", now+15120+12000, p1.CooldownEnd(2))
	}
	erlangAdvanceTo(ar, fc, now+15240)
	if !p1.HasBuff(361303, now+15240) || !p1.HasBuff(361304, now+15240) || !p2.HasBuff(361305, now+15240) {
		t.Fatalf("expected Space phase 2 buffs 361303/361304 and target slow 361305")
	}
	// Phase 2 blocked during 500ms gap (until 15220+500 = 15720).
	rejP2 := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+15400)
	if len(rejP2) != 0 {
		t.Fatalf("expected Space phase 2 blocked during 500ms phaseGap")
	}
	erlangAdvanceTo(ar, fc, now+15800)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+15800)
	erlangAdvanceTo(ar, fc, now+15920)
	if !p1.HasBuff(361603, now+15920) {
		t.Fatalf("expected Space phase 3 buff 361603")
	}
	cdP3, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 2, now+15920).Payload)
	if cdP3.SkillID != 361701 {
		t.Fatalf("expected CooldownPacket slot 2 == 361701, got %d", cdP3.SkillID)
	}
	// Wait out 500ms gap and cast Space phase 3 (3 rays, 0.75^idx damage, single 15% missing-HP heal).
	erlangAdvanceTo(ar, fc, now+16500)
	p1.HP = pycompat.MustDecimal("3224")
	p2.HP = pycompat.MustDecimal("2816")
	p2.RemoveBuffByTemplate(ar, 361403, now+16500)
	p2.RemoveBuffByTemplate(ar, 361111, now+16500)
	p2.RemoveBuffByTemplate(ar, 361112, now+16500)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+16500)
	erlangAdvanceTo(ar, fc, now+16800)
	// Exact Python oracle values: p1.hp = 3374.000, p2.hp = 1794.707.
	if p1.HP.String() != "3374.000" || p2.HP.String() != "1794.707" {
		t.Fatalf("Space phase 3 mismatch vs Python oracle: p1.HP=%s (want 3374.000) p2.HP=%s (want 1794.707)",
			p1.HP.String(), p2.HP.String())
	}
	cdReset, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 2, now+16800).Payload)
	if cdReset.SkillID != 361301 {
		t.Fatalf("expected slot 2 reverted to 361301 after phase 3, got %d", cdReset.SkillID)
	}
}

func TestErlangCCInterruptDeathRespawnAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupErlangArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()

	// 1. Space phase 1 windup interrupted by stun (nEffectType=30, e.g. 361402):
	// resets phase=1, preserves existing longer Space cooldown (15000ms * 0.8 = 12000ms from now+20), emits 1583 (361301).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+20)
	ar.FlushPackets()
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 361402, SourceID: p2.ID}, now+40)
	intr := decodeErlangInterrupts(ar.FlushPackets())
	wantCD := now + 20 + 12000
	if len(intr) != 1 || intr[0] != 361301 || p1.CooldownEnd(2) != wantCD || p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected Space interrupt 361301 + preserved CD=%d; intr=%v cd=%d", wantCD, intr, p1.CooldownEnd(2))
	}
	p1.RemoveBuffByTemplate(ar, 361402, now+45)

	// 2. E2 windup interrupted by silence (10400313: nEffectType=66, fEffectValB=15) -> emits 1583 (361801).
	erlangAdvanceTo(ar, fc, now+600)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now+600)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now+620)
	ar.FlushPackets()
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 10400313, SourceID: p2.ID}, now+630)
	intrE := decodeErlangInterrupts(ar.FlushPackets())
	if len(intrE) != 1 || intrE[0] != 361801 || p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected E2 silence interrupt 361801; intr=%v", intrE)
	}
	p1.RemoveBuffByTemplate(ar, 10400313, now+635)

	// 3. ShiftAll pause/resume during active Space phase window + R landing slow.
	p1.SetCooldown(2, 361301, 0)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+640)
	erlangAdvanceTo(ar, fc, now+760)
	if !p1.HasBuff(361303, now+760) {
		t.Fatalf("expected phase 2 active before ShiftAll")
	}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now+780)
	// Pause for 5000ms via ShiftAll: phaseEnd, phaseGap, and 361402 landing must all shift without firing early!
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	erlangAdvanceTo(ar, fc, now+5800)
	if !p1.HasBuff(361303, now+5800) || p2.HasBuff(361406, now+5800) {
		t.Fatalf("expected ShiftAll to preserve phase 2 and delay 361402 landing; 303=%v 406=%v",
			p1.HasBuff(361303, now+5800), p2.HasBuff(361406, now+5800))
	}
	erlangAdvanceTo(ar, fc, now+6800)
	if !p2.HasBuff(361406, now+6800) {
		t.Fatalf("expected 361406 landing slow after shifted 1000ms knockup")
	}

	// 4. Cleanse 361402 cancels landing slow 361406; death + respawn resets dog and phase.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now+12000)
	p2.Cleanse(ar, now+12100)
	erlangAdvanceTo(ar, fc, now+13200)
	if p2.HasBuff(361406, now+13200) {
		t.Fatalf("expected cleansed 361402 to cancel landing slow 361406")
	}

	p1.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, now+13200)
	if p1.Alive {
		t.Fatalf("expected p1 dead")
	}
	erlangAdvanceTo(ar, fc, now+13300)
	cdDeadSpace, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 2, now+13300).Payload)
	if p1.HasBuff(361303, now+13300) || cdDeadSpace.SkillID != 361301 {
		t.Fatalf("expected phase cleared on death; cdSkill=%d", cdDeadSpace.SkillID)
	}
	erlangAdvanceTo(ar, fc, now+15500)
	if !p1.Alive || !p1.HasBuff(361101, now+15500) || !p1.HasBuff(361102, now+15500) {
		t.Fatalf("expected respawn with spawn buffs 361101/361102")
	}
}
