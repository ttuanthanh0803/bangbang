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

func gundamAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupGundamArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "gundam-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1019, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sGundam, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	sEnemy, err := cat.TankStats(10000002, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000002): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Gundam", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sGundam, Loadout: loadout, Behavior: tanks.NewBehavior(10000019, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000002, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 540, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000002, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestGundamBehaviorCapabilitiesAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupGundamArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("GundamBehavior must implement HandlesSlot0Cast() == true")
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
		t.Fatalf("GundamBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 1 homing missiles with 20% crystal CDR.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(1); cdEnd >= now+8000 {
		t.Fatalf("expected crystal CDR on slot 1 (< %d), got %d", now+8000, cdEnd)
	}

	// Slot 2 laser windup -> IsReady() == true; Interrupt applies CDR'd break cooldown.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Gundam IsReady() == true during slot 2 laser windup")
	}
	p1.Behavior.Interrupt(ar, p1, "stun", now+150)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || r.IsReady() {
		t.Fatalf("expected Gundam IsReady() == false after Interrupt")
	}
	_ = gundamAdvanceTo(ar, fc, now+800)
}

func TestGundamBasicComboAndExtraMissileParity(t *testing.T) {
	ar, fc, p1, p2 := setupGundamArena(t, nil)
	now := fc.Now().UnixMilli()

	fireInterval := p1.FireIntervalMS(ar, now)
	if fireInterval != 450 {
		t.Fatalf("fireInterval = %d, want 450", fireInterval)
	}

	// Hit 1: basic speed_multiplier=2 (2320) -> hits p2, applies 302601, Python HP = 5513.588.
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 540, DY: 612,
	}), now)
	foundFastBasic := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, f := range su.Fires {
					if f.SkillTemplate == 302600 && f.Speed == 2320 {
						foundFastBasic = true
					}
				}
			}
		}
	}
	if !foundFastBasic {
		t.Fatalf("expected basic fire event with speed=2320 (2x speed multiplier)")
	}
	_ = gundamAdvanceTo(ar, fc, now+100)
	if got := pycompat.FormatString(p2.HP); got != "5513.588" {
		t.Fatalf("after Hit 1 p2.HP = %s, want 5513.588", got)
	}
	if !p2.HasBuff(302601, fc.Now().UnixMilli()) || p2.HasBuff(302602, fc.Now().UnixMilli()) {
		t.Fatalf("expected buff 302601 only after Hit 1")
	}

	// Hit 2 at now+450 -> clears 302601, applies 302602, Python HP = 5098.529.
	t2 := now + fireInterval
	_ = gundamAdvanceTo(ar, fc, t2)
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 540, DY: 612,
	}), t2)
	_ = gundamAdvanceTo(ar, fc, t2+100)
	if got := pycompat.FormatString(p2.HP); got != "5098.529" {
		t.Fatalf("after Hit 2 p2.HP = %s, want 5098.529", got)
	}
	if p2.HasBuff(302601, fc.Now().UnixMilli()) || !p2.HasBuff(302602, fc.Now().UnixMilli()) {
		t.Fatalf("expected buff 302602 only after Hit 2")
	}

	// Hit 3 at t2+450 -> clears 302602, applies 302612, deals 1.5*power bonus damage, Python HP = 4712.708.
	t3 := t2 + fireInterval
	_ = gundamAdvanceTo(ar, fc, t3)
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 540, DY: 612,
	}), t3)
	_ = gundamAdvanceTo(ar, fc, t3+100)
	if got := pycompat.FormatString(p2.HP); got != "4712.708" {
		t.Fatalf("after Hit 3 p2.HP = %s, want 4712.708", got)
	}
	if p2.HasBuff(302602, fc.Now().UnixMilli()) || !p2.HasBuff(302612, fc.Now().UnixMilli()) {
		t.Fatalf("expected buff 302612 and 302602 cleared after Hit 3")
	}

	// Combo expiry + ShiftAll check: hit once, shift +5000ms, verify window shifts and expires at +1000ms active time.
	t4 := t3 + fireInterval
	_ = gundamAdvanceTo(ar, fc, t4)
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 540, DY: 612,
	}), t4)
	_ = gundamAdvanceTo(ar, fc, t4+100)
	if !p2.HasBuff(302601, fc.Now().UnixMilli()) {
		t.Fatalf("expected combo mark 302601 after Hit 4")
	}
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	_ = gundamAdvanceTo(ar, fc, fc.Now().UnixMilli()+400)
	if !p2.HasBuff(302601, fc.Now().UnixMilli()) {
		t.Fatalf("expected combo mark 302601 preserved across ShiftAll(+5000ms)")
	}
	// Advance past 1000ms active window -> mark expires and combo resets cleanly.
	_ = gundamAdvanceTo(ar, fc, fc.Now().UnixMilli()+700)
	if p2.HasBuff(302601, fc.Now().UnixMilli()) {
		t.Fatalf("expected combo mark 302601 expired after 1000ms active time")
	}
}

