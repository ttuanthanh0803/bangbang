package tanks_test

import (
	"encoding/binary"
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

func kiritoAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func encodeKiritoAim(sceneID uint32, x, y int16) []byte {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], sceneID)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(x))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(y))
	return buf
}

func setupKiritoArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "kirito-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1096, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sKirito, err := cat.TankStats(10000096, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000096): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Kirito", TankID: 10000096, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sKirito, Loadout: loadout, Behavior: tanks.NewBehavior(10000096, cat),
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

func TestKiritoBehaviorCapabilitiesAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupKiritoArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("KiritoBehavior must implement HandlesSlot0Cast() == true")
	}
	if _, ok := p1.Behavior.(arena.BorrowableBehavior); !ok {
		t.Fatalf("KiritoBehavior must implement arena.BorrowableBehavior")
	}
	if !p1.HasBuff(371101, now) || !p1.HasBuff(371102, now) {
		t.Fatalf("expected spawn passive buffs 371101 and 371102")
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
		t.Fatalf("KiritoBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 10 (R) -> 20% crystal CDR (8000ms -> 6400ms), IsReady() == true, SpeedOverride == 0 during 50ms windup.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Kirito IsReady() == true during slot 10 windup")
	}
	if so, ok := p1.Behavior.(interface {
		SpeedOverride(*arena.Arena, *arena.TankActor, int64) (float64, bool)
	}); !ok {
		t.Fatalf("expected KiritoBehavior to implement SpeedOverride")
	} else if spd, active := so.SpeedOverride(ar, p1, now); !active || spd != 0 {
		t.Fatalf("expected SpeedOverride (0, true) during windup, got (%v, %v)", spd, active)
	}
	if cdEnd := p1.CooldownEnd(10); cdEnd != now+6400 {
		t.Fatalf("expected 20%% crystal CDR on slot 10 (%d), got %d", now+6400, cdEnd)
	}
	_ = kiritoAdvanceTo(ar, fc, now+800)
}

func TestKiritoPassiveLethalHitImmunityAndCommitHP(t *testing.T) {
	ar, fc, p1, p2 := setupKiritoArena(t, nil)
	now := fc.Now().UnixMilli()

	// Put E and R on cooldown first to verify rescue resets both to 0.
	p1.SetCooldown(1, 371201, now+5000)
	p1.SetCooldown(10, 371401, now+7000)

	hpBefore := p1.HP.Text('f')
	_, err := p2.Damage(ar, p1, pycompat.MustDecimal("999999"), arena.DamageOptions{
		School:  combatmath.SchoolTrue,
		SkillID: 999999,
	}, now)
	if err != nil {
		t.Fatalf("Damage: %v", err)
	}
	if !p1.Alive || p1.HP.Text('f') != hpBefore {
		t.Fatalf("expected passive to prevent lethal hit; alive=%v hp=%s want=%s", p1.Alive, p1.HP.Text('f'), hpBefore)
	}
	if !p1.HasBuff(371111, now) || !p1.HasBuff(371113, now) {
		t.Fatalf("expected 371111 and 371113 on lethal rescue")
	}
	if p1.CooldownEnd(1) != 0 || p1.CooldownEnd(10) != 0 {
		t.Fatalf("expected E and R cooldowns reset to 0, got E=%d R=%d", p1.CooldownEnd(1), p1.CooldownEnd(10))
	}
	if !p1.DamageImmune(ar, p2, arena.DamageOptions{School: combatmath.SchoolPhysical}, now+500) {
		t.Fatalf("expected damage immunity while 371111 is active")
	}

	// At +1500ms, 371111 expires and triggers 371114 (28500ms cooldown indicator).
	kiritoAdvanceTo(ar, fc, now+1500)
	if p1.HasBuff(371111, now+1500) {
		t.Fatalf("expected 371111 expired at +1500ms")
	}
	if !p1.HasBuff(371114, now+1500) {
		t.Fatalf("expected 371114 applied on 371111 expiry")
	}

	// Lethal hit while passive is on 30s cooldown kills Kirito.
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("999999"), arena.DamageOptions{
		School:  combatmath.SchoolTrue,
		SkillID: 999999,
	}, now+2000)
	if p1.Alive {
		t.Fatalf("expected second lethal hit during passive CD to kill Kirito")
	}

	// Respawn at +5000ms -> after 30s total from first trigger, OnBeforeCommitHP(0) rescues again.
	kiritoAdvanceTo(ar, fc, now+7500)
	if !p1.Alive {
		t.Fatalf("expected Kirito respawned")
	}
	kiritoAdvanceTo(ar, fc, now+30000)
	p1.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, now+30000)
	if !p1.Alive || !p1.HasBuff(371111, now+30000) {
		t.Fatalf("expected OnBeforeCommitHP(0) to trigger rescue after 30s passive CD")
	}
}

