package tanks_test

import (
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupPeaArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "pea-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1033, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sPea, err := cat.TankStats(10000033, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000033): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Pea", TankID: 10000033, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sPea, Loadout: loadout, Behavior: tanks.NewBehavior(10000033, cat),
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

func collectCooldownUpdates(pkts []arena.Packet) (cd []arena.CooldownEvent, chg []arena.PropsInfo) {
	for _, p := range pkts {
		switch p.MsgID {
		case protocol.MsgSBattleCooldown:
			if ev, err := arena.DecodeCooldown(p.Payload); err == nil {
				cd = append(cd, ev)
			}
		case protocol.MsgSBattleCooldownChg:
			if ev, err := arena.DecodeCooldownChg(p.Payload); err == nil {
				chg = append(chg, ev)
			}
		}
	}
	return cd, chg
}

func TestPeaParityChargesAndCrystalCDR(t *testing.T) {
	ar, fc, pea, _ := setupPeaArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := pea.Behavior.(*tanks.PeaBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := pea.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}

	now := fc.Now().UnixMilli()
	// Cast E (slot 1): consumes 1 charge, 8000ms regen with 20% crystal CDR -> 6400ms
	ar.HandleInput(pea.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	cs1, ok := pea.Cooldowns.Get(1)
	if !ok || cs1.Charges == nil || cs1.Charges.Available != 1 {
		t.Fatalf("expected slot 1 Charges.Available == 1, got %+v", cs1)
	}
	if cs1.NextCharge.AtMS-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on E charge regen (6400), got %d", cs1.NextCharge.AtMS-now)
	}

	// Step to 6400ms: E charge regenerates in Update and must emit S1572 for slot 1 even though Step sets ActiveCaster.
	fc.Advance(6400 * time.Millisecond)
	stepPkts := ar.Step(now + 6400)
	cds, _ := collectCooldownUpdates(stepPkts)
	foundSlot1 := false
	for _, ev := range cds {
		if ev.Slot == 1 && ev.SkillID == 307201 && ev.Count == 2 && ev.NextChargeMS == 0 {
			foundSlot1 = true
		}
	}
	if !foundSlot1 {
		t.Fatalf("expected S1572 slot=1 count=2 when E charge regenerated in Update, got %+v", cds)
	}

	// Cast Space (slot 2): 20000ms with 20% crystal CDR -> 16000ms
	ar.HandleInput(pea.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+6400)
	if pea.CooldownEnd(2)-(now+6400) != 16000 {
		t.Fatalf("expected 20%% crystal CDR on Space cooldown (16000), got %d", pea.CooldownEnd(2)-(now+6400))
	}
}

func TestPeaParityGatlingEnterExitAndMPZero(t *testing.T) {
	ar, fc, pea, enemy := setupPeaArena(t, nil)
	now := fc.Now().UnixMilli()
	// Prevent photosynthesis from hiding or altering MP before test actions.
	ar.HandleInput(pea.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)

	// Flush from HandleInput already returned packets, so test via fresh enter/exit cycle:
	// Exit Gatling via Space recast (slot 2).
	exitPkts := ar.HandleInput(pea.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+100)
	exitCDs, exitChgs := collectCooldownUpdates(exitPkts)
	var gotChg0, gotChg2, gotCD0, gotCD2 bool
	for _, ev := range exitChgs {
		if ev.Slot == 0 && ev.SkillID == 307100 {
			gotChg0 = true
		}
		if ev.Slot == 2 && ev.SkillID == 307301 {
			gotChg2 = true
		}
	}
	for _, ev := range exitCDs {
		if ev.Slot == 0 && ev.SkillID == 307100 {
			gotCD0 = true
		}
		if ev.Slot == 2 && ev.SkillID == 307301 {
			gotCD2 = true
		}
	}
	if !gotChg0 || !gotChg2 || !gotCD0 || !gotCD2 {
		t.Fatalf("expected S1579 and S1572 for slots 0 & 2 on Gatling exit; chg=%+v cd=%+v", exitChgs, exitCDs)
	}
	for _, b := range []int{307301, 307302, 307303, 307304, 307305, 307306} {
		if pea.HasBuff(b, now+100) {
			t.Fatalf("expected Gatling buff %d removed on manual exit", b)
		}
	}

	// Wait for Space CD (20000ms), then re-enter Gatling and check entry S1579/S1572 + S1560 fire rate (125ms).
	now2 := now + 20100
	fc.Advance(20100 * time.Millisecond)
	enterPkts := ar.HandleInput(pea.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now2)
	enterCDs, enterChgs := collectCooldownUpdates(enterPkts)
	gotChg0, gotChg2, gotCD0, gotCD2 = false, false, false, false
	for _, ev := range enterChgs {
		if ev.Slot == 0 && ev.SkillID == 307321 {
			gotChg0 = true
		}
		if ev.Slot == 2 && ev.SkillID == 307311 {
			gotChg2 = true
		}
	}
	for _, ev := range enterCDs {
		if ev.Slot == 0 && ev.SkillID == 307321 {
			gotCD0 = true
		}
		if ev.Slot == 2 && ev.SkillID == 307311 && ev.EndMS == 0 {
			gotCD2 = true
		}
	}
	if !gotChg0 || !gotChg2 || !gotCD0 || !gotCD2 {
		t.Fatalf("expected S1579 and S1572 for slots 0 & 2 on Gatling entry; chg=%+v cd=%+v", enterChgs, enterCDs)
	}
	if got := pea.FireIntervalMS(ar, now2); got != 125 {
		t.Fatalf("expected Gatling fire interval 125ms (500/4), got %d", got)
	}

	// Drain MP to 10, then fire slot 0 in Gatling (aiming away so it misses and doesn't refund +5 MP) -> auto-exits Gatling.
	pea.MP = 10
	firePkts := ar.HandleInput(pea.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 200, DY: 612,
	}), now2+200)
	if pea.MP != 0 {
		t.Fatalf("expected MP == 0 after Gatling shot, got %d", pea.MP)
	}
	if pea.HasBuff(307301, now2+200) {
		t.Fatalf("expected Gatling to auto-exit when MP hits 0")
	}
	autoCDs, autoChgs := collectCooldownUpdates(firePkts)
	if len(autoChgs) < 2 || len(autoCDs) < 2 {
		t.Fatalf("expected S1579/S1572 slot swap packets on Gatling MP=0 auto-exit; chg=%+v cd=%+v", autoChgs, autoCDs)
	}

	// Verify 307121 stacking (+5% basic damage per stack) and +5 MP on basic hit.
	// Step first to flush any pending 1000ms mp_regen tick before setting MP=100.
	ar.Step(now2 + 1000)
	pea.MP = 100
	hpBefore := enemy.HP.String()
	ar.HandleInput(pea.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now2+1000)
	for ms := now2 + 1020; ms <= now2+1200; ms += 20 {
		fc.Advance(20 * time.Millisecond)
		ar.Step(ms)
	}
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected basic attack to hit enemy")
	}
	if !enemy.HasBuff(307121, now2+1200) || !enemy.HasBuff(307122, now2+1200) {
		t.Fatalf("expected 307121 and 307122 applied on basic hit")
	}
	if pea.MP != 105 {
		t.Fatalf("expected +5 MP on basic hit (105), got %d", pea.MP)
	}
	firstDmg := new(apd.Decimal)
	_ = ar.DecCtx.Sub(firstDmg, pycompat.MustDecimal(hpBefore), enemy.HP)
	// Fire second basic hit while 307121 (1 stack) is active: should deal ~5% more damage.
	hpBefore2 := enemy.HP
	ar.HandleInput(pea.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now2+1600)
	for ms := now2 + 1620; ms <= now2+1800; ms += 20 {
		fc.Advance(20 * time.Millisecond)
		ar.Step(ms)
	}
	secondDmg := new(apd.Decimal)
	_ = ar.DecCtx.Sub(secondDmg, hpBefore2, enemy.HP)
	if secondDmg.Cmp(firstDmg) <= 0 {
		t.Fatalf("expected 307121 stack to increase second basic hit damage: first=%s second=%s", firstDmg.String(), secondDmg.String())
	}
}

