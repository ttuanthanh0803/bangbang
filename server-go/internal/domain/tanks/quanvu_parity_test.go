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

func setupQuanVuArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "quanvu-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1056, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sQV, err := cat.TankStats(10000056, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000056): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "QuanVu", TankID: 10000056, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sQV, Loadout: loadout, Behavior: tanks.NewBehavior(10000056, cat),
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

func advanceQuanVuArena(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) {
	for fc.Now().UnixMilli() < targetMS {
		cur := fc.Now().UnixMilli()
		next := cur + 20
		if next > targetMS {
			next = targetMS
		}
		fc.Advance(time.Duration(next-cur) * time.Millisecond)
		ar.Step(next)
	}
}

func TestQuanVuParityChargesAndCrystalCDR(t *testing.T) {
	ar, fc, qv, _ := setupQuanVuArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := qv.Behavior.(*tanks.QuanVuBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Rejected E cast (start == dest) must not set cooldown
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(qv.Position.X), DY: int16(qv.Position.Y),
	}), now)
	if qv.CooldownEnd(1) != 0 {
		t.Fatalf("expected rejected E cast not to set cooldown, got %d", qv.CooldownEnd(1))
	}

	// Cast R (slot 10): consumes 1 charge, applies 20% crystal CDR to charge regen
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	cs10, ok := qv.Cooldowns.Get(10)
	if !ok || cs10.Charges == nil || cs10.Charges.Available != cs10.Charges.Maximum-1 {
		t.Fatalf("expected slot 10 Charges.Available == Max-1, got %+v", cs10)
	}
	if cs10.NextCharge.AtMS <= now {
		t.Fatalf("expected active NextCharge on R cast")
	}
	if pkt := beh.CooldownPacket(ar, qv, 10, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 10")
	}
}

func TestQuanVuRHitsPerTankReduceE(t *testing.T) {
	ar, fc, qv, e1 := setupQuanVuArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	e2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 540, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	npc := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, Name: "Creep", TankID: 10000019, TankLevel: 5,
		Camp: 2, IsNPC: true, NPCTemplateID: 9001, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(e2, now)
	ar.AddActor(npc, now)

	// Cast E1 away from enemies so E goes on 8000ms cooldown.
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 500,
	}), now)
	eEndBefore := qv.CooldownEnd(1)
	if eEndBefore != now+8000 {
		t.Fatalf("expected E cooldown %d, got %d", now+8000, eEndBefore)
	}
	_ = e1

	// Move past E2 window and cast R hitting 2 enemy tanks + 1 non-Robo NPC.
	now += 3100
	advanceQuanVuArena(ar, fc, now)
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	// Should reduce E CD by 2000ms (1000ms * 2 tanks, ignoring NPC).
	if got := qv.CooldownEnd(1); got != eEndBefore-2000 {
		t.Fatalf("expected E cooldown reduced by 2000ms to %d, got %d", eEndBefore-2000, got)
	}
	if !qv.HasBuff(331224, now) {
		t.Fatalf("expected skill damage reduction buff 331224 after R hit")
	}
}

func TestQuanVuSpaceExecuteAndAOEKnockback(t *testing.T) {
	ar, fc, qv, victim := setupQuanVuArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	bystander := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Bystander", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(bystander, now)

	// Put E on cooldown, spend 1 R charge, and lower QuanVu HP.
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 500,
	}), now)
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), now)
	qv.HP = pycompat.DecimalFromInt(1000)

	// Lower victim to <= 30% HP.
	_ = ar.DecCtx.Mul(victim.HP, victim.MaxHP, pycompat.MustDecimal("0.25"))
	bystanderHPBefore := bystander.HP.String()

	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(victim.ID), DX: int16(victim.Position.X), DY: int16(victim.Position.Y),
	}), now)

	if victim.Alive {
		t.Fatalf("expected victim at 25%% HP to be executed by Space")
	}
	if qv.HP.Cmp(pycompat.DecimalFromInt(1000)) <= 0 {
		t.Fatalf("expected QuanVu to heal 25%% missing HP on execute, got %s", qv.HP.String())
	}
	if qv.CooldownEnd(1) != 0 {
		t.Fatalf("expected E cooldown reset to 0 on execute, got %d", qv.CooldownEnd(1))
	}
	cs10, _ := qv.Cooldowns.Get(10)
	if cs10.Charges.Available != cs10.Charges.Maximum || cs10.NextCharge.Active {
		t.Fatalf("expected R charges refilled to max on execute, got %+v", cs10)
	}
	if qv.CooldownEnd(2) != now+1500 {
		t.Fatalf("expected Space cooldown 1500ms on execute, got %d", qv.CooldownEnd(2)-now)
	}
	if bystander.HP.String() == bystanderHPBefore {
		t.Fatalf("expected nearby enemy within 168px of victim to take Space AoE damage")
	}
	if bystander.Motion == nil || bystander.Motion.Kind != 3 {
		t.Fatalf("expected nearby enemy within 168px to be knocked back")
	}
}

