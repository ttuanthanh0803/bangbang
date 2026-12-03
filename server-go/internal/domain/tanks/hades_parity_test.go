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

func hadesAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupHadesArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "hades-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1092, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sHades, err := cat.TankStats(10000092, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000092): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Hades", TankID: 10000092, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sHades, Loadout: loadout, Behavior: tanks.NewBehavior(10000092, cat),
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

func TestHadesBehaviorCapabilitiesAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupHadesArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("HadesBehavior must implement HandlesSlot0Cast() == true")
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
		t.Fatalf("HadesBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 1 (E) in ranged form applies 20% crystal CDR (6000 -> 4800ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+4800 {
		t.Fatalf("expected 20%% crystal CDR on slot 1 (%d), got %d", now+4800, cdEnd)
	}

	// Slot 10 (R) switches to melee form with 20% CDR (6000 -> 4800ms) and independent E bank.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if cdEnd := p1.CooldownEnd(10); cdEnd != now+100+4800 {
		t.Fatalf("expected 20%% crystal CDR on slot 10 (%d), got %d", now+100+4800, cdEnd)
	}
	if p1.CooldownEnd(1) != 0 {
		t.Fatalf("expected independent melee E bank (0), got %d", p1.CooldownEnd(1))
	}

	_ = hadesAdvanceTo(ar, fc, now+600)
}

func TestHadesRangedBasicAndEBankShiftAllLifecycle(t *testing.T) {
	ar, fc, p1, p2 := setupHadesArena(t, nil)
	now := fc.Now().UnixMilli()

	// Put R (slot 10) on cooldown by switching to melee and back after waiting,
	// or cast Ranged E (slot 1) first, then R, then test ranged basic reducing R CD?
	// First cast Ranged E (367201) -> applies 367202 (2000ms slow) and 367203..367206 (5000ms mark).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	rangedECEnd := p1.CooldownEnd(1)
	if rangedECEnd != now+6000 {
		t.Fatalf("expected ranged E cooldown end %d, got %d", now+6000, rangedECEnd)
	}
	slowInst, ok := p2.BuffByTemplate(367202, now)
	if !ok || slowInst.End.AtMS != now+2000 {
		t.Fatalf("expected 367202 slow for 2000ms, got ok=%v inst=%+v", ok, slowInst)
	}
	for tmpl := 367203; tmpl <= 367206; tmpl++ {
		if inst, ok := p2.BuffByTemplate(tmpl, now); !ok || inst.End.AtMS != now+5000 {
			t.Fatalf("expected mark buff %d for 5000ms, got ok=%v", tmpl, ok)
		}
	}

	// Switch to melee via R (slot 10), pause/ShiftAll(+10000ms), wait 6000ms for R CD, switch back to ranged.
	_ = hadesAdvanceTo(ar, fc, now+100)
	t1 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), t1)
	if !p1.HasBuff(367401, t1) || p1.CooldownEnd(1) != 0 {
		t.Fatalf("expected melee form active and independent E bank 0")
	}

	// Pause/resume clock shift by +10,000ms.
	ar.ShiftAll(10_000)
	fc.Advance(10_000 * time.Millisecond)
	shiftedNow := fc.Now().UnixMilli()
	_ = hadesAdvanceTo(ar, fc, shiftedNow+6000)
	curMS := fc.Now().UnixMilli()
	// Cast melee E (367601) at curMS -> melee E bank = curMS + 6000.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), curMS)
	if p1.CooldownEnd(1) != curMS+6000 {
		t.Fatalf("expected melee E cooldown %d, got %d", curMS+6000, p1.CooldownEnd(1))
	}
	// Switch back to ranged at curMS (R is ready!). Ranged E bank was now+16_000 (already expired by curMS=now+16_100).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), curMS)
	if p1.HasBuff(367401, curMS) || !p1.HasBuff(367504, curMS) {
		t.Fatalf("expected switched back to Judge (ranged) form")
	}

	// Now R is on 6000ms CD (ends at curMS+6000) and melee E bank is curMS+6000.
	// Fire ranged basic (367100) at p2 -> must apply 367102 and reduce R remaining CD by 15%!
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), curMS+50)
	// Advance until bullet hits p2 (distance 76px at ~685px/s => ~120ms).
	_ = hadesAdvanceTo(ar, fc, curMS+250)
	hitMS := fc.Now().UnixMilli()
	if !p2.HasBuff(367102, hitMS) {
		t.Fatalf("expected 367102 debuff on target after 367100 hit")
	}
	// R CD end was curMS+6000; it must have been reduced below curMS+6000 by 15% of remaining CD at impact.
	if p1.CooldownEnd(10) >= curMS+6000 {
		t.Fatalf("expected ranged basic hit to reduce R cooldown below %d, got %d", curMS+6000, p1.CooldownEnd(10))
	}

	// Advance until R is ready (Wait: R CD was ~curMS+5140, so curMS+5200 is ready, while melee E bank is curMS+6000!).
	// Wait: at curMS+5300, ShiftAll(+20000), then switch to melee -> melee E bank MUST be curMS+6000+20000!
	_ = hadesAdvanceTo(ar, fc, curMS+5300)
	if p1.CooldownEnd(10) > fc.Now().UnixMilli() {
		t.Fatalf("expected R ready by %d, got %d", fc.Now().UnixMilli(), p1.CooldownEnd(10))
	}
	ar.ShiftAll(20_000)
	fc.Advance(20_000 * time.Millisecond)
	afterShift := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), afterShift)
	wantMeleeEEnd := curMS + 6000 + 20_000
	if p1.CooldownEnd(1) != wantMeleeEEnd {
		t.Fatalf("expected shifted melee E bank %d after ShiftAll, got %d", wantMeleeEEnd, p1.CooldownEnd(1))
	}
}

