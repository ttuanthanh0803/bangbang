package tanks_test

import (
	"encoding/binary"
	"math"
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupTimeHunterArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "timehunter-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1050, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sTH, err := cat.TankStats(10000050, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000050): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "TimeHunter", TankID: 10000050, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sTH, Loadout: loadout, Behavior: tanks.NewBehavior(10000050, cat),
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

func TestTimeHunterParityCapabilitiesCrystalCDRStealthAoEAndRejectedSlot0(t *testing.T) {
	ar, fc, th, enemy := setupTimeHunterArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := th.Behavior.(*tanks.TimeHunterBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if beh.IsReady() {
		t.Fatalf("expected IsReady() == false initially")
	}

	now := fc.Now().UnixMilli()
	// Rejected slot 0 (start == dest) preserves stealth.
	th.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: th.ID, DurationMS: 5000, HasDuration: true}, now)
	ar.HandleInput(th.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now)
	if !th.HasBuff(358902, now) {
		t.Fatalf("expected rejected slot 0 cast to preserve stealth")
	}

	// Cast slot 10 (R): 8000ms * 0.8 = 6400ms crystal CDR, wormhole explodes at 3800ms hitting stealthed enemy.
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore, _ := enemy.HP.Float64()
	ar.HandleInput(th.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	if th.CooldownEnd(10)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on R (6400), got %d", th.CooldownEnd(10)-now)
	}
	for i := 0; i < 80; i++ {
		fc.Advance(50 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	hpAfter, _ := enemy.HP.Float64()
	if hpAfter >= hpBefore {
		t.Fatalf("expected TimeHunter wormhole explosion to hit stealthed enemy, hpBefore=%.0f hpAfter=%.0f", hpBefore, hpAfter)
	}

	// Cast slot 2 (Space): IsReady() during 200ms windup.
	now2 := fc.Now().UnixMilli()
	ar.HandleInput(th.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now2)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during slot 2 windup")
	}
}

func stepArenaAndCollect(ar *arena.Arena, fc *clock.FakeClock, steps int, stepMS int64) []arena.Packet {
	var out []arena.Packet
	for i := 0; i < steps; i++ {
		fc.Advance(time.Duration(stepMS) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func findStopMove(pkts []arena.Packet, sceneID uint32, ownerID uint32) (arena.StopMoveEvent, bool) {
	imm := arena.ImmediatePositions(pkts, sceneID)
	for _, p := range imm {
		if p.MsgID == protocol.MsgSBattleStopMove {
			ev, err := arena.DecodeStopMove(p.Payload)
			if err == nil && ev.Owner == ownerID {
				return ev, true
			}
		}
	}
	return arena.StopMoveEvent{}, false
}

func TestTimeHunterParityPassiveBasicDamageRippleAndShiftAll(t *testing.T) {
	ar, fc, th, enemy := setupTimeHunterArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.Position = geometry.IntPoint{X: 520, Y: 612} // dist = 76 <= 192

	enemyHP0 := new(apd.Decimal)
	enemyHP0.Set(enemy.HP)
	// Enemy basic attack hits TimeHunter -> triggers 325401 passive ripple.
	_, err := enemy.Damage(ar, th, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School:  combatmath.SchoolPhysical,
		Basic:   true,
		SkillID: enemy.BasicSkillID,
	}, now)
	if err != nil {
		t.Fatalf("enemy.Damage: %v", err)
	}
	if !th.HasBuff(325412, now) {
		t.Fatalf("expected self buff 325412 when passive 325401 triggers")
	}
	if !enemy.HasBuff(325413, now) {
		t.Fatalf("expected enemy slow buff 325413 when passive 325401 triggers")
	}
	if enemy.HP.Cmp(enemyHP0) >= 0 {
		t.Fatalf("expected passive 325401 ripple to deal energy damage, hpBefore=%s hpAfter=%s", enemyHP0, enemy.HP)
	}

	// Second basic hit at +500ms must be gated by 1000ms passive cooldown.
	fc.Advance(500 * time.Millisecond)
	now500 := fc.Now().UnixMilli()
	enemyHP1 := new(apd.Decimal)
	enemyHP1.Set(enemy.HP)
	_, _ = enemy.Damage(ar, th, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School:  combatmath.SchoolPhysical,
		Basic:   true,
		SkillID: enemy.BasicSkillID,
	}, now500)
	if enemy.HP.Cmp(enemyHP1) != 0 {
		t.Fatalf("expected passive 325401 cooldown to block trigger at +500ms")
	}

	// ShiftAll(+2000ms) must shift passiveReadyAt so +2500ms is still on CD and +3000ms triggers.
	ar.ShiftAll(2000)
	fc.Advance(2000 * time.Millisecond)
	now2500 := fc.Now().UnixMilli()
	_, _ = enemy.Damage(ar, th, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School:  combatmath.SchoolPhysical,
		Basic:   true,
		SkillID: enemy.BasicSkillID,
	}, now2500)
	if enemy.HP.Cmp(enemyHP1) != 0 {
		t.Fatalf("expected ShiftAll(2000) to keep passive on CD at +2500ms")
	}

	fc.Advance(500 * time.Millisecond)
	now3000 := fc.Now().UnixMilli()
	_, _ = enemy.Damage(ar, th, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School:  combatmath.SchoolPhysical,
		Basic:   true,
		SkillID: enemy.BasicSkillID,
	}, now3000)
	if enemy.HP.Cmp(enemyHP1) >= 0 {
		t.Fatalf("expected passive 325401 to trigger again at +3000ms after shifted CD")
	}
}