func TestQuanVuSpaceNonExecuteKillNoReset(t *testing.T) {
	ar, fc, qv, victim := setupQuanVuArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	bystander := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Bystander", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(bystander, now)

	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 500,
	}), now)

	// Victim has > 30% HP (say 35%), low MaxHP so 360% damage kills it without execute.
	victim.MaxHP = pycompat.DecimalFromInt(500)
	victim.HP = pycompat.DecimalFromInt(175) // 35% > 30%
	bystanderHPBefore := bystander.HP.String()

	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(victim.ID), DX: int16(victim.Position.X), DY: int16(victim.Position.Y),
	}), now)

	if victim.Alive {
		t.Fatalf("expected 360%% Space damage to kill low-HP victim")
	}
	if qv.CooldownEnd(1) == 0 {
		t.Fatalf("expected E cooldown NOT to reset on non-execute Space kill")
	}
	if qv.CooldownEnd(2) != now+25000 {
		t.Fatalf("expected full 25000ms Space cooldown on non-execute kill, got %d", qv.CooldownEnd(2)-now)
	}
	if bystander.HP.String() == bystanderHPBefore || bystander.Motion == nil {
		t.Fatalf("expected bystander within 168px to take AoE damage and knockback")
	}
}

func TestQuanVuSpaceExecuteBlockedCases(t *testing.T) {
	nowBase := int64(1_000_000)
	cases := []struct {
		name  string
		setup func(ar *arena.Arena, v *arena.TankActor)
	}{
		{"DeathFloor", func(_ *arena.Arena, v *arena.TankActor) { v.DeathFloor = 1 }},
		{"Athena359301", func(ar *arena.Arena, v *arena.TankActor) {
			v.ApplyBuff(ar, arena.BuffSpec{TemplateID: 359301, SourceID: v.ID, DurationMS: 3000, HasDuration: true}, nowBase)
		}},
		{"ExecuteImmune", func(_ *arena.Arena, v *arena.TankActor) { v.ExecuteImmune = true }},
		{"NonRoboNPC", func(_ *arena.Arena, v *arena.TankActor) { v.IsNPC = true; v.IsRobo = false }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ar, fc, qv, victim := setupQuanVuArena(t, nil)
			now := fc.Now().UnixMilli()
			tc.setup(ar, victim)
			_ = ar.DecCtx.Mul(victim.HP, victim.MaxHP, pycompat.MustDecimal("0.10"))

			ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
				SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 500,
			}), now)
			ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
				SceneID: ar.SceneID, Slot: 2, TargetID: uint32(victim.ID), DX: int16(victim.Position.X), DY: int16(victim.Position.Y),
			}), now)

			if qv.CooldownEnd(2) != now+25000 {
				t.Fatalf("%s: expected 25000ms Space CD (no execute reset), got %d", tc.name, qv.CooldownEnd(2)-now)
			}
			if qv.CooldownEnd(1) == 0 {
				t.Fatalf("%s: expected E CD not reset", tc.name)
			}
		})
	}
}

