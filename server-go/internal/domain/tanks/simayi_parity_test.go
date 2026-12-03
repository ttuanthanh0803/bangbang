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

func setupSimayiArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "simayi-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1098, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSima, err := cat.TankStats(10000098, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000098): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Simayi", TankID: 10000098, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSima, Loadout: loadout, Behavior: tanks.NewBehavior(10000098, cat),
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

func TestSimayiParityChargesCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, sima, enemy := setupSimayiArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := sima.Behavior.(*tanks.SimayiBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := sima.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}

	now := fc.Now().UnixMilli()
	// Cast E (slot 1): consumes 1 charge, 6000ms regen with 20% crystal CDR -> 4800ms
	ar.HandleInput(sima.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	cs1, ok := sima.Cooldowns.Get(1)
	if !ok || cs1.Charges == nil || cs1.Charges.Available != 2 {
		t.Fatalf("expected slot 1 Charges.Available == 2, got %+v", cs1)
	}
	if cs1.NextCharge.AtMS-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on E charge regen (4800), got %d", cs1.NextCharge.AtMS-now)
	}

	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()
	// Cast R (slot 10): consumes 1 charge, 8000ms regen with 20% crystal CDR -> 6400ms, hits stealthed enemy
	ar.HandleInput(sima.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	cs10, ok := sima.Cooldowns.Get(10)
	if !ok || cs10.Charges == nil || cs10.Charges.Available != 1 {
		t.Fatalf("expected slot 10 Charges.Available == 1, got %+v", cs10)
	}
	if cs10.NextCharge.AtMS-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on R charge regen (6400), got %d", cs10.NextCharge.AtMS-now)
	}
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Simayi R cone to hit stealthed enemy, HP stayed %s", hpBefore)
	}
}

