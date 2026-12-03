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

func setupSwordGodArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "swordgod-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1081, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSG, err := cat.TankStats(10000081, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000081): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "SwordGod", TankID: 10000081, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSG, Loadout: loadout, Behavior: tanks.NewBehavior(10000081, cat),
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

func countSlotCooldownPackets(pkts []arena.Packet, owner uint32, slot uint8) int {
	n := 0
	for _, pkt := range pkts {
		if pkt.MsgID != protocol.MsgSBattleCooldown {
			continue
		}
		ev, err := arena.DecodeCooldown(pkt.Payload)
		if err == nil && ev.OwnerID == owner && ev.Slot == slot {
			n++
		}
	}
	return n
}

func TestSwordGodParityChargesCrystalCDRAndRejectedSlot0(t *testing.T) {
	ar, fc, sg, _ := setupSwordGodArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := sg.Behavior.(*tanks.SwordGodBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	cs1, ok := sg.Cooldowns.Get(1)
	if !ok || cs1 == nil || cs1.Charges == nil || cs1.Charges.Available != 3 {
		t.Fatalf("expected slot 1 charges=3 on spawn, got %+v", cs1)
	}

	now := fc.Now().UnixMilli()
	// Rejected slot 0 (start == dest) must preserve stealth 358902.
	sg.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: sg.ID, DurationMS: 5000, HasDuration: true}, now)
	ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now)
	if !sg.HasBuff(358902, now) {
		t.Fatalf("expected rejected slot 0 cast to preserve stealth")
	}

	// Cast slot 1 (E): charge regen 6000ms * 0.8 = 4800ms; inter-cast 2000ms (no crystal CDR on charge slot 1).
	pkts := ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if cnt := countSlotCooldownPackets(pkts, uint32(sg.ID), 1); cnt != 1 {
		t.Fatalf("expected exactly 1 S1572 packet for slot 1 cast, got %d", cnt)
	}
	cs1After, _ := sg.Cooldowns.Get(1)
	if cs1After.Charges.Available != 2 || cs1After.NextCharge.AtMS != now+4800 {
		t.Fatalf("expected E charge=2, nextCharge=%d, got %+v", now+4800, cs1After)
	}
	if sg.CooldownEnd(1)-now != 2000 {
		t.Fatalf("expected inter-cast CD 2000 on charge slot 1, got %d", sg.CooldownEnd(1)-now)
	}
	if pkt := beh.CooldownPacket(ar, sg, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}

func TestSwordGodParityWalkEnergyAuraSpeedAndNoelVsDoraStasis(t *testing.T) {
	ar, fc, sg, enemy := setupSwordGodArena(t, nil)
	now := fc.Now().UnixMilli()

	// Step at spawn time so initial sword_aura runs (enemy at 76px <= 360px -> +25% of iSpeed=165 -> +41 = 206).
	ar.Step(now)
	if sg.MP != 0 {
		t.Fatalf("expected initial MP=0, got %d", sg.MP)
	}
	if spd := sg.Speed(ar, now); spd != 206 {
		t.Fatalf("expected aura speed 206 (165 + round(165*0.25)), got %v", spd)
	}

	// Walk continuously via C501 (dir=3, right, 24px steps) to accumulate >= 120px and earn +5 MP.
	tCur := now
	for i := 0; i < 6; i++ {
		pos := sg.PositionAt(tCur)
		ar.HandleInput(sg.ID, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
			X: uint16(pos.X), Y: uint16(pos.Y), Direction: 3, SceneID: ar.SceneID,
		}), tCur)
		tCur += 120
		ar.Step(tCur)
	}
	if sg.MP != 5 {
		t.Fatalf("expected +5 MP after walking >= 120px, got %d", sg.MP)
	}

	// Stop walking (dir=8) and wait 2000ms -> energy resets to 0.
	pos := sg.PositionAt(tCur)
	ar.HandleInput(sg.ID, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
		X: uint16(pos.X), Y: uint16(pos.Y), Direction: 8, SceneID: ar.SceneID,
	}), tCur)
	ar.Step(tCur + 2100)
	if sg.MP != 0 {
		t.Fatalf("expected idle > 2000ms to clear MP to 0, got %d", sg.MP)
	}

	// ResourceProvider: DoraTravel must NOT block, NoelBoxID MUST block.
	rp := sg.Behavior.(arena.ResourceProvider)
	tCur += 2100
	sg.DoraTravel = 1
	rp.AddResource(ar, sg, 40, tCur)
	if sg.MP != 40 {
		t.Fatalf("expected DoraTravel not to suppress AddResource, got MP=%d", sg.MP)
	}
	sg.DoraTravel = 0
	sg.NoelBoxID = 999
	rp.AddResource(ar, sg, 20, tCur)
	if sg.MP != 40 {
		t.Fatalf("expected NoelBoxID to suppress AddResource, got MP=%d", sg.MP)
	}
	sg.NoelBoxID = 0

	// Untargetable enemy outside or hidden drops aura speed on next 1000ms tick.
	enemy.Position = geometry.IntPoint{X: 1200, Y: 612}
	enemy.Motion = nil
	ar.Step(now + 4000)
	if spd := sg.Speed(ar, now+4000); spd != 165 {
		t.Fatalf("expected speed 165 without nearby enemy, got %v", spd)
	}
}

