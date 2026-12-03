package tanks_test

import (
	"encoding/binary"
	"encoding/hex"
	"math"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupIronManArena(t *testing.T) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor, *gamedata.Catalog) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap: %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "ironman-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	s1, err := cat.TankStats(10000001, 5, 0)
	if err != nil {
		t.Fatalf("TankStats p1: %v", err)
	}
	s2, err := cat.TankStats(10000001, 5, 0)
	if err != nil {
		t.Fatalf("TankStats p2: %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "IronMan", TankID: 10000001, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: s1, Behavior: tanks.NewBehavior(10000001, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Target", TankID: 10000001, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: s2, Behavior: tanks.NewBehavior(10000001, cat),
	})
	nowMS := fc.Now().UnixMilli()
	ar.AddActor(p1, nowMS)
	ar.AddActor(p2, nowMS)
	ar.FlushPackets()
	return ar, fc, p1, p2, cat
}

func encodeAimRaw(sceneID uint32, x, y int16) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint32(b[0:4], sceneID)
	binary.LittleEndian.PutUint16(b[4:6], uint16(x))
	binary.LittleEndian.PutUint16(b[6:8], uint16(y))
	return b
}

func TestIronManSpaceChannelCancelAndCooldownPacket(t *testing.T) {
	ar, fc, p1, p2, _ := setupIronManArena(t)
	nowMS := fc.Now().UnixMilli()

	// Verify permanent 363102 shield on spawn has ExpiresMS = MaxInt64 and S1558 encodes 0xFFFFFFFF.
	if len(p1.Shields) != 1 || p1.Shields[0].ExpiresMS != math.MaxInt64 {
		t.Fatalf("expected permanent 363102 shield on spawn, got %+v", p1.Shields)
	}
	b1558 := arena.EncodeBuffUpdate(1, ^uint32(0), 1)
	persist := binary.LittleEndian.Uint32(b1558.Payload[4:8])
	if persist != 0xFFFFFFFF {
		t.Fatalf("S1558 iPersistTime = 0x%X, want 0xFFFFFFFF", persist)
	}

	// Cast Space (slot 2) via real C503.
	pkts := ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), nowMS)
	if len(pkts) == 0 {
		t.Fatal("expected packets on Space cast")
	}

	// Verify S1564 SkillEvent has exact 22-byte stride matching Python struct.pack('<IIIhhhhBB', 1, 0, 363301, 444, 612, 600, 612, 1, 1).
	wantReadySE, _ := hex.DecodeString("0100000000000000258b0500bc016402580264020101")
	found1564 := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			found1564 = true
			// First vector: moves (u16 count + count*12B), second: fires (u16 count + count*22B), third: skills (u16 count + count*22B)
			off := 0
			mCnt := int(binary.LittleEndian.Uint16(pkt.Payload[off : off+2]))
			off += 2 + mCnt*12
			fCnt := int(binary.LittleEndian.Uint16(pkt.Payload[off : off+2]))
			off += 2 + fCnt*22
			sCnt := int(binary.LittleEndian.Uint16(pkt.Payload[off : off+2]))
			off += 2
			if sCnt != 1 {
				t.Fatalf("expected 1 SkillEvent, got %d", sCnt)
			}
			gotSE := pkt.Payload[off : off+22]
			if string(gotSE) != string(wantReadySE) {
				t.Fatalf("SkillEvent bytes = %x, want %x", gotSE, wantReadySE)
			}
			// Verify DecodeSceneUpdate also parses 22-byte SkillEvent cleanly.
			if u, err := arena.DecodeSceneUpdate(pkt.Payload); err != nil || len(u.Skills) != 1 || u.Skills[0].SkillID != 363301 {
				t.Fatalf("DecodeSceneUpdate failed: err=%v u=%+v", err, u)
			}
		}
	}
	if !found1564 {
		t.Fatal("expected S1564 scene packet on Space cast")
	}

	// Advance +50ms (iReadyTime for 363301) -> channel begins, buffs 363301..363309 applied.
	fc.Advance(50 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	for _, bid := range []int{363301, 363302, 363303, 363304, 363308, 363309} {
		if !p1.HasBuff(bid, fc.Now().UnixMilli()) {
			t.Fatalf("expected channel buff %d active at +50ms", bid)
		}
	}

	// Aim update via C514 (8 bytes exact) updates beam direction; >8 bytes ignored.
	hpBefore := p2.HP.String()
	ar.HandleInput(1, protocol.MsgCBattleAim, encodeAimRaw(ar.SceneID, 600, 612), fc.Now().UnixMilli())
	ar.HandleInput(1, protocol.MsgCBattleAim, append(encodeAimRaw(ar.SceneID, 100, 100), 0x00), fc.Now().UnixMilli())

	// Advance +1000ms -> cancel_available becomes true, CooldownPacket & S1579/S1572 emit 363601 with end=0.
	fc.Advance(1000 * time.Millisecond)
	tickPkts := ar.Step(fc.Now().UnixMilli())
	var saw1579, saw1572 bool
	for _, pkt := range tickPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldownChg {
			skill := binary.LittleEndian.Uint32(pkt.Payload[0:4])
			slot := pkt.Payload[4]
			end := binary.LittleEndian.Uint64(pkt.Payload[6:14])
			if skill == 363601 && slot == 2 && end == 0 {
				saw1579 = true
			}
		}
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			skill := binary.LittleEndian.Uint32(pkt.Payload[0:4])
			slot := pkt.Payload[4]
			end := binary.LittleEndian.Uint64(pkt.Payload[6:14])
			if skill == 363601 && slot == 2 && end == 0 {
				saw1572 = true
			}
		}
	}
	if !saw1579 || !saw1572 {
		t.Fatalf("expected S1579 (%v) and S1572 (%v) with 363601 end=0 at +1000ms", saw1579, saw1572)
	}
	// Verify CooldownPacket override directly (used by TeamSpaceCooldowns / snapshots).
	cdPkt := p1.CooldownPacket(ar, 2, fc.Now().UnixMilli())
	if binary.LittleEndian.Uint32(cdPkt.Payload[0:4]) != 363601 || binary.LittleEndian.Uint64(cdPkt.Payload[6:14]) != 0 {
		t.Fatalf("CooldownPacket(slot=2) did not return 363601 end=0: skill=%d end=%d",
			binary.LittleEndian.Uint32(cdPkt.Payload[0:4]), binary.LittleEndian.Uint64(cdPkt.Payload[6:14]))
	}
	outSnap := arena.TeamSpaceCooldowns([]arena.Packet{{MsgID: protocol.MsgSBattleSelfData, Payload: []byte{0}}}, ar, p1)
	if len(outSnap) != 2 || binary.LittleEndian.Uint32(outSnap[1].Payload[0:4]) != 363601 {
		t.Fatalf("TeamSpaceCooldowns did not emit 363601 for self snapshot: %+v", outSnap)
	}
	if p2.HP.String() == hpBefore {
		t.Fatalf("expected beam ticks to damage p2 (hp stayed %s)", hpBefore)
	}

	// Cancel Space via real C503 slot 2!
	cancelPkts := ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), fc.Now().UnixMilli())
	if len(cancelPkts) == 0 {
		t.Fatal("expected cancel packets from C503 slot 2")
	}
	var cancel1579, cancel1572 int
	for _, pkt := range cancelPkts {
		switch pkt.MsgID {
		case protocol.MsgSBattleCooldownChg:
			cancel1579++
		case protocol.MsgSBattleCooldown:
			cancel1572++
		}
	}
	if cancel1579 != 1 || cancel1572 != 1 {
		t.Fatalf("expected exactly 1 S1579 and 1 S1572 on ID=1 Space cancel, got S1579=%d S1572=%d", cancel1579, cancel1572)
	}
	if p1.HasBuff(363301, fc.Now().UnixMilli()) {
		t.Fatal("expected 363301 channel buff removed after cancel")
	}
	cdAfter := p1.CooldownPacket(ar, 2, fc.Now().UnixMilli())
	if binary.LittleEndian.Uint32(cdAfter.Payload[0:4]) != 363301 || binary.LittleEndian.Uint64(cdAfter.Payload[6:14]) != uint64(nowMS+20000) {
		t.Fatalf("expected slot 2 restored to 363301 end=%d after cancel, got skill=%d end=%d",
			nowMS+20000, binary.LittleEndian.Uint32(cdAfter.Payload[0:4]), binary.LittleEndian.Uint64(cdAfter.Payload[6:14]))
	}
}

