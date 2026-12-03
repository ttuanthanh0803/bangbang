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

func jokerAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupJokerArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "joker-parity",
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
	sJoker, err := cat.TankStats(10000071, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000071): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Joker", TankID: 10000071, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sJoker, Loadout: loadout, Behavior: tanks.NewBehavior(10000071, cat),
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

func TestJokerBehaviorCapabilitiesChargeRegenAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupJokerArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("JokerBehavior must implement HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := p1.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}
	if cs, ok := p1.Cooldowns.Get(1); !ok || cs.Charges == nil || cs.Charges.Available != 3 {
		t.Fatalf("expected initial E charges == 3, got %+v", cs)
	}
	if !p1.HasBuff(451101, now) || !p1.HasBuff(451102, now) {
		t.Fatalf("expected passive buffs 451101 and 451102 on spawn")
	}
	cp, ok := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if !ok {
		t.Fatalf("JokerBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 1 (E) -> charge skill inter-cast CD stays 1000ms, charge regen gets 20% CDR (8000ms -> 6400ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+1000 {
		t.Fatalf("expected charge-skill slot 1 inter-cast CD (%d), got %d", now+1000, cdEnd)
	}
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges == nil || cs.Charges.Available != 2 || cs.NextCharge.AtMS != now+6400 {
		t.Fatalf("expected 2 charges and NextCharge %d, got charges=%v next=%d", now+6400, cs.Charges, cs.NextCharge.AtMS)
	}

	// Slot 10 (R) -> 20% crystal CDR (8000ms -> 6400ms) and stealth untargetable.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if cdEnd := p1.CooldownEnd(10); cdEnd != now+100+6400 {
		t.Fatalf("expected 20%% crystal CDR on slot 10 (%d), got %d", now+100+6400, cdEnd)
	}
	if !p1.IsUntargetable(ar, now+100) {
		t.Fatalf("expected Joker untargetable after slot 10 stealth")
	}
	_ = jokerAdvanceTo(ar, fc, now+1500)
}

func TestJokerBoxSlowProcAndChargeRecharge(t *testing.T) {
	ar, fc, p1, p2 := setupJokerArena(t, nil)
	now := fc.Now().UnixMilli()

	// Damage Joker so passive 8% max HP heal is observable.
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(500), arena.DamageOptions{School: combatmath.SchoolTrue}, now)
	hpBefore := p1.HP.String()

	// Put Space (slot 2) and R (slot 10) on cooldown first so _proc 8% CDR is observable.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y - 100), // miss intentionally
	}), now)
	if p1.CooldownEnd(2) != now+25000 {
		t.Fatalf("expected slot 2 CD %d, got %d", now+25000, p1.CooldownEnd(2))
	}

	// Reject out-of-range E (>600px).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p1.Position.X + 650), DY: int16(p1.Position.Y),
	}), now)
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges.Available != 3 {
		t.Fatalf("out-of-range E should not spend charge, got %d", cs.Charges.Available)
	}

	// Place E box at enemy position (within 600px) and also verify start==dest is allowed for E.
	p2StartHP := p2.HP
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges.Available != 2 || cs.NextCharge.AtMS != now+8000 {
		t.Fatalf("expected 2 charges and nextCharge=%d, got %d / %d", now+8000, cs.Charges.Available, cs.NextCharge.AtMS)
	}

	// Advance 980ms: box has not detonated yet.
	_ = jokerAdvanceTo(ar, fc, now+980)
	if p2.HP.Cmp(p2StartHP) != 0 {
		t.Fatalf("box should not detonate before 1000ms")
	}

	// Advance to 1000ms: box detonates (3.54 * iAttack physical, slow 451204, passive heal + 8% remaining CD reduction).
	pkts := jokerAdvanceTo(ar, fc, now+1000)
	if p2.HP.Cmp(p2StartHP) >= 0 {
		t.Fatalf("expected box detonation damage to enemy")
	}
	if !p2.HasBuff(451204, now+1000) {
		t.Fatalf("expected slow buff 451204 on enemy after box detonation")
	}
	if p1.HP.String() == hpBefore {
		t.Fatalf("expected passive 8%% max-HP heal on box hit")
	}
	// Remaining CD on slot 2 was 24000ms -> round(24000 * 0.92) = 22080ms -> end = now+1000+22080.
	if got, want := p1.CooldownEnd(2), now+1000+22080; got != want {
		t.Fatalf("expected slot 2 CD reduced to %d, got %d", want, got)
	}
	// Remaining E charge timer was 7000ms -> round(7000 * 0.92) = 6440ms -> nextCharge = now+1000+6440.
	if cs, _ := p1.Cooldowns.Get(1); cs.NextCharge.AtMS != now+1000+6440 {
		t.Fatalf("expected E nextCharge reduced to %d, got %d", now+1000+6440, cs.NextCharge.AtMS)
	}
	// Verify S1572 emitted for slots 1, 2, 10 from proc.
	seenSlots := map[uint8]bool{}
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldown {
			ev, err := arena.DecodeCooldown(p.Payload)
			if err == nil && ev.OwnerID == uint32(p1.ID) {
				seenSlots[ev.Slot] = true
			}
		}
	}
	for _, s := range []uint8{1, 2, 10} {
		if !seenSlots[s] {
			t.Fatalf("expected S1572 for slot %d on proc", s)
		}
	}

	// Advance past reduced E recharge (now+7440) -> charges refill back to 3.
	_ = jokerAdvanceTo(ar, fc, now+7440)
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges.Available != 3 || cs.NextCharge.Active {
		t.Fatalf("expected E recharged to 3 with inactive NextCharge, got avail=%d active=%v", cs.Charges.Available, cs.NextCharge.Active)
	}
}

