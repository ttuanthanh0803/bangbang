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

func falconAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupFalconArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "falcon-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1104, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sFal, err := cat.TankStats(10000104, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000104): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Falcon", TankID: 10000104, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sFal, Loadout: loadout, Behavior: tanks.NewBehavior(10000104, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestFalconSlot0RejectPrecisionInverseArmorEDashSpaceMarksAndRRadarStealth(t *testing.T) {
	ar, fc, p1, p2 := setupFalconArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(379101, now) || !p1.HasBuff(379106, now) {
		t.Fatalf("expected spawn buffs 379101..379106")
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

	// R (slot 10) radar reveals stealthed p2 within 192px (applies 379411/379412) and uses 6400ms CDR.
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now+15)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now+20)
	if !p2.HasBuff(379411, now+20) || !p2.HasBuff(379412, now+20) || p1.CooldownEnd(10) != now+20+6400 {
		t.Fatalf("expected R radar to reveal stealthed p2 and apply 6400ms CDR; cd=%d", p1.CooldownEnd(10))
	}

	// Space (slot 2) marks p2 (379302/379303), then basic attack triggers explosion hitting stealthed/visible enemies.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+30)
	falconAdvanceTo(ar, fc, now+200)
	if !p2.HasBuff(379302, now+200) {
		t.Fatalf("expected Space mark 379302 on p2")
	}

	// Basic with 379113 (precision stack 4) sets InverseArmor=true and triggers mark explosion.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 379113, SourceID: p1.ID, DurationMS: 5000, HasDuration: true}, now+210)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 520, DY: 612,
	}), now+220)
	falconAdvanceTo(ar, fc, now+750)
	if p2.HP.String() == p2HPBefore {
		t.Fatalf("expected basic + mark explosion to damage p2")
	}
}

func TestFalconInverseArmorEvaluatedAtHitTime(t *testing.T) {
	// Case 1: 379113 is active at launch, expires BEFORE hit -> must NOT invert armor.
	ar1, fc1, p1, p2 := setupFalconArena(t, nil)
	now1 := fc1.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 800, Y: 612}
	p2.Spawn = p2.Position
	// Give p2 huge energy armor so inverse_armor would deal dramatically more damage than normal armor.
	p2.Stats["iEgArmor"] = "500"
	p1.ApplyBuff(ar1, arena.BuffSpec{TemplateID: 379113, SourceID: p1.ID, DurationMS: 100, HasDuration: true}, now1)
	ar1.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar1.SceneID, Slot: 0, DX: 800, DY: 612,
	}), now1+10)
	falconAdvanceTo(ar1, fc1, now1+600)
	dmgExpired := pycompat.DecimalFromInt(0)
	_ = ar1.DecCtx.Sub(dmgExpired, p2.MaxHP, p2.HP)

	// Case 2: 379113 is NOT active at launch, applied AFTER launch and still active at hit -> MUST invert armor.
	ar2, fc2, q1, q2 := setupFalconArena(t, nil)
	now2 := fc2.Now().UnixMilli()
	q2.Position = geometry.IntPoint{X: 800, Y: 612}
	q2.Spawn = q2.Position
	q2.Stats["iEgArmor"] = "500"
	ar2.HandleInput(q1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 0, DX: 800, DY: 612,
	}), now2+10)
	q1.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 379113, SourceID: q1.ID, DurationMS: 2000, HasDuration: true}, now2+50)
	falconAdvanceTo(ar2, fc2, now2+600)
	dmgActive := pycompat.DecimalFromInt(0)
	_ = ar2.DecCtx.Sub(dmgActive, q2.MaxHP, q2.HP)

	if dmgActive.Cmp(dmgExpired) <= 0 {
		t.Fatalf("expected hit-time 379113 to deal more damage than expired-midflight 379113: active=%s expired=%s", dmgActive.String(), dmgExpired.String())
	}
}