func TestSwordGodParityEWindupInterruptDistanceMarkAndRefund(t *testing.T) {
	ar, fc, sg, enemy := setupSwordGodArena(t, nil)
	now := fc.Now().UnixMilli()
	rp := sg.Behavior.(arena.ResourceProvider)

	// Spawn a non-player summon with NPCTemplateID != 0 and IsNPC == false (e.g. Kakashi wood style).
	summon := arena.NewTankActor(arena.TankActorConfig{
		ID: 90, Name: "Wood", TankID: 10000055, TankLevel: 5, Camp: 2,
		IsSummon: true, NPCTemplateID: 20003, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: enemy.Stats,
	})
	ar.AddActor(summon, now)

	// 1. Interrupt during 50ms windup cancels E shot.
	rp.AddResource(ar, sg, 100, now)
	ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now)
	if sg.MP != 0 || !sg.HasBuff(355211, now) {
		t.Fatalf("expected E cast to spend 100 MP and apply 355211, got MP=%d", sg.MP)
	}
	sg.Behavior.Interrupt(ar, sg, "stun", now+20)
	pktsFire := ar.Step(now + 60)
	for _, pkt := range pktsFire {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil && len(su.Fires) > 0 {
				t.Fatalf("expected interrupted E windup not to fire projectile")
			}
		}
	}

	// 2. Hit summon at 520,612: must NOT apply 355202 mark on summon.
	t2 := now + 2100
	rp.AddResource(ar, sg, 100, t2)
	ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), t2)
	for step := t2 + 20; step <= t2+400; step += 20 {
		ar.Step(step)
	}
	if summon.HasBuff(355202, t2+400) {
		t.Fatalf("expected E blade NOT to apply 355202 mark to summon with NPCTemplateID!=0")
	}

	// 3. Move summon away and hit enemy tank at (744, 612) -> dist=300, ignores armor, marks 355202, refunds 25 MP over 1500ms!
	summon.Alive = false
	enemy.HP = enemy.MaxHP
	enemy.Position = geometry.IntPoint{X: 744, Y: 612}
	enemy.Motion = nil
	t3 := t2 + 2500
	rp.AddResource(ar, sg, 100, t3)
	ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 800, DY: 612,
	}), t3)
	hpBefore := enemy.HP.String()
	hitAt := int64(0)
	for step := t3 + 20; step <= t3+600; step += 20 {
		ar.Step(step)
		if enemy.HP.String() != hpBefore && hitAt == 0 {
			hitAt = step
		}
	}
	if hitAt == 0 {
		t.Fatalf("expected E blade to hit enemy")
	}
	if !enemy.HasBuff(355202, hitAt) {
		t.Fatalf("expected E blade to apply 355202 mark to enemy player")
	}
	if !sg.HasBuff(355204, hitAt) {
		t.Fatalf("expected E blade hit to grant 355204 refund buff")
	}
	// Step past hitAt + 1500ms (same tick as 355204 unbuff!) -> must receive full 25 MP (5 ticks x 5 MP).
	for step := hitAt + 300; step <= hitAt+1500; step += 300 {
		ar.Step(step)
	}
	if sg.MP != 25 {
		t.Fatalf("expected full 25 MP refund across 5 ticks including +1500ms tick, got MP=%d", sg.MP)
	}
}