func TestJokerSpaceSoulTearMovementCleanseAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupJokerArena(t, nil)
	now := fc.Now().UnixMilli()

	// Cast Space (slot 2) at enemy 76px away.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)

	// Advance 100ms for projectile impact (~40px contact / 800px/s).
	_ = jokerAdvanceTo(ar, fc, now+100)
	if !p2.HasBuff(451302, now+100) {
		t.Fatalf("expected delay parasite buff 451302 after Space hit")
	}

	// Pause/ShiftAll by +5000ms before 451302 expires and tearStart fires.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	shiftedNow := fc.Now().UnixMilli()

	// Advance 460ms (total 560ms since hit -> past 500ms delay) -> 345303 soul tear active.
	_ = jokerAdvanceTo(ar, fc, shiftedNow+460)
	curNow := fc.Now().UnixMilli()
	if !p2.HasBuff(345303, curNow) {
		t.Fatalf("expected soul tear buff 345303 after shifted 500ms delay")
	}

	// Move enemy via C501 (direction 2 = +24,+0 or direction 3 = +24,+0; walk multiple steps).
	hpBeforeMove := p2.HP
	for i := 0; i < 4; i++ {
		tStep := fc.Now().UnixMilli()
		ar.HandleInput(p2.ID, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
			X: uint16(p2.Position.X), Y: uint16(p2.Position.Y), Direction: 3, SceneID: ar.SceneID,
		}), tStep)
		_ = jokerAdvanceTo(ar, fc, tStep+200)
	}
	if p2.HP.Cmp(hpBeforeMove) >= 0 {
		t.Fatalf("expected soul tear true damage when enemy moved >=24px (before=%s after=%s)", hpBeforeMove.String(), p2.HP.String())
	}

	// Cleanse removes 345303 and halts subsequent tear ticks.
	p2.Cleanse(ar, fc.Now().UnixMilli())
	hpAfterCleanse := p2.HP
	tCleanse := fc.Now().UnixMilli()
	ar.HandleInput(p2.ID, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
		X: uint16(p2.Position.X), Y: uint16(p2.Position.Y), Direction: 3, SceneID: ar.SceneID,
	}), tCleanse)
	_ = jokerAdvanceTo(ar, fc, tCleanse+300)
	if p2.HP.Cmp(hpAfterCleanse) != 0 {
		t.Fatalf("expected no tear damage after Cleanse, before=%s after=%s", hpAfterCleanse.String(), p2.HP.String())
	}
}

