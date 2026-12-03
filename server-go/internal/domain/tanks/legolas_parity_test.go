package tanks_test

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func legolasAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupLegolasArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "legolas-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1041, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sLegolas, err := cat.TankStats(10000041, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000041): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Legolas", TankID: 10000041, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sLegolas, Loadout: loadout, Behavior: tanks.NewBehavior(10000041, cat),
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

func TestLegolasBehaviorCapabilitiesChargeRegenAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupLegolasArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("LegolasBehavior must implement HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := p1.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}
	if cs, ok := p1.Cooldowns.Get(1); !ok || cs.Charges == nil || cs.Charges.Available != 3 {
		t.Fatalf("expected initial E charges == 3, got %+v", cs)
	}
	cp, ok := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if !ok {
		t.Fatalf("LegolasBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 1 (E) -> charge skill inter-cast CD stays 1000ms, charge regen gets 20% CDR (6000ms -> 4800ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+1000 {
		t.Fatalf("expected charge-skill slot 1 inter-cast CD (%d), got %d", now+1000, cdEnd)
	}
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges == nil || cs.Charges.Available != 2 || cs.NextCharge.AtMS != now+4800 {
		t.Fatalf("expected 2 charges and NextCharge %d, got charges=%v next=%d", now+4800, cs.Charges, cs.NextCharge.AtMS)
	}

	// Slot 10 (R) -> IsReady() == true during 200ms windup, 20% crystal CDR (10000ms -> 8000ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Legolas IsReady() == true during R windup")
	}
	if cdEnd := p1.CooldownEnd(10); cdEnd != now+100+8000 {
		t.Fatalf("expected 20%% crystal CDR on slot 10 (%d), got %d", now+100+8000, cdEnd)
	}
	_ = legolasAdvanceTo(ar, fc, now+4900)
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges.Available != 3 {
		t.Fatalf("expected E charge regen back to 3 after 4800ms, got %d", cs.Charges.Available)
	}
}

type legolasTestWaterAndAbsorbBehavior struct {
	arena.BaseBehavior
	water  []geometry.Rect
	absorb bool
}

func (b *legolasTestWaterAndAbsorbBehavior) WaterWallRects(_ int64) []geometry.Rect {
	return b.water
}

func (b *legolasTestWaterAndAbsorbBehavior) AbsorbProjectile(_ *arena.Arena, _ *arena.TankActor, _ *arena.FlightProjectile, _, _ geometry.Point, _, _ int64) bool {
	return b.absorb
}

func legolasSceneUpdatesFromPackets(t *testing.T, pkts []arena.Packet) []arena.SceneUpdate {
	t.Helper()
	var out []arena.SceneUpdate
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate: %v", err)
			}
			out = append(out, su)
		}
	}
	return out
}

