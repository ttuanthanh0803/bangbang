package tanks_test

import (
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

func setupWolfArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "wolf-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1040, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sWolf, err := cat.TankStats(10000040, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000040): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Wolf", TankID: 10000040, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sWolf, Loadout: loadout, Behavior: tanks.NewBehavior(10000040, cat),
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

func advanceWolfTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var all []arena.Packet
	for now := fc.Now().UnixMilli(); now < targetMS; {
		step := int64(20)
		if targetMS-now < step {
			step = targetMS - now
		}
		now += step
		fc.Set(time.UnixMilli(now))
		all = append(all, ar.Step(now)...)
	}
	return all
}

func TestWolfParityChargesCrystalCDRAndDeadlines(t *testing.T) {
	ar, fc, wlf, _ := setupWolfArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := wlf.Behavior.(*tanks.WolfBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if err := arena.ValidateNoUnregisteredTimeFields(beh); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields: %v", err)
	}
	cs10, ok := wlf.Cooldowns.Get(10)
	if !ok || cs10 == nil || cs10.Charges == nil || cs10.Charges.Available != 2 {
		t.Fatalf("expected slot 10 charges=2 on spawn, got %+v", cs10)
	}

	now := fc.Now().UnixMilli()
	// Cast slot 10 (R): charge regen 8000ms * 0.8 = 6400ms; inter-cast 4000ms.
	ar.HandleInput(wlf.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	cs10After, _ := wlf.Cooldowns.Get(10)
	if cs10After.Charges.Available != 1 || cs10After.NextCharge.AtMS != now+6400 {
		t.Fatalf("expected R charge=1, nextCharge=%d, got %+v", now+6400, cs10After)
	}
	if wlf.CooldownEnd(10)-now != 4000 {
		t.Fatalf("expected inter-cast CD 4000 on charge slot 10, got %d", wlf.CooldownEnd(10)-now)
	}
	// ShiftAll on pause/resume shifts rNextCharge registered in OnSpawn.
	ar.ShiftAll(1000)
	cs10Shifted, _ := wlf.Cooldowns.Get(10)
	if cs10Shifted.NextCharge.AtMS != now+7400 {
		t.Fatalf("expected ShiftAll to shift rNextCharge to %d, got %d", now+7400, cs10Shifted.NextCharge.AtMS)
	}
	if pkt := beh.CooldownPacket(ar, wlf, 10, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 10")
	}
	// Advance past shifted refill time -> charge restores to 2 and NextCharge clears.
	fc.Set(time.UnixMilli(now + 7400))
	ar.Step(now + 7400)
	cs10Refilled, _ := wlf.Cooldowns.Get(10)
	if cs10Refilled.Charges.Available != 2 || cs10Refilled.NextCharge.Active {
		t.Fatalf("expected R charge=2 and inactive NextCharge at +7400ms, got %+v", cs10Refilled)
	}
}

func TestWolfParityBasicLifestealMissingHPDefenseAndCounterR(t *testing.T) {
	ar, fc, wlf, enemy := setupWolfArena(t, nil)
	now := fc.Now().UnixMilli()
	// Verify passive buffs 314101..314104 applied on spawn.
	for _, bID := range []int{314101, 314102, 314103, 314104} {
		if !wlf.HasBuff(bID, now) {
			t.Fatalf("expected Wolf passive buff %d on spawn", bID)
		}
	}

	// Lower Wolf HP to 50% so 314101 grants 30% basic damage reduction and skill vamp = 37.5%.
	halfHP := pycompat.MustDecimal("2736")
	wlf.HP = halfHP
	enemyBefore := enemy.HP

	// Basic attack (C510) -> fires 314100, heals 25% of HP loss, NO 314112 speed buff.
	ar.HandleInput(wlf.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(wlf.Position.X),
		SY:      int16(wlf.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), now)
	advanceWolfTo(ar, fc, now+200)
	if enemy.HP.Cmp(enemyBefore) >= 0 {
		t.Fatalf("expected Wolf basic shot to damage enemy, before=%s after=%s", enemyBefore, enemy.HP)
	}
	if wlf.HP.Cmp(halfHP) <= 0 {
		t.Fatalf("expected Wolf basic 25%% lifesteal to heal above %s, got %s", halfHP, wlf.HP)
	}
	if wlf.HasBuff(314112, fc.Now().UnixMilli()) {
		t.Fatalf("expected Wolf basic attack NOT to grant skill speed buff 314112")
	}

	// Verify 314101 reduces incoming basic damage based on missing HP.
	wlf.HP = pycompat.MustDecimal("2736") // exactly 50% of 5472 -> 30% reduction
	wolfFullReductionHP := wlf.HP
	// Deal a raw basic hit at full HP vs half HP to compare reduction.
	outHalf, _ := enemy.Damage(ar, wlf, pycompat.MustDecimal("100"), arena.DamageOptions{
		School: combatmath.SchoolPhysical,
		Basic:  true,
	}, fc.Now().UnixMilli())
	wlf.HP = wlf.MaxHP
	outFull, _ := enemy.Damage(ar, wlf, pycompat.MustDecimal("100"), arena.DamageOptions{
		School: combatmath.SchoolPhysical,
		Basic:  true,
	}, fc.Now().UnixMilli())
	if outHalf.Result.HPLoss.Cmp(outFull.Result.HPLoss) >= 0 {
		t.Fatalf("expected 314101 at 50%% HP (%s) to reduce basic damage vs full HP (%s); before=%s", outHalf.Result.HPLoss, outFull.Result.HPLoss, wolfFullReductionHP)
	}

	// Verify OnBasicDamage 25% counter-R proc + ShiftAll on queued +50ms timer + reflected=true (no reflect loop).
	// Set up Wolf vs Wolf so we also verify reflected=true suppresses enemy Wolf's OnBasicDamage!
	sWolf, _ := ar.Catalog.TankStats(10000040, 5, 0)
	wolf2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "EnemyWolf", TankID: 10000040, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: sWolf, Behavior: tanks.NewBehavior(10000040, ar.Catalog),
	})
	t0 := fc.Now().UnixMilli()
	ar.AddActor(wolf2, t0)
	wolf2.HP = pycompat.MustDecimal("3000")
	wlf.HP = pycompat.MustDecimal("3000")

	// Loop basic hits spaced by 300ms (>250ms counterReadyAt ICD) until 25% counter-R triggers.
	triggered := false
	for i := 0; i < 30; i++ {
		cur := fc.Now().UnixMilli()
		_, _ = wolf2.Damage(ar, wlf, pycompat.MustDecimal("50"), arena.DamageOptions{
			School: combatmath.SchoolPhysical,
			Basic:  true,
		}, cur)
		if wlf.HasBuff(314121, cur) && wlf.HasBuff(314122, cur) {
			triggered = true
			// Pause/ShiftAll by 500ms before the +50ms counter R fires.
			ar.ShiftAll(500)
			wolf2Before := wolf2.HP
			// At cur+40ms (before shifted cur+550ms), counter R must NOT have fired yet.
			pktsEarly := advanceWolfTo(ar, fc, cur+520)
			if wolf2.HP.Cmp(wolf2Before) != 0 {
				t.Fatalf("expected ShiftAll to delay counter R until +550ms; early pkts=%d", len(pktsEarly))
			}
			pktsFire := advanceWolfTo(ar, fc, cur+560)
			if wolf2.HP.Cmp(wolf2Before) >= 0 {
				t.Fatalf("expected counter R to damage wolf2 at shifted +550ms")
			}
			// Verify 314401 skill scene emitted and wolf2 did NOT proc 314121 from reflected counter R.
			saw314401 := false
			for _, pkt := range pktsFire {
				if pkt.MsgID == protocol.MsgSBattleScene {
					if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
						for _, sk := range su.Skills {
							if sk.Owner == uint32(wlf.ID) && sk.SkillID == 314401 {
								saw314401 = true
							}
						}
					}
				}
			}
			if !saw314401 {
				t.Fatalf("expected counter R to emit SkillEvent 314401")
			}
			if wolf2.HasBuff(314121, fc.Now().UnixMilli()) {
				t.Fatalf("expected reflected counter R not to trigger enemy Wolf OnBasicDamage")
			}
			break
		}
		advanceWolfTo(ar, fc, cur+300)
	}
	if !triggered {
		t.Fatalf("expected Wolf OnBasicDamage 25%% counter R to trigger within 30 basic hits")
	}
}

