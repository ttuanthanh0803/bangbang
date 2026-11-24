package tanks_test

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupMinionArena(t *testing.T) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "minion-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	s1, err := cat.TankStats(10000060, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000060): %v", err)
	}
	s2, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Minion", TankID: 10000060, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: s1, Behavior: tanks.NewBehavior(10000060, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Target", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: s2, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func advanceArenaTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var all []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		cur := fc.Now().UnixMilli()
		next := cur + 50
		if next > targetMS {
			next = targetMS
		}
		fc.Advance(time.Duration(next-cur) * time.Millisecond)
		all = append(all, ar.Step(next)...)
	}
	return all
}

func TestMinionSpawnCooldownPacketAndStealthReject(t *testing.T) {
	ar, fc, p1, _ := setupMinionArena(t)
	now := fc.Now().UnixMilli()

	if p1.MP != 100 {
		t.Fatalf("spawn MP = %d, want 100", p1.MP)
	}
	cd1 := p1.CooldownPacket(ar, 1, now)
	if cd1.MsgID != protocol.MsgSBattleCooldown || len(cd1.Payload) < 25 {
		t.Fatalf("unexpected CooldownPacket(1): msgID=%d len=%d", cd1.MsgID, len(cd1.Payload))
	}
	skillID := binary.LittleEndian.Uint32(cd1.Payload[0:4])
	slot := cd1.Payload[4]
	count := int8(cd1.Payload[5])
	if skillID != 335201 || slot != 1 || count != 2 {
		t.Fatalf("CooldownPacket(1) = (skill=%d slot=%d count=%d), want (335201, 1, 2)", skillID, slot, count)
	}

	// Apply stealth (358902) and send an out-of-range slot 1 cast via C503; stealth must be preserved.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID}, now)
	if !p1.HasBuff(358902, now) {
		t.Fatal("expected stealth buff 358902")
	}
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 2000, DY: 2000,
	}), now+20)
	if !p1.HasBuff(358902, now+20) {
		t.Fatal("rejected C503 cast stripped stealth buff 358902")
	}
	if p1.MP != 100 {
		t.Fatalf("rejected C503 cast mutated MP to %d", p1.MP)
	}
}

func TestMinionDeviceAreaDamageBuffsAndBasicBonus(t *testing.T) {
	ar, fc, p1, p2 := setupMinionArena(t)
	now := fc.Now().UnixMilli()

	// Baseline basic attack without 335311.
	baseHP := pycompat.MustDecimal(p2.HP.String())
	ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 600, DY: 612,
	}), now+20)
	advanceArenaTo(ar, fc, now+600)
	var loss1 apd.Decimal
	_ = ar.DecCtx.Sub(&loss1, baseHP, p2.HP)
	if loss1.Sign() <= 0 {
		t.Fatalf("expected basic attack to deal damage, HP=%s", p2.HP)
	}

	// Reset p2 HP and wait for basic CD.
	p2.HP = p2.MaxHP
	advanceArenaTo(ar, fc, fc.Now().UnixMilli()+1000)
	now = fc.Now().UnixMilli()

	// Cast Skill 2 (BEE DO BEE DO!) at (840, 612): distance to p2(600, 612) is exactly 240.
	// Python _device_area: d <= 240 -> 335311, 335312; 240 <= d <= 264 -> 335313, 335314.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 840, DY: 612,
	}), now)
	advanceArenaTo(ar, fc, now+1050)

	tNow := fc.Now().UnixMilli()
	for _, b := range []int{335311, 335312, 335313, 335314} {
		if !p2.HasBuff(b, tNow) {
			t.Fatalf("expected target at d=240 to have buff %d", b)
		}
	}
	// Reset p2 HP after device detonation, then fire basic attack with 335311 active -> must be 1.25x loss1.
	p2.HP = p2.MaxHP
	hpBefore := pycompat.MustDecimal(p2.HP.String())
	ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 600, DY: 612,
	}), tNow)
	advanceArenaTo(ar, fc, tNow+600)
	var loss2 apd.Decimal
	_ = ar.DecCtx.Sub(&loss2, hpBefore, p2.HP)
	var wantLoss2 apd.Decimal
	_ = ar.DecCtx.Mul(&wantLoss2, &loss1, pycompat.MustDecimal("1.25"))
	var delta apd.Decimal
	_ = ar.DecCtx.Sub(&delta, &loss2, &wantLoss2)
	delta.Abs(&delta)
	if delta.Cmp(pycompat.MustDecimal("0.01")) > 0 {
		t.Fatalf("basic attack with 335311 dealt %s, want ~%s (1.25 * %s)", loss2.String(), wantLoss2.String(), loss1.String())
	}
	_ = p1
}