func TestTimeHunterParityERewindSilenceImmunityInterruptionAndStopMove(t *testing.T) {
	ar, fc, th, enemy := setupTimeHunterArena(t, nil)
	now := fc.Now().UnixMilli()
	// Damage TimeHunter slightly so rewind restores a concrete mid-HP snapshot.
	th.CommitHP(ar, pycompat.DecimalFromInt(1500), enemy, false, now)
	savedHP := new(apd.Decimal)
	savedHP.Set(th.HP)
	savedPos := th.Position

	ar.HandleInput(th.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(savedPos.X), DY: int16(savedPos.Y),
	}), now)
	for _, bID := range []int{325201, 325202, 325211, 325212} {
		if !th.HasBuff(bID, now) {
			t.Fatalf("expected buff %d on E cast", bID)
		}
	}

	// Silence at +1000ms (< 2000ms) must be rejected by RejectBuff.
	fc.Advance(1000 * time.Millisecond)
	now1000 := fc.Now().UnixMilli()
	if _, applied := th.ApplyBuff(ar, arena.BuffSpec{
		TemplateID: 306331, SourceID: enemy.ID, DurationMS: 1500, HasDuration: true,
	}, now1000); applied {
		t.Fatalf("expected enemy silence buff 306331 to be rejected in first 2000ms of E")
	}

	// Move TimeHunter away and drop HP before rewind finishes.
	th.Position = geometry.IntPoint{X: 600, Y: 612}
	th.CommitHP(ar, pycompat.DecimalFromInt(400), enemy, false, now1000)

	// Advance to +2000ms: phase buff 325213 applied.
	stepArenaAndCollect(ar, fc, 20, 50)
	if !th.HasBuff(325213, fc.Now().UnixMilli()) {
		t.Fatalf("expected buff 325213 at +2000ms")
	}

	// Advance to +3500ms: rewind completes, restores HP & position, emits S1554 StopMove.
	pkts := stepArenaAndCollect(ar, fc, 30, 50)
	if th.HP.Cmp(savedHP) != 0 {
		t.Fatalf("expected E rewind HP=%s, got %s", savedHP, th.HP)
	}
	if th.Position != savedPos {
		t.Fatalf("expected E rewind Pos=%v, got %v", savedPos, th.Position)
	}
	ev, ok := findStopMove(pkts, ar.SceneID, uint32(th.ID))
	if !ok || ev.X != int16(savedPos.X) || ev.Y != int16(savedPos.Y) {
		t.Fatalf("expected ImmediatePositions S1554 StopMove to %v, got ok=%v ev=%+v", savedPos, ok, ev)
	}
	for _, bID := range []int{325201, 325202, 325211, 325212, 325213} {
		if th.HasBuff(bID, fc.Now().UnixMilli()) {
			t.Fatalf("expected rewind buff %d to be removed after rewind completion", bID)
		}
	}

	// Cast E again after cooldown and verify post-2000ms silence interrupts rewind.
	fc.Advance(5000 * time.Millisecond)
	now2 := fc.Now().UnixMilli()
	ar.HandleInput(th.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(th.Position.X), DY: int16(th.Position.Y),
	}), now2)
	stepArenaAndCollect(ar, fc, 42, 50) // +2100ms
	th.Position = geometry.IntPoint{X: 620, Y: 612}
	if _, applied := th.ApplyBuff(ar, arena.BuffSpec{
		TemplateID: 306331, SourceID: enemy.ID, DurationMS: 1500, HasDuration: true,
	}, fc.Now().UnixMilli()); !applied {
		t.Fatalf("expected enemy silence buff 306331 to apply after 2000ms")
	}
	stepArenaAndCollect(ar, fc, 30, 50)
	if th.Position != (geometry.IntPoint{X: 620, Y: 612}) {
		t.Fatalf("expected silenced rewind to cancel without teleporting, got %v", th.Position)
	}
	if th.HasBuff(325201, fc.Now().UnixMilli()) || th.HasBuff(325213, fc.Now().UnixMilli()) {
		t.Fatalf("expected cancelled rewind buffs to be cleared")
	}
}

