package tanks_test

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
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

func TestMinionDeviceAreaDamageBuffsShiftAllAndBasicBonus(t *testing.T) {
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

	// Measure baseline incoming damage on Minion without 335315.
	p1BaseHP := pycompat.MustDecimal(p1.HP.String())
	p2.Damage(ar, p1, pycompat.DecimalFromInt(100), arena.DamageOptions{School: combatmath.SchoolPhysical}, fc.Now().UnixMilli())
	var p1Loss1 apd.Decimal
	_ = ar.DecCtx.Sub(&p1Loss1, p1BaseHP, p1.HP)
	p1.HP = p1.MaxHP

	// Reset p2 HP and wait for basic CD.
	p2.HP = p2.MaxHP
	advanceArenaTo(ar, fc, fc.Now().UnixMilli()+1000)
	now = fc.Now().UnixMilli()
	_ = ar.FlushPackets()

	// Cast Skill 2 (BEE DO BEE DO!) at (840, 612): distance to p2(600, 612) is exactly 240,
	// and distance to p1(444, 612) is 396 (move p1 to 620, 612 -> within 264 to receive 335315).
	p1.Position = geometry.IntPoint{X: 620, Y: 612}
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 840, DY: 612,
	}), now)
	pktsStart := advanceArenaTo(ar, fc, now+1050)

	// Verify 20007 S1556 is 48 bytes with hp=1, maxHP=1, buffCount=1, buff=335321, stacks=1, caster=3000.
	var devID uint32
	for _, pkt := range pktsStart {
		if pkt.MsgID == protocol.MsgSBattleSpawnObj && len(pkt.Payload) >= 48 {
			so, err := arena.DecodeSpawnObject(pkt.Payload)
			if err == nil && so.TemplateID == 20007 {
				devID = so.ObjectID
				if so.HP != 1 || so.MaxHP != 1 {
					t.Fatalf("20007 S1556 HP=%d MaxHP=%d, want 1/1", so.HP, so.MaxHP)
				}
				buffCount := binary.LittleEndian.Uint16(pkt.Payload[33:35])
				buffTpl := binary.LittleEndian.Uint32(pkt.Payload[35:39])
				stacks := pkt.Payload[43]
				caster := binary.LittleEndian.Uint32(pkt.Payload[44:48])
				if buffCount != 1 || buffTpl != 335321 || stacks != 1 || caster != 3000 {
					t.Fatalf("20007 S1556 buff=(count=%d tpl=%d stacks=%d caster=%d), want (1, 335321, 1, 3000)", buffCount, buffTpl, stacks, caster)
				}
			}
		}
	}
	if devID == 0 {
		t.Fatal("expected 48-byte S1556 spawn packet for 20007 device")
	}

	tNow := fc.Now().UnixMilli()
	for _, b := range []int{335311, 335312, 335313, 335314} {
		if !p2.HasBuff(b, tNow) {
			t.Fatalf("expected target at d=240 to have buff %d", b)
		}
	}
	if !p1.HasBuff(335315, tNow) {
		t.Fatalf("expected Minion within 264px to have buff 335315")
	}

	// Verify 335315 reduces incoming damage by 25% on Minion.
	p1Before315 := pycompat.MustDecimal(p1.HP.String())
	p2.Damage(ar, p1, pycompat.DecimalFromInt(100), arena.DamageOptions{School: combatmath.SchoolPhysical}, tNow)
	var p1Loss2 apd.Decimal
	_ = ar.DecCtx.Sub(&p1Loss2, p1Before315, p1.HP)
	var wantP1Loss2 apd.Decimal
	_ = ar.DecCtx.Mul(&wantP1Loss2, &p1Loss1, pycompat.MustDecimal("0.75"))
	var dP1 apd.Decimal
	_ = ar.DecCtx.Sub(&dP1, &p1Loss2, &wantP1Loss2)
	dP1.Abs(&dP1)
	if dP1.Cmp(pycompat.MustDecimal("0.01")) > 0 {
		t.Fatalf("damage on Minion with 335315 = %s, want ~%s (0.75 * %s)", p1Loss2.String(), wantP1Loss2.String(), p1Loss1.String())
	}

	// Reset p2 HP after device detonation, then fire basic attack with 335311 active -> must be 1.25x loss1.
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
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

	// ShiftAll by 5000ms while device (started at now+1000, ends at now+4000) is still active:
	// device must NOT expire early; it must expire at now+9000 and emit Removed(devID) + drop component.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	pktsMid := advanceArenaTo(ar, fc, now+8500)
	for _, pkt := range pktsMid {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				for _, id := range su.Removed {
					if id == devID {
						t.Fatalf("device %d expired early after ShiftAll", devID)
					}
				}
			}
		}
	}
	pktsEnd := advanceArenaTo(ar, fc, now+9100)
	var sawDevRemoved, sawCompDrop bool
	for _, pkt := range pktsEnd {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				for _, id := range su.Removed {
					if id == devID {
						sawDevRemoved = true
					}
				}
			}
		}
		if pkt.MsgID == protocol.MsgSBattleSpawnObj && len(pkt.Payload) >= 35 {
			if so, err := arena.DecodeSpawnObject(pkt.Payload); err == nil && so.TemplateID == 335101 {
				sawCompDrop = true
			}
		}
	}
	if !sawDevRemoved || !sawCompDrop {
		t.Fatalf("expected device Removed (%v) and component 335101 drop (%v) after ShiftAll expiry", sawDevRemoved, sawCompDrop)
	}
}

