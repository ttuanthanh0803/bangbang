package tanks_test

import (
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func doraemonAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupDoraemonArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "doraemon-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1080, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sDora, err := cat.TankStats(10000080, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000080): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Doraemon", TankID: 10000080, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sDora, Loadout: loadout, Behavior: tanks.NewBehavior(10000080, cat),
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

func hasDoraMoveEvent(pkts []arena.Packet, owner uint32, kind, dir uint8) bool {
	for _, pkt := range pkts {
		if pkt.MsgID != protocol.MsgSBattleScene {
			continue
		}
		sc, err := arena.DecodeSceneUpdate(pkt.Payload)
		if err != nil {
			continue
		}
		for _, mv := range sc.Moves {
			if mv.Owner == owner && mv.Kind == kind && mv.Direction == dir {
				return true
			}
		}
	}
	return false
}

func TestDoraemonSlot0RejectPassiveFlightSpaceAreaTargetabilityAndRPortal(t *testing.T) {
	ar, fc, p1, p2, p3 := setupDoraemonArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	cat := ar.Catalog
	sDora, err := cat.TankStats(10000080, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000080): %v", err)
	}
	p4 := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "EnemyDora", TankID: 10000080, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 580, Y: 612},
		Stats: sDora, Behavior: tanks.NewBehavior(10000080, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p4, now)

	if !p1.HasBuff(354101, now) {
		t.Fatalf("expected spawn buff 354101")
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

	// Low-HP passive triggers 354121 untargetable & seals basic attack (slot 0).
	p2.Damage(ar, p1, pycompat.MustDecimal("2600"), arena.DamageOptions{School: "true"}, now+20)
	ar.FlushPackets()
	if !p1.HasBuff(354121, now+20) || !p1.IsUntargetable(ar, now+20) || !p1.SkillSealed(ar, 0, now+20) {
		t.Fatalf("expected low-HP flight 354121 untargetable and slot 0 sealed")
	}
	rejBasic := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), now+22)
	if len(rejBasic) != 0 || p1.CooldownEnd(0) != 0 {
		t.Fatalf("slot 0 must be sealed during 354121 flight (got %d pkts, cd=%d)", len(rejBasic), p1.CooldownEnd(0))
	}

	// Fog 358902 makes p2 NOT area-targetable (Space must skip p2),
	// whereas flying enemy Doraemon p4 (354121) IS area-targetable (Space hits & pulls p4).
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now+25)
	p4.ApplyBuff(ar, arena.BuffSpec{TemplateID: 354121, SourceID: p4.ID, DurationMS: 4000, HasDuration: true}, now+25)
	p2HPBefore := p2.HP.String()
	p4HPBefore := p4.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), now+30)
	if p1.HasBuff(354121, now+30) || !p1.HasBuff(354131, now+30) || !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected Space cast to end 354121 flight, apply 354131, and enter 50ms IsReady()")
	}
	if p1.CooldownEnd(2) != now+30+20000 {
		t.Fatalf("Space CDR = %d, want %d", p1.CooldownEnd(2), now+30+20000)
	}
	pkts := doraemonAdvanceTo(ar, fc, now+700)
	if p2.HP.String() != p2HPBefore || p2.HasBuff(354303, now+700) {
		t.Fatalf("Space must NOT hit fog-stealthed (358902) p2: HP %s -> %s", p2HPBefore, p2.HP.String())
	}
	if p4.HP.String() == p4HPBefore || !p4.HasBuff(354303, now+700) || p4.Position != (geometry.IntPoint{X: 564, Y: 612}) {
		t.Fatalf("expected Space blast to hit and pull flying p4 to (564,612): HP %s->%s pos=%+v", p4HPBefore, p4.HP.String(), p4.Position)
	}
	if !hasDoraMoveEvent(pkts, uint32(p4.ID), 5, 8) {
		t.Fatalf("expected Space pull MoveEvent with Kind=5, Direction=8")
	}

	// R (slot 10) portal at (700,612): flying p1 cannot enter, ally p3 enters -> stasis 1s -> exits at Doraemon with PortalSafeUntil & 213% heal.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 354121, SourceID: p1.ID, DurationMS: 4000, HasDuration: true}, now+710)
	p3.Position = geometry.IntPoint{X: 700, Y: 612}
	p3.HP = pycompat.MustDecimal("1000")
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 700, DY: 612,
	}), now+720)
	// Move p1 away after casting R so ally p3 teleports to p1's new location.
	doraemonAdvanceTo(ar, fc, now+1250)
	p1.Position = geometry.IntPoint{X: 300, Y: 612}
	portalPkts := doraemonAdvanceTo(ar, fc, now+2400)
	if !hasDoraMoveEvent(portalPkts, uint32(p3.ID), 5, 8) {
		t.Fatalf("expected portal MoveEvent with Kind=5, Direction=8")
	}
	// Exact heal: 309 * 2.13 = 658.17 -> 1000 + 658.17 = 1658.17
	if p3.HP.Cmp(pycompat.MustDecimal("1658.17")) != 0 {
		t.Fatalf("expected R portal ally HP=1658.17, got %s", p3.HP.String())
	}
	if p3.Position != (geometry.IntPoint{X: 300, Y: 612}) {
		t.Fatalf("expected R portal to teleport p3 to Doraemon (300,612), got %+v", p3.Position)
	}
	// PortalSafeUntil (500ms after exit at ~now+2270) blocks damage until now+2770.
	if !p3.DamageImmune(ar, p2, arena.DamageOptions{School: "true"}, now+2500) {
		t.Fatalf("expected p3 to have PortalSafeUntil immunity 230ms after portal exit")
	}
	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields: %v", err)
	}
}

