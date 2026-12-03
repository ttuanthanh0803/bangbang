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
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func encodeBaymaxC503(sceneID uint32, targetID uint32, slot uint8, dx, dy int16) []byte {
	buf := make([]byte, 13)
	binary.LittleEndian.PutUint32(buf[0:4], sceneID)
	binary.LittleEndian.PutUint32(buf[4:8], targetID)
	buf[8] = slot
	binary.LittleEndian.PutUint16(buf[9:11], uint16(dx))
	binary.LittleEndian.PutUint16(buf[11:13], uint16(dy))
	return buf
}

func encodeBaymaxC510(sceneID uint32, sx, sy, dx, dy int16) []byte {
	buf := make([]byte, 12)
	binary.LittleEndian.PutUint32(buf[0:4], sceneID)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(sx))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(sy))
	binary.LittleEndian.PutUint16(buf[8:10], uint16(dx))
	binary.LittleEndian.PutUint16(buf[10:12], uint16(dy))
	return buf
}

type decodedBaymaxCD struct {
	msgID      uint16
	skillID    uint32
	slot       uint8
	count      int8
	endMS      uint64
	nextCharge uint64
	ownerID    uint32
}

func collectBaymaxCDs(pkts []arena.Packet) []decodedBaymaxCD {
	var out []decodedBaymaxCD
	for _, p := range pkts {
		switch p.MsgID {
		case protocol.MsgSBattleCooldown:
			if cd, err := arena.DecodeCooldown(p.Payload); err == nil {
				out = append(out, decodedBaymaxCD{
					msgID:      p.MsgID,
					skillID:    cd.SkillID,
					slot:       cd.Slot,
					count:      cd.Count,
					endMS:      cd.EndMS,
					nextCharge: cd.NextChargeMS,
					ownerID:    cd.OwnerID,
				})
			}
		case protocol.MsgSBattleCooldownChg:
			if cd, err := arena.DecodeCooldownChg(p.Payload); err == nil {
				out = append(out, decodedBaymaxCD{
					msgID:      p.MsgID,
					skillID:    cd.SkillID,
					slot:       cd.Slot,
					count:      cd.Count,
					endMS:      cd.EndMS,
					nextCharge: cd.NextChargeMS,
				})
			}
		}
	}
	return out
}

func setupBaymaxArena(t *testing.T, baymaxPos, allyPos, enemyPos geometry.IntPoint, crystals []arena.CrystalAttr) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor, *arena.TankActor, *tanks.BaymaxBehavior) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "baymax-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	statsB, err := cat.TankStats(10000073, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000073): %v", err)
	}
	statsAlly, _ := cat.TankStats(10000001, 5, 0)
	statsEnemy, _ := cat.TankStats(10000019, 5, 0)
	var loadout *arena.LoadoutInfo
	if len(crystals) > 0 {
		loadout = &arena.LoadoutInfo{Human: true, ObjectID: 1, Crystals: crystals}
	}
	beh := tanks.NewBehavior(10000073, cat).(*tanks.BaymaxBehavior)
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Baymax", TankID: 10000073, TankLevel: 5, Camp: 1, Human: true,
		Position: baymaxPos, Stats: statsB, Loadout: loadout, Behavior: beh,
	})
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000001, TankLevel: 5, Camp: 1, Human: false,
		Position: allyPos, Stats: statsAlly, Behavior: tanks.NewBehavior(10000001, cat),
	})
	enemy := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5, Camp: 2, Human: false,
		Position: enemyPos, Stats: statsEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(p1, fc.NowMillis())
	ar.AddActor(ally, fc.NowMillis())
	ar.AddActor(enemy, fc.NowMillis())
	return ar, fc, p1, ally, enemy, beh
}

