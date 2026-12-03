package tanks_test

import (
	"encoding/binary"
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

func lubuAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupLubuArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "lubu-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1075, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sLubu, err := cat.TankStats(10000075, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000075): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "LuBu", TankID: 10000075, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sLubu, Loadout: loadout, Behavior: tanks.NewBehavior(10000075, cat),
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

func TestLuBuBehaviorCapabilitiesAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupLubuArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("LuBuBehavior must implement HandlesSlot0Cast() == true")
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
		t.Fatalf("LuBuBehavior must implement CooldownPacket")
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

	// Slot 1 (E) -> IsReady() == true during 50ms windup, 20% crystal CDR (8000ms -> 6400ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected LuBu IsReady() == true during slot 1 windup")
	}
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+100+6400 {
		t.Fatalf("expected 20%% crystal CDR on slot 1 (%d), got %d", now+100+6400, cdEnd)
	}
	_ = lubuAdvanceTo(ar, fc, now+400)
}

func TestLuBuCombatParityWithPythonOracle(t *testing.T) {
	ar, fc, p1, p2 := setupLubuArena(t, nil)
	now := fc.Now().UnixMilli()

	// Verify spawn MP, passive 349101, and ResourceProvider behavior.
	if p1.MP != 100 || !p1.HasBuff(349101, now) {
		t.Fatalf("unexpected spawn state: MP=%d has349101=%v", p1.MP, p1.HasBuff(349101, now))
	}
	rp, ok := p1.Behavior.(arena.ResourceProvider)
	if !ok {
		t.Fatalf("LuBuBehavior must implement arena.ResourceProvider")
	}
	rp.AddResource(ar, p1, -20, now)
	if p1.MP != 80 {
		t.Fatalf("AddResource(-20) MP = %d, want 80", p1.MP)
	}
	// DoraTravel must NOT suppress AddResource (only NoelBoxID does, matching Python).
	p1.DoraTravel = 99
	rp.AddResource(ar, p1, 20, now)
	p1.DoraTravel = 0
	if p1.MP != 100 {
		t.Fatalf("AddResource(+20) with DoraTravel MP = %d, want 100", p1.MP)
	}
	p1.NoelBoxID = 88
	rp.AddResource(ar, p1, -30, now)
	p1.NoelBoxID = 0
	if p1.MP != 100 {
		t.Fatalf("NoelBoxID should suppress AddResource, got MP=%d", p1.MP)
	}

	// 1. E1 (slot 1) at (520, 612): verify _stop_packets order (S1564 ready=1 -> single S1554 -> S1560),
	//    shield 349112 (638.400), empower buffs, and arrival damage/buffs.
	e1Pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+100)
	if p1.MP != 70 {
		t.Fatalf("after E1 cast MP=%d, want 70", p1.MP)
	}
	if len(p1.Shields) != 1 || p1.Shields[0].ShieldID != "349112" || p1.Shields[0].Remaining.String() != "638.400" {
		t.Fatalf("unexpected E1 shield: %+v", p1.Shields)
	}
	for _, bID := range []int{349111, 349113, 349114} {
		if !p1.HasBuff(bID, now+100) {
			t.Fatalf("expected empower buff %d on E1", bID)
		}
	}
	if p1.Speed(ar, now+100) != 0 || !p1.Blocked(ar, "move", now+100) {
		t.Fatalf("expected zero speed and blocked move during E1 windup")
	}
	idxCD1 := -1
	idxReadyScene := -1
	stopCount := 0
	lastStopIdx := -1
	firstAttrIdx := -1
	for i, pkt := range e1Pkts {
		switch pkt.MsgID {
		case protocol.MsgSBattleCooldown:
			if len(pkt.Payload) >= 5 && pkt.Payload[4] == 1 {
				if idxCD1 != -1 {
					t.Fatalf("duplicate S1572 for slot 1 on E1 cast")
				}
				idxCD1 = i
				sk := binary.LittleEndian.Uint32(pkt.Payload[0:4])
				if sk != 349201 {
					t.Fatalf("E1 S1572 skill=%d, want 349201", sk)
				}
			}
		case protocol.MsgSBattleScene:
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			for _, sk := range su.Skills {
				if sk.SkillID == 349201 && sk.Ready == 1 {
					idxReadyScene = i
				}
			}
		case protocol.MsgSBattleStopMove:
			stopCount++
			lastStopIdx = i
		case protocol.MsgSBattleAttrSync:
			if firstAttrIdx == -1 {
				firstAttrIdx = i
			}
		}
	}
	if idxCD1 == -1 || idxReadyScene == -1 || stopCount != 1 || lastStopIdx < idxReadyScene || firstAttrIdx < lastStopIdx {
		t.Fatalf("bad _stop_packets order on E1: idxCD1=%d readyScene=%d stopCount=%d lastStop=%d firstAttr=%d",
			idxCD1, idxReadyScene, stopCount, lastStopIdx, firstAttrIdx)
	}

	// Advance +50ms -> E1 arrives at (520, 612): EnemyHP=2449.886, 349204 active, 349205+349203 on enemy.
	_ = lubuAdvanceTo(ar, fc, now+150)
	if p2.HP.String() != "2449.886" {
		t.Fatalf("after E1 arrive p2.HP=%s, want 2449.886", p2.HP.String())
	}
	if p1.Position != (geometry.IntPoint{X: 520, Y: 612}) {
		t.Fatalf("after E1 arrive p1.Position=%+v, want (520,612)", p1.Position)
	}
	if !p1.HasBuff(349204, now+150) || !p2.HasBuff(349205, now+150) || !p2.HasBuff(349203, now+150) {
		t.Fatalf("missing expected E1 arrive buffs: 349204=%v 349205=%v 349203=%v",
			p1.HasBuff(349204, now+150), p2.HasBuff(349205, now+150), p2.HasBuff(349203, now+150))
	}

	// 2. E2 (slot 1) recast: S1572 must carry 349211 (end=0) BEFORE S1579 (349201),
	//    cone hits p2 -> 2076.686, heals LuBu 15% of missing HP (4256 - 3256 = 1000 -> +150 -> 3406.000).
	p1.HP = pycompat.MustDecimal("3256")
	e2Pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now+170)
	if p2.HP.String() != "2076.686" {
		t.Fatalf("after E2 p2.HP=%s, want 2076.686", p2.HP.String())
	}
	if p1.HP.String() != "3406.000" {
		t.Fatalf("after E2 missing HP heal p1.HP=%s, want 3406.000", p1.HP.String())
	}
	if p1.HasBuff(349204, now+170) {
		t.Fatalf("expected 349204 consumed by E2")
	}
	e2S1572Idx, e2S1579Idx := -1, -1
	for i, pkt := range e2Pkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown && len(pkt.Payload) >= 14 && pkt.Payload[4] == 1 {
			sk := binary.LittleEndian.Uint32(pkt.Payload[0:4])
			end := binary.LittleEndian.Uint64(pkt.Payload[6:14])
			if sk == 349211 && end == 0 {
				e2S1572Idx = i
			} else {
				t.Fatalf("unexpected E2 S1572 slot 1 packet: sk=%d end=%d", sk, end)
			}
		}
		if pkt.MsgID == protocol.MsgSBattleCooldownChg && len(pkt.Payload) >= 5 && pkt.Payload[4] == 1 {
			sk := binary.LittleEndian.Uint32(pkt.Payload[0:4])
			if sk == 349201 {
				e2S1579Idx = i
			}
		}
	}
	if e2S1572Idx == -1 || e2S1579Idx == -1 || e2S1572Idx >= e2S1579Idx {
		t.Fatalf("expected E2 S1572(349211) before S1579(349201): s1572=%d s1579=%d", e2S1572Idx, e2S1579Idx)
	}

	// 3. Enhanced basic (349121) + splash + 1000ms CD reduction + 15 MP gain.
	//    Match Python oracle run: reset positions & cast R south to empower, then enhanced basic at (650,612).
	ar2, fc2, l1, l2 := setupLubuArena(t, nil)
	t2 := fc2.Now().UnixMilli()
	l2.Position = geometry.IntPoint{X: 650, Y: 612}
	// Spawn a second enemy within 110px of l2 (inside 120px enhanced splash, outside 96px normal splash).
	sE3, _ := loadCatalogForTanks(t).TankStats(10000019, 5, 0)
	l3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "SplashTarget", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 650, Y: 722},
		Stats: sE3, Behavior: tanks.NewBehavior(10000019, loadCatalogForTanks(t)),
	})
	ar2.AddActor(l3, t2)

	ar2.HandleInput(l1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 10, DX: 444, DY: 700,
	}), t2+100)
	if l1.MP != 80 || l1.CooldownEnd(10) != t2+100+6000 {
		t.Fatalf("after R miss MP=%d CD10=%d", l1.MP, l1.CooldownEnd(10))
	}
	enhPkts := ar2.HandleInput(l1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar2.SceneID, SX: 444, SY: 612, DX: 650, DY: 612,
	}), t2+120)
	enh1572Idx, enh1579Idx := -1, -1
	for i, pkt := range enhPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown && len(pkt.Payload) >= 5 && pkt.Payload[4] == 0 {
			if sk := binary.LittleEndian.Uint32(pkt.Payload[0:4]); sk != 349121 {
				t.Fatalf("enhanced basic S1572 skill=%d, want 349121", sk)
			}
			enh1572Idx = i
		}
		if pkt.MsgID == protocol.MsgSBattleCooldownChg && len(pkt.Payload) >= 5 && pkt.Payload[4] == 0 {
			if sk := binary.LittleEndian.Uint32(pkt.Payload[0:4]); sk == 349100 {
				enh1579Idx = i
			}
		}
	}
	if enh1572Idx == -1 || enh1579Idx == -1 || enh1572Idx >= enh1579Idx {
		t.Fatalf("expected enhanced basic S1572(349121) before S1579(349100): s1572=%d s1579=%d", enh1572Idx, enh1579Idx)
	}
	_ = lubuAdvanceTo(ar2, fc2, t2+520)
	if l2.HP.String() != "2343.595" {
		t.Fatalf("enhanced basic hit l2.HP=%s, want 2343.595", l2.HP.String())
	}
	if l3.HP.String() != "2343.595" {
		t.Fatalf("enhanced basic 120px splash should hit l3 at 110px: l3.HP=%s, want 2343.595", l3.HP.String())
	}
	if l1.MP != 95 {
		t.Fatalf("enhanced basic hit MP=%d, want 95", l1.MP)
	}
	if l1.CooldownEnd(10) != t2+100+5000 {
		t.Fatalf("enhanced basic should reduce CD10 by 1000ms: got %d, want %d", l1.CooldownEnd(10), t2+100+5000)
	}

	// 4. Space (slot 2): untargetable, damage immune, CC immune, enemy buff rejected,
	//    t.ready set BEFORE 349302 so SpeedOverride==0 on ApplyBuff, lands at +1000ms.
	l1.MP = 100
	spacePkts := ar2.HandleInput(l1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 2, DX: 700, DY: 612,
	}), t2+1000)
	if !l1.IsUntargetable(ar2, t2+1000) || l1.IsAreaTargetable(ar2, t2+1000) {
		t.Fatalf("expected untargetable & non-area-targetable during Space windup")
	}
	if !l1.DamageImmune(ar2, l2, arena.DamageOptions{School: combatmath.SchoolPhysical}, t2+1000) {
		t.Fatalf("expected DamageImmune during Space windup")
	}
	if !l1.CCImmune(ar2, false, t2+1000) || !l1.CCImmune(ar2, true, t2+1000) {
		t.Fatalf("expected CCImmune (including slow) during Space windup")
	}
	if _, applied := l1.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 349203, SourceID: l2.ID}, t2+1100); applied {
		t.Fatalf("expected enemy buff rejected during Space windup")
	}
	// Verify Space cast emits S1556 (349311) and ready=1 before S1554 and S1560.
	saw349311 := false
	spReady, spStop, spAttr := -1, -1, -1
	for i, pkt := range spacePkts {
		if pkt.MsgID == protocol.MsgSBattleSpawnObj {
			saw349311 = true
		}
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			for _, sk := range su.Skills {
				if sk.SkillID == 349301 && sk.Ready == 1 {
					spReady = i
				}
			}
		}
		if pkt.MsgID == protocol.MsgSBattleStopMove {
			spStop = i
		}
		if pkt.MsgID == protocol.MsgSBattleAttrSync && spAttr == -1 {
			spAttr = i
		}
	}
	if !saw349311 || spReady == -1 || spStop < spReady || spAttr < spStop {
		t.Fatalf("Space packet order mismatch: sawObj=%v ready=%d stop=%d attr=%d", saw349311, spReady, spStop, spAttr)
	}
	landPkts := lubuAdvanceTo(ar2, fc2, t2+2000)
	if l1.Position != (geometry.IntPoint{X: 700, Y: 612}) || l1.IsUntargetable(ar2, t2+2000) {
		t.Fatalf("Space landing failed: pos=%+v untargetable=%v", l1.Position, l1.IsUntargetable(ar2, t2+2000))
	}
	sawRemoved := false
	for _, pkt := range landPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			if len(su.Removed) > 0 {
				sawRemoved = true
			}
		}
	}
	if !sawRemoved {
		t.Fatalf("expected Space landing to emit Removed object (destroyed=true)")
	}

	// 5. R (slot 10) piercing through wall/enemies: exact HP 2381.387 + 349402 root + +20 MP per hit.
	ar3, fc3, r1, r2 := setupLubuArena(t, nil)
	t3 := fc3.Now().UnixMilli()
	r1.Position = geometry.IntPoint{X: 444, Y: 612}
	r2.Position = geometry.IntPoint{X: 600, Y: 612}
	r1.MP = 50
	ar3.HandleInput(r1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar3.SceneID, Slot: 10, DX: 700, DY: 612,
	}), t3+100)
	_ = lubuAdvanceTo(ar3, fc3, t3+600)
	if r2.HP.String() != "2381.387" || !r2.HasBuff(349402, t3+600) || r1.MP != 50 {
		t.Fatalf("R parity mismatch: r2.HP=%s root=%v r1.MP=%d (want 2381.387, true, 50)",
			r2.HP.String(), r2.HasBuff(349402, t3+600), r1.MP)
	}
}