func TestKiritoPassiveEmpowerAndSwordQiBasicFan(t *testing.T) {
	ar, fc, p1, p2 := setupKiritoArena(t, nil)
	now := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 500, Y: 612}
	p2.HP = pycompat.DecimalFromInt(5000)
	p2.MaxHP = pycompat.DecimalFromInt(5000)

	// Cast E to hit p2 and trigger _empower (371121..371124).
	baseInterval := p1.FireIntervalMS(ar, now)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: 700, DY: 612,
	}), now)
	kiritoAdvanceTo(ar, fc, now+400)
	if !p1.HasBuff(371121, now+400) || !p1.HasBuff(371122, now+400) || !p1.HasBuff(371123, now+400) || !p1.HasBuff(371124, now+400) {
		t.Fatalf("expected empower buffs 371121..371124 after E hit")
	}
	if empInterval := p1.FireIntervalMS(ar, now+400); empInterval >= baseInterval {
		t.Fatalf("expected 371122 to reduce fire interval (%d < %d)", empInterval, baseInterval)
	}
	cp := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	cdEvt, err := arena.DecodeCooldown(cp.CooldownPacket(ar, p1, 0, now+400).Payload)
	if err != nil || cdEvt.SkillID != 371131 {
		t.Fatalf("expected slot 0 cooldown override to 371131 while empowered, got %+v err=%v", cdEvt, err)
	}

	// Hurt Kirito to verify 371131 sword qi 25% lifesteal.
	p1.HP = pycompat.DecimalFromInt(1000)
	// Place two enemies behind Kirito at -144/+144 or -72/+72 deg so 371131 hits, plus p2 in front.
	p2.Position = geometry.IntPoint{X: int(p1.Position.X) + 120, Y: int(p1.Position.Y)}
	cat := ar.Catalog
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "EnemySide", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: int(p1.Position.X) + 46, Y: int(p1.Position.Y) + 142},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(p3, now+400)

	fireAt := now + 420
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), fireAt)
	fireCount := 0
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil {
				fireCount += len(su.Fires)
			}
		}
	}
	if fireCount != 5 {
		t.Fatalf("expected 5 projectiles (371100 + 4x 371131) on empowered basic, got %d", fireCount)
	}
	if p1.HasBuff(371121, fireAt) || p1.HasBuff(371122, fireAt) {
		t.Fatalf("expected 371121 and 371122 consumed on empowered basic attack")
	}

	kiritoAdvanceTo(ar, fc, fireAt+700)
	if !p1.HasBuff(371132, fireAt+700) {
		t.Fatalf("expected 371132 armor penetration stack when 371131 hits enemy")
	}
	if p1.HP.Cmp(pycompat.DecimalFromInt(1000)) <= 0 {
		t.Fatalf("expected 25%% lifesteal heal on 371131 hit, hp=%s", p1.HP.Text('f'))
	}
}

