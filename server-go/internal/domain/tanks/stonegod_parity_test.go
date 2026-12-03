package tanks_test

import (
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

func setupStoneGodArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "stonegod-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1109, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sStone, err := cat.TankStats(10000109, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000109): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "StoneGod", TankID: 10000109, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sStone, Loadout: loadout, Behavior: tanks.NewBehavior(10000109, cat),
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

func stoneGodStepRange(ar *arena.Arena, fc *clock.FakeClock, fromMS, toMS int64) []arena.Packet {
	var pkts []arena.Packet
	for cur := fromMS + 10; cur <= toMS; cur += 10 {
		fc.Set(time.UnixMilli(cur))
		pkts = append(pkts, ar.Step(cur)...)
	}
	return pkts
}

func stoneGodCollectCDs(pkts []arena.Packet, owner uint32, slot uint8) []arena.CooldownEvent {
	var out []arena.CooldownEvent
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleCooldown {
			continue
		}
		if cd, err := arena.DecodeCooldown(p.Payload); err == nil && cd.OwnerID == owner && cd.Slot == slot {
			out = append(out, cd)
		}
	}
	return out
}

func stoneGodCollectSceneMoves(pkts []arena.Packet, owner uint32) []arena.MoveEvent {
	var out []arena.MoveEvent
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		su, err := arena.DecodeSceneUpdate(p.Payload)
		if err != nil {
			continue
		}
		for _, m := range su.Moves {
			if m.Owner == owner {
				out = append(out, m)
			}
		}
	}
	return out
}

func stoneGodHasInterrupt(pkts []arena.Packet, owner, skill uint32) bool {
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleInterrupt {
			continue
		}
		if ev, err := arena.DecodeInterrupt(p.Payload); err == nil && ev.OwnerID == owner && ev.SkillID == skill {
			return true
		}
	}
	return false
}

func TestStoneGodParityCapabilitiesAndCrystalCDR(t *testing.T) {
	ar, fc, sg, _ := setupStoneGodArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := sg.Behavior.(*tanks.StoneGodBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}

	now := fc.Now().UnixMilli()
	// Cast slot 2 (Space): 30000ms * 0.8 = 24000ms crystal CDR, IsReady() during 300ms windup.
	pkts := ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during slot 2 windup")
	}
	if sg.CooldownEnd(2)-now != 24000 {
		t.Fatalf("expected 20%% crystal CDR on slot 2 (24000), got %d", sg.CooldownEnd(2)-now)
	}
	if cds := stoneGodCollectCDs(pkts, uint32(sg.ID), 2); len(cds) != 1 {
		t.Fatalf("expected exactly 1 S1572 cooldown packet for slot 2, got %d", len(cds))
	}
	if pkt := beh.CooldownPacket(ar, sg, 2, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 2")
	}
}

func TestStoneGodParityPassiveShieldAndMissingHPSkillDR(t *testing.T) {
	ar, fc, sg, enemy := setupStoneGodArena(t, nil)
	now := fc.Now().UnixMilli()
	if !sg.HasBuff(384101, now) || !sg.HasBuff(384103, now) {
		t.Fatalf("expected spawn passive buffs 384101 and 384103")
	}
	// At +3000ms, periodic shield 384111 (5% of maxHP) is applied.
	stoneGodStepRange(ar, fc, now, now+3000)
	t1 := now + 3000
	if !sg.HasBuff(384111, t1) || sg.ActiveShieldCeil(t1) <= 0 {
		t.Fatalf("expected 384111 shield at +3000ms, hasBuff=%v shield=%d", sg.HasBuff(384111, t1), sg.ActiveShieldCeil(t1))
	}
	// Strip shield and test 384101 missing-HP skill DR (non-basic reduced, basic unaffected).
	sg.RemoveBuffByTemplate(ar, 384111, t1)
	halfHP := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Quo(halfHP, sg.MaxHP, pycompat.DecimalFromInt(2))
	sg.HP = halfHP // 50% missing HP -> 30% skill damage reduction (0.6 * 0.5).
	fullHPBefore := sg.HP.String()
	_, _ = enemy.Damage(ar, sg, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School: combatmath.SchoolPhysical, IgnoreArmor: true, CriticalHandled: true, Critical: false, Basic: false,
	}, t1)
	var skillLoss apd.Decimal
	_ = ar.DecCtx.Sub(&skillLoss, halfHP, sg.HP)
	if skillLoss.Cmp(pycompat.MustDecimal("70")) != 0 {
		t.Fatalf("expected 30%% skill DR at 50%% HP (70 dmg from 100 physical ignore-armor), before=%s after=%s loss=%s", fullHPBefore, sg.HP.String(), skillLoss.String())
	}
	sg.HP = halfHP
	_, _ = enemy.Damage(ar, sg, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School: combatmath.SchoolPhysical, IgnoreArmor: true, CriticalHandled: true, Critical: false, Basic: true,
	}, t1)
	var basicLoss apd.Decimal
	_ = ar.DecCtx.Sub(&basicLoss, halfHP, sg.HP)
	if basicLoss.Cmp(pycompat.MustDecimal("100")) != 0 {
		t.Fatalf("expected 384101 NOT to reduce basic attack damage, loss=%s", basicLoss.String())
	}
}

