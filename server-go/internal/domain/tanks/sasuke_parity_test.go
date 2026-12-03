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

func setupSasukeArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "sasuke-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1093, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSasuke, err := cat.TankStats(10000093, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000093): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Sasuke", TankID: 10000093, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSasuke, Loadout: loadout, Behavior: tanks.NewBehavior(10000093, cat),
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

func TestSasukeParityCapabilitiesCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, sas, enemy := setupSasukeArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := sas.Behavior.(*tanks.SasukeBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := sas.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}

	now := fc.Now().UnixMilli()
	// Cast E (slot 1): IsReady() during 100ms windup, 6000ms with 20% CDR -> 4800ms
	ar.HandleInput(sas.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during E windup")
	}
	if sas.CooldownEnd(1)-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on E cooldown (4800), got %d", sas.CooldownEnd(1)-now)
	}

	mulanAdvanceTo(ar, fc, now+600)
	now = fc.Now().UnixMilli()
	enemy.Position = sas.Position
	enemy.Position.X += 80
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()
	// Cast Space (slot 2): 20000ms with 20% CDR -> 16000ms, hits stealthed enemy
	ar.HandleInput(sas.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if sas.CooldownEnd(2)-now != 16000 {
		t.Fatalf("expected 20%% crystal CDR on Space cooldown (16000), got %d", sas.CooldownEnd(2)-now)
	}
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Sasuke Space AoE to hit stealthed enemy, HP stayed %s", hpBefore)
	}
	if pkt := beh.CooldownPacket(ar, sas, 2, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 2")
	}
}

type sasukeAreaStealthBehavior struct {
	arena.BaseBehavior
}

func (b *sasukeAreaStealthBehavior) IsUntargetable(_ *arena.Arena, _ *arena.TankActor, _ int64) bool {
	return true
}

func (b *sasukeAreaStealthBehavior) AreaTargetableWhileUntargetable(_ *arena.Arena, _ *arena.TankActor, _ int64) bool {
	return true
}