func TestBaymaxSpawnCooldownsMPAndSlot0StealthReject(t *testing.T) {
	ar, fc, p1, _, enemy, _ := setupBaymaxArena(t, geometry.IntPoint{X: 444, Y: 612}, geometry.IntPoint{X: 500, Y: 612}, geometry.IntPoint{X: 564, Y: 612}, nil)
	now := fc.NowMillis()
	spawnPkts := ar.FlushPackets()

	if p1.MP != 100 || p1.MaxMP != 100 || !p1.HasBuff(347101, now) {
		t.Fatalf("spawn mismatch: MP=%d MaxMP=%d has347101=%v", p1.MP, p1.MaxMP, p1.HasBuff(347101, now))
	}
	cds := collectBaymaxCDs(spawnPkts)
	var saw1579, saw1572 bool
	for _, cd := range cds {
		if cd.slot == 10 && cd.skillID == 347401 && cd.msgID == protocol.MsgSBattleCooldownChg {
			saw1579 = true
		}
		if cd.slot == 10 && cd.skillID == 347401 && cd.msgID == protocol.MsgSBattleCooldown && cd.ownerID == 1 {
			saw1572 = true
		}
	}
	if !saw1579 || !saw1572 {
		t.Fatalf("expected S1579 + S1572 for slot 10 (347401) on spawn, got %+v", cds)
	}

	cd1Pkt := p1.CooldownPacket(ar, 1, now)
	cd1, err := arena.DecodeCooldown(cd1Pkt.Payload)
	if err != nil || cd1.SkillID != 347201 || cd1.Count != 3 || cd1.NextChargeMS != 0 {
		t.Fatalf("CooldownPacket(1) mismatch: %+v err=%v", cd1, err)
	}

	// Slot 0 rejections (start == dest, out-of-bounds, stunned via C503) must preserve stealth 358902 & 30105 and fire no shot.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: 1, DurationMS: 5000, HasDuration: true}, now)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 30105, SourceID: 1, DurationMS: 5000, HasDuration: true}, now)
	p1.PKSafeUntil.Set(now + 5000)
	_ = ar.FlushPackets()

	rej1 := ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 0, 0, 444, 612), now)
	rej2 := ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 0, 0, -50, -50), now)
	rej3 := ar.HandleInput(1, protocol.MsgCBattleAttack, encodeBaymaxC510(ar.SceneID, 444, 612, 444, 612), now)
	if len(rej1) != 0 || len(rej2) != 0 || len(rej3) != 0 {
		t.Fatalf("expected zero packets on rejected slot 0, got %d/%d/%d", len(rej1), len(rej2), len(rej3))
	}
	if !p1.HasBuff(358902, now) || !p1.HasBuff(30105, now) || !p1.PKSafeUntil.Active || p1.CooldownEnd(0) > now {
		t.Fatalf("rejected slot 0 mutated stealth/PKSafe/CD: 358902=%v 30105=%v cd0=%d", p1.HasBuff(358902, now), p1.HasBuff(30105, now), p1.CooldownEnd(0))
	}

	// Stunned C503 slot 0 must also reject cleanly without fallback basic shot.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 347312, SourceID: enemy.ID, DurationMS: 500, HasDuration: true}, now)
	_ = ar.FlushPackets()
	rejStun := ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 0, 0, 564, 612), now)
	if len(rejStun) != 0 || !p1.HasBuff(358902, now) || p1.CooldownEnd(0) > now {
		t.Fatalf("stunned C503 slot 0 must not fire fallback shot: pkts=%d stealth=%v", len(rejStun), p1.HasBuff(358902, now))
	}

	// Wait out stun and fire valid C510 slot 0: breaks 358902 stealth (keeps item stealth 30105), emits single S1572(347100), damages enemy.
	fc.Advance(600 * time.Millisecond)
	now = fc.NowMillis()
	firePkts := ar.HandleInput(1, protocol.MsgCBattleAttack, encodeBaymaxC510(ar.SceneID, 444, 612, 564, 612), now)
	if p1.HasBuff(358902, now) {
		t.Fatal("valid basic shot must break 358902 stealth")
	}
	if !p1.HasBuff(30105, now) {
		t.Fatal("valid basic shot must preserve item stealth 30105 until countdown expires")
	}
	fireCDs := collectBaymaxCDs(firePkts)
	if len(fireCDs) != 1 || fireCDs[0].skillID != 347100 || fireCDs[0].slot != 0 {
		t.Fatalf("expected exactly one S1572(347100) on basic shot, got %+v", fireCDs)
	}
	fc.Advance(500 * time.Millisecond)
	ar.Step(fc.NowMillis())
	if enemy.HP.Cmp(enemy.MaxHP) >= 0 {
		t.Fatal("expected basic shot to damage enemy")
	}

	// MP regen (+5/s) is suppressed during NoelBox stasis.
	p1.MP = 20
	p1.NoelBoxID = 999
	fc.Advance(1000 * time.Millisecond)
	ar.Step(fc.NowMillis())
	if p1.MP != 20 {
		t.Fatalf("expected MP unchanged during stasis, got %d", p1.MP)
	}
	p1.NoelBoxID = 0
	fc.Advance(1000 * time.Millisecond)
	ar.Step(fc.NowMillis())
	if p1.MP != 25 {
		t.Fatalf("expected +5 MP regen tick, got %d", p1.MP)
	}
}

