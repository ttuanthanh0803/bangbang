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

func setupWukongArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "wukong-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1036, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sWK, err := cat.TankStats(10000036, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000036): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Wukong", TankID: 10000036, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sWK, Loadout: loadout, Behavior: tanks.NewBehavior(10000036, cat),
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

func advanceWukongTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var all []arena.Packet
	for cur := fc.NowMillis(); cur < targetMS; {
		next := cur + 20
		if next > targetMS {
			next = targetMS
		}
		fc.Set(time.UnixMilli(next))
		all = append(all, ar.Step(next)...)
		cur = next
	}
	return all
}

func TestWukongParityCapabilitiesAndCrystalCDR(t *testing.T) {
	ar, fc, wk, _ := setupWukongArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := wk.Behavior.(*tanks.WukongBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}

	now := fc.Now().UnixMilli()
	// Cast slot 10 (R): 8000ms * 0.8 = 6400ms crystal CDR, IsReady() during 100ms windup.
	ar.HandleInput(wk.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during R windup")
	}
	if wk.CooldownEnd(10)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on R (6400), got %d", wk.CooldownEnd(10)-now)
	}
	if pkt := beh.CooldownPacket(ar, wk, 10, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 10")
	}
}

func TestWukongParityFullCombatLifecycleOracle(t *testing.T) {
	ar, fc, wk, en := setupWukongArena(t, nil)
	now := fc.NowMillis()
	if !wk.HasBuff(310101, now) {
		t.Fatalf("expected spawn passive buff 310101")
	}
	en.Position = geometry.IntPoint{X: 544, Y: 612}

	// 1. Cast E (slot 1): fixed 384px dash (444 -> 828), 6000ms CD, +50% speed (232), empower 310111/310112.
	pkts := ar.HandleInput(wk.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(en.ID), DX: 828, DY: 612,
	}), now)
	if wk.Position != (geometry.IntPoint{X: 828, Y: 612}) {
		t.Fatalf("E dash dest = %+v, want (828,612)", wk.Position)
	}
	if wk.CooldownEnd(1)-now != 6000 {
		t.Fatalf("E CD = %d, want 6000", wk.CooldownEnd(1)-now)
	}
	if !wk.HasBuff(310202, now) || !wk.HasBuff(310203, now) || !wk.HasBuff(310204, now) || !wk.HasBuff(310211, now) {
		t.Fatalf("expected all E buffs 310202/203/204/211 active")
	}
	if !wk.HasBuff(310111, now) || !wk.HasBuff(310112, now) {
		t.Fatalf("expected empower buffs 310111/310112 after E")
	}
	if spd := pycompat.Round(wk.Speed(ar, now)); spd != 232 {
		t.Fatalf("Wukong E speed = %d, want 232", spd)
	}
	sawEmpowerCD := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			if cd, err := arena.DecodeCooldownChg(p.Payload); err == nil && cd.Slot == 0 && cd.SkillID == 310121 {
				sawEmpowerCD = true
			}
		}
	}
	if !sawEmpowerCD {
		t.Fatalf("expected S1579 slot 0 swapped to 310121 on empower")
	}

	// 2. At +100ms, enemy deals non-basic skill damage (200 raw physical):
	//    50% DR (310203) -> wk.HP = 3909.406, consumes 310204, reduces E CD to 4425ms remaining, grants shield 310223 (992.000).
	now += 100
	advanceWukongTo(ar, fc, now)
	// Basic hit first must NOT trigger 310204.
	_, _ = en.Damage(ar, wk, pycompat.MustDecimal("10"), arena.DamageOptions{
		School: combatmath.SchoolPhysical, Basic: true,
	}, now)
	if !wk.HasBuff(310204, now) || len(wk.Shields) != 0 {
		t.Fatalf("basic damage must not consume 310204 or grant shield")
	}
	wk.HP = pycompat.MustDecimal("3968")
	_, _ = en.Damage(ar, wk, pycompat.MustDecimal("200"), arena.DamageOptions{
		School: combatmath.SchoolPhysical, Basic: false, SkillID: 999,
	}, now)
	if wk.HP.String() != "3909.406" {
		t.Fatalf("wk.HP after skill dmg with 310203 = %s, want 3909.406", wk.HP.String())
	}
	if wk.HasBuff(310204, now) {
		t.Fatalf("expected 310204 consumed on skill damage")
	}
	if wk.CooldownEnd(1)-now != 4425 {
		t.Fatalf("expected E remaining CD 4425ms after 25%% refund, got %d", wk.CooldownEnd(1)-now)
	}
	if len(wk.Shields) != 1 || wk.Shields[0].ShieldID != "310223" || wk.Shields[0].Remaining.String() != "992.000" {
		t.Fatalf("expected shield 310223 remaining 992.000, got %+v", wk.Shields)
	}

	// 3. At +200ms, cancel E mid-dash with C510 empowered basic sweep (slot 0).
	//    Oracle: wk.Position=(636,612); after +10ms hit en.HP=2330.504, wk.HP=2121.374 (from 2000), en.Speed=102 (-40% slow).
	now += 100
	advanceWukongTo(ar, fc, now)
	wkPos := wk.PositionAt(now)
	en.Position = geometry.IntPoint{X: int(wkPos.X) + 100, Y: int(wkPos.Y)}
	wk.HP = pycompat.MustDecimal("2000")
	pkts = ar.HandleInput(wk.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(wkPos.X), SY: int16(wkPos.Y),
		DX: int16(en.Position.X), DY: int16(en.Position.Y),
	}), now)
	if wk.Position != (geometry.IntPoint{X: 636, Y: 612}) {
		t.Fatalf("cancelled E pos = %+v, want (636,612)", wk.Position)
	}
	if wk.HasBuff(310211, now) || wk.HasBuff(310111, now) || wk.HasBuff(310112, now) {
		t.Fatalf("expected 310211, 310111, 310112 cleared on empowered basic cast")
	}
	beh := wk.Behavior.(*tanks.WukongBehavior)
	if !beh.IsReady() || !beh.Blocked(ar, wk, "attack", now) {
		t.Fatalf("expected ready & blocked during 10ms empowered basic windup")
	}
	sawRevertCD := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			if cd, err := arena.DecodeCooldownChg(p.Payload); err == nil && cd.Slot == 0 && cd.SkillID == 310100 {
				sawRevertCD = true
			}
		}
	}
	if !sawRevertCD {
		t.Fatalf("expected S1579 slot 0 reverted to 310100")
	}
	now += 10
	advanceWukongTo(ar, fc, now)
	if en.HP.String() != "2330.504" {
		t.Fatalf("en.HP after empowered basic = %s, want 2330.504", en.HP.String())
	}
	if wk.HP.String() != "2121.374" {
		t.Fatalf("wk.HP after 25%% lifesteal = %s, want 2121.374", wk.HP.String())
	}
	if !en.HasBuff(310122, now) || !en.HasBuff(310123, now) {
		t.Fatalf("expected enemy debuffs 310122 and 310123")
	}
	if enSpd := pycompat.Round(en.Speed(ar, now)); enSpd != 102 {
		t.Fatalf("enemy slowed speed = %d, want 102 (-40%%)", enSpd)
	}

	// 4. At +300ms (90ms later), cast R (slot 10): 100ms windup, at +400ms en.HP=2386.336, 310402 stun, empower 310111.
	now += 90
	advanceWukongTo(ar, fc, now)
	en.HP = pycompat.MustDecimal("2816")
	en.Position = geometry.IntPoint{X: wk.Position.X + 150, Y: wk.Position.Y}
	ar.HandleInput(wk.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, TargetID: uint32(en.ID), DX: int16(en.Position.X), DY: int16(en.Position.Y),
	}), now)
	if !beh.IsReady() || pycompat.Round(wk.Speed(ar, now)) != 0 {
		t.Fatalf("expected R windup ready=true and speed=0")
	}
	now += 100
	advanceWukongTo(ar, fc, now)
	if en.HP.String() != "2386.336" {
		t.Fatalf("en.HP after R = %s, want 2386.336", en.HP.String())
	}
	if !en.HasBuff(310402, now) || !wk.HasBuff(310111, now) || beh.IsReady() {
		t.Fatalf("expected enemy stunned (310402), wk empowered (310111), ready=false")
	}

	// 5. At 1_002_000ms, cast Space (slot 2): 700ms vanish (untargetable, damage-immune, CC-immune, rejects enemy buff),
	//    3 objects (310302/304/305), lands at 1_002_700ms -> en.HP=1633.817, 310312 stun, empower.
	now = 1_002_000
	advanceWukongTo(ar, fc, now)
	en.HP = pycompat.MustDecimal("2816")
	wk.RemoveBuffByTemplate(ar, 310111, now)
	en.Position = geometry.IntPoint{X: wk.Position.X + 200, Y: wk.Position.Y}
	spacePkts := ar.HandleInput(wk.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(en.ID), DX: int16(en.Position.X), DY: int16(en.Position.Y),
	}), now)
	if wk.Position != (geometry.IntPoint{X: 836, Y: 612}) {
		t.Fatalf("Space blink pos = %+v, want (836,612)", wk.Position)
	}
	if !wk.IsUntargetable(ar, now) || wk.IsAreaTargetable(ar, now) || !wk.CCImmune(ar, true, now) {
		t.Fatalf("expected untargetable and CCImmune (including slow) during Space vanish")
	}
	if !wk.DamageImmune(ar, en, arena.DamageOptions{School: combatmath.SchoolTrue, Periodic: true}, now) {
		t.Fatalf("expected DamageImmune during Space vanish")
	}
	if _, ok := wk.ApplyBuff(ar, arena.BuffSpec{TemplateID: 310122, SourceID: en.ID}, now); ok {
		t.Fatalf("expected enemy buff rejected during Space vanish")
	}
	spawnedObj := 0
	for _, p := range spacePkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			spawnedObj++
		}
	}
	if spawnedObj != 3 {
		t.Fatalf("expected 3 Space visual objects spawned, got %d", spawnedObj)
	}
	now += 700
	advanceWukongTo(ar, fc, now)
	if en.HP.String() != "1633.817" {
		t.Fatalf("en.HP after Space land = %s, want 1633.817", en.HP.String())
	}
	if !en.HasBuff(310312, now) || !wk.HasBuff(310111, now) || wk.IsUntargetable(ar, now) {
		t.Fatalf("expected enemy stunned (310312), wk empowered (310111), vanish cleared")
	}
}