func TestIronManRejectedCastPreservesStealth(t *testing.T) {
	ar, fc, p1, _, _ := setupIronManArena(t)
	nowMS := fc.Now().UnixMilli()

	// Apply stealth buff 358902.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID}, nowMS)
	if !p1.HasBuff(358902, nowMS) {
		t.Fatal("expected 358902 stealth active")
	}

	// Out-of-range E (slot 1, iRange=600) -> distance 700 rejected -> stealth preserved.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 1144, DY: 612,
	}), fc.Now().UnixMilli())
	if !p1.HasBuff(358902, fc.Now().UnixMilli()) {
		t.Fatal("out-of-range rejected C503 must NOT strip 358902 stealth")
	}

	// Valid R (slot 10) -> stealth stripped and slot 10 goes on cooldown.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), fc.Now().UnixMilli())
	if p1.HasBuff(358902, fc.Now().UnixMilli()) {
		t.Fatal("accepted C503 must strip 358902 stealth")
	}

	// Re-apply stealth, then cast R while on cooldown -> rejected -> stealth preserved.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID}, fc.Now().UnixMilli())
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), fc.Now().UnixMilli())
	if !p1.HasBuff(358902, fc.Now().UnixMilli()) {
		t.Fatal("on-cooldown rejected C503 must NOT strip 358902 stealth")
	}
}