func TestLegolasBasicMarkStackingDetonateLifestealAndBlast(t *testing.T) {
	ar, fc, p1, p2 := setupLegolasArena(t, nil)
	now := fc.Now().UnixMilli()

	// Spawn a second enemy within 144px of p2 to verify stage-3 mark_blast AoE.
	sEnemy, _ := ar.Catalog.TankStats(10000019, 5, 0)
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy3", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 520, Y: 700},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, ar.Catalog),
	})
	ar.AddActor(p3, now)

	// 1st basic attack (C510) -> stage 1 mark (315101) + self speed buff (315121).
	// Absent marks 315102/315103 must not bump BuffVersion.
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	_ = legolasAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()
	if !p2.HasBuff(315101, now) || p2.HasBuff(315102, now) || p2.HasBuff(315103, now) {
		t.Fatalf("expected stage 1 mark 315101 on p2")
	}
	if p2.BuffVersion(315102) != 0 || p2.BuffVersion(315103) != 0 {
		t.Fatalf("absent mark versions bumped unexpectedly: 315102=%d 315103=%d", p2.BuffVersion(315102), p2.BuffVersion(315103))
	}
	if !p1.HasBuff(315121, now) {
		t.Fatalf("expected self speed buff 315121 on basic hit")
	}

	// Damage p1 slightly to verify stage-1 detonate lifesteal via E (315201).
	p1.HP = pycompat.MustDecimal("100")
	hpBefore := p1.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	_ = legolasAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()
	if p2.HasBuff(315101, now) || !p2.HasBuff(315112, now) {
		t.Fatalf("expected mark 315101 detonated and 315112 visual applied")
	}
	if p1.HP.Cmp(pycompat.MustDecimal(hpBefore)) <= 0 {
		t.Fatalf("expected stage-1 mark detonation to heal Legolas, hp %s -> %s", hpBefore, p1.HP.String())
	}

	// Stack 3 basic attacks to reach stage 3 mark (315103), then detonate with E -> spawns 315104 mark_blast.
	for i := 0; i < 3; i++ {
		if cdEnd := p1.CooldownEnd(0); cdEnd > now {
			_ = legolasAdvanceTo(ar, fc, cdEnd)
			now = fc.Now().UnixMilli()
		}
		ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
			DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
		}), now)
		_ = legolasAdvanceTo(ar, fc, now+300)
		now = fc.Now().UnixMilli()
	}
	if !p2.HasBuff(315103, now) {
		t.Fatalf("expected stage 3 mark 315103 after 3 basic hits")
	}
	p1.HP = pycompat.MustDecimal("100")
	p3HPBefore := p3.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	pkts := legolasAdvanceTo(ar, fc, now+500)
	// mark_blast (315104) runs 400ms after E hit, damaging p2 and p3 and healing p1.
	if p3.HP.Cmp(pycompat.MustDecimal(p3HPBefore)) >= 0 {
		t.Fatalf("expected stage-3 mark_blast AoE to damage nearby enemy p3, %s -> %s", p3HPBefore, p3.HP.String())
	}
	if p1.HP.Cmp(pycompat.MustDecimal("100")) <= 0 {
		t.Fatalf("expected stage-3 mark_blast to lifesteal onto p1, got %s", p1.HP.String())
	}
	foundRemoved := false
	for _, su := range legolasSceneUpdatesFromPackets(t, pkts) {
		if len(su.Removed) > 0 {
			foundRemoved = true
		}
	}
	if !foundRemoved {
		t.Fatalf("expected mark_blast 315104 object to be removed after detonation")
	}
}

func TestLegolasEPierceDoubleHitPushSingleMoveAndStopPosition(t *testing.T) {
	ar, fc, p1, p2 := setupLegolasArena(t, nil)
	now := fc.Now().UnixMilli()

	// Make p2 another Legolas winding up R so we can verify pushTarget interrupts it and preserves PeekStopPosition.
	sLeg, _ := ar.Catalog.TankStats(10000041, 5, 0)
	p2.TankID = 10000041
	p2.Stats = sLeg
	p2.Behavior = tanks.NewBehavior(10000041, ar.Catalog)
	p2.Behavior.OnSpawn(ar, p2, now)

	// Add enemy p3 behind p2 to verify piercing E hits both.
	sEnemy, _ := ar.Catalog.TankStats(10000019, 5, 0)
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy3", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, ar.Catalog),
	})
	ar.AddActor(p3, now)

	// First E -> hits p2 and p3, applies 315203.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	_ = legolasAdvanceTo(ar, fc, now+300)
	now = fc.Now().UnixMilli()
	if !p2.HasBuff(315203, now) || !p3.HasBuff(315203, now) {
		t.Fatalf("expected piercing E to mark both p2 and p3 with 315203")
	}

	// Put p2 into R ready windup before 2nd E hits.
	ar.HandleInput(p2.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now+800)
	if r, ok := p2.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected p2 IsReady() == true before E knockback")
	}

	// Second E within 5s -> removes 315203, interrupts p2's R, and pushes p2 with exactly ONE MoveEvent (Kind=3, Dir=8).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+820)
	pkts := legolasAdvanceTo(ar, fc, now+1200)

	if r, _ := p2.Behavior.(interface{ IsReady() bool }); r.IsReady() {
		t.Fatalf("expected 2nd E knockback to interrupt p2's R windup")
	}
	pushMoves := 0
	foundInterrupt := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt && len(pkt.Payload) >= 8 {
			if binary.LittleEndian.Uint32(pkt.Payload[:4]) == uint32(p2.ID) {
				foundInterrupt = true
			}
		}
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate: %v", err)
			}
			for _, mv := range su.Moves {
				if mv.Owner == uint32(p2.ID) && mv.Kind == 3 {
					pushMoves++
					if mv.Direction != 8 || mv.Speed != 720 {
						t.Fatalf("unexpected push MoveEvent: %+v", mv)
					}
				}
			}
		}
	}
	if !foundInterrupt {
		t.Fatalf("expected S1583 interrupt packet for p2")
	}
	if pushMoves != 1 {
		t.Fatalf("expected exactly 1 MoveEvent (Kind=3) for pushTarget, got %d", pushMoves)
	}
	if p2.Position.X <= 520 {
		t.Fatalf("expected p2 pushed right from 520, got %+v", p2.Position)
	}
}