func TestHadesMeleeScythesAndMeleeEBehavior(t *testing.T) {
	ar, fc, p1, p2 := setupHadesArena(t, nil)
	now := fc.Now().UnixMilli()

	// Mark p2 with Ranged E first (within 5s).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)

	// Switch to Melee form.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	baseMeleeInterval := p1.FireIntervalMS(ar, now+100)

	// Give p2 a big shield so melee E deals 0 HP loss -> must NOT grant 367602/367603 (ADR-0005).
	_ = p2.AddShield(ar, "test-shield", pycompat.DecimalFromInt(5000), combatmath.ShieldAll, 5000, now+100)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+200)
	if p1.HasBuff(367602, now+200) || p1.HasBuff(367603, now+200) {
		t.Fatalf("melee E absorbed entirely by shield must not grant 367602/367603")
	}

	// Remove shield and wait for melee E CD (6000ms).
	p2.Shields = nil
	_ = hadesAdvanceTo(ar, fc, now+6300)
	tE := fc.Now().UnixMilli()
	// Refresh mark on p2? No, test melee E first, then test alternating scythes.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tE)
	if !p1.HasBuff(367602, tE) || !p1.HasBuff(367603, tE) {
		t.Fatalf("expected 367602 and 367603 after melee E dealt HP loss")
	}
	enhInterval := p1.FireIntervalMS(ar, tE)
	if enhInterval >= baseMeleeInterval {
		t.Fatalf("expected faster melee fire interval with 367603, base=%d enh=%d", baseMeleeInterval, enhInterval)
	}

	// Cast alternating enhanced melee basics (367120 -> 367140 -> 367120).
	cp := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	cd0Before, _ := arena.DecodeCooldown(cp.CooldownPacket(ar, p1, 0, tE).Payload)
	if cd0Before.SkillID != 367120 {
		t.Fatalf("expected enhanced melee slot 0 skill 367120, got %d", cd0Before.SkillID)
	}
	// Hurt p1 slightly to verify 1.8x lifesteal heals p1.
	p1.HP = pycompat.DecimalFromInt(500)
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tE+50)
	if !p1.HasBuff(367124, tE+50) || !p2.HasBuff(367120, tE+50) {
		t.Fatalf("expected 367124 on Hades and 367120 slow on target")
	}
	if p1.HP.Cmp(pycompat.DecimalFromInt(500)) <= 0 {
		t.Fatalf("expected melee lifesteal to heal Hades above 500, got %s", p1.HP.String())
	}
	cd0After1, _ := arena.DecodeCooldown(cp.CooldownPacket(ar, p1, 0, tE+50).Payload)
	if cd0After1.SkillID != 367140 {
		t.Fatalf("expected alternating enhanced melee slot 0 skill 367140, got %d", cd0After1.SkillID)
	}

	// Switch back to Judge form while 367603 is still active -> AttrBonus must cancel +1.5 AS!
	_ = hadesAdvanceTo(ar, fc, tE+500)
	tSwitch := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tSwitch)
	rangedInterval := p1.FireIntervalMS(ar, tSwitch)
	if rangedInterval != baseMeleeInterval {
		t.Fatalf("expected ranged fire interval (%d) to ignore 367603 (+1.5 AS), got %d", baseMeleeInterval, rangedInterval)
	}
}