func TestIronManLethalShieldBreakSeesDeadAndNoShieldReturn(t *testing.T) {
	ar, fc, p1, p2, _ := setupIronManArena(t)
	p1.RespawnDelayMS = -1 // keep p1 dead across 15.5s so respawn OnSpawn doesn't re-grant shield
	nowMS := fc.Now().UnixMilli()

	// Lethal hit breaking 363102 shield and killing p1 in one blow.
	lethal := pycompat.MustDecimal("1000000")
	_, _ = p2.Damage(ar, p1, lethal, arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)

	if p1.Alive {
		t.Fatal("expected p1 dead after lethal hit")
	}
	if p1.HasBuff(363103, nowMS) {
		t.Fatal("dead IronMan must NOT receive 363103 shield_return buff in OnShieldBreak")
	}

	// Advance 15s -> shield_return must NOT re-grant 363102 to dead actor.
	fc.Advance(15500 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if len(p1.Shields) != 0 {
		t.Fatalf("expected no shield returned after lethal break, got %+v", p1.Shields)
	}
}

func TestIronManShiftAllMidChannelAndPermanentShield(t *testing.T) {
	ar, fc, p1, p2, _ := setupIronManArena(t)

	// Cast Space -> +50ms channel starts.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), fc.Now().UnixMilli())
	fc.Advance(50 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if !p1.HasBuff(363301, fc.Now().UnixMilli()) {
		t.Fatal("expected 363301 channel active")
	}

	// Pause for 60,000ms -> ShiftAll(60_000).
	fc.Advance(60_000 * time.Millisecond)
	ar.ShiftAll(60_000)

	// Permanent 363102 shield must still be alive (no int64 overflow!).
	if len(p1.Shields) != 1 || p1.Shields[0].ExpiresMS != math.MaxInt64 {
		t.Fatalf("permanent 363102 shield lost after ShiftAll(60000): %+v", p1.Shields)
	}
	// Channel must still be active right after ShiftAll, and cancel must still unlock at +1000ms.
	ar.Step(fc.Now().UnixMilli())
	if !p1.HasBuff(363301, fc.Now().UnixMilli()) {
		t.Fatal("channel ended prematurely after ShiftAll(60000)")
	}
	hpBefore := p2.HP.String()
	fc.Advance(1000 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	cdPkt := p1.CooldownPacket(ar, 2, fc.Now().UnixMilli())
	if binary.LittleEndian.Uint32(cdPkt.Payload[0:4]) != 363601 {
		t.Fatalf("expected 363601 cancel available +1000ms after ShiftAll, got skill=%d",
			binary.LittleEndian.Uint32(cdPkt.Payload[0:4]))
	}
	if p2.HP.String() == hpBefore {
		t.Fatal("expected beam to continue damaging p2 after ShiftAll")
	}

	// Advance remaining 3000ms -> channel ends cleanly at +4000ms shifted time.
	fc.Advance(3000 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if p1.HasBuff(363301, fc.Now().UnixMilli()) {
		t.Fatal("expected channel to end at shifted +4000ms")
	}
}

func TestIronManSlot0AndInterruptDuringReady(t *testing.T) {
	ar, fc, p1, p2, _ := setupIronManArena(t)
	nowMS := fc.Now().UnixMilli()

	// Basic attack via C510 deals physical damage on hit and sets slot 0 cooldown.
	atkPayload := arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(p1.Position.X),
		SY:      int16(p1.Position.Y),
		DX:      int16(p2.Position.X),
		DY:      int16(p2.Position.Y),
	})
	pkts := ar.HandleInput(1, protocol.MsgCBattleAttack, atkPayload, nowMS)
	if len(pkts) == 0 {
		t.Fatal("expected packets on C510 basic attack")
	}
	if p1.CooldownEnd(0) != nowMS+p1.FireIntervalMS(ar, nowMS) {
		t.Fatalf("slot 0 cooldown = %d, want %d", p1.CooldownEnd(0), nowMS+p1.FireIntervalMS(ar, nowMS))
	}
	shieldBefore := p2.Shields[0].Remaining.String()
	for i := 0; i < 30; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if len(p2.Shields) == 0 || p2.Shields[0].Remaining.String() == shieldBefore {
		t.Fatalf("expected basic bullet 363100 to damage p2 shield (stayed %s)", shieldBefore)
	}

	// Cast E (slot 1, iReadyTime=100ms), then interrupt before prepared -> emits S1583 and does not spawn 363201.
	tNow := fc.Now().UnixMilli()
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), tNow)
	p1.Behavior.Interrupt(ar, p1, "cc", tNow+20)
	intPkts := ar.FlushPackets()
	saw1583 := false
	for _, pkt := range intPkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(pkt.Payload)
			if err == nil && ev.OwnerID == uint32(p1.ID) && ev.SkillID == 363201 {
				saw1583 = true
			}
		}
	}
	if !saw1583 {
		t.Fatal("expected S1583 Interrupt packet for 363201 when interrupted during ready")
	}
	fc.Advance(200 * time.Millisecond)
	stepPkts := ar.Step(fc.Now().UnixMilli())
	for _, pkt := range stepPkts {
		if pkt.MsgID == protocol.MsgSBattleSpawnObj {
			t.Fatal("interrupted E ready must NOT spawn 363201 area object")
		}
	}
}