func TestSimayiParityOrbSpawnExpireAndSpaceVolley(t *testing.T) {
	ar, fc, sima, enemy := setupSimayiArena(t, nil)
	now := fc.Now().UnixMilli()

	// Verify passive orb accumulation at +5000ms updates slot 2 CooldownPacket skill ID.
	now += 5000
	ar.Step(now)
	if !sima.HasBuff(373102, now) {
		t.Fatalf("expected 1-orb buff 373102 at +5000ms")
	}
	cdPkt := sima.CooldownPacket(ar, 2, now)
	cdEv, err := arena.DecodeCooldown(cdPkt.Payload)
	if err != nil || cdEv.SkillID != 373320 {
		t.Fatalf("expected slot 2 skill 373320 with 1 orb, got %+v (err=%v)", cdEv, err)
	}

	// Cast E at enemy position (520, 612) via C503.
	ar.HandleInput(sima.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)

	// Step +300ms: sima_create deals 1.83x energy damage and spawns SimaOrb with S1556 before S1558 buffs.
	now += 300
	pkts := ar.Step(now)
	var spawnIdx, buffIdx int = -1, -1
	var orbID uint32
	for i, p := range pkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			ev, err := arena.DecodeSpawnObject(p.Payload)
			if err == nil && ev.TemplateID == 373201 && ev.OwnerID == uint32(sima.ID) {
				spawnIdx = i
				orbID = ev.ObjectID
			}
		} else if p.MsgID == protocol.MsgSBattleBuffAdd && spawnIdx >= 0 && buffIdx < 0 {
			ba, err := arena.DecodeBuffAdd(p.Payload)
			if err == nil && ba.TargetID == orbID && ba.TemplateID == 373202 {
				buffIdx = i
			}
		}
	}
	if spawnIdx < 0 || buffIdx < 0 || spawnIdx >= buffIdx {
		t.Fatalf("expected S1556 (idx=%d) strictly before orb S1558 buffs (idx=%d)", spawnIdx, buffIdx)
	}
	orbActor, ok := ar.Actor(int(orbID))
	if !ok || !orbActor.Alive || orbActor.NPCTemplateID != 373201 {
		t.Fatalf("expected alive orb actor %d with NPCTemplateID=373201, got %+v", orbID, orbActor)
	}

	// Damage Simayi so Space heal is observable.
	sima.CommitHP(ar, pycompat.MustDecimal("2000"), enemy, false, now)
	hpBeforeHeal := sima.HP.String()

	// Cast Space (slot 2) at enemy: 1 passive orb + 1 ground orb => 2 volleys, escalating 1.0x then 1.5x.
	spacePkts := ar.HandleInput(sima.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(enemy.ID), DX: 520, DY: 612,
	}), now)

	var saw1579, saw1572, sawOrbRemoved bool
	for _, p := range spacePkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			chg, err := arena.DecodeCooldownChg(p.Payload)
			if err == nil && chg.Slot == 2 && chg.SkillID == 373301 {
				saw1579 = true
			}
		}
		if p.MsgID == protocol.MsgSBattleCooldown {
			cd, err := arena.DecodeCooldown(p.Payload)
			if err == nil && cd.Slot == 2 && cd.SkillID == 373301 {
				saw1572 = true
			}
		}
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil {
				for _, rid := range su.Removed {
					if rid == orbID {
						sawOrbRemoved = true
					}
				}
			}
		}
	}
	if !saw1579 || !saw1572 || !sawOrbRemoved {
		t.Fatalf("expected S1579 (%v), S1572 (%v), and orb Removed (%v) on Space cast", saw1579, saw1572, sawOrbRemoved)
	}

	// Advance 20ms: ground orb at (520,612) hits immediately; verify BlownBullets is NOT emitted before CombatText/HP,
	// and verify Simayi healed.
	now += 20
	hitPkts := ar.Step(now)
	ctIdx, blownIdx := -1, -1
	for i, p := range hitPkts {
		if p.MsgID == protocol.MsgSBattleCombatText && ctIdx < 0 {
			ctIdx = i
		}
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil && len(su.BlownBullets) > 0 && blownIdx < 0 {
				blownIdx = i
			}
		}
	}
	if ctIdx < 0 || blownIdx < 0 || blownIdx <= ctIdx {
		t.Fatalf("expected CombatText (idx=%d) before BlownBullets (idx=%d)", ctIdx, blownIdx)
	}
	if sima.HP.String() == hpBeforeHeal {
		t.Fatalf("expected Space volley hit to heal Simayi from %s", hpBeforeHeal)
	}
	// Step another 40ms (total +60ms from Space cast) so Simayi's self-orb volley from (444,612) also arrives.
	for i := 0; i < 2; i++ {
		now += 20
		ar.Step(now)
	}
	if b, ok := enemy.BuffByTemplate(373311, now); !ok || b.Stacks != 2 {
		t.Fatalf("expected 2 stacks of 373311 after 2 volley hits, got %+v (ok=%v)", b, ok)
	}

	// Advance past +3000ms after despawn: verify NO duplicate Removed packet for the consumed orb.
	for step := 0; step < 200; step++ {
		now += 20
		for _, p := range ar.Step(now) {
			if p.MsgID == protocol.MsgSBattleScene {
				su, err := arena.DecodeSceneUpdate(p.Payload)
				if err == nil {
					for _, rid := range su.Removed {
						if rid == orbID {
							t.Fatalf("unexpected duplicate Removed packet for orb %d at %d", orbID, now)
						}
					}
				}
			}
		}
	}
}