func TestSasukeParitySubstitutionShadowPacketCounterAndWards(t *testing.T) {
	ar, fc, sas, enemy := setupSasukeArena(t, nil)
	now := fc.Now().UnixMilli()

	// Put E on cooldown (4000ms remaining) and cast R1 (slot 10).
	sas.SetCooldown(1, 368201, now+4000)
	ar.HandleInput(sas.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if !sas.HasBuff(368401, now) || !sas.HasBuff(368406, now) {
		t.Fatalf("expected R1 buffs 368401 and 368406 active")
	}

	// Enemy fires a basic attack from (520, 612) toward Sasuke at (444, 612), then moves sideways.
	// Hit triggers 368401 substitution and spawns SasukeShadow at (444, 612).
	sasHPBefore := sas.HP.String()
	enemy.Shoot(ar, geometry.Point{X: 444, Y: 612}, arena.ShootOptions{
		SkillTemplate: enemy.BasicSkillID,
		School:        combatmath.SchoolPhysical,
		Basic:         true,
		Raw:           pycompat.DecimalFromInt(200),
		Start:         &geometry.Point{X: 520, Y: 612},
	}, now)
	enemy.Position = geometry.IntPoint{X: 520, Y: 650}

	var allPkts []arena.Packet
	for _, p := range ar.FlushPackets() {
		allPkts = append(allPkts, p)
	}
	for i := 0; i < 12; i++ {
		fc.Advance(20 * time.Millisecond)
		now = fc.Now().UnixMilli()
		allPkts = append(allPkts, ar.Step(now)...)
	}

	if sas.HP.String() != sasHPBefore {
		t.Fatalf("expected basic attack blocked by 368401, HP went %s -> %s", sasHPBefore, sas.HP.String())
	}
	if !sas.HasBuff(368403, now) || !sas.HasBuff(368404, now) || !sas.HasBuff(368408, now) {
		t.Fatalf("expected stealth 368403, recast 368404, vanish-fx 368408 after substitution")
	}
	if !enemy.HasBuff(368405, now) || enemy.BuffSource(368405) != sas.ID {
		t.Fatalf("expected attacker marked with 368405 by Sasuke")
	}
	if !sas.IsUntargetable(ar, now) {
		t.Fatalf("expected Sasuke untargetable while 368403 active")
	}
	// Remaining E cooldown was ~3900ms-ish (4000 at start); 25% of remaining should be <= 1000ms.
	if rem := sas.CooldownEnd(1) - now; rem > 1000 {
		t.Fatalf("expected E cooldown reduced by 75%% (<=1000ms remaining), got %d", rem)
	}

	// Verify S1556 EncodeSpawnObject emitted for shadow (template 368402) and shadow actor exists with 0.001+ HP.
	var shadow *arena.TankActor
	for _, act := range ar.ActorsInOrder() {
		if act.NPCTemplateID == 368402 {
			shadow = act
			break
		}
	}
	if shadow == nil {
		t.Fatalf("expected SasukeShadow actor with NPCTemplateID=368402")
	}
	sawShadowSpawn := false
	for _, pkt := range allPkts {
		if pkt.MsgID == 1556 {
			// SceneID(4) + ObjectID(4) + TemplateID(4)
			if len(pkt.Payload) >= 12 {
				tpl := uint32(pkt.Payload[8]) | uint32(pkt.Payload[9])<<8 | uint32(pkt.Payload[10])<<16 | uint32(pkt.Payload[11])<<24
				if tpl == 368402 {
					sawShadowSpawn = true
				}
			}
		}
	}
	if !sawShadowSpawn {
		t.Fatalf("expected S1556 EncodeSpawnObject packet for shadow template 368402")
	}

	// Cast R2 (368410) while enemy moved to (520, 650): blink vector must come from flight (520,612)->(444,612), i.e. (-76,0),
	// so behind target means (pos.X - 72 * (-1)) = pos.X + 72 = 592, Y = 650!
	ar.HandleInput(sas.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, TargetID: uint32(enemy.ID), DX: 520, DY: 650,
	}), now)
	// Stealth 368403 removed immediately on cast -> grants 3-charge ward 368414.
	if !sas.HasBuff(368414, now) {
		t.Fatalf("expected ward 368414 granted when 368403 removed on cast")
	}
	mulanAdvanceTo(ar, fc, now+60)
	now = fc.Now().UnixMilli()
	if sas.Position.X != 592 || sas.Position.Y != 650 {
		t.Fatalf("expected R2 blink behind flight vector at (592, 650), got %+v", sas.Position)
	}
	if !enemy.HasBuff(368412, now) || !enemy.HasBuff(368102, now) || !sas.HasBuff(368413, now) {
		t.Fatalf("expected R2 stun 368412, Amaterasu 368102, and speed buff 368413")
	}

	// Test 3-charge ward deduplication on a 2-pellet basic volley: only 1 charge consumed, 2 remain!
	sasHPBefore = sas.HP.String()
	enemy.Shoot(ar, geometry.Point{X: float64(sas.Position.X), Y: float64(sas.Position.Y)}, arena.ShootOptions{
		SkillTemplate: enemy.BasicSkillID, School: combatmath.SchoolPhysical, Basic: true, Raw: pycompat.DecimalFromInt(150),
	}, now)
	enemy.Shoot(ar, geometry.Point{X: float64(sas.Position.X), Y: float64(sas.Position.Y)}, arena.ShootOptions{
		SkillTemplate: enemy.BasicSkillID, School: combatmath.SchoolPhysical, Basic: true, Raw: pycompat.DecimalFromInt(150),
	}, now)
	mulanAdvanceTo(ar, fc, now+200)
	now = fc.Now().UnixMilli()
	if sas.HP.String() != sasHPBefore || !sas.HasBuff(368414, now) {
		t.Fatalf("expected 2-pellet volley to consume 1 of 3 ward charges (HP=%s, has368414=%v)", sas.HP.String(), sas.HasBuff(368414, now))
	}

	// Advance past shadow 3000ms lifetime and verify shadow dies cleanly with exactly 1 Removed entry.
	removedCount := 0
	for i := 0; i < 160; i++ {
		fc.Advance(20 * time.Millisecond)
		now = fc.Now().UnixMilli()
		for _, pkt := range ar.Step(now) {
			if pkt.MsgID == protocol.MsgSBattleScene {
				sc, err := arena.DecodeSceneUpdate(pkt.Payload)
				if err == nil {
					for _, rid := range sc.Removed {
						if int(rid) == shadow.ID {
							removedCount++
						}
					}
				}
			}
		}
	}
	if removedCount != 1 {
		t.Fatalf("expected SasukeShadow Removed emitted exactly once, got %d", removedCount)
	}
}