func TestKiritoEDashCarryWallStunAndInterrupt(t *testing.T) {
	ar, fc, p1, p2 := setupKiritoArena(t, nil)
	now := fc.Now().UnixMilli()

	// Map 101 left inner boundary wall is at x=216 (+36=252); dash left into wall carrying p2.
	p1.Position = geometry.IntPoint{X: 420, Y: 612}
	p2.Position = geometry.IntPoint{X: 350, Y: 612}
	p2.HP = pycompat.DecimalFromInt(5000)
	p2.MaxHP = pycompat.DecimalFromInt(5000)
	p1.HP = pycompat.DecimalFromInt(1500)

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: 100, DY: 612,
	}), now)

	// Mid-dash: Kirito has 371201 and is blocked.
	kiritoAdvanceTo(ar, fc, now+60)
	if !p1.Blocked(ar, "attack", now+60) {
		t.Fatalf("expected Kirito blocked during E dash")
	}
	if !p2.HasBuff(371221, now+60) {
		t.Fatalf("expected carried enemy p2 to have 371221 buff")
	}

	// Finish dash + wall impact.
	kiritoAdvanceTo(ar, fc, now+500)
	if !p2.HasBuff(371232, now+500) {
		t.Fatalf("expected wall collision to apply 1.5s stun 371232 to carried target")
	}
	if p1.HP.Cmp(pycompat.DecimalFromInt(1500)) <= 0 {
		t.Fatalf("expected Kirito wall-impact heal, hp=%s", p1.HP.Text('f'))
	}
	if p2.HP.Cmp(pycompat.DecimalFromInt(4800)) >= 0 {
		t.Fatalf("expected initial + wall impact damage on p2, hp=%s", p2.HP.Text('f'))
	}

	// Verify stun interrupts active E dash cleanly.
	kiritoAdvanceTo(ar, fc, now+7000)
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p1.Motion = nil
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: 0, DX: 800, DY: 612,
	}), now+7000)
	kiritoAdvanceTo(ar, fc, now+7040)
	if !p1.HasBuff(371201, now+7040) {
		t.Fatalf("expected 371201 active before Interrupt (pos=%v cd1=%d)", p1.Position, p1.CooldownEnd(1))
	}
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 371232, SourceID: p2.ID, DurationMS: 1500, HasDuration: true, EffectType: 30, Harmful: true, IsCC: true}, now+7040)
	if p1.HasBuff(371201, now+7040) || p1.Motion != nil {
		t.Fatalf("expected E dash cleared on stun Interrupt (buff371201=%v motion=%v)", p1.HasBuff(371201, now+7040), p1.Motion)
	}
}

func TestKiritoSpaceFifteenCutsAimSteerAndFinalInStrip(t *testing.T) {
	ar, fc, p1, p2 := setupKiritoArena(t, nil)
	now := fc.Now().UnixMilli()

	// Two enemies inside 216px for 15-cut sharing; steer C514 so final strip (224x300) hits ONLY p2 (east), missing p3 (west).
	p1.Position = geometry.IntPoint{X: 600, Y: 612}
	p2.Position = geometry.IntPoint{X: 720, Y: 612} // 120px east
	p2.HP = pycompat.DecimalFromInt(5000)
	p2.MaxHP = pycompat.DecimalFromInt(5000)

	cat := ar.Catalog
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "EnemyWest", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 460, Y: 612}, // 140px west
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	p3.HP = pycompat.DecimalFromInt(5000)
	p3.MaxHP = pycompat.DecimalFromInt(5000)
	ar.AddActor(p3, now)

	// Cast Space initially aimed west toward p3.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 460, DY: 612,
	}), now)

	if !p1.IsUntargetable(ar, now) || !p1.DamageImmune(ar, p2, arena.DamageOptions{School: combatmath.SchoolPhysical}, now) || !p1.CCImmune(ar, false, now) {
		t.Fatalf("expected Kirito untargetable, damage immune, and CC immune during Space vanish")
	}
	if _, applied := p1.ApplyBuff(ar, arena.BuffSpec{SourceID: p2.ID, TemplateID: 371313}, now); applied {
		t.Fatalf("expected ApplyBuff from enemy to be rejected during Space vanish")
	}

	// Cut 0 runs at now. Advance to +100ms, verify 371314 blocks healing on p2, then steer C514 east toward p2!
	kiritoAdvanceTo(ar, fc, now+100)
	p2HPBeforeHeal := p2.HP.Text('f')
	_, _ = p2.RestoreHP(ar, pycompat.DecimalFromInt(500), p2, now+100)
	if p2.HP.Text('f') != p2HPBeforeHeal {
		t.Fatalf("expected 371314 (-100%% healing) to block RestoreHP, before=%s after=%s", p2HPBeforeHeal, p2.HP.Text('f'))
	}
	ar.HandleInput(p1.ID, protocol.MsgCBattleAim, encodeKiritoAim(ar.SceneID, 824, 612), now+200)

	// Advance past final hit at +1500ms.
	kiritoAdvanceTo(ar, fc, now+1520)
	if p1.IsUntargetable(ar, now+1520) {
		t.Fatalf("expected vanish ended at +1520ms")
	}
	if !p2.HasBuff(371305, now+1520) {
		t.Fatalf("expected final in-strip slash to hit and knockup east enemy p2 after C514 steer")
	}
	if p3.HasBuff(371305, now+1520) {
		t.Fatalf("expected steered final slash east NOT to hit west enemy p3")
	}
	if p2.HP.Cmp(p3.HP) >= 0 {
		t.Fatalf("expected p2 (hit by 15 cuts + final) lower HP than p3 (15 cuts only), p2=%s p3=%s", p2.HP.Text('f'), p3.HP.Text('f'))
	}
}