func TestLegolasSpaceRootFieldAndRWingupInterruptShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupLegolasArena(t, nil)
	now := fc.Now().UnixMilli()

	// Space (slot 2) -> blows on p2, spawns 315303 (200ms) -> 315304 (2000ms root).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	_ = legolasAdvanceTo(ar, fc, now+400)
	now = fc.Now().UnixMilli()
	if !p2.HasBuff(315305, now) || !p2.Blocked(ar, "move", now) {
		t.Fatalf("expected Space 315305 root active on p2 at +400ms")
	}
	_ = legolasAdvanceTo(ar, fc, now+2100)
	now = fc.Now().UnixMilli()
	if p2.HasBuff(315305, now) {
		t.Fatalf("expected Space 315305 root to expire after 2000ms")
	}

	// R (slot 10) windup + interrupt clears ready & prevents rain_cast.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if !p1.Blocked(ar, "attack", now) {
		t.Fatalf("expected Legolas blocked during R windup")
	}
	p1.Behavior.Interrupt(ar, p1, "stun", now+50)
	if r, _ := p1.Behavior.(interface{ IsReady() bool }); r.IsReady() {
		t.Fatalf("expected IsReady() == false after Interrupt")
	}
	hpBefore := p2.HP.String()
	_ = legolasAdvanceTo(ar, fc, now+2000)
	now = fc.Now().UnixMilli()
	if p2.HP.String() != hpBefore {
		t.Fatalf("interrupted R still dealt damage: %s -> %s", hpBefore, p2.HP.String())
	}

	// Wait for R cooldown (10000ms), cast R cleanly, and ShiftAll(5000) mid-rain.
	_ = legolasAdvanceTo(ar, fc, now+9000)
	now = fc.Now().UnixMilli()
	// Put a stage-1 mark on p2 first to verify rain_cast detonates it before rain starts.
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	_ = legolasAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()
	if !p2.HasBuff(315101, now) {
		t.Fatalf("expected mark 315101 before R")
	}

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	_ = legolasAdvanceTo(ar, fc, now+220)
	now = fc.Now().UnixMilli()
	if p2.HasBuff(315101, now) {
		t.Fatalf("expected R rain_cast to detonate existing mark at +200ms")
	}

	// Pause/ShiftAll by 5000ms while rain_start (500ms) is pending.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	now = fc.Now().UnixMilli()
	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields failed mid-rain: %v", err)
	}
	hpBeforeRain := p2.HP.String()
	_ = legolasAdvanceTo(ar, fc, now+3600)
	now = fc.Now().UnixMilli()
	if p2.HP.Cmp(pycompat.MustDecimal(hpBeforeRain)) >= 0 {
		t.Fatalf("expected 4 rain ticks after ShiftAll to damage p2, %s -> %s", hpBeforeRain, p2.HP.String())
	}
	if !p2.HasBuff(315405, now-100) {
		t.Fatalf("expected rain slow 315405 during final rain tick")
	}
}

func TestLegolasFlightWaterWallAndProjectileAbsorber(t *testing.T) {
	// 1. Water wall blocks Legolas E (315201) before hitting p2 behind the wall.
	ar, fc, p1, p2 := setupLegolasArena(t, nil)
	now := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 700, Y: 612}
	sWall, _ := ar.Catalog.TankStats(10000019, 5, 0)
	wallBeh := &legolasTestWaterAndAbsorbBehavior{
		water: []geometry.Rect{{Left: 560, Top: 560, Right: 600, Bottom: 660}},
	}
	wallActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Water", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 580, Y: 500},
		Stats: sWall, Behavior: wallBeh,
	})
	ar.AddActor(wallActor, now)

	hpBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	pkts := legolasAdvanceTo(ar, fc, now+500)
	if p2.HP.String() != hpBefore {
		t.Fatalf("expected water wall to block Legolas E before hitting p2, %s -> %s", hpBefore, p2.HP.String())
	}
	expired := false
	for _, su := range legolasSceneUpdatesFromPackets(t, pkts) {
		if len(su.ExpiredBullets) > 0 {
			expired = true
		}
	}
	if !expired {
		t.Fatalf("expected water-blocked Legolas arrow to emit ExpiredBullets")
	}

	// 2. ProjectileAbsorber intercepts Legolas basic arrow (315100) with ExpiredBullets.
	wallBeh.water = nil
	wallBeh.absorb = true
	now = fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	pkts2 := legolasAdvanceTo(ar, fc, now+300)
	if p2.HP.String() != hpBefore {
		t.Fatalf("expected ProjectileAbsorber to absorb Legolas basic arrow")
	}
	expired2 := false
	for _, su := range legolasSceneUpdatesFromPackets(t, pkts2) {
		if len(su.ExpiredBullets) > 0 {
			expired2 = true
		}
	}
	if !expired2 {
		t.Fatalf("expected absorbed Legolas arrow to emit ExpiredBullets")
	}
}