func TestIronManRDecayingSlowAndETicksAndCombos(t *testing.T) {
	// Part A: R (slot 10) hit + decaying slow 363403 matching Python oracle.
	ar, fc, p1, p2, _ := setupIronManArena(t)
	nowMS := fc.Now().UnixMilli()

	p1.HandleInput(ar, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), nowMS)
	for i := 0; i < 30; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if p2.HP.Cmp(pycompat.MustDecimal("2976")) != 0 || len(p2.Shields) != 1 || p2.Shields[0].Remaining.String() != "313.029" {
		t.Fatalf("after R hit: hp=%s shields=%+v, want hp=2976 shield=313.029", p2.HP.String(), p2.Shields)
	}
	slowBuff, ok := p2.BuffByTemplate(363403, fc.Now().UnixMilli())
	if !ok {
		t.Fatal("expected 363403 slow buff on p2 after R hit")
	}
	wantSpeeds := []struct {
		off  int64
		want float64
	}{
		{0, 42},
		{500, 51},
		{1000, 59},
		{1500, 68},
		{2000, 76},
		{2500, 170},
	}
	for _, tc := range wantSpeeds {
		tAt := slowBuff.Started.AtMS + tc.off
		if tc.off == 2500 {
			fc.Advance(time.Duration(tAt-fc.Now().UnixMilli()) * time.Millisecond)
			ar.Step(fc.Now().UnixMilli())
		}
		got := p2.Speed(ar, tAt)
		if got != tc.want {
			t.Fatalf("speed+%dms = %v, want %v", tc.off, got, tc.want)
		}
	}

	// Part B: E (slot 1) 6 ticks matching Python oracle + R-before-E combo stun + E-before-R combo stun.
	ar2, fc2, b1, b2, _ := setupIronManArena(t)
	t0 := fc2.Now().UnixMilli()
	b1.HandleInput(ar2, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 600, DY: 612,
	}), t0)
	fc2.Advance(100 * time.Millisecond)
	ar2.Step(fc2.Now().UnixMilli()) // prepared -> adds 363201
	fc2.Advance(50 * time.Millisecond)
	ar2.Step(fc2.Now().UnixMilli()) // area_start -> removes 363201, adds 363204
	wantShields := []string{"729.943", "567.086", "404.229", "241.372", "78.515"}
	for i := 0; i < 6; i++ {
		fc2.Advance(500 * time.Millisecond)
		pkts := ar2.Step(fc2.Now().UnixMilli())
		if i < 5 {
			if len(b2.Shields) != 1 || b2.Shields[0].Remaining.String() != wantShields[i] {
				t.Fatalf("E tick %d: shield = %+v, want %s", i+1, b2.Shields, wantShields[i])
			}
		} else {
			if len(b2.Shields) != 0 || b2.HP.String() != "2891.658" {
				t.Fatalf("E tick 6: hp=%s shields=%+v, want hp=2891.658 shields=[]", b2.HP.String(), b2.Shields)
			}
			// 363204 object must be removed at tick 6 (+3000ms) AFTER tick damage ran.
			sawRemoved := false
			for _, pkt := range pkts {
				if pkt.MsgID == protocol.MsgSBattleScene {
					if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil && len(su.Removed) > 0 {
						sawRemoved = true
					}
				}
			}
			if !sawRemoved {
				t.Fatal("expected 363204 removed at +3000ms")
			}
		}
	}
	// b2 currently has 363206 (1000ms); hitting b2 with R triggers E->R stun 363203.
	b1.HandleInput(ar2, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 10, DX: 600, DY: 612,
	}), fc2.Now().UnixMilli())
	for i := 0; i < 30; i++ {
		fc2.Advance(20 * time.Millisecond)
		ar2.Step(fc2.Now().UnixMilli())
	}
	if !b2.HasBuff(363203, fc2.Now().UnixMilli()) {
		t.Fatal("expected E->R combo stun 363203 on b2")
	}

	// R-before-E combo: b2 currently has 363402 (<1000ms); casting E immediately stuns on first E tick.
	ar3, fc3, c1, c2, _ := setupIronManArena(t)
	c2.ApplyBuff(ar3, arena.BuffSpec{TemplateID: 363402, SourceID: c1.ID}, fc3.Now().UnixMilli())
	c1.HandleInput(ar3, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar3.SceneID, Slot: 1, DX: 600, DY: 612,
	}), fc3.Now().UnixMilli())
	fc3.Advance(650 * time.Millisecond) // 100 ready + 50 start + 500 first tick
	ar3.Step(fc3.Now().UnixMilli())
	if !c2.HasBuff(363203, fc3.Now().UnixMilli()) {
		t.Fatal("expected R->E combo stun 363203 on c2 when 363402 active")
	}
}