func TestWukongParityInterruptShiftAllAndDeathRespawn(t *testing.T) {
	ar, fc, wk, en := setupWukongArena(t, nil)
	beh := wk.Behavior.(*tanks.WukongBehavior)
	now := fc.NowMillis()

	// A. Interrupt during R windup via stun (310312) emits S1583 and prevents R damage.
	enHPBefore := en.HP.String()
	ar.HandleInput(wk.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(en.Position.X), DY: int16(en.Position.Y),
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected R ready before interrupt")
	}
	wk.ApplyBuff(ar, arena.BuffSpec{TemplateID: 310312, SourceID: en.ID}, now+20)
	intPkts := ar.FlushPackets()
	sawS1583 := false
	for _, p := range intPkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			if ev, err := arena.DecodeInterrupt(p.Payload); err == nil && ev.OwnerID == uint32(wk.ID) && ev.SkillID == 310401 {
				sawS1583 = true
			}
		}
	}
	if !sawS1583 || beh.IsReady() {
		t.Fatalf("expected S1583(310401) and ready cleared on stun interrupt")
	}
	advanceWukongTo(ar, fc, now+120)
	if en.HP.String() != enHPBefore {
		t.Fatalf("interrupted R must not deal damage: got %s, want %s", en.HP.String(), enHPBefore)
	}

	// B. ShiftAll pause/resume while Space vanish (700ms) is pending: +5000ms shift delays land cleanly.
	// Advance past the 500ms stun (310312 applied at now+20 -> expires at now+520) before casting Space.
	advanceWukongTo(ar, fc, now+600)
	now = fc.NowMillis()
	ar.HandleInput(wk.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(en.Position.X), DY: int16(en.Position.Y),
	}), now)
	ar.ShiftAll(5000)
	fc.Set(time.UnixMilli(now + 5500))
	ar.Step(now + 5500)
	if !wk.IsUntargetable(ar, now+5500) || en.HP.String() != enHPBefore {
		t.Fatalf("expected vanish still active at +5500ms after +5000ms ShiftAll")
	}
	fc.Set(time.UnixMilli(now + 5700))
	ar.Step(now + 5700)
	if wk.IsUntargetable(ar, now+5700) || en.HP.String() == enHPBefore {
		t.Fatalf("expected Space land to fire at +5700ms after +5000ms ShiftAll")
	}

	// C. Death while vanished removes all vanish objects cleanly and Respawn restores 310101 without stale callbacks.
	now = now + 30000
	advanceWukongTo(ar, fc, now)
	en.HP = pycompat.MustDecimal("2816")
	ar.HandleInput(wk.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(en.Position.X) + 50, DY: int16(en.Position.Y),
	}), now)
	// Bypass immunity via BypassShield+ResolvedDamage? DamageImmune blocks ResolvedDamage too, so use CommitHP(0) to test death-while-vanished cleanup.
	wk.CommitHP(ar, pycompat.DecimalFromInt(0), en, false, now+100)
	deathPkts := ar.FlushPackets()
	expiredCount := 0
	for _, p := range deathPkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
				expiredCount += len(su.ExpiredBullets)
			}
		}
	}
	if wk.Alive || beh.IsUntargetable(ar, wk, now+100) || beh.DamageImmune(ar, wk, en, arena.DamageOptions{}, now+100) || expiredCount < 3 {
		t.Fatalf("expected death during vanish to clear vanish state and expire 3 objects, alive=%v behUntargetable=%v expired=%d", wk.Alive, beh.IsUntargetable(ar, wk, now+100), expiredCount)
	}
	// Advance past original land time (+700ms) and respawn (+2000ms); stale wukong_land must not fire.
	advanceWukongTo(ar, fc, now+2500)
	if !wk.Alive || !wk.HasBuff(310101, now+2500) || en.HP.String() != "2816" {
		t.Fatalf("expected clean respawn with 310101 and no stale land damage, alive=%v enHP=%s", wk.Alive, en.HP.String())
	}
}
