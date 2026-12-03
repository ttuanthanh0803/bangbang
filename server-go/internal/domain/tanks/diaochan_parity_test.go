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

func diaoChanAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func diaoChanSceneMoves(t *testing.T, pkts []arena.Packet, ownerID uint32) []arena.MoveEvent {
	t.Helper()
	var moves []arena.MoveEvent
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		su, err := arena.DecodeSceneUpdate(p.Payload)
		if err != nil {
			t.Fatalf("DecodeSceneUpdate: %v", err)
		}
		for _, mv := range su.Moves {
			if mv.Owner == ownerID {
				moves = append(moves, mv)
			}
		}
	}
	return moves
}

func diaoChanSceneFires(t *testing.T, pkts []arena.Packet, skillID uint32) []arena.FireEvent {
	t.Helper()
	var fires []arena.FireEvent
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		su, err := arena.DecodeSceneUpdate(p.Payload)
		if err != nil {
			t.Fatalf("DecodeSceneUpdate: %v", err)
		}
		for _, f := range su.Fires {
			if f.SkillTemplate == skillID {
				fires = append(fires, f)
			}
		}
	}
	return fires
}

func setupDiaoChanArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "diaochan-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1074, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sDC, err := cat.TankStats(10000074, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000074): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "DiaoChan", TankID: 10000074, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sDC, Loadout: loadout, Behavior: tanks.NewBehavior(10000074, cat),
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

func TestDiaoChanSlot0RejectSpaceFansChargeCDRAndRCharm(t *testing.T) {
	ar, fc, p1, p2 := setupDiaoChanArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(348101, now) || !p1.HasBuff(348102, now) {
		t.Fatalf("expected spawn buffs 348101/348102")
	}

	// Rejected slot 0 (start == dest) must NOT fall back to generic basic or break stealth.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	ar.FlushPackets()
	rej := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now+10)
	if len(rej) != 0 || !p1.HasBuff(358902, now+10) || p1.CooldownEnd(0) != 0 {
		t.Fatalf("rejected slot 0 should be no-op")
	}

	// Space (slot 2): 100ms ready (IsReady()==true), charge regen 6400ms CDR, fires 348301 fans + returning 348311.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now+20)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() == true during 100ms Space ready")
	}
	cd := p1.CooldownPacket(ar, 2, now+20)
	dec, err := arena.DecodeCooldown(cd.Payload)
	if err != nil || dec.Count != 2 || dec.NextChargeMS != uint64(now+20+6400) {
		t.Fatalf("unexpected Space cooldown: err=%v dec=%+v", err, dec)
	}
	diaoChanAdvanceTo(ar, fc, now+400)
	if !p2.HasBuff(348313, now+400) {
		t.Fatalf("expected Space fan 348301 to hit and debuff p2 with 348313")
	}

	// R (slot 10): 100ms ready -> 348401 charm 348402 on p2, emitting single Direction=8 MoveEvents (no SetMotion duplicate).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 564, DY: 612,
	}), now+500)
	pkts := diaoChanAdvanceTo(ar, fc, now+900)
	if !p2.HasBuff(348402, now+900) {
		t.Fatalf("expected R kiss 348401 to charm p2 (348402)")
	}
	moves := diaoChanSceneMoves(t, pkts, uint32(p2.ID))
	if len(moves) == 0 {
		t.Fatalf("expected charm move events on p2")
	}
	for _, mv := range moves {
		if mv.Kind == 1 && mv.Direction != 8 {
			t.Fatalf("expected charm MoveEvent Direction=8, got %+v", mv)
		}
	}
	// At most 1 kind=1 MoveEvent per 100ms charm step (4 steps between +700..+900 => <=3 kind=1 moves).
	kind1Count := 0
	for _, mv := range moves {
		if mv.Kind == 1 {
			kind1Count++
		}
	}
	if kind1Count > 3 {
		t.Fatalf("expected at most 1 kind=1 MoveEvent per 100ms charm step, got %d (%+v)", kind1Count, moves)
	}
}

