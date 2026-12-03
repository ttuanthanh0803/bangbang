package tanks_test

import (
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

func deadpoolAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupDeadpoolArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "deadpool-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1070, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sDP, err := cat.TankStats(10000070, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000070): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Deadpool", TankID: 10000070, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sDP, Loadout: loadout, Behavior: tanks.NewBehavior(10000070, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestDeadpoolSlot0RejectEMarkFollowSpacePushAndRRebirth(t *testing.T) {
	ar, fc, p1, p2 := setupDeadpoolArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()

	// Rejected slot 0 (start == dest) must NOT fall back to generic basic or break stealth.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	ar.FlushPackets()
	rej := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now+10)
	if len(rej) != 0 || !p1.HasBuff(358902, now+10) || p1.CooldownEnd(0) != 0 {
		t.Fatalf("rejected slot 0 should be no-op")
	}

	// E (slot 1) sets 4800ms CDR (6000*0.8), hits p2 -> applies 344212 follow-up -> recast blinks.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 564, DY: 612,
	}), now+20)
	if p1.CooldownEnd(1) != now+20+4800 {
		t.Fatalf("slot 1 CDR = %d, want %d", p1.CooldownEnd(1), now+20+4800)
	}
	deadpoolAdvanceTo(ar, fc, now+300)
	if !p1.HasBuff(344212, now+300) || !p2.HasBuff(344211, now+300) {
		t.Fatalf("expected E mark 344211 on p2 and 344212 on Deadpool")
	}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 1, DX: 564, DY: 612,
	}), now+310)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during 50ms E follow-up")
	}
	deadpoolAdvanceTo(ar, fc, now+370)
	if !p2.HasBuff(344205, now+370) {
		t.Fatalf("expected E follow-up blink to apply 344205 on p2")
	}

	// R (slot 10) grants 344101 -> lethal hit triggers 1000ms rebirth stasis (IsReady() == true, HP=1) -> returns at 50% MaxHP.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 564, DY: 612,
	}), now+400)
	if !p1.HasBuff(344101, now+400) {
		t.Fatalf("expected R buff 344101")
	}
	p2.Damage(ar, p1, pycompat.MustDecimal("99999"), arena.DamageOptions{School: "true"}, now+410)
	if !p1.Alive || !p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.HP.String() != "1.000" {
		t.Fatalf("expected rebirth rescue: alive=%v ready=%v HP=%s", p1.Alive, p1.Behavior.(interface{ IsReady() bool }).IsReady(), p1.HP.String())
	}
	deadpoolAdvanceTo(ar, fc, now+1420)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p1.HasBuff(344112, now+1420) {
		t.Fatalf("expected rebirth return after 1000ms with 344112")
	}
}