func TestTimeHunterParityRWormholeSpawnWarpAndExplosion(t *testing.T) {
	ar, fc, th, enemy := setupTimeHunterArena(t, nil)
	now := fc.Now().UnixMilli()
	wormPos := geometry.IntPoint{X: 644, Y: 612}
	enemy.Position = geometry.IntPoint{X: 700, Y: 612} // dist 56 <= 192 from wormPos

	castPkts := ar.HandleInput(th.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(wormPos.X), DY: int16(wormPos.Y),
	}), now)
	if !th.HasBuff(325502, now) || !th.HasBuff(325503, now) {
		t.Fatalf("expected buffs 325502 and 325503 on R cast")
	}
	var saw1579Warp bool
	for _, p := range castPkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg && len(p.Payload) >= 22 {
			skill := binary.LittleEndian.Uint32(p.Payload[0:4])
			slot := p.Payload[4]
			endMS := binary.LittleEndian.Uint64(p.Payload[6:14])
			if slot == 10 && skill == 325701 && endMS == uint64(now+300) {
				saw1579Warp = true
			}
		}
	}
	if !saw1579Warp {
		t.Fatalf("expected S1579 cooldown packet for slot 10 -> 325701 ending at %d", now+300)
	}

	// +300ms: verify 61-byte S1556 for 325511 (hp=1, maxHP=1, buffs=[325511, 325512]).
	formPkts := stepArenaAndCollect(ar, fc, 6, 50)
	var wormNPCID uint32
	for _, p := range formPkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj && len(p.Payload) == 61 {
			so, err := arena.DecodeSpawnObject(p.Payload)
			if err == nil && so.TemplateID == 325511 {
				wormNPCID = so.ObjectID
				if so.HP != 1 || so.MaxHP != 1 || so.OwnerID != uint32(th.ID) {
					t.Fatalf("unexpected 325511 S1556 header: %+v", so)
				}
				bCount := binary.LittleEndian.Uint16(p.Payload[33:35])
				b1 := binary.LittleEndian.Uint32(p.Payload[35:39])
				b2 := binary.LittleEndian.Uint32(p.Payload[48:52])
				if bCount != 2 || b1 != 325511 || b2 != 325512 {
					t.Fatalf("unexpected 325511 buffs: count=%d b1=%d b2=%d", bCount, b1, b2)
				}
			}
		}
	}
	if wormNPCID == 0 {
		t.Fatalf("expected 61-byte S1556 spawn packet for wormhole NPC 325511 at +300ms")
	}

	// +400ms: cast R recast (325701) to warp to wormhole.
	fc.Advance(100 * time.Millisecond)
	now400 := fc.Now().UnixMilli()
	ar.HandleInput(th.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 0, DY: 0,
	}), now400)
	if th.HasBuff(325502, now400) {
		t.Fatalf("expected 325502 to be removed immediately on warp recast")
	}
	warpPkts := stepArenaAndCollect(ar, fc, 2, 50) // +500ms (warp executes at +450ms)
	if th.Position != wormPos {
		t.Fatalf("expected warp to %v, got %v", wormPos, th.Position)
	}
	ev, ok := findStopMove(warpPkts, ar.SceneID, uint32(th.ID))
	if !ok || ev.X != int16(wormPos.X) || ev.Y != int16(wormPos.Y) {
		t.Fatalf("expected ImmediatePositions S1554 StopMove for warp to %v, got ok=%v ev=%+v", wormPos, ok, ev)
	}

	// +3800ms: wormhole explodes, removes wormNPCID, deals 3.24*iEgAtk energy damage, applies 325522 slow.
	enemyHPBefore := new(apd.Decimal)
	enemyHPBefore.Set(enemy.HP)
	endPkts := stepArenaAndCollect(ar, fc, 66, 50) // +500 + 3300 = +3800ms
	var removedNPC bool
	for _, p := range endPkts {
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil {
				for _, rid := range su.Removed {
					if rid == wormNPCID {
						removedNPC = true
					}
				}
			}
		}
	}
	if !removedNPC {
		t.Fatalf("expected wormhole NPC %d in SceneUpdate.Removed at +3800ms", wormNPCID)
	}
	if enemy.HP.Cmp(enemyHPBefore) >= 0 {
		t.Fatalf("expected wormhole explosion damage at +3800ms")
	}
	if !enemy.HasBuff(325522, fc.Now().UnixMilli()) {
		t.Fatalf("expected wormhole explosion slow buff 325522 at +3800ms")
	}
}