func TestGundamSkillEHomingAndShiftAllParity(t *testing.T) {
	ar, fc, p1, p2 := setupGundamArena(t, nil)
	now := fc.Now().UnixMilli()

	// Out-of-range target (> 600) is rejected with no cooldown applied.
	p2.Position = geometry.IntPoint{X: 1100, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: 1100, DY: 612,
	}), now)
	if p1.CooldownEnd(1) > now {
		t.Fatalf("expected out-of-range E cast to be rejected without setting cooldown")
	}

	// Move back in range -> cast E, check 6000ms cooldown and 4 missiles hitting for Python HP = 4868.356.
	p2.Position = geometry.IntPoint{X: 540, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: 540, DY: 612,
	}), now)
	if gotCD := p1.CooldownEnd(1); gotCD != now+6000 {
		t.Fatalf("E CooldownEnd = %d, want %d", gotCD, now+6000)
	}
	// Pause/ShiftAll mid-salvo after first missile (+600ms) -> remaining 3 missiles shift by +3000ms.
	_ = gundamAdvanceTo(ar, fc, now+600)
	ar.ShiftAll(3000)
	fc.Advance(3000 * time.Millisecond)
	_ = gundamAdvanceTo(ar, fc, now+6000)
	if got := pycompat.FormatString(p2.HP); got != "4868.356" {
		t.Fatalf("after 4 E missiles (with ShiftAll) p2.HP = %s, want 4868.356", got)
	}
}

func TestGundamSkillSpaceLaserInterruptDeathAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupGundamArena(t, nil)
	now := fc.Now().UnixMilli()

	// Cast Space (slot 2) at p2 -> windup 500ms, CD 25000ms, blocks move/attack/skills.
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 540, DY: 612,
	}), now)
	if p1.CooldownEnd(2) != now+25000 {
		t.Fatalf("Space CooldownEnd = %d, want %d", p1.CooldownEnd(2), now+25000)
	}
	foundReady := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, s := range su.Skills {
					if s.SkillID == 302801 && s.Ready == 1 {
						foundReady = true
					}
				}
			}
		}
	}
	if !foundReady {
		t.Fatalf("expected SkillEvent(302801, Ready=1) on Space cast")
	}
	if !p1.Blocked(ar, "move", now+100) || !p1.Blocked(ar, "attack", now+100) {
		t.Fatalf("expected Gundam blocked for move and attack during Space windup")
	}

	// ShiftAll(+4000ms) mid-windup at +200ms -> laser must NOT fire until +300ms after shift.
	_ = gundamAdvanceTo(ar, fc, now+200)
	ar.ShiftAll(4000)
	fc.Advance(4000 * time.Millisecond)
	_ = gundamAdvanceTo(ar, fc, now+4400)
	if pycompat.FormatString(p2.HP) != "5773" {
		t.Fatalf("laser fired early during ShiftAll pause: p2.HP = %s", pycompat.FormatString(p2.HP))
	}
	_ = gundamAdvanceTo(ar, fc, now+4520)
	if got := pycompat.FormatString(p2.HP); got != "5003.412" {
		t.Fatalf("after Space laser p2.HP = %s, want 5003.412", got)
	}
	if p1.Blocked(ar, "move", fc.Now().UnixMilli()) {
		t.Fatalf("expected Gundam unblocked after Space laser fires")
	}

	// Test interrupt during windup (C503 -> stun -> emits S1583 + S1572 with 10000ms break CD).
	ar2, fc2, g2, e2 := setupGundamArena(t, nil)
	t0 := fc2.Now().UnixMilli()
	ar2.HandleInput(g2.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 2, DX: 540, DY: 612,
	}), t0)
	_ = gundamAdvanceTo(ar2, fc2, t0+100)
	g2.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 999301, SourceID: e2.ID, EffectType: 30, DurationMS: 1000, HasDuration: true}, t0+100)
	if g2.IsChannelingOrReady() {
		t.Fatalf("expected IsChannelingOrReady() == false after stun interrupt")
	}
	if g2.CooldownEnd(2) != t0+100+10000 {
		t.Fatalf("break CD = %d, want %d", g2.CooldownEnd(2), t0+100+10000)
	}
	_ = gundamAdvanceTo(ar2, fc2, t0+600)
	if pycompat.FormatString(e2.HP) != "5773" {
		t.Fatalf("interrupted Space laser must not deal damage, got p2.HP = %s", pycompat.FormatString(e2.HP))
	}
}