func TestHadesSpaceDescentDomainFearEscapeAndDeathRespawn(t *testing.T) {
	ar, fc, p1, p2 := setupHadesArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p3, now)

	// Cast Space (367301) locking onto p2 (distance 76 <= 480).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(p2.ID), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if !p1.IsChannelingOrReady() || !p1.Blocked(ar, "attack", now) {
		t.Fatalf("expected Hades IsReady and Blocked during 10ms windup")
	}
	if !p2.HasBuff(367301, now) || !p2.HasBuff(367306, now) || !p2.HasBuff(367307, now) {
		t.Fatalf("expected 367301, 367306, 367307 on locked target p2")
	}

	// Advance +10ms -> hades_vanish.
	_ = hadesAdvanceTo(ar, fc, now+10)
	tVanish := fc.Now().UnixMilli()
	if !p1.IsUntargetable(ar, tVanish) || !p1.DamageImmune(ar, p2, arena.DamageOptions{}, tVanish) || !p1.CCImmune(ar, false, tVanish) {
		t.Fatalf("expected untargetable, damage immune, cc immune while vanished")
	}
	if _, applied := p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 367102, SourceID: p2.ID}, tVanish); applied {
		t.Fatalf("expected enemy buff rejected while vanished")
	}
	if p1.Speed(ar, tVanish) != 0 {
		t.Fatalf("expected speed 0 while vanished, got %v", p1.Speed(ar, tVanish))
	}

	// Advance +1000ms -> hades_arrive.
	pkts := hadesAdvanceTo(ar, fc, tVanish+1000)
	tArrive := fc.Now().UnixMilli()
	if p1.IsUntargetable(ar, tArrive) || p1.HasBuff(367303, tArrive) {
		t.Fatalf("expected vanish cleared and 367303 removed on arrive")
	}
	if !p1.HasBuff(367310, tArrive) {
		t.Fatalf("expected Hades to gain 367310 unstoppable inside domain")
	}
	if !p3.HasBuff(367308, tArrive) || !p3.HasBuff(367309, tArrive) || !p3.HasBuff(367313, tArrive) {
		t.Fatalf("expected nearby enemy p3 to be feared by domain")
	}
	// Verify p3 fear MoveEvent (kind=1) emitted once with Direction=8, and p1 arrive MoveEvent (kind=5) has Direction=8.
	fearMoves := 0
	arriveMoves := 0
	for _, pkt := range pkts {
		if pkt.MsgID != protocol.MsgSBattleScene {
			continue
		}
		sc, err := arena.DecodeSceneUpdate(pkt.Payload)
		if err != nil {
			continue
		}
		for _, mv := range sc.Moves {
			if int(mv.Owner) == p3.ID && mv.Kind == 1 {
				fearMoves++
				if mv.Direction != 8 {
					t.Fatalf("expected fear MoveEvent Direction=8, got %d", mv.Direction)
				}
			}
			if int(mv.Owner) == p1.ID && mv.Kind == 5 {
				arriveMoves++
				if mv.Direction != 8 {
					t.Fatalf("expected arrive MoveEvent Direction=8, got %d", mv.Direction)
				}
			}
		}
	}
	if fearMoves != 1 {
		t.Fatalf("expected exactly 1 fear MoveEvent for p3 on arrive tick, got %d", fearMoves)
	}
	if arriveMoves != 1 {
		t.Fatalf("expected exactly 1 arrive MoveEvent for Hades, got %d", arriveMoves)
	}

	// Move locked target p2 outside 264 -> next domain tick applies 367321 stun.
	p2.Position = geometry.IntPoint{X: p1.Position.X + 350, Y: p1.Position.Y}
	p2.Motion = nil
	_ = hadesAdvanceTo(ar, fc, tArrive+250)
	if !p2.HasBuff(367321, fc.Now().UnixMilli()) {
		t.Fatalf("expected 367321 stun when locked target escaped domain (>264)")
	}

	// ShiftAll during active domain must shift domain expiry cleanly.
	// Note: 250ms already elapsed since tArrive, so 3750ms remains; at +3500ms domain is still active, at +3750ms it expires.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	_ = hadesAdvanceTo(ar, fc, fc.Now().UnixMilli()+3500)
	if !p1.HasBuff(367310, fc.Now().UnixMilli()) {
		t.Fatalf("expected domain still active at shifted time +3500ms")
	}

	// Switch to melee, then kill Hades -> Respawn must reset melee=false and Cooldowns[0/10].SkillID.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), fc.Now().UnixMilli())
	if !p1.HasBuff(367401, fc.Now().UnixMilli()) {
		t.Fatalf("expected melee form before death")
	}
	p1.HP = pycompat.DecimalFromInt(1)
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(5000), arena.DamageOptions{
		School: combatmath.SchoolTrue,
	}, fc.Now().UnixMilli())
	if p1.Alive {
		t.Fatalf("expected Hades dead")
	}
	p1.Respawn(ar, fc.Now().UnixMilli()+5000)
	cs0, _ := p1.Cooldowns.Get(0)
	cs10, _ := p1.Cooldowns.Get(10)
	if cs0.SkillID != 367100 || cs10.SkillID != 367401 {
		t.Fatalf("expected respawn to reset slot 0/10 SkillID to 367100/367401, got %d/%d", cs0.SkillID, cs10.SkillID)
	}
}