func TestMinionTurretSummonMarksDeathAndComponentPickup(t *testing.T) {
	ar, fc, p1, p2 := setupMinionArena(t)
	now := fc.Now().UnixMilli()
	_ = ar.FlushPackets()

	// Cast Skill 1 (Gelu Paor!) at (520, 612) via C503.
	castPkts := ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)

	if p1.MP != 70 {
		t.Fatalf("MP after E = %d, want 70", p1.MP)
	}
	cd1 := p1.CooldownPacket(ar, 1, now)
	if count := int8(cd1.Payload[5]); count != 1 {
		t.Fatalf("E charge count = %d, want 1", count)
	}

	// Verify C503 Slot 1 emitted exactly ONE S1572 cooldown packet and S1556 20006 before buff 335221.
	var s1572Count, spawnIdx, buffIdx int
	spawnIdx, buffIdx = -1, -1
	for i, pkt := range castPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown && len(pkt.Payload) >= 26 && pkt.Payload[4] == 1 {
			s1572Count++
		}
		if pkt.MsgID == protocol.MsgSBattleSpawnObj && len(pkt.Payload) >= 35 {
			if so, err := arena.DecodeSpawnObject(pkt.Payload); err == nil && so.TemplateID == 20006 {
				spawnIdx = i
				wantHP, _ := ar.DecCtx.CeilInt64(decMulTest(ar, p1.MaxHP, "0.6"))
				if int64(so.HP) != wantHP || int64(so.MaxHP) != wantHP {
					t.Fatalf("20006 S1556 HP=%d MaxHP=%d, want %d", so.HP, so.MaxHP, wantHP)
				}
			}
		}
		if pkt.MsgID == protocol.MsgSBattleBuffAdd && len(pkt.Payload) >= 17 {
			if tpl := binary.LittleEndian.Uint32(pkt.Payload[4:8]); tpl == 335221 {
				buffIdx = i
			}
		}
	}
	if s1572Count != 1 {
		t.Fatalf("expected 1 S1572 cooldown packet for slot 1 cast, got %d", s1572Count)
	}
	if spawnIdx < 0 || buffIdx < 0 || spawnIdx > buffIdx {
		t.Fatalf("expected S1556 (20006) before S1558 (335221), got spawnIdx=%d buffIdx=%d", spawnIdx, buffIdx)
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
	if turret.NPCTemplateID != 20006 || turret.LastInterval != 1000 || turret.LastSpeed != 0 {
		t.Fatalf("turret metadata = (tmpl=%d, intv=%d, spd=%d), want (20006, 1000, 0)", turret.NPCTemplateID, turret.LastInterval, turret.LastSpeed)
	}
	if turret.HasBuff(50353, now) {
		t.Fatal("turret must reject speed-lock buff 50353")
	}

	// Advance 2600ms: turret should fire at 1000ms and 2000ms, hitting p2 and applying 335212 stacks.
	advanceArenaTo(ar, fc, now+2600)
	if p2.HP.Cmp(p2.MaxHP) >= 0 {
		t.Fatalf("expected turret to deal damage to p2, HP=%s/%s", p2.HP, p2.MaxHP)
	}
	if !p2.HasBuff(335212, fc.Now().UnixMilli()) {
		t.Fatalf("expected p2 to have turret mark buff 335212")
	}

	// Kill turret and check component drop + pickup when Minion is within 72px (with ShiftAll in between).
	turret.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, fc.Now().UnixMilli())
	ar.Step(fc.Now().UnixMilli())
	if turret.Alive {
		t.Fatal("expected turret to be dead")
	}
	ar.ShiftAll(3000)
	fc.Advance(3000 * time.Millisecond)
	p1.Position = geometry.IntPoint{X: 520, Y: 612}
	// Advance 250ms for shifted minion_pickup tick.
	advanceArenaTo(ar, fc, fc.Now().UnixMilli()+250)
	if !p1.HasBuff(335103, fc.Now().UnixMilli()) {
		t.Fatalf("expected Minion to pick up component after ShiftAll and gain shield buff 335103")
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

func TestMinionTurretWolfTauntImmobilityAndOwnerRespawn(t *testing.T) {
	ar, fc, p1, p2 := setupMinionArena(t)
	cat := loadCatalogForTanks(t)
	sWolf, err := cat.TankStats(10000040, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000040): %v", err)
	}
	now := fc.Now().UnixMilli()
	wolf := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Wolf", TankID: 10000040, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 640, Y: 612},
		Stats: sWolf, Behavior: tanks.NewBehavior(10000040, cat),
	})
	ar.AddActor(wolf, now)
	// Move p2 out of range so turret targets Wolf cleanly.
	p2.Position = geometry.IntPoint{X: 1600, Y: 612}

	// Spawn turret at (520, 612).
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	var turret *arena.TankActor
	for _, act := range ar.ActorsInOrder() {
		if act.IsNPC && act.OwnerID == p1.ID {
			turret = act
			break
		}
	}
	if turret == nil {
		t.Fatal("expected MinionTurret")
	}

	// Verify PositionOverride pins turret even if Position is mutated.
	turret.Position = geometry.IntPoint{X: 100, Y: 100}
	if pos := turret.PositionAt(now); pos.X != 520 || pos.Y != 612 {
		t.Fatalf("expected turret PositionOverride=(520,612), got %v", pos)
	}

	// Keep Wolf out of turret range during +2000ms stepTick, then move Wolf into range at +2500ms and taunt turret.
	// stepTick won't run again until +3000ms, so any 335211 shot before +2900ms must come from Wolf's TauntAttack.
	wolf.Position = geometry.IntPoint{X: 1600, Y: 612}
	advanceArenaTo(ar, fc, now+2450)
	wolf.Position = geometry.IntPoint{X: 640, Y: 612}
	p1.Position = geometry.IntPoint{X: 200, Y: 200} // Keep Minion outside Wolf taunt radius.
	wolfBefore := pycompat.MustDecimal(wolf.HP.String())
	tauntPkts := ar.HandleInput(wolf.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+2500)
	tauntPkts = append(tauntPkts, advanceArenaTo(ar, fc, now+2800)...)
	var sawTauntFire bool
	for _, pkt := range tauntPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				for _, f := range su.Fires {
					if f.Owner == uint32(turret.ID) && f.SkillTemplate == 335211 {
						sawTauntFire = true
					}
				}
			}
		}
	}
	if !sawTauntFire {
		t.Fatalf("expected Wolf taunt to trigger MinionTurret TauntAttack (335211) before +3000ms")
	}
	if wolf.HP.Cmp(wolfBefore) >= 0 {
		t.Fatalf("expected taunted MinionTurret shot to damage Wolf (was %s, got %s)", wolfBefore.String(), wolf.HP.String())
	}

	// Kill Minion (p1) and respawn p1 (Generation increments) while old turret is still alive.
	prevGen := p1.Generation
	p1.CommitHP(ar, pycompat.DecimalFromInt(0), wolf, false, fc.Now().UnixMilli())
	ar.Step(fc.Now().UnixMilli())
	if p1.Alive {
		t.Fatal("expected Minion to be dead")
	}
	advanceArenaTo(ar, fc, fc.Now().UnixMilli()+2100)
	if !p1.Alive || p1.Generation != prevGen+1 {
		t.Fatalf("expected Minion respawned with generation=%d, got alive=%v gen=%d", prevGen+1, p1.Alive, p1.Generation)
	}

	// Old turret must still deal stacked damage & apply 335212 to p2 after owner respawn.
	if !turret.Alive {
		t.Fatalf("expected turret to still be alive after owner respawn, HP=%s", turret.HP)
	}
	p2.Position = geometry.IntPoint{X: 600, Y: 612}
	wolf.Position = geometry.IntPoint{X: 1600, Y: 612}
	p2.HP = p2.MaxHP
	p2PreHit := pycompat.MustDecimal(p2.HP.String())
	advanceArenaTo(ar, fc, fc.Now().UnixMilli()+2200)
	if p2.HP.Cmp(p2PreHit) >= 0 {
		t.Fatalf("expected surviving turret to still hit p2 after owner respawn (turretAlive=%v HP=%s)", turret.Alive, turret.HP)
	}
	if !p2.HasBuff(335212, fc.Now().UnixMilli()) {
		t.Fatalf("expected surviving turret to still apply 335212 to p2 after owner respawn")
	}

	// Kill old turret while p1(gen=2) stands right on it: component MUST drop (S1556 335101),
	// AND p1(gen=2) MUST NOT be able to pick up old-gen(1) component!
	p1.Position = geometry.IntPoint{X: 520, Y: 612}
	ar.FlushPackets()
	turret.CommitHP(ar, pycompat.DecimalFromInt(0), wolf, false, fc.Now().UnixMilli())
	pktsDeath := ar.Step(fc.Now().UnixMilli())
	var dropped bool
	for _, pkt := range pktsDeath {
		if pkt.MsgID == protocol.MsgSBattleSpawnObj && len(pkt.Payload) >= 35 {
			if so, err := arena.DecodeSpawnObject(pkt.Payload); err == nil && so.TemplateID == 335101 {
				dropped = true
			}
		}
	}
	if !dropped {
		t.Fatal("expected old turret death after owner respawn to still drop component 335101")
	}
	advanceArenaTo(ar, fc, fc.Now().UnixMilli()+300)
	if p1.HasBuff(335103, fc.Now().UnixMilli()) {
		t.Fatal("respawned Minion (gen=2) must NOT pick up old-generation (gen=1) component")
	}
}