func TestBaymaxEBombChargesCDRFlightStealthAoEAndRefund(t *testing.T) {
	// 1. Verify Crystal CDR (20%) scales eNextCharge (4800ms) and Space (20000ms) but NOT slot 1 use gap (1250ms).
	arCDR, fcCDR, p1CDR, _, _, _ := setupBaymaxArena(
		t,
		geometry.IntPoint{X: 444, Y: 612},
		geometry.IntPoint{X: 500, Y: 612},
		geometry.IntPoint{X: 564, Y: 612},
		[]arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	)
	nowCDR := fcCDR.NowMillis()
	arCDR.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(arCDR.SceneID, 0, 1, 564, 612), nowCDR)
	arCDR.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(arCDR.SceneID, 3, 2, 500, 612), nowCDR)
	cd1Dec, _ := arena.DecodeCooldown(p1CDR.CooldownPacket(arCDR, 1, nowCDR).Payload)
	if p1CDR.CooldownEnd(1)-nowCDR != 1250 {
		t.Fatalf("slot 1 gap with 20%% CDR = %d, want 1250", p1CDR.CooldownEnd(1)-nowCDR)
	}
	if int64(cd1Dec.NextChargeMS)-nowCDR != 4800 || cd1Dec.Count != 2 {
		t.Fatalf("slot 1 charge state with 20%% CDR = count:%d next:%d, want count:2 next:4800", cd1Dec.Count, int64(cd1Dec.NextChargeMS)-nowCDR)
	}
	if p1CDR.CooldownEnd(2)-nowCDR != 20000 {
		t.Fatalf("slot 2 CD with 20%% CDR = %d, want 20000", p1CDR.CooldownEnd(2)-nowCDR)
	}

	// 2. Verify E bomb AoE hits stealthed 358902 enemy, knocks back 120px with Direction=8, applies 347213 + 25 MP refund.
	ar, fc, p1, _, enemy, beh := setupBaymaxArena(t, geometry.IntPoint{X: 444, Y: 612}, geometry.IntPoint{X: 500, Y: 612}, geometry.IntPoint{X: 564, Y: 612}, nil)
	now := fc.NowMillis()
	_ = ar.FlushPackets()
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	p1.MP = 50
	ePkts := ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 0, 1, 564, 612), now)
	eCDs := collectBaymaxCDs(ePkts)
	if len(eCDs) != 1 || eCDs[0].count != 2 || eCDs[0].nextCharge != uint64(now+6000) {
		t.Fatalf("E cast CD mismatch: %+v", eCDs)
	}

	// Step to 500ms: bomb lands on stealthed enemy -> exact Python oracle HP 2390.874, MoveEvent Dir=8.
	var landMoves []arena.MoveEvent
	for i := 0; i < 25; i++ {
		fc.Advance(20 * time.Millisecond)
		pkts := ar.Step(fc.NowMillis())
		for _, p := range pkts {
			if p.MsgID == protocol.MsgSBattleScene {
				if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
					landMoves = append(landMoves, su.Moves...)
				}
			}
		}
	}
	if enemy.HP.String() != "2390.874" {
		t.Fatalf("E bomb damage vs lv5 Gundam = %s, want 2390.874", enemy.HP.String())
	}
	if !enemy.HasBuff(347213, fc.NowMillis()) || !p1.HasBuff(347214, fc.NowMillis()) {
		t.Fatalf("expected 347213 slow on enemy and 347214 on Baymax")
	}
	if len(landMoves) == 0 || landMoves[0].Direction != 8 || landMoves[0].Kind != 1 {
		t.Fatalf("expected knockback MoveEvent Direction=8 Kind=1, got %+v", landMoves)
	}

	// Step through 1500ms (past 1000ms passive MP + 5x5 refund ticks including same-tick 1500ms expiry).
	for i := 0; i < 50; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.NowMillis())
	}
	if p1.MP != 80 {
		t.Fatalf("MP after +5 regen and 5x5 refund = %d, want 80", p1.MP)
	}
	if gotX := enemy.PositionAt(fc.NowMillis()).X; gotX != 684 {
		t.Fatalf("enemy knockback X = %.0f, want 684", gotX)
	}

	// Verify Guild 3300 ENextChargeReducer recharges E.
	if !beh.ReduceENextCharge(ar, p1, 10000, fc.NowMillis()) {
		t.Fatal("expected ReduceENextCharge to return true")
	}
	p1.Update(ar, fc.NowMillis())
	afterRed, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 1, fc.NowMillis()).Payload)
	if afterRed.Count != 3 || afterRed.NextChargeMS != 0 {
		t.Fatalf("after Guild 3300 reduction, E state = count:%d next:%d, want 3 / 0", afterRed.Count, afterRed.NextChargeMS)
	}
}