func TestJokerRCloneBlinkImmediateStopStealthAndOnDeathExplosion(t *testing.T) {
	ar, fc, p1, p2 := setupJokerArena(t, nil)
	now := fc.Now().UnixMilli()

	// Move p2 right next to Joker's cast origin so clone explosion hits p2.
	p2.Position = geometry.IntPoint{X: p1.Position.X + 60, Y: p1.Position.Y}

	// Cast R (slot 10) blinking away from p2.
	rawPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p1.Position.X - 200), DY: int16(p1.Position.Y),
	}), now)

	// Verify ImmediatePositions converts R blink MoveEvent (kind=5, direction=8, speed=0) to S1554 NotifyStopMove.
	post := arena.ImmediatePositions(rawPkts, ar.SceneID)
	hasStopMove := false
	hasSpawnObj := false
	var cloneID int
	for _, pkt := range post {
		if pkt.MsgID == protocol.MsgSBattleStopMove {
			ev, err := arena.DecodeStopMove(pkt.Payload)
			if err == nil && ev.Owner == uint32(p1.ID) && ev.X == int16(p1.Position.X) {
				hasStopMove = true
			}
		}
		if pkt.MsgID == protocol.MsgSBattleSpawnObj {
			ev, err := arena.DecodeSpawnObject(pkt.Payload)
			if err == nil && ev.TemplateID == 451401 && ev.OwnerID == uint32(p1.ID) {
				hasSpawnObj = true
				cloneID = int(ev.ObjectID)
			}
		}
	}
	if !hasStopMove {
		t.Fatalf("expected ImmediatePositions to emit S1554 NotifyStopMove for Joker R blink (Direction=8)")
	}
	if !hasSpawnObj || cloneID == 0 {
		t.Fatalf("expected S1556 spawn packet with template 451401 for Joker clone")
	}

	clone, ok := ar.Actor(cloneID)
	if !ok || !clone.Alive || clone.NPCTemplateID != 451401 {
		t.Fatalf("expected live Joker clone actor with NPCTemplateID 451401")
	}

	// Verify stealth buff 451403 makes Joker untargetable until revealed by true sight (buff type 32) or attack cast.
	if !p1.IsUntargetable(ar, now) {
		t.Fatalf("expected Joker untargetable after R stealth")
	}
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 32, EffectType: 32, SourceID: p2.ID, DurationMS: 300, HasDuration: true}, now+50)
	if p1.IsUntargetable(ar, now+50) {
		t.Fatalf("expected true sight (EffectType 32) to reveal Joker")
	}
	_ = jokerAdvanceTo(ar, fc, now+400)
	if !p1.IsUntargetable(ar, now+400) {
		t.Fatalf("expected Joker untargetable again after true sight expires")
	}

	// Basic attack (C510) breaks stealth immediately.
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+420)
	if p1.HasBuff(451403, now+420) || p1.IsUntargetable(ar, now+420) {
		t.Fatalf("expected C510 basic attack to break R stealth")
	}

	// Damage Joker and test clone OnDamage >= 8% max HP triggers _proc.
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(500), arena.DamageOptions{School: combatmath.SchoolTrue}, now+440)
	hpBeforeCloneDmg := p1.HP
	rCDBefore := p1.CooldownEnd(10)
	tenPct := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Mul(tenPct, clone.MaxHP, pycompat.MustDecimal("0.10"))
	_, _ = p2.Damage(ar, clone, tenPct, arena.DamageOptions{School: combatmath.SchoolTrue}, now+460)
	if p1.HP.Cmp(hpBeforeCloneDmg) <= 0 {
		t.Fatalf("expected clone taking >=8%% maxHP to trigger owner heal")
	}
	if p1.CooldownEnd(10) >= rCDBefore {
		t.Fatalf("expected clone taking >=8%% maxHP to reduce owner R CD")
	}

	// Kill clone early -> clone must explode via OnDeath (clone.Alive == false before area damage runs) and emit 451411 + Removed.
	p2HPBeforeBoom := p2.HP
	_, _ = p2.Damage(ar, clone, clone.MaxHP, arena.DamageOptions{School: combatmath.SchoolTrue}, now+800)
	endPkts := jokerAdvanceTo(ar, fc, now+820)
	if clone.Alive {
		t.Fatalf("expected clone dead after lethal damage")
	}
	if p2.HP.Cmp(p2HPBeforeBoom) >= 0 {
		t.Fatalf("expected clone death explosion (2.7 * iAttack) to damage nearby enemy")
	}
	found451411 := false
	foundRemoved := false
	for _, pkt := range endPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err != nil {
				continue
			}
			for _, sk := range su.Skills {
				if sk.SkillID == 451411 && sk.Owner == uint32(clone.ID) {
					found451411 = true
				}
			}
			for _, rid := range su.Removed {
				if rid == uint32(clone.ID) {
					foundRemoved = true
				}
			}
		}
	}
	if !found451411 || !foundRemoved {
		t.Fatalf("expected skill 451411 (%v) and Removed (%v) on clone death", found451411, foundRemoved)
	}
}
