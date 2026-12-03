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

func setupPhoenixArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "phoenix-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1059, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sPhoenix, err := cat.TankStats(10000059, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000059): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Phoenix", TankID: 10000059, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sPhoenix, Loadout: loadout, Behavior: tanks.NewBehavior(10000059, cat),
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

func TestPhoenixParityCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, phx, enemy := setupPhoenixArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := phx.Behavior.(*tanks.PhoenixBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := phx.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}

	now := fc.Now().UnixMilli()
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()

	// Cast R (slot 10): 8000ms with 20% CDR -> 6400ms, hits stealthed enemy
	ar.HandleInput(phx.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if phx.CooldownEnd(10)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on R cooldown (6400), got %d", phx.CooldownEnd(10)-now)
	}
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Phoenix R AoE to hit stealthed enemy, HP stayed %s", hpBefore)
	}
	if pkt := beh.CooldownPacket(ar, phx, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}

func TestPhoenixParityBasicAndBurnLifecycle(t *testing.T) {
	ar, fc, phx, enemy := setupPhoenixArena(t, nil)
	now := fc.Now().UnixMilli()

	// Basic attack (slot 0 via MsgCBattleAttack) deals energy damage and does NOT apply 334111 burn.
	ar.HandleInput(phx.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(phx.Position.X),
		SY:      int16(phx.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), now)
	fc.Advance(200 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if enemy.HP.Cmp(enemy.MaxHP) >= 0 {
		t.Fatalf("expected basic attack 334010 to damage enemy, HP=%s MaxHP=%s", enemy.HP.String(), enemy.MaxHP.String())
	}
	if enemy.HasBuff(334111, fc.Now().UnixMilli()) || enemy.HasBuff(334112, fc.Now().UnixMilli()) {
		t.Fatalf("basic attack 334010 must NOT apply passive burn 334111/334112")
	}

	// Cast R (slot 10): applies silence (334411), slow (334412), and burn (334111/334112).
	t1 := fc.Now().UnixMilli()
	ar.HandleInput(phx.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), t1)
	if !enemy.HasBuff(334411, t1) || !enemy.HasBuff(334412, t1) {
		t.Fatalf("expected R to apply silence 334411 and slow 334412")
	}
	if !enemy.HasBuff(334111, t1) || !enemy.HasBuff(334112, t1) {
		t.Fatalf("expected R to apply burn 334111 and ASPD slow 334112")
	}
	hpAfterR := enemy.HP.String()

	// Burn ticks at +1000ms and +2000ms.
	fc.Advance(1000 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	hpAfterBurn1 := enemy.HP.String()
	if hpAfterBurn1 == hpAfterR {
		t.Fatalf("expected 1st burn tick at +1000ms, HP stayed %s", hpAfterR)
	}
	fc.Advance(1000 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	hpAfterBurn2 := enemy.HP.String()
	if hpAfterBurn2 == hpAfterBurn1 {
		t.Fatalf("expected 2nd burn tick at +2000ms, HP stayed %s", hpAfterBurn1)
	}

	// Cleanse removes 334111 and stops subsequent burn ticks.
	phx.SetCooldown(10, 334041, fc.Now().UnixMilli())
	t2 := fc.Now().UnixMilli()
	ar.HandleInput(phx.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), t2)
	enemy.Cleanse(ar, t2+100)
	hpAfterCleanse := enemy.HP.String()
	fc.Advance(1000 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if enemy.HP.String() != hpAfterCleanse {
		t.Fatalf("expected cleansed burn to stop ticking, HP %s -> %s", hpAfterCleanse, enemy.HP.String())
	}
}

func TestPhoenixParityEDashTrailRecastAndShiftAll(t *testing.T) {
	ar, fc, phx, enemy := setupPhoenixArena(t, nil)
	beh := phx.Behavior.(*tanks.PhoenixBehavior)
	now := fc.Now().UnixMilli()

	// Cast E1 toward enemy at (520, 612): dashes 432px, hits enemy, grants recast 334023 + 334232.
	pkts := ar.HandleInput(phx.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)
	if !phx.HasBuff(334212, now) || !phx.HasBuff(334252, now) {
		t.Fatalf("expected dash buffs 334212 (proj block) and 334252 (50%% DR)")
	}
	if spd, ok := beh.SpeedOverride(ar, phx, now); !ok || spd != 0 {
		t.Fatalf("expected SpeedOverride == (0, true) during dash, got (%v, %v)", spd, ok)
	}
	// Verify MoveEvent(Kind: 3) has Direction: 8.
	foundDashMove := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil {
				for _, m := range su.Moves {
					if m.Owner == uint32(phx.ID) && m.Kind == 3 && m.Direction == 8 && m.Speed == 600 {
						foundDashMove = true
					}
				}
			}
		}
	}
	if !foundDashMove {
		t.Fatalf("expected MoveEvent with Kind=3, Speed=600, Direction=8 on E dash")
	}

	// Step forward 160ms: first flame trail spawns at 144ms, dash hits enemy and grants recast.
	var stepPkts []arena.Packet
	for i := 0; i < 8; i++ {
		fc.Advance(20 * time.Millisecond)
		stepPkts = append(stepPkts, ar.Step(fc.Now().UnixMilli())...)
	}
	if err := arena.ValidateNoUnregisteredTimeFields(beh); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields failed during dash/trail: %v", err)
	}
	hitNow := fc.Now().UnixMilli()
	if !phx.HasBuff(334232, hitNow) {
		t.Fatalf("expected 334232 recast buff after E1 hits enemy")
	}
	cdPkt := beh.CooldownPacket(ar, phx, 1, hitNow)
	if cdPkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}
	cdEv, err := arena.DecodeCooldown(cdPkt.Payload)
	if err != nil || cdEv.SkillID != 334023 || cdEv.EndMS != 0 {
		t.Fatalf("expected recast CooldownPacket skill=334023 end=0, got %+v (err=%v)", cdEv, err)
	}

	// Verify S1579 + S1572 recast packets were emitted when hit occurred.
	got1579Recast, got1572Recast := false, false
	for _, p := range stepPkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			if info, e := arena.DecodeCooldownChg(p.Payload); e == nil && info.Slot == 1 && info.SkillID == 334023 && info.EndMS == 0 {
				got1579Recast = true
			}
		}
		if p.MsgID == protocol.MsgSBattleCooldown {
			if ev, e := arena.DecodeCooldown(p.Payload); e == nil && ev.Slot == 1 && ev.SkillID == 334023 && ev.EndMS == 0 {
				got1572Recast = true
			}
		}
	}
	if !got1579Recast || !got1572Recast {
		t.Fatalf("expected S1579 (%v) and S1572 (%v) on recast grant", got1579Recast, got1572Recast)
	}

	// Finish dash (advance to +720ms) and verify ImmediatePositions converts Kind=5 MoveEvent to S1554.
	var endPkts []arena.Packet
	for i := 0; i < 30; i++ {
		fc.Advance(20 * time.Millisecond)
		endPkts = append(endPkts, ar.Step(fc.Now().UnixMilli())...)
	}
	imm := arena.ImmediatePositions(endPkts, ar.SceneID)
	gotStopMove := false
	for _, p := range imm {
		if p.MsgID == protocol.MsgSBattleStopMove {
			if ev, e := arena.DecodeStopMove(p.Payload); e == nil && ev.Owner == uint32(phx.ID) {
				gotStopMove = true
			}
		}
	}
	if !gotStopMove {
		t.Fatalf("expected ImmediatePositions to convert endDash MoveEvent(Kind=5, Direction=8) to S1554")
	}

	// Pause/ShiftAll(+5000ms) while trails are active: trails must survive and still tick 3 times.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)

	// Move enemy onto the first trail position (approx 444+86=530, 612) and advance 3000ms.
	enemy.Position = geometry.IntPoint{X: 530, Y: 612}
	enemy.Motion = nil
	hpBeforeTrails := enemy.HP.String()
	trailTicks := 0
	prevHP := hpBeforeTrails
	for i := 0; i < 160; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
		if enemy.HP.String() != prevHP {
			prevHP = enemy.HP.String()
			trailTicks++
		}
	}
	if trailTicks < 2 {
		t.Fatalf("expected active trails to continue ticking after ShiftAll(5000), got %d HP changes", trailTicks)
	}

	// Wait until recast window expires without recasting -> Update must emit S1579 and S1572 reverting slot 1 to 334021.
	// Reset and test clean recast expiry and 2nd-E cast emission.
	ar2, fc2, phx2, enemy2 := setupPhoenixArena(t, nil)
	t0 := fc2.Now().UnixMilli()
	ar2.HandleInput(phx2.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 600, DY: 612,
	}), t0)
	for i := 0; i < 40; i++ {
		fc2.Advance(20 * time.Millisecond)
		ar2.Step(fc2.Now().UnixMilli())
	}
	if !phx2.HasBuff(334232, fc2.Now().UnixMilli()) {
		t.Fatalf("expected recast buff active before 3s expiry")
	}
	var expiryPkts []arena.Packet
	for i := 0; i < 160; i++ {
		fc2.Advance(20 * time.Millisecond)
		expiryPkts = append(expiryPkts, ar2.Step(fc2.Now().UnixMilli())...)
	}
	gotExp1579, gotExp1572 := false, false
	for _, p := range expiryPkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			if info, e := arena.DecodeCooldownChg(p.Payload); e == nil && info.Slot == 1 && info.SkillID == 334021 {
				gotExp1579 = true
			}
		}
		if p.MsgID == protocol.MsgSBattleCooldown {
			if ev, e := arena.DecodeCooldown(p.Payload); e == nil && ev.Slot == 1 && ev.SkillID == 334021 {
				gotExp1572 = true
			}
		}
	}
	if !gotExp1579 || !gotExp1572 {
		t.Fatalf("expected Update expiry of 334232 to emit S1579 (%v) and S1572 (%v) reverting to 334021", gotExp1579, gotExp1572)
	}

	// Now test E2 cast within recast window: must emit S1579 (334021) + S1572 (334021) and NOT grant a 3rd cast.
	phx2.SetCooldown(1, 334021, fc2.Now().UnixMilli())
	enemy2.Position = geometry.IntPoint{X: 520, Y: 612}
	enemy2.HP = enemy2.MaxHP
	tStart := fc2.Now().UnixMilli()
	ar2.HandleInput(phx2.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 600, DY: 612,
	}), tStart)
	for i := 0; i < 40; i++ {
		fc2.Advance(20 * time.Millisecond)
		ar2.Step(fc2.Now().UnixMilli())
	}
	enemy2.Position = geometry.IntPoint{X: 820, Y: 612}
	recastPkts := ar2.HandleInput(phx2.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 700, DY: 612,
	}), fc2.Now().UnixMilli())
	gotE2_1579, gotE2_1572 := false, false
	for _, p := range recastPkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			if info, e := arena.DecodeCooldownChg(p.Payload); e == nil && info.Slot == 1 && info.SkillID == 334021 {
				gotE2_1579 = true
			}
		}
		if p.MsgID == protocol.MsgSBattleCooldown {
			if ev, e := arena.DecodeCooldown(p.Payload); e == nil && ev.Slot == 1 && ev.SkillID == 334021 {
				gotE2_1572 = true
			}
		}
	}
	if !gotE2_1579 || !gotE2_1572 {
		t.Fatalf("expected 2nd E cast to emit S1579 (%v) and S1572 (%v) for 334021", gotE2_1579, gotE2_1572)
	}
	for i := 0; i < 40; i++ {
		fc2.Advance(20 * time.Millisecond)
		ar2.Step(fc2.Now().UnixMilli())
	}
	if phx2.HasBuff(334232, fc2.Now().UnixMilli()) {
		t.Fatalf("2nd E cast must NOT grant another recast 334232")
	}
}