func TestDiaoChanReturningFanShiftAllNoDoubleShift(t *testing.T) {
	ar, fc, p1, p2 := setupDiaoChanArena(t, nil)
	// Move p2 far away so outgoing 348301 reaches max 480px range and spawns returning 348311.
	p2.Position = geometry.IntPoint{X: 1100, Y: 612}
	now := fc.Now().UnixMilli()

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 900, DY: 612,
	}), now+20)

	// Outgoing 348301 fires at now+120, flies 800ms -> expires at now+920 and launches 348311 returning fan.
	pkts := diaoChanAdvanceTo(ar, fc, now+940)
	fires := diaoChanSceneFires(t, pkts, 348311)
	if len(fires) != 3 {
		t.Fatalf("expected 3 returning 348311 fans, got %d", len(fires))
	}

	var retProj *arena.FlightProjectile
	for _, pr := range ar.ActiveProjectiles() {
		if pr.SkillTemplate == 348311 {
			retProj = pr
			break
		}
	}
	if retProj == nil {
		t.Fatalf("expected active 348311 projectile")
	}
	beforeX := retProj.Pos.X

	// Pause/resume clock shift (+5000ms) must shift retProj deadlines ONCE, not twice.
	const shiftMS = int64(5000)
	ar.ShiftAll(shiftMS)
	fc.Advance(time.Duration(shiftMS) * time.Millisecond)

	diaoChanAdvanceTo(ar, fc, fc.Now().UnixMilli()+200)
	if retProj.Pos.X >= beforeX {
		t.Fatalf("expected returning fan to fly left toward DiaoChan (X=%v -> < %v); double-shift sends it backwards", retProj.Pos.X, beforeX)
	}

	// Returning fan finishes around 2000ms (480px / 240px/s), must NOT exceed 5000ms limit.
	diaoChanAdvanceTo(ar, fc, fc.Now().UnixMilli()+2200)
	for _, pr := range ar.ActiveProjectiles() {
		if pr.SkillTemplate == 348311 {
			t.Fatalf("expected returning 348311 fan to expire after returning to DiaoChan, still active at %+v", pr.Pos)
		}
	}
}

func TestDiaoChanEDashFlowersPriorityInterruptAndRespawn(t *testing.T) {
	cat := loadCatalogForTanks(t)
	ar, fc, p1, p2 := setupDiaoChanArena(t, nil)
	now := fc.Now().UnixMilli()

	// Add closer enemy NPC at X=500 (dist=56 vs tank p2 at X=564 dist=120 from start; after 360px dash to 804, p2 is closer too, so put NPC near 804).
	npc := arena.NewTankActor(arena.TankActorConfig{
		ID: 50, Name: "EnemyNPC", TankID: 10000019, TankLevel: 5,
		Camp: 2, IsNPC: true, NPCTemplateID: 2001, Position: geometry.IntPoint{X: 780, Y: 612},
		Stats: p2.Stats, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(npc, now)
	p2.Position = geometry.IntPoint{X: 860, Y: 612} // dist from 804 is 56 (> NPC dist 24), but tank has priority!

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 804, DY: 612,
	}), now+20)

	// Advance past 100ms ready (now+120) so dash starts.
	pkts := diaoChanAdvanceTo(ar, fc, now+140)
	dashMoves := diaoChanSceneMoves(t, pkts, uint32(p1.ID))
	kind3 := 0
	for _, mv := range dashMoves {
		if mv.Kind == 3 {
			kind3++
			if mv.Direction != 8 {
				t.Fatalf("expected E dash MoveEvent Direction=8, got %+v", mv)
			}
		}
	}
	if kind3 != 1 {
		t.Fatalf("expected exactly 1 E dash MoveEvent (no SetMotion duplicate), got %d (%+v)", kind3, dashMoves)
	}
	// Invincibility 348202 lasts 1000ms (from now+120 to now+1120).
	if !p1.HasBuff(348202, now+140) || !p1.DamageImmune(ar, p2, arena.DamageOptions{}, now+700) {
		t.Fatalf("expected 1000ms invincibility buff 348202 during E")
	}

	// First flower spawns at now+320 (200ms after dash start), prioritizing Tank p2 over closer NPC.
	flowerPkts := diaoChanAdvanceTo(ar, fc, now+400)
	flowers := diaoChanSceneFires(t, flowerPkts, 348211)
	if len(flowers) != 1 || flowers[0].DX != int16(p2.Position.X) {
		t.Fatalf("expected first 348211 flower to target tank p2 (%d), got %+v", p2.Position.X, flowers)
	}

	// Verify E 100ms ready interrupt emits 1583 and clears IsReady().
	diaoChanAdvanceTo(ar, fc, now+7000)
	ar.FlushPackets()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 860, DY: 612,
	}), now+7000)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() during R windup")
	}
	p1.Behavior.Interrupt(ar, p1, "cc", now+7020)
	intPkts := ar.FlushPackets()
	saw1583 := false
	for _, pkt := range intPkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(pkt.Payload)
			if err == nil && ev.OwnerID == uint32(p1.ID) && ev.SkillID == 348401 {
				saw1583 = true
			}
		}
	}
	if !saw1583 || p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected 1583 interrupt packet and IsReady()==false, saw1583=%v", saw1583)
	}

	// Verify death & respawn re-applies passive buffs 348101/348102.
	p1.Respawn(ar, now+7500)
	if !p1.HasBuff(348101, now+7500) || !p1.HasBuff(348102, now+7500) {
		t.Fatalf("expected respawn to re-apply passive buffs 348101/348102")
	}
}