func TestSwordGodParitySpaceLock3xMarkAndZeroTargetStealth(t *testing.T) {
	ar, fc, sg, enemy := setupSwordGodArena(t, nil)
	now := fc.Now().UnixMilli()

	// 1. Space with 0 enemies in range 1200 must still emit 1 S1572 and break stealth 358902.
	enemy.Position = geometry.IntPoint{X: 2500, Y: 612}
	enemy.Motion = nil
	sg.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: sg.ID, DurationMS: 5000, HasDuration: true}, now)
	pkts0 := ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if cnt := countSlotCooldownPackets(pkts0, uint32(sg.ID), 2); cnt != 1 {
		t.Fatalf("expected 1 S1572 on 0-target Space cast, got %d", cnt)
	}
	if sg.HasBuff(358902, now) {
		t.Fatalf("expected 0-target Space cast to break stealth 358902")
	}

	// 2. Space locks enemy player with 355202 mark and skips summons; detonates at +1500ms for 3x physical + 15% missing HP true dmg.
	t2 := now + 26000
	enemy.Position = geometry.IntPoint{X: 600, Y: 612}
	enemy.Motion = nil
	enemy.HP = pycompat.MustDecimal("2000")
	summon := arena.NewTankActor(arena.TankActorConfig{
		ID: 91, Name: "Wood", TankID: 10000055, TankLevel: 5, Camp: 2,
		IsSummon: true, NPCTemplateID: 20003, Position: geometry.IntPoint{X: 550, Y: 612},
		Stats: enemy.Stats,
	})
	ar.AddActor(summon, t2)
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 355202, SourceID: sg.ID}, t2)

	pkts2 := ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), t2)
	if cnt := countSlotCooldownPackets(pkts2, uint32(sg.ID), 2); cnt != 1 {
		t.Fatalf("expected 1 S1572 on Space cast with target, got %d", cnt)
	}
	if summon.HasBuff(355301, t2) {
		t.Fatalf("expected Space NOT to lock summon with NPCTemplateID!=0")
	}
	if !enemy.HasBuff(355301, t2) {
		t.Fatalf("expected Space to apply 355301 lock on enemy player")
	}
	ar.Step(t2 + 1500)
	if enemy.HasBuff(355202, t2+1500) {
		t.Fatalf("expected Space detonation to consume 355202 mark")
	}
	if !enemy.HasBuff(355305, t2+1500) {
		t.Fatalf("expected Space detonation to apply 355305 hit visual buff")
	}
	if enemy.HP.Cmp(pycompat.MustDecimal("2000")) >= 0 {
		t.Fatalf("expected Space detonation to damage enemy, got HP=%s", enemy.HP.String())
	}
}

func TestSwordGodParityRCleanseStunCastKnockbackAndDebuff355406(t *testing.T) {
	ar, fc, sg, enemy := setupSwordGodArena(t, nil)
	now := fc.Now().UnixMilli()

	// Stun SwordGod (511205 has iAspect=1, nEffectType=30): R (slot 10) must still cast via C503 and cleanse it!
	enemy.Position = geometry.IntPoint{X: 540, Y: 612}
	enemy.Motion = nil
	sg.ApplyBuff(ar, arena.BuffSpec{TemplateID: 511205, SourceID: enemy.ID, DurationMS: 3000, HasDuration: true}, now)
	if !sg.Blocked(ar, "attack", now) {
		t.Fatalf("expected 511205 stun to block basic attack")
	}

	pkts := ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), now)
	if cnt := countSlotCooldownPackets(pkts, uint32(sg.ID), 10); cnt != 1 {
		t.Fatalf("expected 1 S1572 for R cast, got %d", cnt)
	}
	if sg.Blocked(ar, "attack", now) {
		t.Fatalf("expected R cleanse to clear enemy stun")
	}
	if sg.MP != 50 || !sg.HasBuff(355403, now) {
		t.Fatalf("expected R to grant +50 MP and 355403 speed buff, got MP=%d", sg.MP)
	}
	if !enemy.HasBuff(355406, now) {
		t.Fatalf("expected R to apply 355406 damage reduction debuff")
	}

	// Verify R knockback emits exactly 1 MoveEvent with Direction=8, Kind=1, Speed=720.
	moveCount := 0
	for _, pkt := range pkts {
		if pkt.MsgID != protocol.MsgSBattleScene {
			continue
		}
		su, err := arena.DecodeSceneUpdate(pkt.Payload)
		if err != nil {
			continue
		}
		for _, mv := range su.Moves {
			if mv.Owner == uint32(enemy.ID) && mv.Kind == 1 {
				moveCount++
				if mv.Direction != 8 || mv.Speed != 720 {
					t.Fatalf("expected R knockback MoveEvent dir=8 speed=720, got %+v", mv)
				}
			}
		}
	}
	if moveCount != 1 {
		t.Fatalf("expected exactly 1 R knockback MoveEvent, got %d", moveCount)
	}

	// Verify 355406 reduces enemy damage vs SwordGod by 25% (non-true school, since true bypasses reductions).
	raw := pycompat.DecimalFromInt(1000)
	outVsSG, _ := enemy.Damage(ar, sg, raw, arena.DamageOptions{
		School: combatmath.SchoolPhysical, IgnoreArmor: true, CriticalHandled: true, Critical: false,
	}, now+50)
	if outVsSG.Result.HPLoss.Cmp(pycompat.MustDecimal("750")) != 0 {
		t.Fatalf("expected 355406 to reduce dmg 1000 -> 750 against SwordGod, got %s", outVsSG.Result.HPLoss.String())
	}
}