func TestPhoenixParitySpaceEggSuccessFailStunInterruptRespawn(t *testing.T) {
	ar, fc, phx, enemy := setupPhoenixArena(t, nil)
	now := fc.Now().UnixMilli()

	// Put E and R on long CD, then stun Phoenix -> Space (iUseInStun=1) must still cast!
	phx.SetCooldown(1, 334021, now+6000)
	phx.SetCooldown(10, 334041, now+8000)
	phx.ApplyBuff(ar, arena.BuffSpec{TemplateID: 334332, SourceID: enemy.ID, DurationMS: 2000, HasDuration: true}, now)
	if !phx.Blocked(ar, "attack", now) {
		t.Fatalf("expected Phoenix stunned before Space")
	}

	ar.HandleInput(phx.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now)
	if !phx.HasBuff(334303, now) || !phx.HasBuff(334304, now) || !phx.HasBuff(334305, now) {
		t.Fatalf("expected Space to activate egg buffs 334303/334304/334305 even while stunned")
	}
	expectedHalfHP := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Mul(expectedHalfHP, phx.MaxHP, pycompat.MustDecimal("0.5"))
	if phx.HP.Cmp(expectedHalfHP) != 0 {
		t.Fatalf("expected Space to cost 50%% MaxHP (%s), got HP=%s", expectedHalfHP.String(), phx.HP.String())
	}

	// Step 500ms: enemy within 288px takes pulse damage and gets 334312 (-60% speed) and 334313 (-50% dmg to Phoenix).
	fc.Advance(500 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	t500 := fc.Now().UnixMilli()
	if !enemy.HasBuff(334312, t500) || !enemy.HasBuff(334313, t500) {
		t.Fatalf("expected egg pulse to apply 334312 and 334313 at +500ms")
	}

	// Advance remaining 2000ms (total 2500ms): shield unbroken -> rebirth succeeds!
	for i := 0; i < 4; i++ {
		fc.Advance(500 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	tEnd := fc.Now().UnixMilli()
	if phx.HP.Cmp(phx.MaxHP) != 0 {
		t.Fatalf("expected successful rebirth to restore full HP (%s), got %s", phx.MaxHP.String(), phx.HP.String())
	}
	if phx.CooldownEnd(1) > tEnd || phx.CooldownEnd(10) > tEnd {
		t.Fatalf("expected successful rebirth to reset E/R CDs to %d, got E=%d R=%d", tEnd, phx.CooldownEnd(1), phx.CooldownEnd(10))
	}
	if !enemy.HasBuff(334332, tEnd) {
		t.Fatalf("expected successful rebirth to stun nearby enemy (334332)")
	}
	if !phx.HasBuff(334333, tEnd) || phx.HasBuff(334305, tEnd) || phx.HasBuff(334303, tEnd) {
		t.Fatalf("expected 334333 active and 334303/334305 removed on rebirth")
	}

	// Test non-lethal shield-break failure & lethal death/respawn lifecycle on fresh arena.
	ar2, fc2, phx2, enemy2 := setupPhoenixArena(t, nil)
	t0 := fc2.Now().UnixMilli()
	phx2.SetCooldown(1, 334021, t0+6000)
	ar2.HandleInput(phx2.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 2, DX: 444, DY: 612,
	}), t0)
	// 1600 true damage exceeds 50% MaxHP shield (1568) without killing Phoenix (1568 HP left).
	_, _ = enemy2.Damage(ar2, phx2, pycompat.MustDecimal("1600"), arena.DamageOptions{
		School:      "true",
		IgnoreArmor: true,
	}, t0+100)
	if !phx2.Alive {
		t.Fatalf("expected Phoenix to survive non-lethal shield break")
	}
	if phx2.HasBuff(334303, t0+100) || phx2.HasBuff(334305, t0+100) {
		t.Fatalf("expected shield break to end egg immediately")
	}
	if !phx2.HasBuff(334321, t0+100) {
		t.Fatalf("expected 334321 fail buff on non-lethal shield break")
	}
	if phx2.CooldownEnd(1) <= t0+100 {
		t.Fatalf("failed rebirth must NOT reset E cooldown")
	}

	// Lethal damage kills Phoenix, clears active E recast, and respawns with 334101.
	_, _ = enemy2.Damage(ar2, phx2, pycompat.MustDecimal("50000"), arena.DamageOptions{
		School:      "true",
		IgnoreArmor: true,
	}, t0+200)
	if phx2.Alive {
		t.Fatalf("expected 50000 true damage to kill Phoenix")
	}
	fc2.Advance(2500 * time.Millisecond)
	ar2.Step(fc2.Now().UnixMilli())
	if !phx2.Alive || !phx2.HasBuff(334101, fc2.Now().UnixMilli()) {
		t.Fatalf("expected Phoenix to respawn alive with passive 334101")
	}
}

func TestPhoenixParityBorrowedModeAndDeadlineValidation(t *testing.T) {
	ar, fc, phx, enemy := setupPhoenixArena(t, nil)
	now := fc.Now().UnixMilli()

	// Verify borrowed mode disables passive _burn and shifts borrowed eSecondUntil/trails via ShiftDeadlines.
	donor := tanks.NewBehavior(10000059, ar.Catalog).(*tanks.PhoenixBehavior)
	bb, ok := any(donor).(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("expected *PhoenixBehavior to implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)

	pktsBefore := len(ar.FlushPackets())
	_ = pktsBefore
	used := donor.Cast(ar, phx, arena.CastRequest{
		Slot:  1,
		Start: phx.Position,
		Dest:  geometry.IntPoint{X: 600, Y: 612},
	}, now)
	if !used {
		t.Fatalf("expected borrowed Phoenix E Cast(1) to succeed")
	}
	// Step 160ms so dash hits enemy.
	for i := 0; i < 8; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	hitNow := fc.Now().UnixMilli()
	if enemy.HP.Cmp(enemy.MaxHP) >= 0 {
		t.Fatalf("expected borrowed Phoenix E to deal dash damage")
	}
	if enemy.HasBuff(334111, hitNow) || enemy.HasBuff(334112, hitNow) {
		t.Fatalf("borrowed Phoenix E must NOT apply passive _burn (334111/334112)")
	}
	// Verify borrowed ShiftDeadlines shifts eSecondUntil (which was not registered in ar.Deadlines).
	cdBefore := donor.CooldownPacket(ar, phx, 1, hitNow)
	if ev, err := arena.DecodeCooldown(cdBefore.Payload); err != nil || ev.SkillID != 334023 {
		t.Fatalf("expected borrowed CooldownPacket to show recast 334023 before shift, got %+v", ev)
	}
	donor.ShiftDeadlines(3000)
	cdAfter := donor.CooldownPacket(ar, phx, 1, hitNow+3500)
	if ev, err := arena.DecodeCooldown(cdAfter.Payload); err != nil || ev.SkillID != 334023 {
		t.Fatalf("expected ShiftDeadlines(3000) to preserve borrowed recast window past +3500ms, got %+v", ev)
	}
}
