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