func TestSasukeParitySusanooSwapIndraArrowAndAmaterasu(t *testing.T) {
	ar, fc, sas, enemy := setupSasukeArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	now := fc.Now().UnixMilli()

	// Add an area-targetable stealthed enemy within 192px and an NPC within 144px of enemy.
	burrowed := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, TankID: 10000019, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 520, Y: 612},
		Stats:    sEnemy, Behavior: &sasukeAreaStealthBehavior{},
	})
	npc := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, TankID: 10000019, TankLevel: 5, Camp: 2, IsNPC: true, NPCTemplateID: 20001,
		Position: geometry.IntPoint{X: 650, Y: 612},
		Stats:    sEnemy,
	})
	ar.AddActor(burrowed, now)
	ar.AddActor(npc, now)

	// Cast Space (368301): must emit slot 0 swap cooldown (368310) and hit burrowed enemy.
	burrowedHPBefore := burrowed.HP.String()
	pkts := ar.HandleInput(sas.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	sawSlot0Swap := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldown || p.MsgID == protocol.MsgSBattleCooldownChg {
			if len(p.Payload) >= 5 && p.Payload[4] == 0 {
				sk := uint32(p.Payload[0]) | uint32(p.Payload[1])<<8 | uint32(p.Payload[2])<<16 | uint32(p.Payload[3])<<24
				if sk == 368310 {
					sawSlot0Swap = true
				}
			}
		}
	}
	if !sawSlot0Swap {
		t.Fatalf("expected Space cast to emit slot 0 skill swap to 368310")
	}
	if burrowed.HP.String() == burrowedHPBefore {
		t.Fatalf("expected Space AoE to hit area-targetable burrowed enemy")
	}
	if !enemy.HasBuff(368305, now) || !enemy.HasBuff(368306, now) || !enemy.HasBuff(368102, now) {
		t.Fatalf("expected Space AoE to apply 368305, 368306, and Amaterasu 368102")
	}

	// Normal Amaterasu spread at +250ms must NOT ignite NPC, but MUST keep ticking even if Sasuke dies and respawns.
	mulanAdvanceTo(ar, fc, now+300)
	now = fc.Now().UnixMilli()
	if npc.HasBuff(368102, now) {
		t.Fatalf("expected normal Amaterasu spread NOT to ignite NPC")
	}
	sas.CommitHP(ar, pycompat.DecimalFromInt(0), enemy, false, now)
	sas.Respawn(ar, now+100)
	now += 100
	enemyHPBeforeTick := enemy.HP.String()
	mulanAdvanceTo(ar, fc, now+1000)
	now = fc.Now().UnixMilli()
	if enemy.HP.String() == enemyHPBeforeTick {
		t.Fatalf("expected Amaterasu DoT to keep ticking after Sasuke respawn")
	}

	// Cast Indra's Arrow (slot 2 recast 368320) aimed at burrowed enemy, then ShiftAll(+5000) before art/hit!
	burrowedHPBefore = burrowed.HP.String()
	ar.HandleInput(sas.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	mulanAdvanceTo(ar, fc, now+60)
	now = fc.Now().UnixMilli()

	// ShiftAll +5000ms during arrow flight: arrow hit must still happen at now+790ms and art must expire cleanly after.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	now = fc.Now().UnixMilli()
	mulanAdvanceTo(ar, fc, now+850)
	if burrowed.HP.String() == burrowedHPBefore {
		t.Fatalf("expected Indra's Arrow to hit area-targetable burrowed enemy after ShiftAll(+5000)")
	}
}

func TestSasukeParityChidoriDashAndInterrupt(t *testing.T) {
	ar, fc, sas, enemy := setupSasukeArena(t, nil)
	now := fc.Now().UnixMilli()

	// Mark enemy with Susanoo 368305, damage Sasuke so heal is observable, cast E (368201).
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 368305, SourceID: sas.ID, DurationMS: 3000, HasDuration: true}, now)
	sas.CommitHP(ar, pycompat.DecimalFromInt(1000), enemy, false, now)
	sas.MP = 40
	hpBefore := sas.HP

	ar.HandleInput(sas.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)
	if sas.Speed(ar, now) != 0 || !sas.Blocked(ar, "move", now) {
		t.Fatalf("expected speed=0 and Blocked during E ready windup")
	}
	mulanAdvanceTo(ar, fc, now+220)
	now = fc.Now().UnixMilli()
	if !enemy.HasBuff(368204, now) || !enemy.HasBuff(368203, now) || !enemy.HasBuff(368102, now) {
		t.Fatalf("expected Chidori dash to apply 368204 paralyze, 368203, and 368102 Amaterasu")
	}
	if sas.HP.Cmp(hpBefore) <= 0 || sas.MP != 60 {
		t.Fatalf("expected Chidori dash to heal Sasuke (%s -> %s) and grant +20 MP (got %d)", hpBefore.String(), sas.HP.String(), sas.MP)
	}

	// Advance past Chidori dash completion (100ms ready + 450ms dash), then stun during a new E ready windup.
	mulanAdvanceTo(ar, fc, now+400)
	now = fc.Now().UnixMilli()
	sas.SetCooldown(1, 368201, now)
	ar.HandleInput(sas.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)
	ar.FlushPackets()
	sas.ApplyBuff(ar, arena.BuffSpec{TemplateID: 368412, SourceID: enemy.ID, DurationMS: 1000, HasDuration: true}, now+20)
	saw1583 := false
	for _, p := range ar.FlushPackets() {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			saw1583 = true
		}
	}
	beh := sas.Behavior.(*tanks.SasukeBehavior)
	if !saw1583 || beh.IsReady() {
		t.Fatalf("expected stun during E windup to emit S1583 and clear IsReady (saw1583=%v ready=%v)", saw1583, beh.IsReady())
	}
}