func TestQuanVuE1DashAndE2BlinkDoT(t *testing.T) {
	ar, fc, qv, victim := setupQuanVuArena(t, nil)
	now := fc.Now().UnixMilli()

	// Cast E1 toward victim at (520, 612).
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)
	if !qv.HasBuff(331206, now) {
		t.Fatalf("expected unstoppable buff 331206 on E1")
	}

	// Advance 80ms so dash hits victim.
	now += 80
	advanceQuanVuArena(ar, fc, now)
	if !victim.HasBuff(331204, now) {
		t.Fatalf("expected root buff 331204 on E1 dash hit")
	}

	hpBeforeE2 := victim.HP.String()
	// Cast E2 blink on victim.
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(victim.ID), DX: int16(victim.Position.X), DY: int16(victim.Position.Y),
	}), now)
	if !victim.HasBuff(331211, now) || !victim.HasBuff(331212, now) {
		t.Fatalf("expected knockup 331211 and DoT 331212 on E2")
	}
	hpAfterImmediate := victim.HP.String()
	if hpAfterImmediate == hpBeforeE2 {
		t.Fatalf("expected immediate 50%% damage on E2")
	}

	// Advance 900ms for all 3 DoT ticks (+300, +600, +900ms).
	advanceQuanVuArena(ar, fc, now+900)
	if victim.HP.Cmp(pycompat.MustDecimal(hpAfterImmediate)) >= 0 {
		t.Fatalf("expected E2 DoT ticks to reduce victim HP further")
	}
}

type testWaterWallBehavior struct {
	arena.BaseBehavior
	rects []geometry.Rect
}

func (b *testWaterWallBehavior) WaterWallRects(_ int64) []geometry.Rect {
	return b.rects
}

func hasCooldownPacket(pkts []arena.Packet, msgID uint16, skillID uint32, slot uint8) bool {
	for _, pkt := range pkts {
		if pkt.MsgID != msgID {
			continue
		}
		if msgID == protocol.MsgSBattleCooldownChg {
			if info, err := arena.DecodeCooldownChg(pkt.Payload); err == nil && info.SkillID == skillID && info.Slot == slot {
				return true
			}
		} else if msgID == protocol.MsgSBattleCooldown {
			if ev, err := arena.DecodeCooldown(pkt.Payload); err == nil && ev.SkillID == skillID && ev.Slot == slot {
				return true
			}
		}
	}
	return false
}

func TestQuanVuE1PiercesCreepsStopsOnTankAndAOERoots(t *testing.T) {
	ar, fc, qv, tank1 := setupQuanVuArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	// Place tank1 further away so creep in path is >168px away from impact.
	tank1.Position = geometry.IntPoint{X: 760, Y: 612}
	creep := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, Name: "Creep", TankID: 10000019, TankLevel: 5,
		Camp: 2, IsNPC: true, NPCTemplateID: 9001, Position: geometry.IntPoint{X: 480, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	tankNear := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "NearTank", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 790, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	tankFar := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, AcctID: 1005, Name: "FarTank", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 960, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(creep, now)
	ar.AddActor(tankNear, now)
	ar.AddActor(tankFar, now)

	creepHP := creep.HP.String()
	tank1HPBefore := tank1.HP.String()
	nearHPBefore := tankNear.HP.String()
	farHPBefore := tankFar.HP.String()

	pkts := ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 880, DY: 612,
	}), now)
	if !hasCooldownPacket(pkts, protocol.MsgSBattleCooldownChg, 331211, 1) {
		t.Fatalf("expected S1579 switching E1 to E2 (331211) on cast")
	}

	// Advance past creep and up to tank1 impact (~260ms).
	advanceQuanVuArena(ar, fc, now+380)
	curNow := fc.Now().UnixMilli()

	if creep.HP.String() != creepHP || creep.HasBuff(331204, curNow) {
		t.Fatalf("expected E1 dash to pierce creep untouched, got hp=%s->%s root=%v", creepHP, creep.HP.String(), creep.HasBuff(331204, curNow))
	}
	if qv.Position.X >= tank1.Position.X {
		t.Fatalf("expected E1 dash to stop on first enemy tank around x=%d, got qv.X=%d", tank1.Position.X, qv.Position.X)
	}
	if tank1.HP.String() == tank1HPBefore || !tank1.HasBuff(331204, curNow) {
		t.Fatalf("expected tank1 damaged and rooted by E1")
	}
	if tankNear.HP.String() == nearHPBefore || !tankNear.HasBuff(331204, curNow) {
		t.Fatalf("expected nearby tank within 168px of impact to take E1 AoE damage and 1s root")
	}
	if tankFar.HP.String() != farHPBefore || tankFar.HasBuff(331204, curNow) {
		t.Fatalf("expected distant tank outside 168px to take no E1 AoE damage or root")
	}
	// Verify tank1 took 1x E1 hit (same damage as tankNear with identical stats).
	if tank1.HP.Cmp(tankNear.HP) != 0 {
		t.Fatalf("expected primary target and AoE target with identical stats to take equal single 200%% hit: tank1=%s tankNear=%s", tank1.HP.String(), tankNear.HP.String())
	}
}