func TestStoneGodParityBurrowEmergeSlowShiftAllAndAutoEmerge(t *testing.T) {
	ar, fc, sg, enemy := setupStoneGodArena(t, nil)
	now := fc.Now().UnixMilli()
	// Damage StoneGod so burrow 5% missing-HP heal is observable.
	sg.HP = pycompat.DecimalFromInt(500)
	// Cast slot 1 (E burrow) via HandleInput.
	pkts := ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now)
	if !sg.HasBuff(384201, now) || !sg.HasBuff(384205, now) || !sg.HasBuff(384111, now) {
		t.Fatalf("expected burrow buffs and refreshed passive shield")
	}
	if cds := stoneGodCollectCDs(pkts, uint32(sg.ID), 1); len(cds) != 1 || cds[0].SkillID != 384211 {
		t.Fatalf("expected 1 S1572 packet swapped to 384211, got %+v", cds)
	}
	// Blocked from basic attack while burrowed, and E2 is silenced until +1000ms.
	if !sg.Blocked(ar, "attack", now+100) {
		t.Fatalf("expected attack blocked while burrowed")
	}
	if atkPkts := ar.HandleInput(sg.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now+100); len(atkPkts) != 0 {
		t.Fatalf("expected basic attack ignored while burrowed")
	}
	ar.Step(now + 500)
	if e2Early := ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 500, DY: 612,
	}), now+500); len(e2Early) != 0 {
		t.Fatalf("expected E2 rejected before 1000ms silence expires")
	}

	// Advance to +1000ms: heal at +500/+1000, stealth 384208 + 384217 + 384218 at +1000ms.
	stoneGodStepRange(ar, fc, now, now+1000)
	t1000 := now + 1000
	if sg.HP.Cmp(pycompat.DecimalFromInt(500)) <= 0 {
		t.Fatalf("expected missing HP heal during burrow, got %s", sg.HP.String())
	}
	if !sg.IsUntargetable(ar, t1000) || !sg.IsAreaTargetable(ar, t1000) {
		t.Fatalf("expected burrowed StoneGod untargetable=true & areaTargetable=true at +1000ms")
	}

	// Cast E2 at +1200ms targeting enemy position (520, 612).
	tE2 := now + 1200
	stoneGodStepRange(ar, fc, t1000, tE2)
	e2Pkts := ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), tE2)
	if cds := stoneGodCollectCDs(e2Pkts, uint32(sg.ID), 1); len(cds) != 1 || cds[0].SkillID != 384201 {
		t.Fatalf("expected 1 S1572(384201) on E2 cast, got %+v", cds)
	}

	// Advance 500ms -> emerge at tE2+500 (1700ms): hits enemy, applies 384222 knockup, 8000ms CD.
	tEmerge := tE2 + 500
	enemyHPBefore := enemy.HP.String()
	stoneGodStepRange(ar, fc, tE2, tEmerge)
	if sg.CooldownEnd(1) != tEmerge+8000 {
		t.Fatalf("expected slot 1 8000ms CD on emerge (%d), got %d", tEmerge+8000, sg.CooldownEnd(1))
	}
	if enemy.HP.String() == enemyHPBefore || !enemy.HasBuff(384222, tEmerge) {
		t.Fatalf("expected emerge damage and 384222 knockup on enemy")
	}

	// ShiftAll(+5000ms) while stone_fall is polling -> slow 384223 must wait until 384222 finishes!
	tMid := tEmerge + 200
	stoneGodStepRange(ar, fc, tEmerge, tMid)
	ar.ShiftAll(5000)
	tShift := tMid + 5000
	fc.Set(time.UnixMilli(tShift))
	stoneGodStepRange(ar, fc, tShift, tShift+300) // now 500ms into 1000ms knockup
	if enemy.HasBuff(384223, tShift+300) {
		t.Fatalf("expected stone_fall slow 384223 NOT to apply prematurely after ShiftAll")
	}
	stoneGodStepRange(ar, fc, tShift+300, tShift+900) // past knockup end
	if !enemy.HasBuff(384223, tShift+900) {
		t.Fatalf("expected stone_fall slow 384223 applied after shifted knockup ends")
	}

	// Wait for slot 1 CD and test auto-emerge path (no E2 cast).
	tNextE := tEmerge + 8000 + 5000
	stoneGodStepRange(ar, fc, tShift+900, tNextE)
	ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), tNextE)
	stoneGodStepRange(ar, fc, tNextE, tNextE+3000)
	cdAt3s := sg.CooldownPacket(ar, 1, tNextE+3000)
	dec3s, _ := arena.DecodeCooldown(cdAt3s.Payload)
	if dec3s.SkillID != 384201 {
		t.Fatalf("expected slot 1 CD icon reverted to 384201 at +3000ms phaseEnd, got %d", dec3s.SkillID)
	}
	enemyHPBeforeAuto := enemy.HP.String()
	stoneGodStepRange(ar, fc, tNextE+3000, tNextE+4000)
	if enemy.HP.String() == enemyHPBeforeAuto {
		t.Fatalf("expected auto-emerge at +4000ms to damage nearby enemy")
	}
}