func TestLuBuInterruptDeathRespawnWaterWallAbsorbShiftAllAndBorrowedE(t *testing.T) {
	cat := loadCatalogForTanks(t)

	// 1a. E1 interrupted by stun (30) during 50ms windup -> emits S1583, clears IsReady().
	ar, fc, p1, p2 := setupLubuArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+100)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() during E1 windup")
	}
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 349205, SourceID: p2.ID}, now+110)
	pktsInt := ar.FlushPackets()
	saw1583 := false
	for _, pkt := range pktsInt {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			saw1583 = true
		}
	}
	if !saw1583 || p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected S1583 interrupt and IsReady()==false: saw1583=%v ready=%v", saw1583, p1.Behavior.(interface{ IsReady() bool }).IsReady())
	}
	_ = lubuAdvanceTo(ar, fc, now+200)
	if p1.Position != (geometry.IntPoint{X: 444, Y: 612}) {
		t.Fatalf("interrupted E1 must not blink, pos=%+v", p1.Position)
	}

	// 1b. E1 interrupted via Update when slot 1 is silenced (SkillSealed(1)).
	arSil, fcSil, ps1, ps2 := setupLubuArena(t, nil)
	tSil := fcSil.Now().UnixMilli()
	arSil.HandleInput(ps1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arSil.SceneID, Slot: 1, DX: 520, DY: 612,
	}), tSil+100)
	ps1.ApplyBuff(arSil, arena.BuffSpec{EffectType: 35, SourceID: ps2.ID, DurationMS: 1000, HasDuration: true}, tSil+110)
	arSil.FlushPackets()
	pktsSil := arSil.Step(tSil + 120)
	sawSil1583 := false
	for _, pkt := range pktsSil {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			sawSil1583 = true
		}
	}
	if !sawSil1583 || ps1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected silence Update to emit S1583 and clear IsReady: saw=%v ready=%v", sawSil1583, ps1.Behavior.(interface{ IsReady() bool }).IsReady())
	}

	// 2. Death during Space windup -> removes object via ExpiredBullets (not Removed); Respawn resets MP & regen.
	arD, fcD, d1, d2 := setupLubuArena(t, nil)
	tD := fcD.Now().UnixMilli()
	arD.HandleInput(d1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arD.SceneID, Slot: 2, DX: 600, DY: 612,
	}), tD+100)
	// Bypass damage immune via direct lethal damage with ResolvedDamage=99999? DamageImmune still blocks!
	// Clear ready via Interrupt directly or CommitHP(0) (simulating kill before/on windup) -> verify ExpiredBullets & respawn.
	d1.CommitHP(arD, pycompat.DecimalFromInt(0), d2, false, tD+200)
	deathPkts := arD.FlushPackets()
	sawDeathExp, sawDeathRem := false, false
	for _, pkt := range deathPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			if len(su.ExpiredBullets) > 0 {
				sawDeathExp = true
			}
			if len(su.Removed) > 0 {
				sawDeathRem = true
			}
		}
	}
	if !sawDeathExp || sawDeathRem || d1.Alive || d1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("Space death cleanup mismatch: exp=%v rem=%v alive=%v ready=%v", sawDeathExp, sawDeathRem, d1.Alive, d1.Behavior.(interface{ IsReady() bool }).IsReady())
	}
	_ = lubuAdvanceTo(arD, fcD, tD+2200)
	if !d1.Alive || d1.MP != 100 {
		t.Fatalf("expected LuBu respawned at +2000ms with MP=100: alive=%v mp=%d", d1.Alive, d1.MP)
	}

	// 3. Basic attack (349100) blocked by ThuyTinh water wall -> ExpiredBullets, no damage.
	arW, fcW, w1, w2 := setupLubuArena(t, nil)
	tW := fcW.Now().UnixMilli()
	sThuy, _ := cat.TankStats(10000079, 5, 0)
	thuy := arena.NewTankActor(arena.TankActorConfig{
		ID: 12, Name: "ThuyTinh", TankID: 10000079, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 600, Y: 750}, Stats: sThuy, Behavior: tanks.NewBehavior(10000079, cat),
	})
	arW.AddActor(thuy, tW)
	w2.Position = geometry.IntPoint{X: 600, Y: 612}
	arW.HandleInput(thuy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arW.SceneID, Slot: 1, DX: 522, DY: 612,
	}), tW)
	w2Before := w2.HP.String()
	arW.HandleInput(w1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: arW.SceneID, SX: int16(w1.Position.X), SY: int16(w1.Position.Y), DX: int16(w2.Position.X), DY: int16(w2.Position.Y),
	}), tW+20)
	wPkts := lubuAdvanceTo(arW, fcW, tW+500)
	if w2.HP.String() != w2Before {
		t.Fatalf("WaterWall should block LuBu basic 349100: HP %s -> %s", w2Before, w2.HP.String())
	}
	sawWaterExp := false
	for _, pkt := range wPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			if len(su.ExpiredBullets) > 0 {
				sawWaterExp = true
			}
		}
	}
	if !sawWaterExp {
		t.Fatalf("expected ExpiredBullets when 349100 hits WaterWall")
	}

	// 4. Basic attack (349100) absorbed by Aquaman dash (off-center 60px -> no 36px tank contact, 96px absorb).
	arAq, fcAq, a1, a2 := setupLubuArena(t, nil)
	tAq := fcAq.Now().UnixMilli()
	sAq, _ := cat.TankStats(10000110, 5, 0)
	aq := arena.NewTankActor(arena.TankActorConfig{
		ID: 13, Name: "Aquaman", TankID: 10000110, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 460, Y: 672}, Stats: sAq, Behavior: tanks.NewBehavior(10000110, cat),
	})
	arAq.AddActor(aq, tAq)
	a2.Position = geometry.IntPoint{X: 1200, Y: 612}
	// Aquaman casts E dash horizontally along y=672 at tAq -> CheckAbsorbed 96px catches bullet along y=612.
	arAq.HandleInput(aq.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arAq.SceneID, Slot: 1, DX: 940, DY: 672,
	}), tAq)
	aqHPBefore := aq.HP.String()
	arAq.HandleInput(a1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: arAq.SceneID, SX: 444, SY: 612, DX: 700, DY: 612,
	}), tAq+20)
	aqPkts := lubuAdvanceTo(arAq, fcAq, tAq+600)
	if aq.HP.String() != aqHPBefore {
		t.Fatalf("Aquaman dash should absorb off-center 349100: HP %s -> %s", aqHPBefore, aq.HP.String())
	}
	sawAqExp := false
	for _, pkt := range aqPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			if len(su.ExpiredBullets) > 0 {
				sawAqExp = true
			}
		}
	}
	if !sawAqExp {
		t.Fatalf("expected ExpiredBullets when 349100 absorbed off-center by Aquaman")
	}

	// 5. ShiftAll pause/resume shifts 5s MP regen & Space windup without drift.
	arS, fcS, s1, s2 := setupLubuArena(t, nil)
	tS := fcS.Now().UnixMilli()
	s1.MP = 60
	arS.HandleInput(s1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arS.SceneID, Slot: 2, DX: 520, DY: 612,
	}), tS+100) // MP -> 10, windup ends at tS+1100
	shiftDelta := int64(10000)
	fcS.Advance(time.Duration(shiftDelta) * time.Millisecond)
	arS.ShiftAll(shiftDelta)
	_ = lubuAdvanceTo(arS, fcS, tS+shiftDelta+1080)
	if !s1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected Space still winding up 20ms before shifted deadline")
	}
	_ = lubuAdvanceTo(arS, fcS, tS+shiftDelta+1100)
	if s1.Behavior.(interface{ IsReady() bool }).IsReady() || s2.HP.Cmp(s2.MaxHP) >= 0 {
		t.Fatalf("expected Space landed at shifted deadline: ready=%v s2.HP=%s", s1.Behavior.(interface{ IsReady() bool }).IsReady(), s2.HP.String())
	}
	// Shifted 5s regen fires at tS+shiftDelta+5000 (+10 MP -> 20).
	_ = lubuAdvanceTo(arS, fcS, tS+shiftDelta+5000)
	if s1.MP != 20 {
		t.Fatalf("expected shifted 5s regen (+10 MP -> 20), got %d", s1.MP)
	}

	// 6. Borrowed E mode (Kakashi borrowing LuBu E): suppresses empower & LuBu CD packets,
	//    delegates resource spend, and still reports 349211 via CooldownPacket when 349204 active.
	arB, fcB, b1, b2 := setupLubuArena(t, nil)
	tB := fcB.Now().UnixMilli()
	donor := tanks.NewLuBuBehavior()
	bb, ok := donor.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("LuBuBehavior must implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)
	b1.Behavior = donor
	b1.MP = 80
	arB.FlushPackets()
	okCast := donor.Cast(arB, b1, arena.CastRequest{
		Slot: 1, Start: b1.Position, Dest: b2.Position,
	}, tB+100)
	if !okCast {
		t.Fatalf("expected borrowed LuBu E1 cast to succeed")
	}
	if b1.HasBuff(349111, tB+100) || b1.HasBuff(349112, tB+100) || len(b1.Shields) > 0 {
		t.Fatalf("borrowed LuBu E must suppress _empower shield and buffs")
	}
	bPkts := arB.FlushPackets()
	for _, pkt := range bPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown || pkt.MsgID == protocol.MsgSBattleCooldownChg {
			t.Fatalf("borrowed LuBu E must not emit LuBu S1572/S1579 packets")
		}
	}
	_ = lubuAdvanceTo(arB, fcB, tB+150)
	if !b1.HasBuff(349204, tB+150) {
		t.Fatalf("expected borrowed LuBu E1 hit to grant recast buff 349204")
	}
	cpB := donor.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	}).CooldownPacket(arB, b1, 1, tB+150)
	if cpB == nil || binary.LittleEndian.Uint32(cpB.Payload[0:4]) != 349211 {
		t.Fatalf("expected borrowed CooldownPacket(1) to return 349211 during 349204")
	}
}