func TestIronManSpaceFull20TicksEnergyReductionCCImmunityAndNonLethalShieldReturn(t *testing.T) {
	ar, fc, p1, p2, _ := setupIronManArena(t)
	p1.HP = pycompat.MustDecimal("1488.000")

	// Cast Space on p1 (ID=1), verify 50% energy reduction, CC immunity, 20 ticks lifesteal, and natural end.
	p1.HandleInput(ar, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), fc.Now().UnixMilli())
	fc.Advance(50 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())

	// Enemy tries to stun p1 while channeling -> blocked by 363302 (CC immune).
	if _, applied := p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 363203, SourceID: p2.ID}, fc.Now().UnixMilli()); applied {
		t.Fatal("channeling IronMan must resist enemy stun via 363302")
	}
	// Verify 363309 reduces incoming energy damage by 50% vs unreduced energy damage.
	savedShields := append([]combatmath.Shield(nil), p1.Shields...)
	p1.Shields = nil
	hpBeforeEnergy := p1.HP
	outEnergy, _ := p2.Damage(ar, p1, pycompat.MustDecimal("100"), arena.DamageOptions{School: combatmath.SchoolEnergy}, fc.Now().UnixMilli())
	p1.HP = hpBeforeEnergy
	p1.RemoveBuffByTemplate(ar, 363309, fc.Now().UnixMilli())
	outNoRed, _ := p2.Damage(ar, p1, pycompat.MustDecimal("100"), arena.DamageOptions{School: combatmath.SchoolEnergy}, fc.Now().UnixMilli())
	p1.HP = hpBeforeEnergy
	p1.Shields = savedShields
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 363309, SourceID: p1.ID}, fc.Now().UnixMilli())
	if outEnergy.Result.HPLoss.Cmp(outNoRed.Result.HPLoss) >= 0 {
		t.Fatalf("expected 363309 to reduce energy damage: with=%s without=%s", outEnergy.Result.HPLoss.String(), outNoRed.Result.HPLoss.String())
	}

	for i := 0; i < 20; i++ {
		fc.Advance(200 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if p1.HP.String() != "2231.998" || p2.HP.String() != "0.000" {
		t.Fatalf("after 20 Space ticks: p1.HP=%s p2.HP=%s, want 2231.998 / 0.000", p1.HP.String(), p2.HP.String())
	}
	if p1.Speed(ar, fc.Now().UnixMilli()) != 170 {
		t.Fatalf("expected p1 speed restored to 170 after channel_end, got %v", p1.Speed(ar, fc.Now().UnixMilli()))
	}

	// Verify ID != 1 Space cancel emits exactly 2 S1572 packets.
	ar2, fc2, _, b2, _ := setupIronManArena(t)
	b2.HandleInput(ar2, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 2, DX: 444, DY: 612,
	}), fc2.Now().UnixMilli())
	fc2.Advance(1050 * time.Millisecond)
	ar2.Step(fc2.Now().UnixMilli())
	ar2.FlushPackets()
	b2.HandleInput(ar2, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 2, DX: 444, DY: 612,
	}), fc2.Now().UnixMilli())
	pkts2 := ar2.FlushPackets()
	cnt1572, cnt1579 := 0, 0
	for _, pkt := range pkts2 {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			cnt1572++
		} else if pkt.MsgID == protocol.MsgSBattleCooldownChg {
			cnt1579++
		}
	}
	if cnt1579 != 0 || cnt1572 != 2 {
		t.Fatalf("expected 0 S1579 and 2 S1572 on ID=2 Space cancel, got S1579=%d S1572=%d", cnt1579, cnt1572)
	}

	// Non-lethal 363102 shield break -> 363104 + 363103 + AoE explosion + 15000ms shield return.
	ar3, fc3, c1, c2, _ := setupIronManArena(t)
	c2ShieldBefore := c2.Shields[0].Remaining.String()
	_, _ = c2.Damage(ar3, c1, pycompat.MustDecimal("2000"), arena.DamageOptions{School: combatmath.SchoolPhysical, IgnoreArmor: true}, fc3.Now().UnixMilli())
	if !c1.Alive || !c1.HasBuff(363104, fc3.Now().UnixMilli()) || !c1.HasBuff(363103, fc3.Now().UnixMilli()) {
		t.Fatalf("expected c1 alive with 363104 & 363103 after non-lethal shield break")
	}
	if c2.Shields[0].Remaining.String() == c2ShieldBefore {
		t.Fatalf("expected 363102 break AoE (<=300px) to damage c2 shield")
	}
	fc3.Advance(15000 * time.Millisecond)
	ar3.Step(fc3.Now().UnixMilli())
	if len(c1.Shields) != 1 || c1.Shields[0].Remaining.String() != "892.800" || c1.Shields[0].ExpiresMS != math.MaxInt64 {
		t.Fatalf("expected 363102 shield (892.800, permanent) restored after 15000ms, got %+v", c1.Shields)
	}
}