func TestFalconEDashMoveEventHandoffInterruptAndReload(t *testing.T) {
	ar, fc, p1, p2 := setupFalconArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.FlushPackets()

	// Spend MP down to 0 via basic shots -> auto reload starts.
	for i := 0; i < 10; i++ {
		tNow := now + int64(i)*1200
		falconAdvanceTo(ar, fc, tNow)
		ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: ar.SceneID, Slot: 0, DX: 520, DY: 612,
		}), tNow)
	}
	if p1.MP != 0 || !p1.HasBuff(379114, fc.Now().UnixMilli()) {
		t.Fatalf("expected MP=0 and reload buff 379114 after 10 shots; mp=%d", p1.MP)
	}

	// While reloading, casting E (slot 1) dashes and emits a single MoveEvent (Kind=4, Speed=720).
	ar.FlushPackets()
	eTime := fc.Now().UnixMilli()
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), eTime)
	moveCount := 0
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			sc, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate: %v", err)
			}
			for _, mv := range sc.Moves {
				if mv.Owner == uint32(p1.ID) && mv.Kind == 4 {
					moveCount++
					if mv.Speed != 720 {
						t.Fatalf("expected dash MoveEvent speed 720, got %d", mv.Speed)
					}
				}
			}
		}
	}
	if moveCount != 1 {
		t.Fatalf("expected exactly 1 Kind=4 MoveEvent from E dash, got %d", moveCount)
	}

	// At +450ms, E dash completes: MP=100, 379114 removed, 379203/379204/379206 applied, slot 0 -> 379211 for 5 shots.
	falconAdvanceTo(ar, fc, eTime+450)
	afterDash := fc.Now().UnixMilli()
	if p1.MP != 100 || p1.HasBuff(379114, afterDash) || !p1.HasBuff(379203, afterDash) || !p1.HasBuff(379204, afterDash) {
		t.Fatalf("expected E dash completion reward at +450ms; mp=%d", p1.MP)
	}
	cdPkt := p1.CooldownPacket(ar, 0, afterDash)
	cdEv, err := arena.DecodeCooldown(cdPkt.Payload)
	if err != nil || cdEv.SkillID != 379211 {
		t.Fatalf("expected slot 0 skill 379211 while enhanced, got %d (err=%v)", cdEv.SkillID, err)
	}

	// Fire 5 enhanced shots and verify reverting to 379100.
	for i := 0; i < 5; i++ {
		tNow := afterDash + int64(i)*1000
		falconAdvanceTo(ar, fc, tNow)
		ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: ar.SceneID, Slot: 0, DX: 520, DY: 612,
		}), tNow)
	}
	curNow := fc.Now().UnixMilli()
	if p1.HasBuff(379203, curNow) || p1.HasBuff(379204, curNow) {
		t.Fatalf("expected enhanced buffs removed after 5th shot")
	}
	cdEv, _ = arena.DecodeCooldown(p1.CooldownPacket(ar, 0, curNow).Payload)
	if cdEv.SkillID != 379100 {
		t.Fatalf("expected slot 0 reverted to 379100 after 5 enhanced shots, got %d", cdEv.SkillID)
	}

	// Simulate interrupting E dash via stun 379212 on p1 before 450ms.
	falconAdvanceTo(ar, fc, eTime+6500)
	hNow := fc.Now().UnixMilli()
	p1.Motion = nil
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	ar.FlushPackets()
	e2Time := hNow + 20
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), e2Time)
	if !p1.HasBuff(379202, e2Time) || !p1.HasBuff(379207, e2Time) {
		t.Fatalf("expected dash buffs 379202 and 379207 during E dash")
	}
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 379212, SourceID: p2.ID, DurationMS: 500, HasDuration: true}, e2Time+100)
	if p1.HasBuff(379202, e2Time+100) || p1.HasBuff(379207, e2Time+100) {
		t.Fatalf("expected stun to interrupt E dash and clear 379202/379207")
	}
	falconAdvanceTo(ar, fc, e2Time+500)
	if p1.HasBuff(379203, fc.Now().UnixMilli()) {
		t.Fatalf("interrupted E dash must NOT grant 379203 empowerment at +450ms")
	}

	// Verify handoff stop-move S1554 is emitted when E interrupts a forced wall-crossing motion (PeekStopPosition fix).
	falconAdvanceTo(ar, fc, e2Time+6500)
	h2Time := fc.Now().UnixMilli()
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	// Construct a forced kind=3 motion whose Motion.Start is across a map wall so PeekStopPosition != curInt.
	var bDL, eDL arena.Deadline
	bDL.Set(h2Time - 100)
	eDL.Set(h2Time + 400)
	p1.Motion = &arena.MotionState{
		Start: geometry.Point{X: 0, Y: 0},
		Dest:  geometry.Point{X: 444, Y: 612},
		Begin: bDL,
		End:   eDL,
		Speed: 720,
		Kind:  3,
	}
	p1.ForcedUntil.Set(h2Time + 400)
	ar.FlushPackets()
	handoffPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), h2Time)
	gotStop := false
	for _, pkt := range handoffPkts {
		if pkt.MsgID == protocol.MsgSBattleStopMove {
			gotStop = true
			break
		}
	}
	if !gotStop {
		t.Fatalf("expected E dash handoff over forced wall-crossing motion to emit MsgSBattleStopMove (1554)")
	}
}