func TestWolfParityDashContactInterruptAndShiftAll(t *testing.T) {
	ar, fc, wlf, enemy := setupWolfArena(t, nil)
	wlf.Position = geometry.IntPoint{X: 300, Y: 612}
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	enemyBefore := enemy.HP
	now := fc.Now().UnixMilli()

	// Cast E (slot 1) toward enemy.
	pktsCast := ar.HandleInput(wlf.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(enemy.ID), DX: 700, DY: 612,
	}), now)
	if !wlf.HasBuff(314202, now) {
		t.Fatalf("expected Wolf to gain dash buff 314202")
	}
	if !wlf.Blocked(ar, "attack", now) {
		t.Fatalf("expected Wolf to be blocked while dashing")
	}
	sawFire314201 := false
	for _, pkt := range pktsCast {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				for _, f := range su.Fires {
					if f.Owner == uint32(wlf.ID) && f.SkillTemplate == 314201 {
						sawFire314201 = true
					}
				}
			}
		}
	}
	if !sawFire314201 {
		t.Fatalf("expected E dash to emit FireEvent 314201")
	}

	// ShiftAll mid-dash by 1000ms and advance until dash hits enemy.
	ar.ShiftAll(1000)
	fc.Set(time.UnixMilli(now + 1000))
	pktsDash := advanceWolfTo(ar, fc, now+1600)
	endNow := fc.Now().UnixMilli()

	if enemy.HP.Cmp(enemyBefore) >= 0 {
		t.Fatalf("expected Wolf E dash to damage enemy after ShiftAll, before=%s after=%s", enemyBefore, enemy.HP)
	}
	if wlf.HasBuff(314202, endNow) {
		t.Fatalf("expected 314202 removed on dash hit")
	}
	if !enemy.HasBuff(314212, endNow) {
		t.Fatalf("expected slow buff 314212 on dash target")
	}
	if !wlf.HasBuff(314112, endNow) {
		t.Fatalf("expected passive speed buff 314112 after E hit")
	}
	if wlf.Blocked(ar, "attack", endNow) {
		t.Fatalf("expected Wolf unblocked after dash hit")
	}
	saw314211, sawBlown := false, false
	for _, pkt := range pktsDash {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				for _, sk := range su.Skills {
					if sk.Owner == uint32(wlf.ID) && sk.SkillID == 314211 {
						saw314211 = true
					}
				}
				if len(su.BlownBullets) > 0 {
					sawBlown = true
				}
			}
		}
	}
	if !saw314211 || !sawBlown {
		t.Fatalf("expected 314211 skill event (%v) and BlownBullets (%v) on E contact", saw314211, sawBlown)
	}

	// Test CC interrupt during a second dash (miss trajectory, stunned mid-dash).
	t2 := endNow + 6000
	advanceWolfTo(ar, fc, t2)
	wlf.Position = geometry.IntPoint{X: 300, Y: 612}
	enemy.Position = geometry.IntPoint{X: 300, Y: 900}
	ar.HandleInput(wlf.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), t2)
	advanceWolfTo(ar, fc, t2+40)
	// Stun Wolf -> Interrupt cancels dash, removes 314202, unblocks Wolf after stun expires.
	wlf.ApplyBuff(ar, arena.BuffSpec{
		TemplateID:  999030,
		SourceID:    enemy.ID,
		EffectType:  30,
		DurationMS:  200,
		HasDuration: true,
		Harmful:     true,
		IsCC:        true,
	}, t2+40)
	if wlf.HasBuff(314202, t2+40) {
		t.Fatalf("expected stun interrupt to remove dash buff 314202")
	}
	advanceWolfTo(ar, fc, t2+300)
	if wlf.Blocked(ar, "attack", t2+300) {
		t.Fatalf("expected Wolf unblocked after dash interrupt and stun expiry")
	}
}

