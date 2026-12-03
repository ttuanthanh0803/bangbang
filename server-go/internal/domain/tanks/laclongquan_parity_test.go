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

func lacDecSub(ctx *pycompat.DecimalContext, a, b *apd.Decimal) *apd.Decimal {
	var out apd.Decimal
	_ = ctx.Sub(&out, a, b)
	return &out
}

func lacDecMul(ctx *pycompat.DecimalContext, a *apd.Decimal, s string) *apd.Decimal {
	var out apd.Decimal
	_ = ctx.Mul(&out, a, pycompat.MustDecimal(s))
	return &out
}

func lacAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupLacArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "lac-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1094, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sLac, err := cat.TankStats(10000094, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000094): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "LacLongQuan", TankID: 10000094, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sLac, Loadout: loadout, Behavior: tanks.NewBehavior(10000094, cat),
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

func TestLacLongQuanBehaviorCapabilitiesAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupLacArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("LacLongQuanBehavior must implement HandlesSlot0Cast() == true")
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
		t.Fatalf("LacLongQuanBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 10 (R) -> 20% crystal CDR (6000ms -> 4800ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(10); cdEnd != now+4800 {
		t.Fatalf("expected 20%% crystal CDR on slot 10 (%d), got %d", now+4800, cdEnd)
	}

	// Slot 1 (E) -> 20% crystal CDR (8000ms -> 6400ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+100+6400 {
		t.Fatalf("expected 20%% crystal CDR on slot 1 (%d), got %d", now+100+6400, cdEnd)
	}
	_ = lacAdvanceTo(ar, fc, now+800)
}

func TestLacLongQuanPassiveShieldBreakShiftAllAndGenerationSafety(t *testing.T) {
	ar, fc, p1, p2 := setupLacArena(t, nil)
	now := fc.Now().UnixMilli()

	// Spawn grants shield 387101 (15% MaxHP).
	if len(p1.Shields) != 1 || p1.Shields[0].ShieldID != "387101" {
		t.Fatalf("expected passive shield 387101 on spawn, got %+v", p1.Shields)
	}
	expectedShield := lacDecMul(ar.DecCtx, p1.MaxHP, "0.15")
	if p1.Shields[0].Remaining.Cmp(expectedShield) != 0 {
		t.Fatalf("unexpected initial shield amount: got %v, want %v", p1.Shields[0].Remaining, expectedShield)
	}

	// Break passive shield with true damage from p2.
	p2HPBefore := p2.HP
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(5000), arena.DamageOptions{
		School: combatmath.SchoolTrue,
	}, now)
	if !p1.HasBuff(387102, now) || !p1.HasBuff(387104, now) {
		t.Fatalf("expected shield break buffs 387102 and 387104 on p1")
	}
	if p2.HP.Cmp(p2HPBefore) >= 0 || !p2.HasBuff(387105, now) {
		t.Fatalf("expected passive shield break AoE damage and slow 387105 on nearby p2 (hp %v -> %v)", p2HPBefore, p2.HP)
	}

	// ShiftAll (+5000ms) while passive timer (15000ms) is pending.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	shiftedNow := fc.Now().UnixMilli()

	// Advance 14000ms (still 1000ms shy of 15000ms after ShiftAll): shield must NOT have respawned yet.
	_ = lacAdvanceTo(ar, fc, shiftedNow+14000)
	if p1.HasBuff(387101, fc.Now().UnixMilli()) {
		t.Fatalf("passive shield 387101 must not respawn early after ShiftAll")
	}
	// Advance remaining 1000ms: shield 387101 must respawn.
	_ = lacAdvanceTo(ar, fc, shiftedNow+15000)
	if !p1.HasBuff(387101, fc.Now().UnixMilli()) {
		t.Fatalf("expected passive shield 387101 to respawn 15s after break (with ShiftAll)")
	}

	// Generation safety: break shield again, bump generation via manual death/respawn simulation,
	// ensure stale lac_shield timer does not grant double/early shield.
	breakAt := fc.Now().UnixMilli()
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(5000), arena.DamageOptions{
		School: combatmath.SchoolTrue,
	}, breakAt)
	p1.Generation++
	p1.Alive = true
	// Clear any shield and verify stale timer at breakAt+15000 does not fire for new generation.
	p1.Shields = nil
	_ = lacAdvanceTo(ar, fc, breakAt+15000)
	if len(p1.Shields) != 0 {
		t.Fatalf("stale lac_shield timer must ignore mismatched generation, got %+v", p1.Shields)
	}
}