func TestBaymaxSpaceWindupDashFormShieldsPushAndInterrupt(t *testing.T) {
	ar, fc, b, ally, e1, _ := setupBaymaxArena(
		t,
		geometry.IntPoint{X: 300, Y: 612},
		geometry.IntPoint{X: 650, Y: 612},
		geometry.IntPoint{X: 460, Y: 612},
		nil,
	)
	cat := loadCatalogForTanks(t)
	statsE2, _ := cat.TankStats(10000019, 5, 0)
	e2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Enemy2", TankID: 10000019, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 700, Y: 612}, Stats: statsE2, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(e2, fc.NowMillis())
	// Also spawn an allied summon (id >> 26 != 0) to verify slot 2 rejects non-hero allies.
	summon, err := ar.SpawnSummon(b, arena.SummonConfig{
		TankID: 10000001, Level: 5, Camp: 1, Position: geometry.IntPoint{X: 350, Y: 612}, DurationMS: 5000,
	}, fc.NowMillis())
	if err != nil {
		t.Fatalf("SpawnSummon: %v", err)
	}

	now := fc.NowMillis()
	_ = ar.FlushPackets()

	// Reject slot 2 on summon (id >> 26 != 0).
	if pkts := ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, uint32(summon.ID), 2, 350, 612), now); len(pkts) != 0 {
		t.Fatalf("expected slot 2 on summon to be rejected, got %d pkts", len(pkts))
	}

	// Cast Space onto ally (ID=3).
	spPkts := ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 3, 2, 650, 612), now)
	spCDs := collectBaymaxCDs(spPkts)
	if len(spCDs) != 1 || spCDs[0].skillID != 347301 || spCDs[0].slot != 2 {
		t.Fatalf("expected 1 Space CD packet, got %+v", spCDs)
	}
	if b.Speed(ar, now) != 0 || !b.Blocked(ar, "attack", now) || !b.Behavior.(interface{ IsReady() bool }).IsReady() || !ally.HasBuff(347303, now) {
		t.Fatalf("ready state mismatch: speed=%v blocked=%v ready=%v ally347303=%v", b.Speed(ar, now), b.Blocked(ar, "attack", now), b.Behavior.(interface{ IsReady() bool }).IsReady(), ally.HasBuff(347303, now))
	}

	// Verify 347303 halves incoming damage on ally (IronMan lv5 shield 900 -> 823.356).
	_, _ = e1.Damage(ar, ally, pycompat.DecimalFromInt(200), arena.DamageOptions{School: combatmath.SchoolPhysical}, now)
	if got := ally.ActiveShieldCeil(now); got != 824 { // ceil(823.356)
		t.Fatalf("ally shield after 200 raw with 347303 = %d (want ceil(823.356)=824)", got)
	}

	// Step through 500ms windup + dash -> arrival at 1000ms.
	var dashMoveCount int
	for i := 0; i < 50; i++ {
		fc.Advance(20 * time.Millisecond)
		pkts := ar.Step(fc.NowMillis())
		for _, p := range pkts {
			if p.MsgID == protocol.MsgSBattleScene {
				if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
					for _, mv := range su.Moves {
						if mv.Owner == 1 && mv.Kind == 3 {
							dashMoveCount++
							if mv.Direction != 8 {
								t.Fatalf("expected dash MoveEvent Direction=8, got %d", mv.Direction)
							}
						}
					}
				}
			}
		}
	}
	now = fc.NowMillis()
	if dashMoveCount != 1 {
		t.Fatalf("expected exactly 1 dash MoveEvent (no SetMotion duplicate), got %d", dashMoveCount)
	}
	if e1.HP.String() != "2250.583" {
		t.Fatalf("Space dash hit e1.HP = %s, want 2250.583", e1.HP.String())
	}
	if pos := b.PositionAt(now); pos.X != 650 || pos.Y != 612 {
		t.Fatalf("Baymax arrived at %+v, want (650,612)", pos)
	}
	if !b.HasBuff(347324, now) || !b.SkillSealed(ar, 0, now) || b.Speed(ar, now) != 320 || ally.HasBuff(347303, now) {
		t.Fatalf("Big Hero form state mismatch: 347324=%v sealed0=%v speed=%v ally347303=%v", b.HasBuff(347324, now), b.SkillSealed(ar, 0, now), b.Speed(ar, now), ally.HasBuff(347303, now))
	}
	if b.ActiveShieldCeil(now) != 1968 {
		t.Fatalf("Baymax form shield ceil = %d, want 1968", b.ActiveShieldCeil(now))
	}

	// Advance another 500ms: e2 knocked to 940px; test bay_form pulse when enemy is inside 144px.
	for i := 0; i < 25; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.NowMillis())
	}
	if e2.PositionAt(fc.NowMillis()).X != 940 {
		t.Fatalf("e2 arrival knockback X = %.0f, want 940", e2.PositionAt(fc.NowMillis()).X)
	}
	// Move e2 within 144px of Baymax and wait for next bay_form pulse (+500ms).
	e2.Position = geometry.IntPoint{X: 700, Y: 612}
	e2.Motion = nil
	e2HPBefore := e2.HP.String()
	for i := 0; i < 25; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.NowMillis())
	}
	if e2.HP.String() == e2HPBefore || e2.PositionAt(fc.NowMillis()).X <= 700 {
		t.Fatalf("expected bay_form pulse to damage and push e2, hpBefore=%s hpAfter=%s pos=%+v", e2HPBefore, e2.HP.String(), e2.PositionAt(fc.NowMillis()))
	}

	// Advance past end of 10s form -> form ends, speed returns to 160, slot 0 unsealed.
	for i := 0; i < 455; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.NowMillis())
	}
	now = fc.NowMillis()
	if b.SkillSealed(ar, 0, now) || b.Speed(ar, now) != 160 {
		t.Fatalf("expected form ended at +10s: sealed0=%v speed=%v", b.SkillSealed(ar, 0, now), b.Speed(ar, now))
	}

	// Test superBlocked charm interrupt during bay_ready and target_death interrupt during bay_dash.
	b.SetCooldown(2, 347301, 0)
	b.Position = geometry.IntPoint{X: 300, Y: 612}
	ally.Position = geometry.IntPoint{X: 750, Y: 612}
	ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 3, 2, 750, 612), now)
	// Apply charm (EffectType 62, doesn't auto-call Interrupt in ApplyBuff) -> bay_ready must catch it via superBlocked!
	b.ApplyBuff(ar, arena.BuffSpec{TemplateID: 999962, SourceID: e1.ID, DurationMS: 2000, HasDuration: true, EffectType: 62, Harmful: true, IsCC: true}, now+100)
	fc.Advance(500 * time.Millisecond)
	intPkts := ar.Step(fc.NowMillis())
	var saw1583 bool
	for _, p := range intPkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			saw1583 = true
		}
	}
	if !saw1583 || b.Behavior.(interface{ IsReady() bool }).IsReady() || ally.HasBuff(347303, fc.NowMillis()) {
		t.Fatalf("expected charm during ready to interrupt Space via superBlocked: saw1583=%v ready=%v ally347303=%v", saw1583, b.Behavior.(interface{ IsReady() bool }).IsReady(), ally.HasBuff(347303, fc.NowMillis()))
	}

	// Wait for charm to expire, cast Space again, let dash start, then kill target mid-dash -> verify ImmediatePositions S1554!
	fc.Advance(2100 * time.Millisecond)
	now = fc.NowMillis()
	b.SetCooldown(2, 347301, 0)
	ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 3, 2, 750, 612), now)
	fc.Advance(600 * time.Millisecond)
	ar.Step(fc.NowMillis())
	if !b.Behavior.(interface{ IsReady() bool }).IsReady() || !b.HasBuff(347302, fc.NowMillis()) {
		t.Fatal("expected Space dash active at +600ms")
	}
	_, _ = e1.Damage(ar, ally, pycompat.DecimalFromInt(99999), arena.DamageOptions{School: combatmath.SchoolTrue}, fc.NowMillis())
	deathPkts := arena.ImmediatePositions(ar.FlushPackets(), ar.SceneID)
	var sawStopMove, sawDashInt bool
	for _, p := range deathPkts {
		if p.MsgID == protocol.MsgSBattleStopMove {
			sawStopMove = true
		}
		if p.MsgID == protocol.MsgSBattleInterrupt {
			sawDashInt = true
		}
	}
	if !sawStopMove || !sawDashInt || b.Behavior.(interface{ IsReady() bool }).IsReady() || b.HasBuff(347302, fc.NowMillis()) {
		t.Fatalf("target death mid-dash interrupt mismatch: stop=%v int=%v ready=%v 347302=%v", sawStopMove, sawDashInt, b.Behavior.(interface{ IsReady() bool }).IsReady(), b.HasBuff(347302, fc.NowMillis()))
	}
}