func TestQuanVuE1CrossesWaterWalls(t *testing.T) {
	ar, fc, qv, enemy := setupQuanVuArena(t, nil)
	enemy.Position = geometry.IntPoint{X: 1000, Y: 900}
	cat := loadCatalogForTanks(t)
	sWall, _ := cat.TankStats(10000019, 5, 0)
	wallActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 9, Name: "WaterWall", TankID: 10000019, TankLevel: 5,
		Camp: 2, IsMapObject: true, Position: geometry.IntPoint{X: 560, Y: 612},
		Stats:    sWall,
		Behavior: &testWaterWallBehavior{rects: []geometry.Rect{{Left: 530, Top: 560, Right: 602, Bottom: 664}}},
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(wallActor, now)

	// Cast E1 through water wall toward (800, 612) — should pass through water wall.
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 800, DY: 612,
	}), now)
	advanceQuanVuArena(ar, fc, now+600)
	if qv.Position.X <= 650 {
		t.Fatalf("expected E1 dash to cross water wall toward x=800, stopped at x=%d", qv.Position.X)
	}
}

func TestQuanVuE2CooldownTimingAndExpiry(t *testing.T) {
	// Case A: casting E2 restarts 8s cooldown from E2 cast time and emits S1579 back to 331201.
	ar, fc, qv, victim := setupQuanVuArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 500,
	}), now)
	if qv.CooldownEnd(1) != now+8000 {
		t.Fatalf("expected E1 initial CD %d, got %d", now+8000, qv.CooldownEnd(1))
	}

	// Move victim into 216px range and advance 2000ms before casting E2.
	victim.Position = geometry.IntPoint{X: 520, Y: 500}
	now2 := now + 2000
	advanceQuanVuArena(ar, fc, now2)
	pkts := ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(victim.ID), DX: int16(victim.Position.X), DY: int16(victim.Position.Y),
	}), now2)
	if qv.CooldownEnd(1) != now2+8000 {
		t.Fatalf("expected E2 to restart 8s cooldown from E2 cast (%d), got %d", now2+8000, qv.CooldownEnd(1))
	}
	if !hasCooldownPacket(pkts, protocol.MsgSBattleCooldownChg, 331201, 1) {
		t.Fatalf("expected S1579 reverting E2 to E1 (331201) on E2 cast")
	}

	// Case B: letting 3s E2 window expire leaves remaining 5s from E1 and emits S1579.
	ar2, fc2, qv2, _ := setupQuanVuArena(t, nil)
	t0 := fc2.Now().UnixMilli()
	ar2.HandleInput(qv2.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 444, DY: 500,
	}), t0)
	fc2.Advance(3000 * time.Millisecond)
	stepPkts := ar2.Step(t0 + 3000)
	if qv2.CooldownEnd(1) != t0+8000 {
		t.Fatalf("expected unused E2 expiry to retain E1 cooldown %d, got %d", t0+8000, qv2.CooldownEnd(1))
	}
	if !hasCooldownPacket(stepPkts, protocol.MsgSBattleCooldownChg, 331201, 1) {
		t.Fatalf("expected S1579 reverting to 331201 when E2 window expires")
	}
}