func TestIronManChannelingReadyDeathRespawnAndBotBeam(t *testing.T) {
	// Part A: IsReady / IsChanneling / IsChannelingOrReady lifecycle across windup -> channel -> cancel.
	ar, fc, p1, _, _ := setupIronManArena(t)
	if p1.IsChannelingOrReady() {
		t.Fatal("expected idle IronMan IsChannelingOrReady() == false")
	}
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), fc.Now().UnixMilli())
	if !p1.IsChannelingOrReady() {
		t.Fatal("expected ready IronMan IsChannelingOrReady() == true")
	}
	if ch, ok := p1.Behavior.(interface{ IsChanneling() bool }); !ok || ch.IsChanneling() {
		t.Fatalf("expected IsChanneling() == false during 50ms windup (ok=%v)", ok)
	}
	fc.Advance(50 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if !p1.IsChannelingOrReady() {
		t.Fatal("expected channeling IronMan IsChannelingOrReady() == true")
	}
	if ch, ok := p1.Behavior.(interface{ IsChanneling() bool }); !ok || !ch.IsChanneling() {
		t.Fatal("expected IsChanneling() == true during Space beam")
	}
	fc.Advance(1000 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), fc.Now().UnixMilli())
	if p1.IsChannelingOrReady() {
		t.Fatal("expected IsChannelingOrReady() == false after Space cancel")
	}

	// Part B: Death mid-channel clears channel/ready + respawn restores 363102 + stale shield_return ignored.
	arD, fcD, d1, d2, _ := setupIronManArena(t)
	d1.RespawnDelayMS = 2000
	// Break d1 shield first at T=0 -> queues shield_return at T+15000ms.
	_, _ = d2.Damage(arD, d1, pycompat.MustDecimal("2000"), arena.DamageOptions{School: combatmath.SchoolPhysical, IgnoreArmor: true}, fcD.Now().UnixMilli())
	if len(d1.Shields) != 0 {
		t.Fatalf("expected d1 shield broken, got %+v", d1.Shields)
	}
	// Start Space at T=0 -> +50ms grants fresh shield & starts channel.
	d1.HandleInput(arD, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arD.SceneID, Slot: 2, DX: 600, DY: 612,
	}), fcD.Now().UnixMilli())
	fcD.Advance(50 * time.Millisecond)
	arD.Step(fcD.Now().UnixMilli())
	if !d1.IsChannelingOrReady() {
		t.Fatal("expected d1 channeling before lethal hit")
	}
	// Kill d1 mid-channel.
	_, _ = d2.Damage(arD, d1, pycompat.MustDecimal("1000000"), arena.DamageOptions{School: combatmath.SchoolPhysical, IgnoreArmor: true}, fcD.Now().UnixMilli())
	if d1.Alive || d1.IsChannelingOrReady() {
		t.Fatalf("expected dead d1 with IsChannelingOrReady()==false, alive=%v ch=%v", d1.Alive, d1.IsChannelingOrReady())
	}
	cdDeath := d1.CooldownPacket(arD, 2, fcD.Now().UnixMilli())
	if binary.LittleEndian.Uint32(cdDeath.Payload[0:4]) != 363301 {
		t.Fatalf("expected slot 2 restored to 363301 on death, got %d", binary.LittleEndian.Uint32(cdDeath.Payload[0:4]))
	}
	// Advance 2000ms -> respawn triggers OnSpawn and restores 363102 shield.
	fcD.Advance(2000 * time.Millisecond)
	arD.Step(fcD.Now().UnixMilli())
	if !d1.Alive || len(d1.Shields) != 1 || d1.Shields[0].Remaining.String() != "892.800" {
		t.Fatalf("expected d1 respawned with 892.800 363102 shield, alive=%v shields=%+v", d1.Alive, d1.Shields)
	}
	// Damage d1's new shield slightly, then advance past old T+15000ms stale shield_return -> must NOT overwrite.
	_, _ = d2.Damage(arD, d1, pycompat.MustDecimal("100"), arena.DamageOptions{School: combatmath.SchoolPhysical, IgnoreArmor: true}, fcD.Now().UnixMilli())
	shieldBeforeStale := d1.Shields[0].Remaining.String()
	fcD.Advance(14000 * time.Millisecond)
	arD.Step(fcD.Now().UnixMilli())
	if len(d1.Shields) != 1 || d1.Shields[0].Remaining.String() != shieldBeforeStale {
		t.Fatalf("stale shield_return from prior life overwrote current shield: got %+v, want %s", d1.Shields, shieldBeforeStale)
	}

	// Part C: Bot Space beam rotation (AimBotChannel + ShiftAll) matching Python oracle.
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap: %v", err)
	}
	fcB := clock.NewFake(time.UnixMilli(1_000_000))
	arB, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "ironman-bot-beam", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fcB,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sBot, _ := cat.TankStats(10000001, 5, 0)
	sTgt, _ := cat.TankStats(10000001, 5, 0)
	bot := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 2001, Name: "BotIM", TankID: 10000001, TankLevel: 5,
		Camp: 1, Human: false, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sBot, Behavior: tanks.NewBehavior(10000001, cat),
	})
	tgt := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Target", TankID: 10000001, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 444, Y: 412},
		Stats: sTgt, Behavior: tanks.NewBehavior(10000001, cat),
	})
	arB.AddActor(tgt, fcB.Now().UnixMilli())
	arB.AddActor(bot, fcB.Now().UnixMilli())
	arB.FlushPackets()

	bot.ExecuteCast(arB, arena.CastRequest{
		Slot: 2, Start: bot.Position, Dest: geometry.IntPoint{X: 600, Y: 612},
	}, fcB.Now().UnixMilli())
	fcB.Advance(50 * time.Millisecond)
	arB.Step(fcB.Now().UnixMilli())
	arB.FlushPackets()

	aimer, ok := bot.Behavior.(interface {
		AimBotChannel(*arena.Arena, *arena.TankActor, geometry.IntPoint, int64)
	})
	if !ok {
		t.Fatal("expected IronManBehavior to expose AimBotChannel")
	}
	aimer.AimBotChannel(arB, bot, tgt.Position, fcB.Now().UnixMilli())
	aimPkts := arB.FlushPackets()
	saw1603 := false
	for _, pkt := range aimPkts {
		if pkt.MsgID == protocol.MsgSBattleBeamAim && len(pkt.Payload) == 8 {
			saw1603 = true
		}
	}
	if !saw1603 {
		t.Fatal("expected MsgSBattleBeamAim (1603) from AimBotChannel")
	}

	// Pause mid-rotation (+5000ms ShiftAll) and verify exact Python oracle hits at +2400/+2600/+3000/+4000ms.
	for i := 1; i <= 20; i++ {
		if i == 5 {
			fcB.Advance(5000 * time.Millisecond)
			arB.ShiftAll(5000)
		}
		fcB.Advance(200 * time.Millisecond)
		arB.Step(fcB.Now().UnixMilli())
		switch i {
		case 12:
			if len(tgt.Shields) != 1 || tgt.Shields[0].Remaining.String() != "892.800" {
				t.Fatalf("bot beam tick 12 (+2400ms): shields=%+v, want 892.800", tgt.Shields)
			}
		case 13:
			if len(tgt.Shields) != 1 || tgt.Shields[0].Remaining.String() != "621.371" {
				t.Fatalf("bot beam tick 13 (+2600ms): shields=%+v, want 621.371", tgt.Shields)
			}
		case 15:
			if len(tgt.Shields) != 1 || tgt.Shields[0].Remaining.String() != "78.513" {
				t.Fatalf("bot beam tick 15 (+3000ms): shields=%+v, want 78.513", tgt.Shields)
			}
		case 20:
			if tgt.HP.String() != "1697.368" || len(tgt.Shields) != 0 || bot.IsChannelingOrReady() {
				t.Fatalf("bot beam tick 20 (+4000ms): hp=%s shields=%+v ch=%v, want 1697.368 [] false",
					tgt.HP.String(), tgt.Shields, bot.IsChannelingOrReady())
			}
		}
	}
}
