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

func natsuAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupNatsuArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "natsu-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1090, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sNatsu, err := cat.TankStats(10000090, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000090): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Natsu", TankID: 10000090, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sNatsu, Loadout: loadout, Behavior: tanks.NewBehavior(10000090, cat),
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

func TestNatsuBehaviorCapabilitiesCrystalCDRAndSpeedOverride(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupNatsuArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("NatsuBehavior must implement HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := p1.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}
	cp, ok := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if !ok {
		t.Fatalf("NatsuBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 1 (E) -> IsReady() == true, SpeedOverride (0, true), 20% crystal CDR (6000ms -> 4800ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Natsu IsReady() == true during slot 1 windup")
	}
	if so, ok := p1.Behavior.(interface {
		SpeedOverride(*arena.Arena, *arena.TankActor, int64) (float64, bool)
	}); !ok {
		t.Fatalf("expected NatsuBehavior to implement SpeedOverride")
	} else if spd, ov := so.SpeedOverride(ar, p1, now); !ov || spd != 0 {
		t.Fatalf("expected SpeedOverride (0, true) during windup, got (%v, %v)", spd, ov)
	}
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+4800 {
		t.Fatalf("expected 20%% crystal CDR on slot 1 (%d), got %d", now+4800, cdEnd)
	}
	_ = natsuAdvanceTo(ar, fc, now+400)
}

func TestNatsuFullLifecycleAndPythonOracleParity(t *testing.T) {
	ar, fc, p1, p2 := setupNatsuArena(t, nil)
	now := fc.Now().UnixMilli()

	// Spawn passive buff 365101 must be active.
	if !p1.HasBuff(365101, now) {
		t.Fatalf("expected spawn passive buff 365101")
	}

	// 1. Basic attack (slot 0 via C510): energy damage, must NOT increment passive stacks.
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	natsuAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()
	if got := p2.HP.Text('f'); got != "2597.618" {
		t.Fatalf("after basic attack: p2.HP = %s, want 2597.618", got)
	}
	if p1.HasBuff(365102, now) {
		t.Fatalf("basic attack must not grant passive stack")
	}

	// 2. Normal E (slot 1): ready=1, speed=0, blocked during 100ms windup; deals 1.28 energy + 40% slow (365202).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 1,
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if !p1.Blocked(ar, "move", now) || p1.Speed(ar, now) != 0 {
		t.Fatalf("expected Natsu blocked & speed=0 during E windup")
	}
	if !p1.HasBuff(365102, now) || !p1.HasBuff(365103, now) {
		t.Fatalf("expected stage 1 passive buffs 365102/365103")
	}
	natsuAdvanceTo(ar, fc, now+100)
	now = fc.Now().UnixMilli()
	if got := p2.HP.Text('f'); got != "2318.089" {
		t.Fatalf("after normal E: p2.HP = %s, want 2318.089", got)
	}
	if !p2.HasBuff(365202, now) || p2.Speed(ar, now) != 102 {
		t.Fatalf("after normal E: expected p2 slow 365202 (speed=102), got has=%v speed=%v", p2.HasBuff(365202, now), p2.Speed(ar, now))
	}

	// 3. Normal R (slot 10): dash to (490, 612), verify no bogus dir=0 MoveEvent, arrival 1.76 energy + 365303/365304/365305.
	natsuAdvanceTo(ar, fc, now+2000)
	now = fc.Now().UnixMilli()
	rCastPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 10, DX: 490, DY: 612,
	}), now)
	var moveCount int
	for _, pkt := range rCastPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			sc, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate: %v", err)
			}
			for _, mv := range sc.Moves {
				moveCount++
				if mv.Direction != 8 || mv.Kind != 3 || mv.X != 490 || mv.Y != 612 {
					t.Fatalf("unexpected MoveEvent during Natsu R cast: %+v (want Dir=8 Kind=3 Dest=(490,612))", mv)
				}
			}
		}
	}
	if moveCount == 0 {
		t.Fatalf("expected MoveEvent(s) during Natsu R cast")
	}
	if !p1.HasBuff(365104, now) || !p1.HasBuff(365105, now) {
		t.Fatalf("expected stage 2 passive buffs 365104/365105")
	}
	natsuAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()
	if p1.Position != (geometry.IntPoint{X: 490, Y: 612}) {
		t.Fatalf("after normal R: p1.Position = %+v, want (490,612)", p1.Position)
	}
	if got := p2.HP.Text('f'); got != "1933.736" {
		t.Fatalf("after normal R: p2.HP = %s, want 1933.736", got)
	}
	if spd := p1.Speed(ar, now); spd != 248 {
		t.Fatalf("after normal R: p1.Speed = %v, want 248", spd)
	}
	if arm := p1.CombatStat(ar, "iArmor", now).Text('f'); arm != "315.0" && arm != "315" {
		t.Fatalf("after normal R: p1.Armor = %s, want 315", arm)
	}

	// 4. Space (slot 2): reaches stack 3 (365108), swaps slots 1->365501 and 10->365601, emits S1579/S1572.
	spacePkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p1.ID), Slot: 2,
		DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now)
	if !p1.HasBuff(365108, now) {
		t.Fatalf("expected stack 3 buff 365108 after Space cast")
	}
	if p1.Speed(ar, now) != 264 {
		t.Fatalf("after Space cast: p1.Speed = %v, want 264", p1.Speed(ar, now))
	}
	if arm := p1.CombatStat(ar, "iArmor", now).Text('f'); arm != "336.0" && arm != "336" {
		t.Fatalf("after Space cast: p1.Armor = %s, want 336", arm)
	}
	var sawSlot1Swap, sawSlot10Swap bool
	for _, pkt := range spacePkts {
		if pkt.MsgID == protocol.MsgSBattleCooldownChg {
			info, _ := arena.DecodeCooldownChg(pkt.Payload)
			if info.Slot == 1 && info.SkillID == 365501 {
				sawSlot1Swap = true
			}
			if info.Slot == 10 && info.SkillID == 365601 {
				sawSlot10Swap = true
			}
		}
	}
	if !sawSlot1Swap || !sawSlot10Swap {
		t.Fatalf("expected S1579 slot swaps (365501, 365601), got slot1=%v slot10=%v", sawSlot1Swap, sawSlot10Swap)
	}

	// 5. Wait 4000ms (Space active, aura ticks have run), reset HPs, cast Enhanced E (slot 1):
	// consumes 3 stacks -> refunds 6000ms CD, applies 365109/365110 burst, hits 1.66 energy + 0.3 lifesteal + 365503 silence.
	natsuAdvanceTo(ar, fc, now+4000)
	now = fc.Now().UnixMilli()
	p2.HP = pycompat.MustDecimal(p2.MaxHP.Text('f'))
	_ = ar.DecCtx.Sub(p1.HP, p1.MaxHP, pycompat.MustDecimal("1000"))

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 1,
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if p1.HasBuff(365108, now) {
		t.Fatalf("expected 365108 consumed on 4th skill cast")
	}
	if p1.CooldownEnd(1) != now {
		t.Fatalf("expected 6000ms passive CD refund on slot 1 (%d), got %d", now, p1.CooldownEnd(1))
	}
	if arm := p1.CombatStat(ar, "iArmor", now).Text('f'); arm != "420.0" && arm != "420" {
		t.Fatalf("during +100%% burst: p1.Armor = %s, want 420", arm)
	}

	natsuAdvanceTo(ar, fc, now+100)
	now = fc.Now().UnixMilli()
	if got := p2.HP.Text('f'); got != "2453.485" {
		t.Fatalf("after Enhanced E: p2.HP = %s, want 2453.485", got)
	}
	if got := p1.HP.Text('f'); got != "3236.755" {
		t.Fatalf("after Enhanced E lifesteal: p1.HP = %s, want 3236.755", got)
	}
	if !p2.SkillSealed(ar, 1, now) || !p2.SkillSealed(ar, 2, now) || !p2.SkillSealed(ar, 10, now) || p2.SkillSealed(ar, 0, now) {
		t.Fatalf("expected 365503 silence on slots 1/2/10 only (not slot 0)")
	}

	// Verify decaying burst at +300ms (total +100ms + 200ms = +300ms from Enhanced E cast).
	natsuAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()
	if spd := p1.Speed(ar, now); spd != 314 {
		t.Fatalf("at +300ms burst decay: p1.Speed = %v, want 314", spd)
	}
	if arm := p1.CombatStat(ar, "iArmor", now).Text('f'); arm != "399.0" && arm != "399" {
		t.Fatalf("at +300ms burst decay: p1.Armor = %s, want 399", arm)
	}

	// 6. Wait until Space expires (4000ms remaining -> advance past +3700ms); slots must revert to 365201 / 365301.
	endPkts := natsuAdvanceTo(ar, fc, now+3700)
	now = fc.Now().UnixMilli()
	var revSlot1, revSlot10 bool
	for _, pkt := range endPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldownChg {
			info, _ := arena.DecodeCooldownChg(pkt.Payload)
			if info.Slot == 1 && info.SkillID == 365201 {
				revSlot1 = true
			}
			if info.Slot == 10 && info.SkillID == 365301 {
				revSlot10 = true
			}
		}
	}
	if !revSlot1 || !revSlot10 {
		t.Fatalf("expected S1579 slot reverts on Space expiry, got slot1=%v slot10=%v", revSlot1, revSlot10)
	}
	if p1.HasBuff(365402, now) || p1.HasBuff(365405, now) || p1.HasBuff(365406, now) {
		t.Fatalf("expected Space buffs expired at +8000ms")
	}
}