func TestMinionBorrowedModeIsolation(t *testing.T) {
	ar, fc, p1, _ := setupMinionArena(t)
	now := fc.Now().UnixMilli()

	cat := loadCatalogForTanks(t)
	beh := tanks.NewBehavior(10000060, cat)
	bb, ok := beh.(arena.BorrowableBehavior)
	if !ok {
		t.Fatal("MinionBehavior must implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)

	// Execute Cast(slot=1) directly in borrowed mode (OnSpawn was NOT called).
	p1.MP = 100
	ar.FlushPackets()
	acted := beh.Cast(ar, p1, arena.CastRequest{
		Slot:  1,
		Start: p1.Position,
		Dest:  geometry.IntPoint{X: 520, Y: 612},
	}, now)
	if !acted {
		t.Fatal("expected borrowed Minion E cast to succeed")
	}
	for _, pkt := range ar.FlushPackets() {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			t.Fatalf("borrowed Minion E must not emit its own S1572 cooldown packet")
		}
	}

	// Find turret and kill it: dropComponent must be suppressed in borrowed mode.
	var turret *arena.TankActor
	for _, act := range ar.ActorsInOrder() {
		if act.IsNPC && act.OwnerID == p1.ID {
			turret = act
			break
		}
	}
	if turret == nil {
		t.Fatal("expected turret spawned in borrowed mode")
	}
	turret.CommitHP(ar, pycompat.DecimalFromInt(0), p1, false, now+100)
	pkts := ar.Step(now + 100)
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleSpawnObj {
			if so, err := arena.DecodeSpawnObject(pkt.Payload); err == nil && so.TemplateID == 335101 {
				t.Fatal("borrowed Minion E must suppress dropComponent (335101)")
			}
		}
	}

	// ShiftDeadlines on borrowed MinionBehavior must shift eNextCharge (without OnSpawn registration).
	shifter, ok := beh.(arena.DeadlineShifter)
	if !ok {
		t.Fatal("MinionBehavior must implement arena.DeadlineShifter")
	}
	cdBefore := beh.CooldownPacket(ar, p1, 1, now+100)
	nextBefore := binary.LittleEndian.Uint64(cdBefore.Payload[14:22])
	shifter.ShiftDeadlines(4000)
	cdAfter := beh.CooldownPacket(ar, p1, 1, now+4100)
	nextAfter := binary.LittleEndian.Uint64(cdAfter.Payload[14:22])
	if nextAfter != nextBefore+4000 {
		t.Fatalf("borrowed ShiftDeadlines(4000) NextCharge = %d, want %d", nextAfter, nextBefore+4000)
	}
}

func decMulTest(ar *arena.Arena, a *apd.Decimal, s string) *apd.Decimal {
	out := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Mul(out, a, pycompat.MustDecimal(s))
	return out
}