func TestDiaoChanFiveMarkDetonationAndBorrowedIsolation(t *testing.T) {
	ar, fc, p1, p2 := setupDiaoChanArena(t, nil)
	p2.MaxHP = pycompat.MustDecimal("10000")
	p2.HP = pycompat.MustDecimal("10000")
	now := fc.Now().UnixMilli()

	// At 120px distance, all 3 Space fans (348301) hit p2 -> 3 marks (348113).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), now+20)
	diaoChanAdvanceTo(ar, fc, now+400)
	if !p2.HasBuff(348113, now+400) {
		t.Fatalf("expected 3 marks (348113) after 3 fan hits")
	}

	// 4th hit via R (348401) -> 4 marks (348114), healing DiaoChan via 25% skill lifesteal.
	p1.HP = pycompat.MustDecimal("1000")
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 564, DY: 612,
	}), now+500)
	diaoChanAdvanceTo(ar, fc, now+900)
	if !p2.HasBuff(348114, now+900) {
		t.Fatalf("expected 4th mark (348114) after R hit")
	}

	// 5th hit via Space fan detonates 348122 + 348123 root (500ms) + true damage.
	diaoChanAdvanceTo(ar, fc, now+3200)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), now+3200)
	diaoChanAdvanceTo(ar, fc, now+3600)
	if !p2.HasBuff(348122, now+3600) || !p2.HasBuff(348123, now+3600) {
		t.Fatalf("expected 5th mark detonation buffs 348122 and 348123")
	}
	if p1.HP.Cmp(pycompat.MustDecimal("1000")) <= 0 {
		t.Fatalf("expected 25%% skill lifesteal to heal DiaoChan above 1000, got %s", p1.HP.String())
	}

	// Borrowed mode (Kakashi borrowing DiaoChan E): SetBorrowedMode(true) suppresses marks & lifesteal.
	ar2, fc2, dBorrowed, enemy := setupDiaoChanArena(t, nil)
	bb, ok := dBorrowed.Behavior.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("expected DiaoChanBehavior to implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)
	dBorrowed.HP = pycompat.MustDecimal("1000")
	bNow := fc2.Now().UnixMilli()
	ar2.HandleInput(dBorrowed.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 564, DY: 612,
	}), bNow+20)
	diaoChanAdvanceTo(ar2, fc2, bNow+600)
	if enemy.HasBuff(348111, bNow+600) {
		t.Fatalf("borrowed DiaoChan E must NOT apply 348111 mark")
	}
	if dBorrowed.HP.Cmp(pycompat.MustDecimal("1000")) != 0 {
		t.Fatalf("borrowed DiaoChan E must NOT lifesteal, HP changed to %s", dBorrowed.HP.String())
	}
}

func TestDiaoChanCheckAbsorbedPreContact(t *testing.T) {
	cat := loadCatalogForTanks(t)
	ar, fc, p1, p2 := setupDiaoChanArena(t, nil)
	// Replace p2 with Aquaman (10000110) positioned 85px off R's path (> 72px contact radius, < 96px Aquaman absorb radius).
	sAqua, err := cat.TankStats(10000110, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000110): %v", err)
	}
	ar.RemoveActor(p2.ID)
	aqua := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Aquaman", TankID: 10000110, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 700, Y: 697},
		Stats: sAqua, Behavior: tanks.NewBehavior(10000110, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(aqua, now)

	// Aquaman Q-dashes 360px horizontally along Y=697 (85px away from DiaoChan's R kiss along Y=612).
	ar.HandleInput(aqua.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 340, DY: 697,
	}), now)
	// DiaoChan fires R kiss along Y=612.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 800, DY: 612,
	}), now+20)

	diaoChanAdvanceTo(ar, fc, now+500)
	if aqua.HasBuff(348402, now+500) {
		t.Fatalf("Aquaman Q dash should absorb 348401 before contact/charm")
	}
	for _, pr := range ar.ActiveProjectiles() {
		if pr.SkillTemplate == 348401 {
			t.Fatalf("expected 348401 to be absorbed and unregistered")
		}
	}
}