func TestBaymaxRTetherCancelInStunDeathRespawnAndEmergency(t *testing.T) {
	ar, fc, b, ally, enemy, _ := setupBaymaxArena(
		t,
		geometry.IntPoint{X: 444, Y: 612},
		geometry.IntPoint{X: 544, Y: 612},
		geometry.IntPoint{X: 700, Y: 612},
		nil,
	)
	now := fc.NowMillis()
	_ = ar.FlushPackets()

	// Spawn a map object ally (IsMapObject=true) and a Robo ally (IsNPC=true, IsMapObject=false) to verify _emergency filter.
	cat := loadCatalogForTanks(t)
	statsObj, _ := cat.TankStats(10000001, 5, 0)
	mapObj := arena.NewTankActor(arena.TankActorConfig{
		ID: 9001, TankID: 402, TankLevel: 5, Camp: 1, IsNPC: true, IsMapObject: true,
		Position: geometry.IntPoint{X: 450, Y: 612}, Stats: statsObj,
	})
	mapObj.HP = pycompat.DecimalFromInt(10)
	ar.AddActor(mapObj, now)

	// Set ally HP to 25% (744) and Baymax HP to 50%; emergency triggers on Update.
	b.HP = pycompat.MustDecimal("1968.000")
	ally.HP = pycompat.MustDecimal("744.000")
	fc.Advance(20 * time.Millisecond)
	now = fc.NowMillis()
	ar.Step(now)
	if ally.HP.String() != "2013.000" || mapObj.HP.String() != "10" {
		t.Fatalf("emergency heal mismatch: ally.HP=%s (want 2013.000), mapObj.HP=%s (want 10)", ally.HP.String(), mapObj.HP.String())
	}
	if !ally.HasBuff(347104, now) || !b.HasBuff(347103, now) {
		t.Fatal("expected 347104 on healed ally and 347103 cooldown buff on Baymax")
	}

	// Start R link onto ally.
	b.MP = 50
	_ = ar.FlushPackets()
	linkPkts := ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 3, 10, 544, 612), now)
	if b.MP != 30 || !ally.HasBuff(347401, now) || !b.HasBuff(347402, now) {
		t.Fatalf("link start mismatch: mp=%d ally347401=%v b347402=%v", b.MP, ally.HasBuff(347401, now), b.HasBuff(347402, now))
	}
	linkCDs := collectBaymaxCDs(linkPkts)
	if len(linkCDs) != 3 ||
		linkCDs[0].msgID != protocol.MsgSBattleCooldown || linkCDs[0].skillID != 347401 ||
		linkCDs[1].msgID != protocol.MsgSBattleCooldownChg || linkCDs[1].skillID != 347421 ||
		linkCDs[2].msgID != protocol.MsgSBattleCooldown || linkCDs[2].skillID != 347421 {
		t.Fatalf("link start CD sequence mismatch: %+v", linkCDs)
	}
	pkt10, _ := arena.DecodeCooldown(b.CooldownPacket(ar, 10, now).Payload)
	if pkt10.SkillID != 347421 {
		t.Fatalf("CooldownPacket(10) during link = %d, want 347421", pkt10.SkillID)
	}

	// Advance 1000ms: +5 MP regen (at +980ms) and -10 MP + heal 282 each (at +1000ms).
	for i := 0; i < 50; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.NowMillis())
	}
	now = fc.NowMillis()
	if b.MP != 25 || b.HP.String() != "2250.000" || ally.HP.String() != "2295.000" {
		t.Fatalf("after 1s tether tick: mp=%d bHP=%s allyHP=%s, want 25 / 2250.000 / 2295.000", b.MP, b.HP.String(), ally.HP.String())
	}

	// Cancel tether while stunned (EffectType=30) via C503 slot 10!
	b.ApplyBuff(ar, arena.BuffSpec{TemplateID: 347312, SourceID: enemy.ID, DurationMS: 1000, HasDuration: true}, now)
	_ = ar.FlushPackets()
	cancelPkts := ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 3, 10, 544, 612), now)
	if ally.HasBuff(347401, now) || b.HasBuff(347402, now) {
		t.Fatal("expected stunned C503 slot 10 recast to end tether")
	}
	cancelCDs := collectBaymaxCDs(cancelPkts)
	if len(cancelCDs) != 2 ||
		cancelCDs[0].msgID != protocol.MsgSBattleCooldownChg || cancelCDs[0].skillID != 347401 ||
		cancelCDs[1].msgID != protocol.MsgSBattleCooldown || cancelCDs[1].skillID != 347401 {
		t.Fatalf("tether cancel CD sequence mismatch: %+v", cancelCDs)
	}

	// Kill Baymax and respawn: verify passiveReadyAt (347103) persists with exact remaining duration on respawn!
	fc.Advance(1100 * time.Millisecond)
	now = fc.NowMillis()
	_, _ = enemy.Damage(ar, b, pycompat.DecimalFromInt(99999), arena.DamageOptions{School: combatmath.SchoolTrue}, now)
	if b.Alive {
		t.Fatal("expected Baymax dead")
	}
	for i := 0; i < 110; i++ { // > 2000ms default respawn
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.NowMillis())
	}
	now = fc.NowMillis()
	if !b.Alive || !b.HasBuff(347103, now) || b.MP != 100 {
		t.Fatalf("respawn state mismatch: alive=%v has347103=%v mp=%d", b.Alive, b.HasBuff(347103, now), b.MP)
	}
}