func TestMinionTurretSummonMarksDeathAndComponentPickup(t *testing.T) {
	ar, fc, p1, p2 := setupMinionArena(t)
	now := fc.Now().UnixMilli()

	// Cast Skill 1 (Gelu Paor!) at (520, 612) via C503.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)

	if p1.MP != 70 {
		t.Fatalf("MP after E = %d, want 70", p1.MP)
	}
	cd1 := p1.CooldownPacket(ar, 1, now)
	if count := int8(cd1.Payload[5]); count != 1 {
		t.Fatalf("E charge count = %d, want 1", count)
	}

	var turret *arena.TankActor
	for _, act := range ar.ActorsInOrder() {
		if act.IsNPC && act.OwnerID == p1.ID {
			turret = act
			break
		}
	}
	if turret == nil {
		t.Fatal("expected MinionTurret summon to be spawned")
	}

	// Advance 2600ms: turret should fire at 1000ms and 2000ms, hitting p2 and applying 335212 stacks.
	advanceArenaTo(ar, fc, now+2600)
	if p2.HP.Cmp(p2.MaxHP) >= 0 {
		t.Fatalf("expected turret to deal damage to p2, HP=%s/%s", p2.HP, p2.MaxHP)
	}
	if !p2.HasBuff(335212, fc.Now().UnixMilli()) {
		t.Fatalf("expected p2 to have turret mark buff 335212")
	}

	// Kill turret and check component drop + pickup when Minion is within 72px.
	p1.Position = geometry.IntPoint{X: 520, Y: 612}
	turret.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, fc.Now().UnixMilli())
	ar.Step(fc.Now().UnixMilli())
	if turret.Alive {
		t.Fatal("expected turret to be dead")
	}
	// Advance 250ms for minion_pickup tick (scheduled at +100ms).
	advanceArenaTo(ar, fc, fc.Now().UnixMilli()+250)
	if !p1.HasBuff(335103, fc.Now().UnixMilli()) {
		t.Fatalf("expected Minion to pick up component and gain shield buff 335103")
	}
	if len(p1.Shields) == 0 {
		t.Fatal("expected Minion to have active 335103 shield after component pickup")
	}
	initialShield := pycompat.MustDecimal(p1.Shields[0].Remaining.String())
	advanceArenaTo(ar, fc, fc.Now().UnixMilli()+1100)
	if p1.Shields[0].Remaining.Cmp(initialShield) >= 0 {
		t.Fatalf("expected 335103 shield to decay after 1s: before=%s after=%s", initialShield, p1.Shields[0].Remaining)
	}
}

func TestMinionSpaceLaserInterruptAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupMinionArena(t)
	now := fc.Now().UnixMilli()

	// Cast Space (slot 10) at (800, 612).
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 800, DY: 612,
	}), now)

	if !p1.Blocked(ar, "attack", now) {
		t.Fatal("expected Minion to be blocked during Space windup")
	}
	if spd := p1.Speed(ar, now); spd != 0 {
		t.Fatalf("expected Speed==0 during windup, got %v", spd)
	}

	// Apply stun (335402) at now+100ms; Update must interrupt Space and emit S1583.
	advanceArenaTo(ar, fc, now+100)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 335402, SourceID: p2.ID}, fc.Now().UnixMilli())
	pkts := advanceArenaTo(ar, fc, now+200)
	foundInterrupt := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			foundInterrupt = true
			break
		}
	}
	if !foundInterrupt {
		t.Fatal("expected S1583 interrupt packet when stunned during Space windup")
	}
	if p1.CooldownEnd(10) <= fc.Now().UnixMilli() {
		t.Fatalf("expected Space interrupt cooldown (> %d), got %d", fc.Now().UnixMilli(), p1.CooldownEnd(10))
	}

	// Wait for stun and interrupt cooldown to expire, then cast Space again and ShiftAll by 5000ms.
	advanceArenaTo(ar, fc, now+5000)
	castAt := fc.Now().UnixMilli()
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 800, DY: 612,
	}), castAt)

	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	// Before castAt + 5600, laser must NOT have fired yet.
	advanceArenaTo(ar, fc, castAt+5400)
	if p2.HP.Cmp(p2.MaxHP) != 0 {
		t.Fatalf("laser fired early after ShiftAll: p2.HP=%s", p2.HP)
	}
	// After castAt + 5600, laser fires and freezes p2.
	advanceArenaTo(ar, fc, castAt+5700)
	if p2.HP.Cmp(p2.MaxHP) >= 0 {
		t.Fatalf("expected laser to hit p2 after ShiftAll, HP=%s", p2.HP)
	}
	if !p2.HasBuff(335402, fc.Now().UnixMilli()) {
		t.Fatalf("expected laser to apply freeze buff 335402")
	}
}