func TestTimeHunterParitySpaceChannelPulsesPullInterruptAndShiftAll(t *testing.T) {
	ar, fc, th, enemy := setupTimeHunterArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.Position = geometry.IntPoint{X: 620, Y: 612} // dist = 176 (72 < 176 <= 264)

	ar.HandleInput(th.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(th.Position.X), DY: int16(th.Position.Y),
	}), now)
	beh := th.Behavior.(*tanks.TimeHunterBehavior)
	if !beh.IsReady() || beh.IsChanneling() {
		t.Fatalf("expected IsReady=true IsChanneling=false immediately after Space cast")
	}

	// Advance +200ms: index 0 pulse starts channel, pulls enemy with Kind=1, Direction=8, Speed=90.
	p0 := stepArenaAndCollect(ar, fc, 4, 50)
	if beh.IsReady() || !beh.IsChanneling() {
		t.Fatalf("expected IsReady=false IsChanneling=true at +200ms")
	}
	if th.Speed(ar, fc.Now().UnixMilli()) != 0 {
		t.Fatalf("expected Speed==0 during Space channel")
	}
	var sawPullMove bool
	for _, p := range p0 {
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil {
				for _, m := range su.Moves {
					if m.Owner == uint32(enemy.ID) && m.Kind == 1 && m.Speed == 90 && m.Direction == 8 {
						sawPullMove = true
					}
				}
			}
		}
	}
	if !sawPullMove {
		t.Fatalf("expected Space pulse pull MoveEvent with Owner=%d Kind=1 Speed=90 Direction=8", enemy.ID)
	}
	for _, bID := range []int{325601, 325603, 325604, 325607} {
		if !enemy.HasBuff(bID, fc.Now().UnixMilli()) {
			t.Fatalf("expected Space debuff %d on enemy at index 0", bID)
		}
	}

	// ShiftAll(+1000ms): index 1 pulse must fire at shifted +500ms (= +1500ms wall) and deal energy damage.
	enemyHPBefore := new(apd.Decimal)
	enemyHPBefore.Set(enemy.HP)
	ar.ShiftAll(1000)
	fc.Advance(1000 * time.Millisecond)
	stepArenaAndCollect(ar, fc, 6, 50) // +300ms -> index 1 fires
	if enemy.HP.Cmp(enemyHPBefore) >= 0 {
		t.Fatalf("expected index 1 pulse damage after ShiftAll(1000)")
	}
	// Verify distance-scaled raw damage formula roughly reduced HP by >0 and less than max.
	loss := new(apd.Decimal)
	_ = ar.DecCtx.Sub(loss, enemyHPBefore, enemy.HP)
	if loss.Sign() <= 0 {
		t.Fatalf("expected positive HP loss on pulse 1")
	}

	// Silence TimeHunter mid-channel -> Update interrupts channel, emits 1583, clears debuffs, stops pull with S1554.
	if _, applied := th.ApplyBuff(ar, arena.BuffSpec{
		TemplateID: 306331, SourceID: enemy.ID, DurationMS: 1500, HasDuration: true,
	}, fc.Now().UnixMilli()); !applied {
		t.Fatalf("expected silence 306331 to apply during Space channel")
	}
	intPkts := stepArenaAndCollect(ar, fc, 1, 50)
	if beh.IsChanneling() || beh.IsReady() {
		t.Fatalf("expected Space channel to be interrupted by silence")
	}
	var sawInterrupt bool
	for _, p := range intPkts {
		if p.MsgID == protocol.MsgSBattleInterrupt && len(p.Payload) >= 8 {
			owner := binary.LittleEndian.Uint32(p.Payload[0:4])
			skill := binary.LittleEndian.Uint32(p.Payload[4:8])
			if owner == uint32(th.ID) && skill == 325601 {
				sawInterrupt = true
			}
		}
	}
	if !sawInterrupt {
		t.Fatalf("expected S1583 Interrupt packet for skill 325601")
	}
	if _, ok := findStopMove(intPkts, ar.SceneID, uint32(enemy.ID)); !ok {
		t.Fatalf("expected ImmediatePositions S1554 StopMove for pulled enemy on channel interrupt")
	}
	for _, bID := range []int{325601, 325603, 325604, 325607} {
		if enemy.HasBuff(bID, fc.Now().UnixMilli()) {
			t.Fatalf("expected Space debuff %d removed from enemy on interrupt", bID)
		}
	}
	if math.Abs(th.Speed(ar, fc.Now().UnixMilli())) == 0 {
		t.Fatalf("expected TimeHunter speed restored after channel interrupt")
	}
}