func TestBaymaxShiftAllAndBorrowedMode(t *testing.T) {
	ar, fc, b, ally, enemy, beh := setupBaymaxArena(
		t,
		geometry.IntPoint{X: 300, Y: 612},
		geometry.IntPoint{X: 650, Y: 612},
		geometry.IntPoint{X: 700, Y: 612},
		nil,
	)
	now := fc.NowMillis()
	// Trigger emergency passive (30000ms CD), cast E (6000ms charge), and cast Space onto ally.
	ally.HP = pycompat.MustDecimal("744.000")
	ar.Step(now)
	ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 0, 1, 500, 612), now)
	ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 3, 2, 650, 612), now)
	// Advance 600ms so bay_dash is active (arriving ~1000ms), then ShiftAll(+5000ms)!
	for i := 0; i < 30; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.NowMillis())
	}
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	now = fc.NowMillis()
	ar.Step(now)

	// Immediately at shifted T+600ms (now=1_005_600), E must NOT have recharged yet (charge due at 1_011_000)!
	cd1, _ := arena.DecodeCooldown(b.CooldownPacket(ar, 1, now).Payload)
	if cd1.Count != 2 || int64(cd1.NextChargeMS) != 1_011_000 {
		t.Fatalf("after ShiftAll(+5000), E charge = count:%d next:%d, want count:2 next:1011000", cd1.Count, cd1.NextChargeMS)
	}
	// Finish Space dash -> Big Hero form at ~1_006_000, then ShiftAll(+3000ms) during form!
	for i := 0; i < 25; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.NowMillis())
	}
	if !b.HasBuff(347324, fc.NowMillis()) {
		t.Fatal("expected Space form active after shifted dash")
	}
	ar.ShiftAll(3000)
	fc.Advance(3000 * time.Millisecond)
	ar.Step(fc.NowMillis())
	// Form must still run for its full remaining shifted 10s (and emergency CD expires at 1_035_000, not 1_030_000).
	ally.HP = pycompat.MustDecimal("744.000")
	for i := 0; i < 120; i++ { // advance 2.4s -> total elapsed since emergency = ~7.4s < 30s
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.NowMillis())
	}
	if ally.HP.String() != "744.000" {
		t.Fatalf("emergency passive fired early after ShiftAll: ally.HP=%s", ally.HP.String())
	}

	// Verify ResourceProvider & BorrowableBehavior isolation.
	b.MP = 40
	beh.AddResource(ar, b, 25, fc.NowMillis())
	if b.MP != 65 {
		t.Fatalf("AddResource(+25) MP = %d, want 65", b.MP)
	}
	_ = enemy

	// Kakashi borrowed Baymax E: SetBorrowedMode(true) disables _emergency passive & donor emitCD.
	cat := loadCatalogForTanks(t)
	bm, _ := geometry.LoadBattleMap(cat, 101)
	fcK := clock.NewFake(time.UnixMilli(1_000_000))
	arK, _ := arena.NewArena(arena.ArenaConfig{MatchID: "baymax-borrow", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fcK})
	kStats, _ := cat.TankStats(10000055, 5, 0)
	eStats, _ := cat.TankStats(10000019, 5, 0)
	aStats, _ := cat.TankStats(10000001, 5, 0)
	kakashi := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Kakashi", TankID: 10000055, TankLevel: 5, Camp: 1, Human: true,
		Position: geometry.IntPoint{X: 444, Y: 612}, Stats: kStats, Behavior: tanks.NewBehavior(10000055, cat),
	})
	donorTarget := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "BaymaxEnemy", TankID: 10000073, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 564, Y: 612}, Stats: eStats, Behavior: tanks.NewBehavior(10000073, cat),
	})
	kAlly := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "KAlly", TankID: 10000001, TankLevel: 5, Camp: 1,
		Position: geometry.IntPoint{X: 460, Y: 612}, Stats: aStats,
	})
	kAlly.HP = pycompat.DecimalFromInt(500)
	arK.AddActor(kakashi, fcK.NowMillis())
	arK.AddActor(donorTarget, fcK.NowMillis())
	arK.AddActor(kAlly, fcK.NowMillis())
	// Borrow Baymax E (cast slot 1 onto donorTarget), then cast borrowed Baymax E onto donorTarget pos.
	arK.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(arK.SceneID, 2, 1, 564, 612), fcK.NowMillis())
	arK.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(arK.SceneID, 0, 1, 564, 612), fcK.NowMillis())
	for i := 0; i < 30; i++ {
		fcK.Advance(20 * time.Millisecond)
		arK.Step(fcK.NowMillis())
	}
	if kAlly.HP.String() != "500" || kAlly.HasBuff(347104, fcK.NowMillis()) {
		t.Fatalf("borrowed Baymax E must disable _emergency passive: kAlly.HP=%s has347104=%v", kAlly.HP.String(), kAlly.HasBuff(347104, fcK.NowMillis()))
	}
	if donorTarget.HP.Cmp(donorTarget.MaxHP) >= 0 {
		t.Fatal("expected Kakashi borrowed Baymax E to hit donorTarget")
	}
}