func TestStoneGodParityStormRingsR2InterruptAndCancel(t *testing.T) {
	ar, fc, sg, enemy := setupStoneGodArena(t, nil)
	now := fc.Now().UnixMilli()
	// Place enemy in outer storm ring (distance = 150px > 120, <= 192 -> 5x = 1.25*power).
	enemy.Position = geometry.IntPoint{X: 444 + 150, Y: 612}
	enemy.HP = pycompat.DecimalFromInt(5000)
	enemy.MaxHP = pycompat.DecimalFromInt(5000)

	ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if !sg.HasBuff(384401, now) || !sg.HasBuff(384402, now) {
		t.Fatalf("expected storm buffs 384401 and 384402 active")
	}
	stoneGodStepRange(ar, fc, now, now+500)
	// Verify outer ring dealt 1.25 * power (more than 0.25 * power) and gained 1 stack (384414).
	if !sg.HasBuff(384414, now+500) || enemy.HasBuff(384412, now+500) {
		t.Fatalf("expected outer ring stack 384414 and no inner-ring immunity buff 384412")
	}
	var outerLoss apd.Decimal
	_ = ar.DecCtx.Sub(&outerLoss, pycompat.DecimalFromInt(5000), enemy.HP)
	// Advance 4 more ticks -> 5 hits at +2500ms unlocks R2 (384421).
	stoneGodStepRange(ar, fc, now+500, now+2500)
	tUnlock := now + 2500
	if !sg.HasBuff(384418, tUnlock) || !sg.HasBuff(384431, tUnlock) || sg.HasBuff(384402, tUnlock) {
		t.Fatalf("expected 5-stack R2 unlock state at +2500ms")
	}
	decCD, _ := arena.DecodeCooldown(sg.CooldownPacket(ar, 10, tUnlock).Payload)
	if decCD.SkillID != 384421 || int64(decCD.EndMS) != tUnlock {
		t.Fatalf("expected slot 10 CooldownPacket swapped to 384421 end=%d, got %+v", tUnlock, decCD)
	}

	// Move enemy into inner ring (distance = 80px <= 120) -> applies 384412 & 0.25x dmg.
	enemy.Position = geometry.IntPoint{X: 444 + 80, Y: 612}
	hpBeforeInner := enemy.HP.String()
	stoneGodStepRange(ar, fc, tUnlock, now+3000)
	if !enemy.HasBuff(384412, now+3000) {
		t.Fatalf("expected inner-ring buff 384412 on enemy")
	}
	var innerLoss apd.Decimal
	_ = ar.DecCtx.Sub(&innerLoss, pycompat.MustDecimal(hpBeforeInner), enemy.HP)
	if outerLoss.Cmp(&innerLoss) <= 0 {
		t.Fatalf("expected outer ring loss (%s) > inner ring loss (%s)", outerLoss.String(), innerLoss.String())
	}

	// Cast R2 (slot 10) via HandleInput at +3100ms, verify 150ms windup and 5 boulders hitting enemy.
	tR2 := now + 3100
	stoneGodStepRange(ar, fc, now+3000, tR2)
	r2Pkts := ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 524, DY: 612,
	}), tR2)
	// Python _end_storm emits (1579, 1572) and cast appends (1572) for slot 10, so 2 S1572 packets arrive.
	if cds := stoneGodCollectCDs(r2Pkts, uint32(sg.ID), 10); len(cds) != 2 || cds[0].SkillID != 384401 || cds[1].SkillID != 384401 {
		t.Fatalf("expected 2 S1572(384401) on R2 cast, got %+v", cds)
	}
	if sg.CooldownEnd(10) != tR2+6000 {
		t.Fatalf("expected slot 10 6000ms CD on R2 cast, got %d", sg.CooldownEnd(10)-tR2)
	}
	hpBeforeBoulder := enemy.HP.String()
	// Windup 150ms + boulder flight ~250ms (speed 480/1.5 = 320px/s, dist 80px) -> hits by +400ms.
	stoneGodStepRange(ar, fc, tR2, tR2+400)
	if enemy.HP.String() == hpBeforeBoulder || !enemy.HasBuff(384422, tR2+400) || !enemy.HasBuff(384423, tR2+400) {
		t.Fatalf("expected R2 boulder hit + 384422/384423 on enemy")
	}

	// Test Space (slot 2) cancels active Storm.
	tNextR := tR2 + 6500
	stoneGodStepRange(ar, fc, tR2+400, tNextR)
	ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 524, DY: 612,
	}), tNextR)
	if !sg.HasBuff(384401, tNextR) {
		t.Fatalf("expected storm active before Space cancel")
	}
	ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 300, DY: 612,
	}), tNextR+100)
	if sg.HasBuff(384401, tNextR+100) || sg.HasBuff(384402, tNextR+100) {
		t.Fatalf("expected Space cast to cancel active Storm")
	}
	// Stun during Space 300ms windup interrupts with S1583(384301).
	_, applied := sg.ApplyBuff(ar, arena.BuffSpec{TemplateID: 384422, SourceID: enemy.ID}, tNextR+150)
	if !applied {
		t.Fatalf("expected stun applied during Space windup")
	}
	intPkts := ar.FlushPackets()
	if !stoneGodHasInterrupt(intPkts, uint32(sg.ID), 384301) {
		t.Fatalf("expected S1583 interrupt packet for 384301 on stun during windup")
	}
}