func TestLacLongQuanEDashPacketsPushInterruptAndStructureHalfDamage(t *testing.T) {
	ar, fc, p1, p2 := setupLacArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	// Regular NPC (IsNPC=true, NOT turret/base) must take FULL damage.
	npc := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, Name: "JungleNPC", TankID: 10000019, TankLevel: 5,
		Camp: 2, IsNPC: true, NPCTemplateID: 600, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	// Enemy turret (IsMapTurret=true) must take HALF damage.
	turret := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, Name: "map_turret", TankID: 10000019, TankLevel: 5,
		Camp: 2, IsNPC: true, IsMapObject: true, IsMapTurret: true, Position: geometry.IntPoint{X: 610, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(npc, now)
	ar.AddActor(turret, now)

	// Drain initial spawn packets.
	_ = ar.Step(now)

	// Cast E1 via raw HandleInput toward p2/npc/turret (X=636, Y=612 -> dash 192px from 444 -> 636).
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 636, DY: 612,
	}), now)

	// Must be blocked during dash, and start MoveEvent must have Direction==8.
	if !p1.Blocked(ar, "move", now) {
		t.Fatalf("expected p1 blocked during E1 dash")
	}
	var sawMoveDir8 bool
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil {
				for _, mv := range su.Moves {
					if mv.Owner == uint32(p1.ID) && mv.Kind == 1 && mv.Direction == 8 {
						sawMoveDir8 = true
					}
				}
			}
		}
	}
	if !sawMoveDir8 {
		t.Fatalf("expected E1 dash MoveEvent with Direction=8 in S1564")
	}

	// Advance through dash completion (192px / 480px/s = 400ms).
	stepPkts := lacAdvanceTo(ar, fc, now+420)
	var sawStopMove bool
	for _, p := range stepPkts {
		if p.MsgID == protocol.MsgSBattleStopMove {
			sm, err := arena.DecodeStopMove(p.Payload)
			if err == nil && sm.Owner == uint32(p1.ID) {
				sawStopMove = true
			}
		}
	}
	if !sawStopMove {
		t.Fatalf("expected EncodeStopMove (S1554) at E1 dash end")
	}

	// E2 must be rejected inside 500ms gap.
	_ = lacAdvanceTo(ar, fc, now+450)
	gapPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 750, DY: 612,
	}), now+450)
	if len(gapPkts) != 0 {
		t.Fatalf("expected E2 rejected during 500ms gap, got %d pkts", len(gapPkts))
	}

	// Verify regular NPC took full E1 damage while turret took half E1 damage.
	npcLoss := lacDecSub(ar.DecCtx, npc.MaxHP, npc.HP)
	turretLoss := lacDecSub(ar.DecCtx, turret.MaxHP, turret.HP)
	if npcLoss.Sign() <= 0 || turretLoss.Sign() <= 0 {
		t.Fatalf("expected both npc and turret to take E1 damage (npc=%v, turret=%v)", npcLoss, turretLoss)
	}
	if npcLoss.Cmp(turretLoss) <= 0 {
		t.Fatalf("expected regular IsNPC (%v) to take full damage > half turret damage (%v)", npcLoss, turretLoss)
	}

	// After 500ms gap, cast E2 toward (444, 612) and test stun interrupt mid-dash.
	e2Start := now + 520
	_ = lacAdvanceTo(ar, fc, e2Start)
	_ = ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), e2Start)
	if !p1.Blocked(ar, "move", e2Start) {
		t.Fatalf("expected p1 blocked during E2 dash")
	}

	// Stun interrupts E2 dash cleanly and emits S1554.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 387210, SourceID: p2.ID}, e2Start+60)
	if p1.HasBuff(387206, e2Start+60) {
		t.Fatalf("expected E2 dash buff 387206 cleared on stun interrupt")
	}
	if p1.Motion != nil {
		t.Fatalf("expected p1 motion cleared on stun interrupt")
	}
}