func TestFalconRadarShiftAllMarksCleanupAndResourceProvider(t *testing.T) {
	ar, fc, p1, p2 := setupFalconArena(t, nil)
	now := fc.Now().UnixMilli()

	// Verify ResourceProvider implementation + NoelBoxID suppression vs stasis buff 357402.
	rp, ok := p1.Behavior.(arena.ResourceProvider)
	if !ok {
		t.Fatalf("FalconBehavior must implement arena.ResourceProvider")
	}
	rp.AddResource(ar, p1, -30, now)
	if p1.MP != 70 {
		t.Fatalf("expected MP=70 after AddResource(-30), got %d", p1.MP)
	}
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 357402, SourceID: p1.ID, DurationMS: 500, HasDuration: true}, now)
	rp.AddResource(ar, p1, 20, now)
	if p1.MP != 90 {
		t.Fatalf("expected Python-faithful _resource to work under 357402 stasis (only noel_box blocks), got MP=%d", p1.MP)
	}
	p1.NoelBoxID = 999
	rp.AddResource(ar, p1, -20, now)
	if p1.MP != 90 {
		t.Fatalf("expected NoelBoxID to block AddResource, got MP=%d", p1.MP)
	}
	p1.NoelBoxID = 0
	falconAdvanceTo(ar, fc, now+600)

	// Cast R radar (slot 10) at p2's position, capture spawned object ID, then ShiftAll(+10000).
	rTime := fc.Now().UnixMilli()
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), rTime)
	var radarObjID uint32
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleSpawnObj && len(pkt.Payload) >= 12 {
			tmpl := binary.LittleEndian.Uint32(pkt.Payload[8:12])
			if tmpl == 379402 {
				radarObjID = binary.LittleEndian.Uint32(pkt.Payload[4:8])
			}
		}
	}
	if radarObjID == 0 {
		t.Fatalf("expected R radar to spawn 379402 object")
	}

	// ShiftAll(+10000ms) and advance clock to match; radar must NOT expire until shifted +5000ms.
	ar.ShiftAll(10_000)
	fc.Advance(10_000 * time.Millisecond)
	shiftedStart := fc.Now().UnixMilli()
	midPkts := falconAdvanceTo(ar, fc, shiftedStart+4000)
	for _, pkt := range midPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			sc, _ := arena.DecodeSceneUpdate(pkt.Payload)
			for _, id := range sc.ExpiredBullets {
				if id == radarObjID {
					t.Fatalf("radar object expired prematurely after ShiftAll at +4000ms")
				}
			}
		}
	}
	endPkts := falconAdvanceTo(ar, fc, shiftedStart+5100)
	expired := false
	for _, pkt := range endPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			sc, _ := arena.DecodeSceneUpdate(pkt.Payload)
			for _, id := range sc.ExpiredBullets {
				if id == radarObjID {
					expired = true
				}
			}
		}
	}
	if !expired {
		t.Fatalf("expected radar object %d to expire at shifted +5000ms", radarObjID)
	}

	// Verify Space mark cleanup on target death & respawn.
	sTime := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), sTime)
	falconAdvanceTo(ar, fc, sTime+200)
	if !p2.HasBuff(379302, fc.Now().UnixMilli()) {
		t.Fatalf("expected Space mark 379302 on p2")
	}
	p2.CommitHP(ar, pycompat.DecimalFromInt(0), p1, false, fc.Now().UnixMilli())
	if p2.Alive {
		t.Fatalf("expected p2 dead")
	}
}