func TestStoneGodParitySpaceDashAttachPeriodicAndBurst(t *testing.T) {
	ar, fc, sg, enemy := setupStoneGodArena(t, nil)
	cat := ar.Catalog
	sAlly, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats ally: %v", err)
	}
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 540, Y: 612},
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(ally, now)

	// Give enemy Panda E non-periodic immunity (303111) to prove attach tick uses Periodic: true!
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	enemy.HP = pycompat.DecimalFromInt(500)
	enemy.MaxHP = pycompat.DecimalFromInt(500)
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 303111, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)

	// Cast Space (slot 2) toward enemy.
	ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now)
	// Advance 300ms windup -> dash starts (must emit exactly 1 MoveEvent with Kind=3, Direction=8).
	ar.FlushPackets()
	windupPkts := stoneGodStepRange(ar, fc, now, now+300)
	moves := stoneGodCollectSceneMoves(windupPkts, uint32(sg.ID))
	if len(moves) != 1 || moves[0].Kind != 3 || moves[0].Direction != 8 {
		t.Fatalf("expected exactly 1 MoveEvent(Kind=3, Direction=8) on Space dash start, got %+v", moves)
	}

	// Step dash -> collides with enemy, enters attach state.
	stoneGodStepRange(ar, fc, now+300, now+420)
	tAttach := now + 420
	if !sg.IsUntargetable(ar, tAttach) || !sg.CCImmune(ar, false, tAttach) || !sg.DamageImmune(ar, enemy, arena.DamageOptions{School: combatmath.SchoolTrue}, tAttach) {
		t.Fatalf("expected attached StoneGod to be untargetable, CC-immune, and damage-immune")
	}
	// Enemy harmful buff is rejected while attached.
	if _, ok := sg.ApplyBuff(ar, arena.BuffSpec{TemplateID: 384422, SourceID: enemy.ID}, tAttach); ok {
		t.Fatalf("expected enemy buff rejected while StoneGod is attached")
	}

	// First periodic attach tick (+500ms after collision) bypasses 303111 (Periodic: true) and damages enemy!
	enemyHPBeforeTick := enemy.HP.String()
	stoneGodStepRange(ar, fc, tAttach, tAttach+500)
	if enemy.HP.String() == enemyHPBeforeTick || !enemy.HasBuff(384337, tAttach+500) || !enemy.HasBuff(384338, tAttach+500) {
		t.Fatalf("expected periodic attach tick to bypass 303111 and apply 384337/384338 (before=%s after=%s)", enemyHPBeforeTick, enemy.HP.String())
	}

	// Kill attached enemy -> OnTargetDeath ends attach with burst (20% shield on ally & self).
	enemy.CommitHP(ar, pycompat.DecimalFromInt(0), sg, false, tAttach+550)
	if sg.IsUntargetable(ar, tAttach+550) || sg.DamageImmune(ar, enemy, arena.DamageOptions{School: combatmath.SchoolTrue}, tAttach+550) {
		t.Fatalf("expected attach state and damage immunity cleared on target death")
	}
	if !ally.HasBuff(384343, tAttach+550) || ally.ActiveShieldCeil(tAttach+550) <= 0 {
		t.Fatalf("expected burst shield 384343 on nearby ally after attached target died")
	}
}