func TestQuanVuRShieldHitReducesEAndGrantsBuff(t *testing.T) {
	ar, fc, qv, victim := setupQuanVuArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 500,
	}), now)
	eEndBefore := qv.CooldownEnd(1)

	now += 3100
	advanceQuanVuArena(ar, fc, now)
	// Shield absorbs all of R's damage (HPLoss == 0), yet hit must still count!
	_ = victim.AddShield(ar, "test-shield", pycompat.DecimalFromInt(10000), combatmath.ShieldAll, 5000, now)
	hpBefore := victim.HP.String()

	pkts := ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if victim.HP.String() != hpBefore {
		t.Fatalf("expected shield to absorb all HP loss")
	}
	if qv.CooldownEnd(1) != eEndBefore-1000 {
		t.Fatalf("expected R shield hit to reduce E CD by 1000ms to %d, got %d", eEndBefore-1000, qv.CooldownEnd(1))
	}
	if !hasCooldownPacket(pkts, protocol.MsgSBattleCooldown, 331201, 1) {
		t.Fatalf("expected S1572 packet updating E cooldown on R hit")
	}
	if !qv.HasBuff(331224, now) {
		t.Fatalf("expected 331224 skill damage reduction buff when R hits shield")
	}
}

func TestQuanVuSpaceExecuteEmitsResetPackets(t *testing.T) {
	ar, fc, qv, victim := setupQuanVuArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 500,
	}), now)
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), now)
	_ = ar.DecCtx.Mul(victim.HP, victim.MaxHP, pycompat.MustDecimal("0.20"))

	pkts := ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(victim.ID), DX: int16(victim.Position.X), DY: int16(victim.Position.Y),
	}), now)
	if !hasCooldownPacket(pkts, protocol.MsgSBattleCooldownChg, 331201, 1) ||
		!hasCooldownPacket(pkts, protocol.MsgSBattleCooldown, 331201, 1) ||
		!hasCooldownPacket(pkts, protocol.MsgSBattleCooldown, 331221, 10) ||
		!hasCooldownPacket(pkts, protocol.MsgSBattleCooldown, 331301, 2) {
		t.Fatalf("expected Space execute kill to emit E reset (1579+1572), R refill (1572), and Space 1.5s CD (1572)")
	}
}

func TestQuanVuSpaceKnockbackZeroDistPreservesMotion(t *testing.T) {
	ar, fc, qv, victim := setupQuanVuArena(t, nil)
	now := fc.Now().UnixMilli()

	// Place QuanVu and victim at the exact same coordinates while victim is actively moving.
	victim.Position = qv.Position
	victim.SetMotion(ar, geometry.Point{X: 444, Y: 612}, geometry.Point{X: 500, Y: 612}, 180, 2, 0, now)
	if victim.Motion == nil {
		t.Fatalf("expected victim.Motion to be active before Space cast")
	}

	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(victim.ID), DX: int16(victim.Position.X), DY: int16(victim.Position.Y),
	}), now)

	if victim.Motion == nil || victim.Motion.Kind != 0 {
		t.Fatalf("expected zero-distance Space knockback to leave victim.Motion intact, got %+v", victim.Motion)
	}
}

type testQuanVuOnDamageCallbackBehavior struct {
	arena.BaseBehavior
	onHit func(a *arena.Arena, attacker *arena.TankActor, nowMS int64)
}

func (b *testQuanVuOnDamageCallbackBehavior) OnDamage(a *arena.Arena, _ *arena.TankActor, attacker *arena.TankActor, _ arena.HitOutcome, _ arena.DamageOptions, nowMS int64) {
	if b.onHit != nil {
		b.onHit(a, attacker, nowMS)
	}
}

func TestQuanVuRReevaluatesAttackInsideAoELoop(t *testing.T) {
	ar, fc, qv, first := setupQuanVuArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	// First victim boosts QuanVu's iAttack stat on hit so second victim (same stats) takes higher damage.
	first.Behavior = &testQuanVuOnDamageCallbackBehavior{
		onHit: func(_ *arena.Arena, attacker *arena.TankActor, _ int64) {
			attacker.Stats["iAttack"] = "5000"
		},
	}
	second := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Second", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(second, now)

	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)

	if second.HP.Cmp(first.HP) >= 0 {
		t.Fatalf("expected second victim to take re-evaluated iAttack damage (< %s), got %s", first.HP.String(), second.HP.String())
	}
}