func TestPeaParityPhotosynthesisMoveAndShiftAll(t *testing.T) {
	ar, fc, pea, _ := setupPeaArena(t, nil)
	now := fc.Now().UnixMilli()
	// Damage pea so photosynthesis heal is observable.
	pea.CommitHP(ar, pycompat.MustDecimal("1000"), nil, false, now)
	pea.MP = 50

	// Issue a valid 1-step east walk (direction 3): 24px at 165px/s -> round(24000/165) = 145ms.
	ar.HandleInput(pea.ID, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
		X: 444, Y: 612, Direction: 3, SceneID: ar.SceneID,
	}), now)

	// Step at +2500ms: must NOT be in photosynthesis yet because walk finished at +145ms (begin at +2645ms).
	fc.Advance(2500 * time.Millisecond)
	ar.Step(now + 2500)
	if pea.IsUntargetable(ar, now+2500) || pea.HasBuff(307131, now+2500) {
		t.Fatalf("photosynthesis started too early at +2500ms (walk ended at +145ms)")
	}

	// Pause/ShiftAll by +10_000ms before photo_begin (+2645ms -> +12645ms).
	ar.ShiftAll(10_000)
	fc.Advance(10_000 * time.Millisecond)
	if pea.IsUntargetable(ar, now+12644) {
		t.Fatalf("photosynthesis must not start before shifted deadline")
	}
	ar.Step(now + 12645)
	if !pea.IsUntargetable(ar, now+12645) || !pea.HasBuff(307131, now+12645) || !pea.HasBuff(307132, now+12645) || !pea.HasBuff(307133, now+12645) {
		t.Fatalf("expected photosynthesis active and untargetable at +12645ms after ShiftAll")
	}

	// Direction 8 (stop move) must NOT break photosynthesis.
	ar.HandleInput(pea.ID, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
		X: 468, Y: 612, Direction: 8, SceneID: ar.SceneID,
	}), now+12700)
	if !pea.IsUntargetable(ar, now+12700) {
		t.Fatalf("direction=8 stop move must not break photosynthesis")
	}

	// Advance +500ms from photo_begin -> first photo_tick restores 2.5% MaxHP and +5 MP.
	hpBefore := pea.HP
	mpBefore := pea.MP
	fc.Advance(500 * time.Millisecond)
	ar.Step(now + 13145)
	if pea.HP.Cmp(hpBefore) <= 0 || pea.MP <= mpBefore {
		t.Fatalf("expected photo_tick to heal HP and restore MP; hp=%s->%s mp=%d->%d", hpBefore.String(), pea.HP.String(), mpBefore, pea.MP)
	}

	// Valid move breaks photosynthesis synchronously.
	ar.HandleInput(pea.ID, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
		X: 468, Y: 612, Direction: 3, SceneID: ar.SceneID,
	}), now+13200)
	if pea.IsUntargetable(ar, now+13200) || pea.HasBuff(307131, now+13200) {
		t.Fatalf("expected valid move to break photosynthesis synchronously")
	}
}