func TestLegolasGuild3300AndKakashiBorrowedE(t *testing.T) {
	ar, fc, p1, p2 := setupLegolasArena(t, nil)
	now := fc.Now().UnixMilli()

	// Cast 2 E charges so eCount == 1 and eNextCharge is +6000ms.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	_ = legolasAdvanceTo(ar, fc, now+1000)
	now = fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)

	red, ok := p1.Behavior.(arena.ENextChargeReducer)
	if !ok {
		t.Fatalf("LegolasBehavior must implement arena.ENextChargeReducer for Guild skill 3300")
	}
	red.ReduceENextCharge(ar, p1, 10000, now+100)
	p1.Update(ar, now+100)
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges.Available != 2 {
		t.Fatalf("expected Guild 3300 ReduceENextCharge + Update to restore 1 charge (to 2), got %d", cs.Charges.Available)
	}

	// Borrowed mode: SetBorrowedMode(true) isolates OnBulletHit & Cooldowns[1].Charges, and ShiftDeadlines shifts donor timer.
	donor := tanks.NewBehavior(10000041, ar.Catalog)
	bb, ok := donor.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("LegolasBehavior must implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)

	sKakashi, _ := ar.Catalog.TankStats(10000055, 5, 0)
	kakashi := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Kakashi", TankID: 10000055, TankLevel: 5,
		Camp: 1, Position: geometry.IntPoint{X: 444, Y: 650},
		Stats: sKakashi, Behavior: tanks.NewBehavior(10000055, ar.Catalog),
	})
	ar.AddActor(kakashi, now+200)
	kakashi.SetCooldown(1, 330201, 0)
	donor.Cast(ar, kakashi, arena.CastRequest{
		Slot:  1,
		Start: kakashi.Position,
		Dest:  p2.Position,
	}, now+200)
	if cs, _ := kakashi.Cooldowns.Get(1); cs != nil && cs.Charges != nil {
		t.Fatalf("expected borrowed Legolas Cast not to overwrite host Cooldowns[1].Charges, got %+v", cs.Charges)
	}
	// Verify OnBulletHit is suppressed in borrowed mode.
	donor.OnBulletHit(ar, kakashi, p2, &arena.FlightProjectile{
		SkillTemplate:    315100,
		SourceGeneration: kakashi.Generation,
	}, arena.HitOutcome{}, now+250)
	if kakashi.HasBuff(315121, now+250) {
		t.Fatalf("expected borrowed Legolas OnBulletHit to be suppressed")
	}
	// Verify ShiftDeadlines shifts borrowed eNextCharge.
	pktBefore := donor.CooldownPacket(ar, kakashi, 1, now+200)
	if sh, ok := donor.(arena.DeadlineShifter); ok {
		sh.ShiftDeadlines(3000)
	} else {
		t.Fatalf("LegolasBehavior must implement arena.DeadlineShifter for borrowed donor ShiftAll")
	}
	pktAfter := donor.CooldownPacket(ar, kakashi, 1, now+200)
	if pktBefore == nil || pktAfter == nil {
		t.Fatalf("expected non-nil CooldownPacket on borrowed donor")
	}
	cdBefore, _ := arena.DecodeCooldown(pktBefore.Payload)
	cdAfter, _ := arena.DecodeCooldown(pktAfter.Payload)
	if cdAfter.NextChargeMS != cdBefore.NextChargeMS+3000 {
		t.Fatalf("expected borrowed ShiftDeadlines(3000) to shift NextChargeMS %d -> %d, got %d", cdBefore.NextChargeMS, cdBefore.NextChargeMS+3000, cdAfter.NextChargeMS)
	}
}