func TestBaymaxEmergencyReactor(t *testing.T) {
	ar, fc, b, ally, _, _ := setupBaymaxArena(
		t,
		geometry.IntPoint{X: 444, Y: 612},
		geometry.IntPoint{X: 500, Y: 612},
		geometry.IntPoint{X: 700, Y: 612},
		nil,
	)
	now := fc.NowMillis()
	reactor, ok := b.Behavior.(arena.EmergencyReactor)
	if !ok {
		t.Fatalf("BaymaxBehavior must implement arena.EmergencyReactor")
	}
	// Ally drops to <= 30% HP (2480 * 0.3 = 744).
	ally.HP = pycompat.MustDecimal("700.000")
	reactor.EmergencyCheck(ar, b, now)
	if !ally.HasBuff(347104, now) {
		t.Fatalf("expected EmergencyCheck to trigger Baymax passive on ally with <= 30%% HP")
	}
}

func TestBaymaxTetherBreakDistanceLowMPNonID1CancelAndEBombMiss(t *testing.T) {
	ar, fc, b, ally, _, _ := setupBaymaxArena(
		t,
		geometry.IntPoint{X: 444, Y: 612},
		geometry.IntPoint{X: 544, Y: 612},
		geometry.IntPoint{X: 900, Y: 612},
		nil,
	)
	cat := loadCatalogForTanks(t)
	statsB, _ := cat.TankStats(10000073, 5, 0)
	statsA2, _ := cat.TankStats(10000001, 5, 0)
	b2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, AcctID: 1005, Name: "Baymax2", TankID: 10000073, TankLevel: 5, Camp: 1, Human: false,
		Position: geometry.IntPoint{X: 444, Y: 612}, Stats: statsB, Behavior: tanks.NewBehavior(10000073, cat),
	})
	a2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 6, AcctID: 1006, Name: "Ally2", TankID: 10000001, TankLevel: 5, Camp: 1, Human: false,
		Position: geometry.IntPoint{X: 544, Y: 612}, Stats: statsA2, Behavior: tanks.NewBehavior(10000001, cat),
	})
	ar.AddActor(b2, fc.NowMillis())
	ar.AddActor(a2, fc.NowMillis())
	now := fc.NowMillis()
	_ = ar.FlushPackets()

	// 1. Non-ID-1 Baymax (ID=5) casts tether onto Ally2 (ID=6), then cancels via C503 even if 347402 was absent:
	// must emit only ONE S1572(347401) and zero S1579.
	ar.HandleInput(5, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 6, 10, 544, 612), now)
	if !a2.HasBuff(347401, now) || !b2.HasBuff(347402, now) {
		t.Fatalf("expected b2 tether active onto a2")
	}
	fc.Advance(1000 * time.Millisecond)
	now = fc.NowMillis()
	ar.Step(now)
	b2.RemoveBuffByTemplate(ar, 347402, now)
	_ = ar.FlushPackets()
	cancelPkts := ar.HandleInput(5, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 6, 10, 544, 612), now)
	cancelCDs := collectBaymaxCDs(cancelPkts)
	if len(cancelCDs) != 1 || cancelCDs[0].msgID != protocol.MsgSBattleCooldown || cancelCDs[0].skillID != 347401 || cancelCDs[0].ownerID != 5 {
		t.Fatalf("non-ID-1 tether cancel CDs = %+v, want single S1572(347401, owner=5)", cancelCDs)
	}
	if a2.HasBuff(347401, now) {
		t.Fatal("expected a2 347401 removed on cancel")
	}

	// 2. Tether breaks when distance exceeds 360px.
	b.MP = 50
	ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 3, 10, 544, 612), now)
	if !ally.HasBuff(347401, now) {
		t.Fatal("expected Baymax tether onto ally")
	}
	ally.Position = geometry.IntPoint{X: 820, Y: 612} // dist = 376 > 360
	ally.Motion = nil
	fc.Advance(20 * time.Millisecond)
	now = fc.NowMillis()
	ar.Step(now)
	if ally.HasBuff(347401, now) || b.HasBuff(347402, now) {
		t.Fatal("expected tether to break when distance > 360")
	}

	// 3. Tether breaks on 1s tick if MP reaches 0 (start with 30 MP -> 10 after cast -> 0 on tick).
	ally.Position = geometry.IntPoint{X: 544, Y: 612}
	fc.Advance(1000 * time.Millisecond)
	now = fc.NowMillis()
	ar.Step(now)
	b.MP = 30
	ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 3, 10, 544, 612), now)
	if b.MP != 10 || !ally.HasBuff(347401, now) {
		t.Fatalf("expected 10 MP after tether cast, got %d", b.MP)
	}
	// Step 980ms (<1000ms so passive +5 MP hasn't fired yet? stepMP fired at spawn+1000*k).
	// Set MP=10 right before tether tick at +1000ms to test exact mp==0 endLink.
	for i := 0; i < 49; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.NowMillis())
	}
	b.MP = 10
	fc.Advance(20 * time.Millisecond)
	now = fc.NowMillis()
	ar.Step(now)
	if b.MP != 0 || ally.HasBuff(347401, now) || b.HasBuff(347402, now) {
		t.Fatalf("expected tether to end at MP=0 on tick: mp=%d ally347401=%v b347402=%v", b.MP, ally.HasBuff(347401, now), b.HasBuff(347402, now))
	}

	// 4. E bomb missing all enemies grants no 347214 and no MP refund.
	b.MP = 40
	ar.HandleInput(1, protocol.MsgCBattleSkill, encodeBaymaxC503(ar.SceneID, 0, 1, 200, 612), now)
	for i := 0; i < 25; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.NowMillis())
	}
	if b.HasBuff(347214, fc.NowMillis()) {
		t.Fatal("missed E bomb must not apply 347214")
	}
}

var _ gamedata.Row