func TestKiritoUltimateWindupInterruptAndLanding(t *testing.T) {
	ar, fc, p1, p2 := setupKiritoArena(t, nil)
	now := fc.Now().UnixMilli()

	// 1. Silence during 50ms windup interrupts R with S1583 and prevents blink/damage.
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p2.Position = geometry.IntPoint{X: 700, Y: 612}
	p2HPBefore := p2.HP.Text('f')

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 700, DY: 612,
	}), now)
	kiritoAdvanceTo(ar, fc, now+20)
	pkts := func() []arena.Packet {
		p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 318216, SourceID: p2.ID, DurationMS: 500, HasDuration: true, EffectType: 35, Harmful: true, IsCC: true}, now+20)
		return kiritoAdvanceTo(ar, fc, now+600)
	}()
	sawInterrupt := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(p.Payload)
			if err == nil && ev.SkillID == 371401 {
				sawInterrupt = true
			}
		}
	}
	if !sawInterrupt {
		t.Fatalf("expected S1583 interrupt for 371401 when silenced during windup")
	}
	if p1.Position != (geometry.IntPoint{X: 444, Y: 612}) || p2.HP.Text('f') != p2HPBefore {
		t.Fatalf("expected interrupted R not to blink or damage; pos=%v p2hp=%s", p1.Position, p2.HP.Text('f'))
	}

	// 2. Un-interrupted R blinks at +50ms and lands at +550ms dealing 1.27*power and 1s root 371405 within 144px.
	t2 := now + 9000
	kiritoAdvanceTo(ar, fc, t2)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 644, DY: 612,
	}), t2)
	kiritoAdvanceTo(ar, fc, t2+60)
	if !p1.IsUntargetable(ar, t2+60) || !p1.HasBuff(371401, t2+60) {
		t.Fatalf("expected Kirito vanished with 371401 after 50ms blink")
	}
	if p1.Position.X != 644 {
		t.Fatalf("expected Kirito blinked to x=644, got %v", p1.Position)
	}
	kiritoAdvanceTo(ar, fc, t2+560)
	if p1.IsUntargetable(ar, t2+560) {
		t.Fatalf("expected R vanish ended at +550ms")
	}
	if !p2.HasBuff(371405, t2+560) || p2.HP.Text('f') == p2HPBefore {
		t.Fatalf("expected R landing within 144px to root (371405) and damage p2")
	}
}

func TestKiritoBorrowedEModeAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupKiritoArena(t, nil)
	now := fc.Now().UnixMilli()

	// 1. Validate Borrowed E mode suppresses _empower and passive lethal rescue.
	donor := tanks.NewKiritoBehavior()
	bb := donor.(arena.BorrowableBehavior)
	bb.SetBorrowedMode(true)
	cat := ar.Catalog
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	host := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "KakashiHost", TankID: 10000055, TankLevel: 5,
		Camp: 1, Position: geometry.IntPoint{X: 420, Y: 612},
		Stats: sEnemy, Behavior: donor,
	})
	ar.AddActor(host, now)
	if host.HasBuff(371101, now) || host.HasBuff(371102, now) {
		t.Fatalf("borrowed KiritoBehavior OnSpawn must not apply Kirito passive buffs")
	}
	p2.Position = geometry.IntPoint{X: 350, Y: 612}
	host.ExecuteCast(ar, arena.CastRequest{
		Slot: 1, Start: host.Position, Dest: geometry.IntPoint{X: 100, Y: 612},
	}, now)
	kiritoAdvanceTo(ar, fc, now+400)
	if host.HasBuff(371121, now+400) || host.HasBuff(371122, now+400) {
		t.Fatalf("borrowed Kirito E must NOT trigger _empower on host")
	}

	// 2. Active E dash + carry + passive deadline survive pause/resume ShiftAll and pass reflection check.
	kiritoAdvanceTo(ar, fc, now+1000)
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: 700, DY: 612,
	}), now+1000)
	kiritoAdvanceTo(ar, fc, now+1080)
	for _, act := range ar.ActorsInOrder() {
		if err := arena.ValidateNoUnregisteredTimeFields(act); err != nil {
			t.Fatalf("ValidateNoUnregisteredTimeFields failed during active E dash: %v", err)
		}
	}
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	kiritoAdvanceTo(ar, fc, now+6500)
	if p1.HasBuff(371201, now+6500) {
		t.Fatalf("expected E dash to complete cleanly after ShiftAll(5000)")
	}
}