func TestDeadpoolSpaceKnockbackSingleMoveEventCollisionWallAndShiftAll(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "deadpool-space",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1071, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sDP, _ := cat.TankStats(10000070, 5, 0)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Deadpool", TankID: 10000070, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 800, Y: 612},
		Stats: sDP, Behavior: tanks.NewBehavior(10000070, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy1", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 900, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 1044, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	// Give enemies plenty of HP so slash + collision + wall all land without killing early.
	p2.MaxHP = pycompat.MustDecimal("20000")
	p2.HP = pycompat.MustDecimal("20000")
	p3.MaxHP = pycompat.MustDecimal("20000")
	p3.HP = pycompat.MustDecimal("20000")
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	ar.AddActor(p3, now)
	ar.FlushPackets()

	// Give p2 an active walking motion and verify PeekStopPosition does not clear it before Interrupt,
	// and verify Space emits exactly 1 MoveEvent (dest=1188,612, speed=720, kind=1).
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 2, DX: 900, DY: 612,
	}), now)
	var pushMoves []arena.MoveEvent
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			sc, err := arena.DecodeSceneUpdate(p.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate: %v", err)
			}
			for _, m := range sc.Moves {
				if m.Owner == uint32(p2.ID) {
					pushMoves = append(pushMoves, m)
				}
			}
		}
	}
	if len(pushMoves) != 1 || pushMoves[0].Kind != 1 || pushMoves[0].Speed != 720 || pushMoves[0].X != 1188 || pushMoves[0].Y != 612 {
		t.Fatalf("expected exactly 1 MoveEvent to (1188,612) speed=720 kind=1, got %+v", pushMoves)
	}
	if p2.HP.Cmp(pycompat.MustDecimal("20000")) >= 0 {
		t.Fatalf("expected Space initial slash damage on p2")
	}

	// Advance 220ms (past p3 at x=1044), verify single deduplicated collision with p3 (344305 on both).
	deadpoolAdvanceTo(ar, fc, now+220)
	if !p2.HasBuff(344305, now+220) || !p3.HasBuff(344305, now+220) {
		t.Fatalf("expected collision stun 344305 on p2 (%v) and p3 (%v)", p2.HasBuff(344305, now+220), p3.HasBuff(344305, now+220))
	}
	p3HPAfterHit := p3.HP.String()

	// Pause/resume ShiftAll(5000) mid-push must shift stepPush + end deadlines cleanly without breaking wall impact.
	fc.Advance(5000 * time.Millisecond)
	ar.ShiftAll(5000)
	deadpoolAdvanceTo(ar, fc, now+5000+420)
	if p3.HP.String() != p3HPAfterHit {
		t.Fatalf("p3 took duplicate collision damage: before=%s after=%s", p3HPAfterHit, p3.HP.String())
	}
	if !p2.HasBuff(344307, now+5000+420) {
		t.Fatalf("expected wall collision stun 344307 on p2 after ShiftAll")
	}
	if p2.Position.X != 1188 || p2.Position.Y != 612 {
		t.Fatalf("expected p2 stopped at wall x=1188 y=612, got %+v", p2.Position)
	}
}

func TestDeadpoolRebirthStacksShiftAllAndDeathCleanup(t *testing.T) {
	ar, fc, p1, p2 := setupDeadpoolArena(t, nil)
	now := fc.Now().UnixMilli()
	baseAttack := p1.CombatStat(ar, "iAttack", now)

	// Trigger 2 rebirths: verify +15% attack per stack (10% XML + 5% AttrBonus), ShiftAll mid-rebirth, and 50% MaxHP return.
	for stack := 1; stack <= 2; stack++ {
		if stack > 1 {
			now += 8500
			deadpoolAdvanceTo(ar, fc, now)
		}
		ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: ar.SceneID, Slot: 10, DX: 564, DY: 612,
		}), now)
		if !p1.HasBuff(344101, now) {
			t.Fatalf("stack %d: expected R buff 344101", stack)
		}
		p2.Damage(ar, p1, pycompat.MustDecimal("99999"), arena.DamageOptions{School: "true"}, now+20)
		if !p1.Alive || !p1.IsUntargetable(ar, now+20) || !p1.CCImmune(ar, true, now+20) || !p1.Blocked(ar, "move", now+20) {
			t.Fatalf("stack %d: expected rebirth stasis protections active", stack)
		}
		// Enemy buff must be rejected during rebirth.
		if _, applied := p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 344305, SourceID: p2.ID}, now+30); applied {
			t.Fatalf("stack %d: expected enemy buff rejected during rebirth", stack)
		}
		if stack == 1 {
			// Pause/resume ShiftAll(5000) during rebirth stasis.
			fc.Advance(5000 * time.Millisecond)
			ar.ShiftAll(5000)
			now += 5000
			if !p1.IsUntargetable(ar, now+500) {
				t.Fatalf("expected rebirth stasis still active at +500ms after ShiftAll")
			}
		}
		deadpoolAdvanceTo(ar, fc, now+1040)
		if p1.IsUntargetable(ar, now+1040) {
			t.Fatalf("stack %d: expected rebirth finished at +1040ms", stack)
		}
		b, ok := p1.BuffByTemplate(344112, now+1040)
		if !ok || b.Stacks != stack {
			t.Fatalf("stack %d: expected 344112 stacks=%d, got ok=%v stacks=%v", stack, stack, ok, b)
		}
		var wantMult string
		if stack == 1 {
			wantMult = "1.15"
		} else {
			wantMult = "1.30"
		}
		var wantAtk, diff apd.Decimal
		_ = ar.DecCtx.Mul(&wantAtk, baseAttack, pycompat.MustDecimal(wantMult))
		curAtk := p1.CombatStat(ar, "iAttack", now+1040)
		_ = ar.DecCtx.Sub(&diff, curAtk, &wantAtk)
		if diff.Abs(&diff).Cmp(pycompat.MustDecimal("0.01")) > 0 {
			t.Fatalf("stack %d: iAttack=%s want=%s", stack, curAtk.String(), wantAtk.String())
		}
	}

	// After 4s buffs (344110) expire, verify permanent 2 stacks of 344113 give 30% damage reduction.
	deadpoolAdvanceTo(ar, fc, now+5500)
	if p1.HasBuff(344110, now+5500) || !p1.HasBuff(344113, now+5500) {
		t.Fatalf("expected 344110 expired and 344113 still active")
	}
	hpBefore := p1.HP
	out, _ := p2.Damage(ar, p1, pycompat.MustDecimal("100"), arena.DamageOptions{School: "physical", IgnoreArmor: true}, now+5500)
	if out.Result.HPLoss.String() != "70.000" {
		t.Fatalf("expected 2 stacks of 344113 to reduce 100 physical (ignore-armor) damage to 70.000, got %s (before=%s after=%s)", out.Result.HPLoss.String(), hpBefore.String(), p1.HP.String())
	}

	// Real death (without 344101) must wipe 344111..344113 and respawn cleanly via OnSpawn.
	p2.Damage(ar, p1, pycompat.MustDecimal("99999"), arena.DamageOptions{School: "true"}, now+5510)
	if p1.Alive {
		t.Fatalf("expected Deadpool to die without 344101")
	}
	deadpoolAdvanceTo(ar, fc, now+11000)
	if !p1.Alive || p1.HasBuff(344112, now+11000) || p1.HasBuff(344113, now+11000) {
		t.Fatalf("expected respawned Deadpool alive with rebirth stacks cleared")
	}
}