func TestWolfParitySpaceTauntForcedBasicCooldownAndDeathEnd(t *testing.T) {
	ar, fc, wlf, enemy := setupWolfArena(t, nil)
	wlf.Position = geometry.IntPoint{X: 444, Y: 612}
	enemy.Position = geometry.IntPoint{X: 600, Y: 612}
	now := fc.Now().UnixMilli()

	// Trigger passiveReadyAt ICD first via R so we verify Space bypasses ICD (space=True).
	ar.HandleInput(wlf.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), now)
	// Also add a BaseBehavior enemy actor within 192px to verify HandlesSlot0Cast() fallback during taunt.
	baseStats, _ := ar.Catalog.TankStats(10000019, 5, 0)
	baseEnemy := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "BaseDummy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 580, Y: 612},
		Stats: baseStats, Behavior: &arena.BaseBehavior{},
	})
	ar.AddActor(baseEnemy, now)

	// Cast Space (slot 2): hits enemies within 192px, applies 314303/314304/314305 for 3000ms.
	enemyBefore := enemy.HP
	pktsSpace := ar.HandleInput(wlf.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now)
	if enemy.HP.Cmp(enemyBefore) >= 0 {
		t.Fatalf("expected Space to damage enemy")
	}
	if !wlf.HasBuff(314112, now) {
		t.Fatalf("expected Space to grant 314112 speed buff bypassing ICD")
	}
	b303, ok303 := enemy.BuffByTemplate(314303, now)
	if !ok303 || b303.End.AtMS != now+3000 {
		t.Fatalf("expected 314303 duration=3000ms (end=%d), got ok=%v buff=%+v", now+3000, ok303, b303)
	}
	if !enemy.HasBuff(314304, now) || !enemy.HasBuff(314305, now) {
		t.Fatalf("expected taunt buffs 314304 and 314305 on enemy")
	}
	if !enemy.SkillSealed(ar, 1, now) || !enemy.SkillSealed(ar, 2, now) || !enemy.SkillSealed(ar, 10, now) {
		t.Fatalf("expected taunted enemy skills 1/2/10 sealed")
	}

	// Verify both Gundam (enemy) and BaseBehavior (baseEnemy) fired forced basic attacks AND emitted S1572 CD packets!
	checkCDAndFire := func(pkts []arena.Packet, ownerID int) (sawCD, sawFire bool) {
		for _, pkt := range pkts {
			if pkt.MsgID == protocol.MsgSBattleCooldown {
				if cd, err := arena.DecodeCooldown(pkt.Payload); err == nil && cd.OwnerID == uint32(ownerID) && cd.Slot == 0 {
					sawCD = true
				}
			}
			if pkt.MsgID == protocol.MsgSBattleScene {
				if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
					for _, f := range su.Fires {
						if f.Owner == uint32(ownerID) {
							sawFire = true
						}
					}
				}
			}
		}
		return sawCD, sawFire
	}
	gCD, gFire := checkCDAndFire(pktsSpace, enemy.ID)
	bCD, bFire := checkCDAndFire(pktsSpace, baseEnemy.ID)
	if !gCD || !gFire {
		t.Fatalf("expected taunted Gundam to both fire (%v) and emit S1572 slot-0 CD (%v)", gFire, gCD)
	}
	if !bCD || !bFire {
		t.Fatalf("expected taunted BaseBehavior fallback to both fire (%v) and emit S1572 slot-0 CD (%v)", bFire, bCD)
	}

	// Advance 300ms and verify enemy was pulled closer toward Wolf.
	startX := enemy.Position.X
	advanceWolfTo(ar, fc, now+300)
	if enemy.Position.X >= startX {
		t.Fatalf("expected taunted enemy to walk toward Wolf (startX=%d, curX=%d)", startX, enemy.Position.X)
	}

	// ShiftAll mid-taunt by 1000ms -> taunt must remain active at old expiry +3000, and end at +4000.
	ar.ShiftAll(1000)
	fc.Set(time.UnixMilli(now + 1300))
	advanceWolfTo(ar, fc, now+3500)
	if !enemy.HasBuff(314303, fc.Now().UnixMilli()) {
		t.Fatalf("expected ShiftAll to preserve taunt 314303 past unshifted +3000ms")
	}

	// Kill Wolf before shifted taunt end (+4000ms) -> Interrupt ends active taunts cleanly.
	killAt := fc.Now().UnixMilli()
	wlf.CommitHP(ar, pycompat.DecimalFromInt(0), enemy, false, killAt)
	if enemy.HasBuff(314303, killAt) || enemy.HasBuff(314304, killAt) || enemy.HasBuff(314305, killAt) {
		t.Fatalf("expected Wolf death Interrupt to end taunt buffs on enemy")
	}
	if enemy.Motion != nil {
		t.Fatalf("expected Wolf death Interrupt to stop taunt motion on enemy")
	}

	// Respawn Wolf -> re-applies passive buffs 314101..314104 while preserving R charge state.
	advanceWolfTo(ar, fc, killAt+2200)
	respNow := fc.Now().UnixMilli()
	if !wlf.Alive {
		t.Fatalf("expected Wolf to respawn after 2000ms")
	}
	for _, bID := range []int{314101, 314102, 314103, 314104} {
		if !wlf.HasBuff(bID, respNow) {
			t.Fatalf("expected Wolf passive buff %d re-applied on respawn", bID)
		}
	}
}