func TestStoneGodParityAllyAttachDeathAndRespawn(t *testing.T) {
	ar, fc, sg, enemy := setupStoneGodArena(t, nil)
	cat := ar.Catalog
	sAlly, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats ally: %v", err)
	}
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	enemy.Position = geometry.IntPoint{X: 1200, Y: 612}
	now := fc.Now().UnixMilli()
	ar.AddActor(ally, now)

	// Attach to ally.
	ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now)
	stoneGodStepRange(ar, fc, now, now+900)
	if !ally.HasBuff(384334, now+900) || !ally.HasBuff(384335, now+900) || !ally.HasBuff(384336, now+900) {
		t.Fatalf("expected ally attach to grant 384334 shield, 384335 AS, and 384336 CC immunity")
	}

	// Kill StoneGod directly -> Interrupt(!Alive) cleans up attach, Respawn re-arms passives.
	sg.CommitHP(ar, pycompat.DecimalFromInt(0), enemy, false, now+950)
	if sg.DamageImmuneFlag {
		t.Fatalf("expected DamageImmuneFlag restored on StoneGod death while attached")
	}
	stoneGodStepRange(ar, fc, now+950, now+3000)
	if !sg.Alive || !sg.HasBuff(384101, now+3000) || !sg.HasBuff(384103, now+3000) {
		t.Fatalf("expected StoneGod respawned at +2000ms with passives 384101 and 384103")
	}
}