func TestPeaParityTrapAndBombLifecycleAndDeath(t *testing.T) {
	ar, fc, pea, enemy := setupPeaArena(t, nil)
	now := fc.Now().UnixMilli()
	pea.MP = 50
	pea.CommitHP(ar, pycompat.MustDecimal("1500"), nil, false, now)

	// Cast E trap on enemy's position (520, 612).
	ar.HandleInput(pea.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)

	// Arms at +1000ms and immediately checks contact -> triggers on enemy at 520,612.
	hpBefore := enemy.HP
	fc.Advance(1000 * time.Millisecond)
	ar.Step(now + 1000)
	if enemy.HP.Cmp(hpBefore) >= 0 {
		t.Fatalf("expected armed trap to damage enemy at +1000ms")
	}
	if pea.MP < 75 {
		t.Fatalf("expected +25 MP from trap hit (50 -> >=75), got %d", pea.MP)
	}
	if !enemy.HasBuff(307231, now+1000) || !enemy.HasBuff(307232, now+1000) {
		t.Fatalf("expected trap root (307231) and reveal (307232) buffs on enemy")
	}
	if enemy.HasBuff(307231, now+2500) {
		t.Fatalf("expected 307231 root to expire at +1500ms")
	}

	// Cast R cherry bomb (slot 10) on enemy at +1100ms, detonates at +3100ms.
	ar.HandleInput(pea.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, TargetID: uint32(enemy.ID), DX: 520, DY: 612,
	}), now+1100)
	if !enemy.HasBuff(307401, now+1100) {
		t.Fatalf("expected 307401 bomb buff on target")
	}
	hpBeforeBomb := enemy.HP
	fc.Advance(2100 * time.Millisecond)
	ar.Step(now + 3100)
	if enemy.HP.Cmp(hpBeforeBomb) >= 0 {
		t.Fatalf("expected cherry bomb to detonate at +2000ms and deal damage")
	}
	if !enemy.HasBuff(307403, now+3100) {
		t.Fatalf("expected 307403 explosion visual buff on carrier")
	}

	// Cast another R bomb on enemy, then kill Pea -> Interrupt removes 307401 from carrier and cancels explosion.
	ar.HandleInput(pea.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, TargetID: uint32(enemy.ID), DX: 520, DY: 612,
	}), now+15000)
	if !enemy.HasBuff(307401, now+15000) {
		t.Fatalf("expected 307401 bomb buff before Pea death")
	}
	pea.CommitHP(ar, pycompat.DecimalFromInt(0), enemy, false, now+15500)
	if enemy.HasBuff(307401, now+15500) {
		t.Fatalf("expected Pea death to remove 307401 bomb buff from carrier")
	}
	hpAfterPeaDeath := enemy.HP
	fc.Advance(2000 * time.Millisecond)
	ar.Step(now + 17500)
	if enemy.HP.Cmp(hpAfterPeaDeath) != 0 {
		t.Fatalf("expected cancelled bomb not to detonate after Pea death")
	}
}