func TestSimayiParityRKnockbackOrbPushKillRewardAndShiftAll(t *testing.T) {
	ar, fc, sima, enemy := setupSimayiArena(t, nil)
	now := fc.Now().UnixMilli()

	// Move enemy closer to 540, 612 and spawn an orb via E at 500, 612.
	enemy.Position = geometry.IntPoint{X: 540, Y: 612}
	ar.HandleInput(sima.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 500, DY: 612,
	}), now)
	now += 300
	ar.Step(now)

	// Put Space on cooldown and consume 1 E charge so 10% CDR from orb push is measurable.
	sima.SetCooldown(2, 373301, now+10000)

	// Cast R (slot 10) toward (540, 612): pushes both enemy and orb.
	rPkts := ar.HandleInput(sima.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 540, DY: 612,
	}), now)
	moveCount := 0
	for _, p := range rPkts {
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil {
				moveCount += len(su.Moves)
			}
		}
	}
	if moveCount != 2 {
		t.Fatalf("expected exactly 2 MoveEvents (1 enemy + 1 orb), got %d", moveCount)
	}

	// ShiftAll +60000ms before stepping orb push & expiry timers!
	const shiftMS = int64(60_000)
	ar.ShiftAll(shiftMS)
	now += shiftMS

	// Step 20ms: pushed orb contacts enemy, stuns (373421), reduces E/R charges & Space CD by 10%,
	// and spawns a new orb at enemy's position.
	now += 20
	ar.Step(now)
	if !enemy.HasBuff(373421, now) {
		t.Fatalf("expected pushed orb hit to apply stun 373421 to enemy")
	}
	// Space CD was 10000ms at R cast -> after 20ms (remaining 9980ms), 10% reduction leaves round(9980*0.9) = 8982ms.
	if rem := sima.CooldownEnd(2) - now; rem != 8982 {
		t.Fatalf("expected 10%% Space CD reduction after ShiftAll (8982ms remaining), got %d", rem)
	}
	orbsAlive := 0
	for _, ac := range ar.ActorsInOrder() {
		if ac.Alive && ac.NPCTemplateID == 373201 {
			orbsAlive++
		}
	}
	if orbsAlive < 2 {
		t.Fatalf("expected original orb + contact-spawned orb (>=2 alive), got %d", orbsAlive)
	}

	// Verify orb expiry explosion at +8000ms from spawn (and ShiftAll safety).
	now += 8000
	expPkts := ar.Step(now)
	saw373430 := false
	for _, p := range expPkts {
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil {
				for _, sk := range su.Skills {
					if sk.SkillID == 373430 {
						saw373430 = true
					}
				}
			}
		}
	}
	if !saw373430 {
		t.Fatalf("expected orb expiry skill 373430 at +8000ms")
	}

	// Verify killing an enemy tank with R during Cast emits slot 2 S1579 + S1572 and resets Space CD.
	enemy.Position = geometry.IntPoint{X: 500, Y: 612}
	enemy.CommitHP(ar, pycompat.MustDecimal("10"), sima, false, now)
	sima.SetCooldown(2, 373301, now+15000)
	killPkts := ar.HandleInput(sima.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 500, DY: 612,
	}), now)
	if enemy.Alive {
		t.Fatalf("expected enemy to die from R")
	}
	if !sima.HasBuff(373104, now) || sima.CooldownEnd(2) != now {
		t.Fatalf("expected 3 orbs (373104) and Space CD reset to %d on tank kill, got cd=%d", now, sima.CooldownEnd(2))
	}
	var sawSlot2Chg, sawSlot2CD bool
	for _, p := range killPkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			if ev, err := arena.DecodeCooldownChg(p.Payload); err == nil && ev.Slot == 2 && ev.SkillID == 373340 {
				sawSlot2Chg = true
			}
		}
		if p.MsgID == protocol.MsgSBattleCooldown {
			if ev, err := arena.DecodeCooldown(p.Payload); err == nil && ev.Slot == 2 && ev.SkillID == 373340 {
				sawSlot2CD = true
			}
		}
	}
	if !sawSlot2Chg || !sawSlot2CD {
		t.Fatalf("expected slot 2 S1579 (%v) and S1572 (%v) on R kill", sawSlot2Chg, sawSlot2CD)
	}

	// Verify death + respawn resets orbs to 0 and advances generation so stale passive timers are ignored.
	sima.CommitHP(ar, pycompat.DecimalFromInt(0), enemy, false, now)
	if sima.Alive {
		t.Fatalf("expected Simayi dead")
	}
	now += 5000
	ar.Step(now)
	if !sima.Alive {
		t.Fatalf("expected Simayi respawned at +5000ms")
	}
	if sima.HasBuff(373102, now) || sima.HasBuff(373104, now) {
		t.Fatalf("expected orb buffs cleared on respawn")
	}
	if err := arena.ValidateNoUnregisteredTimeFields(sima.Behavior); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields: %v", err)
	}
}