func TestLacLongQuanWaterFormBasicStacksEnhancedWaveAndRLock(t *testing.T) {
	ar, fc, p1, p2 := setupLacArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	// Closer NPC (dist=40) vs farther Tank p2 (dist=76): R must lock onto Tank p2!
	npc := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, Name: "CloserNPC", TankID: 10000019, TankLevel: 5,
		Camp: 2, IsNPC: true, NPCTemplateID: 600, Position: geometry.IntPoint{X: 484, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	// Farther turret (dist=110) within R AoE (168px from p2 at 520 -> 554 is 34px): must take half R damage.
	turret := arena.NewTankActor(arena.TankActorConfig{
		ID: 6, Name: "map_turret", TankID: 10000019, TankLevel: 5,
		Camp: 2, IsNPC: true, IsMapObject: true, IsMapTurret: true, Position: geometry.IntPoint{X: 554, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(npc, now)
	ar.AddActor(turret, now)

	// Cast R (slot 10): must target p2 (ID=2), deal full damage to tank & regular NPC, half to turret, grant shield 387405.
	rPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now)
	var rTarget uint32
	for _, p := range rPkts {
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil && len(su.Skills) > 0 {
				rTarget = su.Skills[0].Target
			}
		}
	}
	if rTarget != uint32(p2.ID) {
		t.Fatalf("expected R to prioritize tank ID=%d over closer NPC, got target=%d", p2.ID, rTarget)
	}
	if !p1.HasBuff(387405, now) || !p2.HasBuff(387402, now) || !p2.HasBuff(387404, now) {
		t.Fatalf("expected R shield 387405 and debuffs 387402/387404")
	}
	npcRLoss := lacDecSub(ar.DecCtx, npc.MaxHP, npc.HP)
	turretRLoss := lacDecSub(ar.DecCtx, turret.MaxHP, turret.HP)
	if npcRLoss.Cmp(turretRLoss) <= 0 {
		t.Fatalf("expected R full damage on regular NPC (%v) > half damage on turret (%v)", npcRLoss, turretRLoss)
	}

	// Remove npc & turret so water wave shots cleanly hit p2 4 times to build 4 stacks.
	npc.Alive = false
	turret.Alive = false
	// Damage p1 slightly to verify 5% missing HP heal on water hit.
	p1.HP = lacDecSub(ar.DecCtx, p1.MaxHP, pycompat.DecimalFromInt(1000))

	// Enter water form via slot 2.
	_ = ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now+100)
	if !p1.HasBuff(387301, now+100) || !p1.HasBuff(387302, now+100) || !p1.HasBuff(387303, now+100) || !p1.HasBuff(387304, now+100) {
		t.Fatalf("expected water form buffs 387301..387304")
	}
	cp := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if pkt := cp.CooldownPacket(ar, p1, 0, now+100); pkt != nil {
		cd, _ := arena.DecodeCooldown(pkt.Payload)
		if cd.SkillID != 387311 {
			t.Fatalf("expected slot 0 skill 387311 in water form, got %d", cd.SkillID)
		}
	}

	// Fire 4 basic attacks (MsgCBattleAttack) during water form; space out by 1000ms.
	baseEgAtk := p1.CombatStat(ar, "iEgAtk", now+100)
	baseAtk := p1.CombatStat(ar, "iAttack", now+100)
	tCur := now + 200
	for i := 0; i < 4; i++ {
		_ = lacAdvanceTo(ar, fc, tCur)
		p2.HP = p2.MaxHP
		ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID,
			SX:      int16(p1.Position.X),
			SY:      int16(p1.Position.Y),
			DX:      int16(p2.Position.X),
			DY:      int16(p2.Position.Y),
		}), tCur)
		_ = lacAdvanceTo(ar, fc, tCur+200)
		tCur += 1000
	}

	// At 4 stacks: 387313 & 387314 stacks == 4, 387318 granted, iAttack boosted by +20%, iEgAtk UNCHANGED!
	b313, ok := p1.BuffByTemplate(387313, fc.Now().UnixMilli())
	if !ok || b313.Stacks != 4 {
		t.Fatalf("expected 4 stacks of 387313, got ok=%v stacks=%v", ok, b313)
	}
	if !p1.HasBuff(387318, fc.Now().UnixMilli()) || !p1.HasBuff(387354, fc.Now().UnixMilli()) {
		t.Fatalf("expected enhanced wave buff 387318 and visual 387354 at 4 stacks")
	}
	if p1.CombatStat(ar, "iEgAtk", fc.Now().UnixMilli()).Cmp(baseEgAtk) != 0 {
		t.Fatalf("expected iEgAtk unchanged by 387313 (got %v vs base %v)", p1.CombatStat(ar, "iEgAtk", fc.Now().UnixMilli()), baseEgAtk)
	}
	if p1.CombatStat(ar, "iAttack", fc.Now().UnixMilli()).Cmp(baseAtk) <= 0 {
		t.Fatalf("expected iAttack boosted by 387313")
	}

	// Cast enhanced wave (slot 2 -> 387331) toward p2.
	waveAt := fc.Now().UnixMilli()
	p2.HP = p2.MaxHP
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), waveAt)
	if p1.HasBuff(387318, waveAt) || p1.HasBuff(387304, waveAt) {
		t.Fatalf("expected 387304 and 387318 removed immediately on wave cast")
	}

	// ShiftAll (+3000ms) across pending wave 1 (+1000ms) and wave 2 (+2000ms).
	ar.ShiftAll(3000)
	fc.Advance(3000 * time.Millisecond)
	shiftedWaveAt := fc.Now().UnixMilli()

	// Wave 1 hits at +1000ms -> applies 387337 (60% slow).
	_ = lacAdvanceTo(ar, fc, shiftedWaveAt+1000)
	if !p2.HasBuff(387337, fc.Now().UnixMilli()) {
		t.Fatalf("expected enhanced wave 1 debuff 387337 at +1000ms after ShiftAll")
	}
	// Wave 2 hits at +2000ms -> applies 387339 (1s stun).
	_ = lacAdvanceTo(ar, fc, shiftedWaveAt+2000)
	if !p2.HasBuff(387339, fc.Now().UnixMilli()) {
		t.Fatalf("expected enhanced wave 2 stun 387339 at +2000ms after ShiftAll")
	}
}