func TestSwordGodParityDeathRespawnAndShiftAll(t *testing.T) {
	ar, fc, sg, enemy := setupSwordGodArena(t, nil)
	now := fc.Now().UnixMilli()

	// Cast E to start eNextCharge at now + 6000.
	ar.HandleInput(sg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)
	cs1, _ := sg.Cooldowns.Get(1)
	if cs1.NextCharge.AtMS != now+6000 {
		t.Fatalf("expected eNextCharge=%d, got %d", now+6000, cs1.NextCharge.AtMS)
	}

	// ShiftAll(5000) must shift eNextCharge ONCE to now+11000 (not double-shifted to +16000).
	ar.ShiftAll(5000)
	ar.Step(now + 10999)
	csBefore, _ := sg.Cooldowns.Get(1)
	if csBefore.Charges.Available != 2 {
		t.Fatalf("expected E charge still 2 at +10999 after ShiftAll(5000), got %d", csBefore.Charges.Available)
	}
	ar.Step(now + 11000)
	csAfter, _ := sg.Cooldowns.Get(1)
	if csAfter.Charges.Available != 3 {
		t.Fatalf("expected E charge refilled to 3 at +11000 after ShiftAll(5000), got %d", csAfter.Charges.Available)
	}

	// Kill SwordGod and let respawn run -> MP must be 0 on respawn (despite iMp=100 in XML).
	tKill := now + 11100
	enemy.Damage(ar, sg, pycompat.DecimalFromInt(999999), arena.DamageOptions{School: combatmath.SchoolTrue}, tKill)
	if sg.Alive {
		t.Fatalf("expected SwordGod dead")
	}
	ar.Step(tKill + 6000)
	if !sg.Alive || sg.MP != 0 {
		t.Fatalf("expected respawned SwordGod alive with MP=0, got alive=%v MP=%d", sg.Alive, sg.MP)
	}
}

func TestSwordGodParityBorrowedModeIsolation(t *testing.T) {
	ar, fc, _, enemy := setupSwordGodArena(t, nil)
	now := fc.Now().UnixMilli()
	cat := ar.Catalog
	sKak, err := cat.TankStats(10000055, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000055): %v", err)
	}
	kak := arena.NewTankActor(arena.TankActorConfig{
		ID: 10, AcctID: 1010, Name: "Kakashi", TankID: 10000055, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 300, Y: 612},
		Stats: sKak, Behavior: tanks.NewBehavior(10000055, cat),
	})
	ar.AddActor(kak, now)

	donor := tanks.NewBehavior(10000081, cat)
	donor.(arena.BorrowableBehavior).SetBorrowedMode(true)
	kak.MP = 100
	if !donor.Cast(ar, kak, arena.CastRequest{
		Slot:  1,
		Start: kak.Position,
		Dest:  enemy.Position,
	}, now) {
		t.Fatalf("expected borrowed SwordGod E cast to succeed")
	}
	if cs1, ok := kak.Cooldowns.Get(1); ok && cs1.Charges != nil {
		t.Fatalf("expected borrowed SwordGod E NOT to overwrite Kakashi slot 1 Charges")
	}
	if pkt := donor.CooldownPacket(ar, kak, 1, now); pkt != nil {
		t.Fatalf("expected borrowed SwordGod CooldownPacket to return nil, got %+v", pkt)
	}
	// Calling donor.Update past 2000ms idle must NOT wipe Kakashi's MP.
	kak.MP = 80
	donor.Update(ar, kak, now+5000)
	if kak.MP != 80 {
		t.Fatalf("expected borrowed SwordGod Update NOT to wipe Kakashi MP, got %d", kak.MP)
	}
}