func TestNatsuEnhancedRDashAndInterruptDeathRespawnShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupNatsuArena(t, nil)
	now := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 660, Y: 612}
	p2.Spawn = p2.Position

	// Space + Enhanced R toward (660, 612): distance 216 -> 360ms dash.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p1.ID), Slot: 2,
		DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now)
	_ = ar.DecCtx.Sub(p2.HP, p2.MaxHP, pycompat.MustDecimal("500"))
	_ = ar.DecCtx.Sub(p1.HP, p1.MaxHP, pycompat.MustDecimal("1000"))

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 10,
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)

	// Verify 365403 (-30% damage taken) on energy damage (true damage bypasses reductions in combatmath).
	dmgOut, _ := p2.Damage(ar, p1, pycompat.MustDecimal("1000"), arena.DamageOptions{
		School: combatmath.SchoolEnergy, IgnoreArmor: true,
	}, now)
	if dmgOut.Result.HPLoss.Text('f') != "700.000" && dmgOut.Result.HPLoss.Text('f') != "700" {
		t.Fatalf("expected 365403 30%% damage reduction on energy damage 1000 -> 700, got %s", dmgOut.Result.HPLoss.Text('f'))
	}
	// Restore p1.HP back before R arrives so we match oracle HP.
	_ = ar.DecCtx.Sub(p1.HP, p1.MaxHP, pycompat.MustDecimal("1000"))

	// Test ShiftAll(5000) mid-dash and mid-aura!
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	now = fc.Now().UnixMilli()
	natsuAdvanceTo(ar, fc, now+360)
	now = fc.Now().UnixMilli()

	if p1.Position != (geometry.IntPoint{X: 660, Y: 612}) {
		t.Fatalf("after Enhanced R + ShiftAll: p1.Position = %+v, want (660,612)", p1.Position)
	}
	if got := p2.HP.Text('f'); got != "1785.904" {
		t.Fatalf("after Enhanced R: p2.HP = %s, want 1785.904", got)
	}
	if got := p1.HP.Text('f'); got != "3278.029" {
		t.Fatalf("after Enhanced R heal: p1.HP = %s, want 3278.029", got)
	}
	if !p1.HasBuff(365303, now) || !p1.HasBuff(365604, now) || p1.HasBuff(365305, now) {
		t.Fatalf("Enhanced R must apply 365604 + 365303 (not 365305)")
	}
	if p1.HasBuff(365601, now) {
		t.Fatalf("dash buff 365601 must be removed on arrival")
	}

	// Test 365404 CC duration reduction (apply 1000ms slow from enemy -> 700ms).
	inst, ok := p1.ApplyBuff(ar, arena.BuffSpec{
		TemplateID: 365202, SourceID: p2.ID,
		EffectType: 201, SpeedDelta: pycompat.MustDecimal("-0.4"),
		DurationMS: 1000, HasDuration: true, Harmful: true,
	}, now)
	if !ok || inst.End.AtMS != now+700 {
		t.Fatalf("expected 365404 to reduce 1000ms CC to 700ms, got ok=%v end=%d (want %d)", ok, inst.End.AtMS, now+700)
	}

	// Test Stun interrupt during Enhanced E windup emits S1583 and clears ready.
	natsuAdvanceTo(ar, fc, now+6000)
	now = fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 1, DX: 700, DY: 612,
	}), now)
	if !p1.IsChannelingOrReady() {
		t.Fatalf("expected IsChannelingOrReady() == true during E windup")
	}
	_, _ = p1.ApplyBuff(ar, arena.BuffSpec{
		TemplateID: 999301, SourceID: p2.ID, EffectType: 30, DurationMS: 200, HasDuration: true, Harmful: true,
	}, now)
	if p1.IsChannelingOrReady() {
		t.Fatalf("expected stun to interrupt E windup")
	}
	stunPkts := ar.Step(now)
	var sawInterrupt bool
	for _, pkt := range stunPkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			sawInterrupt = true
		}
	}
	if !sawInterrupt {
		t.Fatalf("expected S1583 MsgSBattleInterrupt when stunned during E windup")
	}

	// Test Death & Respawn: resets stacks & aura, re-applies 365101 on respawn.
	natsuAdvanceTo(ar, fc, now+500)
	now = fc.Now().UnixMilli()
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("999999"), arena.DamageOptions{
		School: combatmath.SchoolTrue, IgnoreReductions: true,
	}, now)
	if p1.Alive {
		t.Fatalf("expected Natsu dead after lethal true damage")
	}
	natsuAdvanceTo(ar, fc, now+2100)
	now = fc.Now().UnixMilli()
	if !p1.Alive {
		t.Fatalf("expected Natsu respawned")
	}
	if !p1.HasBuff(365101, now) {
		t.Fatalf("expected passive 365101 re-applied on respawn")
	}
	if p1.HasBuff(365102, now) || p1.HasBuff(365104, now) || p1.HasBuff(365106, now) || p1.HasBuff(365108, now) || p1.HasBuff(365402, now) {
		t.Fatalf("expected old stacks/aura cleared across death & respawn")
	}
}