func TestGundamSkillRRecoilSlowAndWallParity(t *testing.T) {
	ar, fc, p1, p2 := setupGundamArena(t, nil)
	now := fc.Now().UnixMilli()

	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 540, DY: 612,
	}), now)
	if p1.CooldownEnd(10) != now+8000 {
		t.Fatalf("R CooldownEnd = %d, want %d", p1.CooldownEnd(10), now+8000)
	}
	if p1.Motion == nil || p1.Motion.Kind != 3 || p1.Motion.Dest.X != 252 || p1.Motion.Dest.Y != 612 {
		t.Fatalf("unexpected R recoil motion: %+v, want Dest=(252,612) Kind=3", p1.Motion)
	}
	foundRecoilMove := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, m := range su.Moves {
					if m.Owner == uint32(p1.ID) && m.Kind == 3 && m.X == 252 && m.Y == 612 && m.Speed == 960 {
						foundRecoilMove = true
					}
				}
			}
		}
	}
	if !foundRecoilMove {
		t.Fatalf("expected MoveEvent(Kind=3, Dest=(252,612), Speed=960) on R cast")
	}

	_ = gundamAdvanceTo(ar, fc, now+60)
	if got := pycompat.FormatString(p2.HP); got != "5562.012" {
		t.Fatalf("after R bullet hit p2.HP = %s, want 5562.012", got)
	}
	_ = gundamAdvanceTo(ar, fc, now+400)
	if p1.PositionAt(fc.Now().UnixMilli()).X != 252 || p1.PositionAt(fc.Now().UnixMilli()).Y != 612 {
		t.Fatalf("expected Gundam recoiled to (252,612), got %+v", p1.PositionAt(fc.Now().UnixMilli()))
	}
	if got := pycompat.FormatString(p2.HP); got != "5406.365" {
		t.Fatalf("after R bullet + extra missile proc p2.HP = %s, want 5406.365", got)
	}
	if !p2.HasBuff(302912, fc.Now().UnixMilli()) {
		t.Fatalf("expected slow buff 302912 on target hit by R")
	}
	if spd := pycompat.Round(p2.Speed(ar, fc.Now().UnixMilli())); spd != 78 {
		t.Fatalf("expected slowed enemy speed = 78, got %d", spd)
	}
}

func TestGundamBorrowedEModeSuppressesPassive(t *testing.T) {
	ar, fc, p1, p2 := setupGundamArena(t, nil)
	now := fc.Now().UnixMilli()

	bb, ok := p1.Behavior.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("GundamBehavior must implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: 540, DY: 612,
	}), now)
	_ = gundamAdvanceTo(ar, fc, now+3000)

	// In borrowed mode, 4 missiles deal raw damage without applying 302601/302602/302612 marks or 25% extra missiles.
	for _, tmpl := range []int{302601, 302602, 302612} {
		if p2.HasBuff(tmpl, fc.Now().UnixMilli()) {
			t.Fatalf("expected buff %d suppressed in borrowed mode", tmpl)
		}
	}
	if p2.HP.Cmp(p2.MaxHP) >= 0 {
		t.Fatalf("expected borrowed E missiles to deal damage, got HP=%s >= MaxHP=%s", pycompat.FormatString(p2.HP), pycompat.FormatString(p2.MaxHP))
	}
}