func TestDeadpoolEMarkCleanseStaleClearAndControlInterrupt(t *testing.T) {
	ar, fc, p1, p2 := setupDeadpoolArena(t, nil)
	now := fc.Now().UnixMilli()

	// E hits p2 -> 344211 on p2, 344212 on Deadpool -> Cleanse on p2 triggers Update to clear mark & restore slot 1 to 344201.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 564, DY: 612,
	}), now)
	deadpoolAdvanceTo(ar, fc, now+300)
	if !p1.HasBuff(344212, now+300) || !p2.HasBuff(344211, now+300) {
		t.Fatalf("expected E mark active")
	}
	p2.Cleanse(ar, now+310)
	if p2.HasBuff(344211, now+310) {
		t.Fatalf("expected 344211 cleansed")
	}
	pkts := deadpoolAdvanceTo(ar, fc, now+330)
	if p1.HasBuff(344212, now+330) {
		t.Fatalf("expected Update to remove 344212 after target mark cleansed")
	}
	foundRestore := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			props, err := arena.DecodeCooldownChg(p.Payload)
			if err == nil && props.Slot == 1 && props.SkillID == 344201 {
				foundRestore = true
			}
		}
	}
	if !foundRestore {
		t.Fatalf("expected S1579 restoring slot 1 to 344201 after mark cleared")
	}

	// Wait CD, apply second E mark, start follow-up ready (50ms), and interrupt with stun (nEffectType=30).
	deadpoolAdvanceTo(ar, fc, now+6500)
	t2 := now + 6500
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 564, DY: 612,
	}), t2)
	deadpoolAdvanceTo(ar, fc, t2+300)
	ar.FlushPackets()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 1, DX: 564, DY: 612,
	}), t2+310)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during E follow-up windup")
	}
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 344305, SourceID: p2.ID}, t2+320)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected stun to interrupt E follow-up windup")
	}
	pkts = deadpoolAdvanceTo(ar, fc, t2+380)
	if p2.HasBuff(344205, t2+380) || p1.HasBuff(344204, t2+380) {
		t.Fatalf("expected interrupted E follow-up not to blink or apply 344204/344205")
	}
	foundIntr := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(p.Payload)
			if err == nil && ev.OwnerID == uint32(p1.ID) && ev.SkillID == 344202 {
				foundIntr = true
			}
		}
	}
	if !foundIntr {
		t.Fatalf("expected S1583 interrupt packet for 344202")
	}
}