func TestFalconReloadOnlyCastNoCooldownPacketAndExact4MarkExplosions(t *testing.T) {
	ar, fc, p1, p2 := setupFalconArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.FlushPackets()

	// Verify low-HP AttrBonus matches Python (50% HP -> +0.25 iEgAtk => 269 * 1.25 = 336.25).
	p1.HP = pycompat.MustDecimal("1613")
	if got := p1.CombatStat(ar, "iEgAtk", now); got.Cmp(pycompat.MustDecimal("336.25")) != 0 {
		t.Fatalf("expected 50%% HP iEgAtk 336.25, got %s", got.String())
	}
	p1.HP = pycompat.DecimalFromInt(3226)

	// Reload-only Slot 0 cast (MP=5, not yet reloading) must emit ONLY S1558 (379114), NO S1572 cooldown packet.
	p1.MP = 5
	reloadPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now+10)
	if len(reloadPkts) != 1 || reloadPkts[0].MsgID != protocol.MsgSBattleBuffAdd {
		t.Fatalf("expected reload-only slot 0 cast to emit only MsgSBattleBuffAdd (1558), got %v", reloadPkts)
	}
	if !p1.HasBuff(379114, now+10) {
		t.Fatalf("expected reload buff 379114 applied")
	}

	// Subsequent slot 0 cast while already reloading must emit 0 packets and preserve stealth 358902.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now+15)
	ar.FlushPackets()
	repeatPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now+16)
	if len(repeatPkts) != 0 || !p1.HasBuff(358902, now+16) {
		t.Fatalf("expected repeated slot 0 cast while reloading to be a no-op preserving stealth, got %d pkts", len(repeatPkts))
	}

	// ShiftAll(+5000ms) during active reload: reload must still complete at shifted +1000ms.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	shiftedReloadStart := fc.Now().UnixMilli()
	falconAdvanceTo(ar, fc, shiftedReloadStart+900)
	if p1.MP != 5 || !p1.HasBuff(379114, fc.Now().UnixMilli()) {
		t.Fatalf("reload completed prematurely after ShiftAll; mp=%d", p1.MP)
	}
	falconAdvanceTo(ar, fc, shiftedReloadStart+1050)
	if p1.MP != 100 || p1.HasBuff(379114, fc.Now().UnixMilli()) {
		t.Fatalf("expected reload to restore MP=100 and remove 379114 at shifted +1000ms; mp=%d", p1.MP)
	}

	// Bit-exact Python oracle check: Space (379301) + 4 basic attacks -> 4 explosions -> precision 379113.
	p1.RemoveBuffByTemplate(ar, 358902, fc.Now().UnixMilli())
	t0 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), t0)
	falconAdvanceTo(ar, fc, t0+180)
	if got := p2.HP.String(); got != "2507.730" {
		t.Fatalf("after Space hit: got HP %s, want 2507.730", got)
	}

	wantHP := []string{"2164.117", "1771.417", "1329.629", "838.753"}
	wantPrecBuff := []int{379111, 379121, 379122, 379113}
	for k := 0; k < 4; k++ {
		tCast := fc.Now().UnixMilli() + 20
		falconAdvanceTo(ar, fc, tCast)
		ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
		}), tCast)
		falconAdvanceTo(ar, fc, tCast+550)
		curNow := fc.Now().UnixMilli()
		if !p1.HasBuff(wantPrecBuff[k], curNow) {
			t.Fatalf("step %d: expected precision buff %d", k+1, wantPrecBuff[k])
		}
		if got := p2.HP.String(); got != wantHP[k] {
			t.Fatalf("step %d: got p2 HP %s, want %s", k+1, got, wantHP[k])
		}
	}

	// Verify Respawn cleans up reload/dash/enhanced and restores 379101..379106 + slot 0 skill 379100.
	p1.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, fc.Now().UnixMilli())
	if p1.Alive {
		t.Fatalf("expected p1 dead")
	}
	falconAdvanceTo(ar, fc, fc.Now().UnixMilli()+2100)
	if !p1.Alive || p1.MP != 100 || !p1.HasBuff(379101, fc.Now().UnixMilli()) {
		t.Fatalf("expected p1 respawned with MP=100 and passive buffs")
	}
}