func TestDoraemonETrapComboInterruptDeathAndShiftAll(t *testing.T) {
	ar, fc, p1, p2, p3 := setupDoraemonArena(t, nil)
	cat := ar.Catalog
	sChuDu, err := cat.TankStats(10000112, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000112): %v", err)
	}
	sZhuge, err := cat.TankStats(10000060, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000060): %v", err)
	}
	chudu := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "AllyChuDu", TankID: 10000112, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sChuDu, Behavior: tanks.NewBehavior(10000112, cat),
	})
	zhuge := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, AcctID: 1005, Name: "AllyZhuge", TankID: 10000060, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sZhuge, Behavior: tanks.NewBehavior(10000060, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(chudu, now)
	ar.AddActor(zhuge, now)

	// Give ChuDu a wound debuff and damaged HP/MP; put Zhuge in stasis (357402).
	chudu.HP = pycompat.MustDecimal("1000")
	chudu.MP = 20
	chudu.ApplyBuff(ar, arena.BuffSpec{TemplateID: 334111, SourceID: p2.ID, DurationMS: 3000, HasDuration: true}, now)
	zhuge.HP = pycompat.MustDecimal("1000")
	zhuge.ApplyBuff(ar, arena.BuffSpec{TemplateID: 357402, SourceID: p2.ID, DurationMS: 3000, HasDuration: true}, now)
	_ = p3

	// Cast E trap at (564, 612) where p2, chudu, zhuge stand.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 564, DY: 612,
	}), now)
	// Advance to trap tick 2 (now + 500 + 500 = now + 1000).
	doraemonAdvanceTo(ar, fc, now+1000)

	// ChuDu should be cleansed, healed by 309*2.09=645.81 -> 1645.81, and gain +30 MP -> 50.
	if chudu.HasBuff(334111, now+1000) || chudu.HP.Cmp(pycompat.MustDecimal("1645.81")) != 0 || chudu.MP != 50 {
		t.Fatalf("unexpected ChuDu trap heal/cleanse/MP: hasDebuff=%v HP=%s MP=%d", chudu.HasBuff(334111, now+1000), chudu.HP.String(), chudu.MP)
	}
	// Zhuge in stasis/effect_blocked must remain untouched.
	if zhuge.HP.Cmp(pycompat.MustDecimal("1000")) != 0 {
		t.Fatalf("expected stasis/effect_blocked Zhuge not healed, got HP=%s", zhuge.HP.String())
	}
	// Enemy p2 must match exact Python oracle after tick 2: HP=2704.043, 354208 mark, sealed slot 2.
	if p2.HP.Cmp(pycompat.MustDecimal("2704.043")) != 0 || !p2.HasBuff(354208, now+1000) || !p2.SkillSealed(ar, 2, now+1000) {
		t.Fatalf("unexpected enemy after E tick 2: HP=%s has354208=%v sealed2=%v", p2.HP.String(), p2.HasBuff(354208, now+1000), p2.SkillSealed(ar, 2, now+1000))
	}

	// Cast Space on marked enemy p2 -> triggers E+Space combo (10% max HP true dmg + 354304 root 2s) -> HP=1560.377.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), now+1000)
	doraemonAdvanceTo(ar, fc, now+1700)
	if p2.HP.Cmp(pycompat.MustDecimal("1560.377")) != 0 || !p2.HasBuff(354303, now+1700) || !p2.HasBuff(354304, now+1700) {
		t.Fatalf("unexpected enemy after Space combo: HP=%s has354303=%v has354304=%v", p2.HP.String(), p2.HasBuff(354303, now+1700), p2.HasBuff(354304, now+1700))
	}

	// ShiftAll (+5000ms pause) shifts queued Space ready / E ticks / portals cleanly without losing state.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 700, DY: 612,
	}), now+1700)
	// Reset Space CD for ready-interrupt test and cast Space, then interrupt with silence (354203).
	p1.SetCooldown(2, 354301, 0)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), now+1720)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.Speed(ar, now+1720) != 0 {
		t.Fatalf("expected IsReady() and Speed==0 during 50ms Space windup")
	}
	ar.FlushPackets()
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 354203, SourceID: p2.ID, DurationMS: 1000, HasDuration: true}, now+1730)
	pkts := ar.FlushPackets()
	interrupted := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			interrupted = true
		}
	}
	if !interrupted || p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected silence 354203 during Space ready to emit 1583 interrupt and clear IsReady()")
	}

	// Pause/ShiftAll (+5000ms) while R projectile/portal & marks are active.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	doraemonAdvanceTo(ar, fc, fc.Now().UnixMilli()+700)

	// Death removes open R portal.
	p2.Damage(ar, p1, pycompat.MustDecimal("99999"), arena.DamageOptions{School: "true"}, fc.Now().UnixMilli())
	if p1.Alive {
		t.Fatalf("expected p1 to die")
	}
	deathPkts := ar.FlushPackets()
	removedObj := false
	for _, pkt := range deathPkts {
		if pkt.MsgID != protocol.MsgSBattleScene {
			continue
		}
		sc, err := arena.DecodeSceneUpdate(pkt.Payload)
		if err == nil && len(sc.ExpiredBullets) > 0 {
			removedObj = true
		}
	}
	if !removedObj {
		t.Fatalf("expected Doraemon death to expire active portal object")
	}
	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields after death: %v", err)
	}
}