func TestQuanVuNPCTemplateIDExcludedWithoutIsNPC(t *testing.T) {
	ar, fc, qv, fakeNPC := setupQuanVuArena(t, nil)
	fakeNPC.NPCTemplateID = 9001
	fakeNPC.IsNPC = false

	now := fc.Now().UnixMilli()
	// Put E on cooldown via cast away from enemy.
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 500,
	}), now)
	eEnd := qv.CooldownEnd(1)

	// R hitting NPCTemplateID != 0 must NOT reduce E cooldown.
	now += 3100
	advanceQuanVuArena(ar, fc, now)
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if qv.CooldownEnd(1) != eEnd {
		t.Fatalf("expected R hitting NPCTemplateID!=0 not to reduce E CD (%d), got %d", eEnd, qv.CooldownEnd(1))
	}

	// Space on NPCTemplateID != 0 at 10% HP must NOT execute-reset cooldowns.
	_ = ar.DecCtx.Mul(fakeNPC.HP, fakeNPC.MaxHP, pycompat.MustDecimal("0.10"))
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(fakeNPC.ID), DX: int16(fakeNPC.Position.X), DY: int16(fakeNPC.Position.Y),
	}), now)
	if qv.CooldownEnd(2) != now+25000 {
		t.Fatalf("expected full 25000ms Space CD on NPCTemplateID!=0 target, got %d", qv.CooldownEnd(2)-now)
	}
}

func TestQuanVuShiftAllAndRespawnLifecycle(t *testing.T) {
	ar, fc, qv, victim := setupQuanVuArena(t, nil)
	now := fc.Now().UnixMilli()

	// Spend 1 R charge and cast E1 toward (500, 612) (misses victim moved to (540, 612)).
	victim.Position = geometry.IntPoint{X: 540, Y: 612}
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), now)
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 470, DY: 612,
	}), now)

	// ShiftAll +10000ms (pause/resume).
	const pauseMS = int64(10_000)
	ar.ShiftAll(pauseMS)
	fc.Advance(time.Duration(pauseMS) * time.Millisecond)
	now += pauseMS

	// E2 window (3000ms) must STILL be active immediately after ShiftAll!
	beh := qv.Behavior.(*tanks.QuanVuBehavior)
	if pkt := beh.CooldownPacket(ar, qv, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	} else {
		cd, err := arena.DecodeCooldown(pkt.Payload)
		if err != nil || cd.SkillID != 331211 {
			t.Fatalf("expected shifted E2 window (331211) active after ShiftAll, got %+v (err=%v)", cd, err)
		}
	}

	// Advance 2000ms -> E2 window still active; cast E2 on victim to queue DoT, then shift again!
	now += 2000
	advanceQuanVuArena(ar, fc, now)
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(victim.ID), DX: int16(victim.Position.X), DY: int16(victim.Position.Y),
	}), now)
	hpAfterE2 := victim.HP.String()

	ar.ShiftAll(pauseMS)
	fc.Advance(time.Duration(pauseMS) * time.Millisecond)
	now += pauseMS
	advanceQuanVuArena(ar, fc, now+900)
	if victim.HP.Cmp(pycompat.MustDecimal(hpAfterE2)) >= 0 {
		t.Fatalf("expected shifted E2 DoT ticks to apply after ShiftAll")
	}

	// Kill QuanVu while E2 window is active -> OnDeath clears E2 window, Respawn preserves E1/R cooldowns.
	now = fc.Now().UnixMilli()
	ar.HandleInput(qv.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 500,
	}), now)
	qv.CommitHP(ar, pycompat.DecimalFromInt(0), victim, false, now)
	if qv.Alive {
		t.Fatalf("expected QuanVu dead")
	}
	cdDead, _ := arena.DecodeCooldown(beh.CooldownPacket(ar, qv, 1, now).Payload)
	if cdDead.SkillID != 331201 {
		t.Fatalf("expected OnDeath to clear E2 window back to 331201, got %d", cdDead.SkillID)
	}
	advanceQuanVuArena(ar, fc, now+2100)
	if !qv.Alive {
		t.Fatalf("expected QuanVu to respawn after 2000ms")
	}
}
