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

func setupScorpionArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "scorpion-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1069, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sScorp, err := cat.TankStats(10000069, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000069): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Scorpion", TankID: 10000069, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sScorp, Loadout: loadout, Behavior: tanks.NewBehavior(10000069, cat),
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

func scorpionAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var all []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		all = append(all, ar.Step(fc.Now().UnixMilli())...)
	}
	return all
}

func TestScorpionParityChargesAndCrystalCDR(t *testing.T) {
	ar, fc, scorp, _ := setupScorpionArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := scorp.Behavior.(*tanks.ScorpionBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := scorp.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}

	now := fc.Now().UnixMilli()
	ar.FlushPackets()
	// Cast Space (slot 2): consumes 1 charge, 15000ms regen with 20% crystal CDR -> 12000ms
	ar.HandleInput(scorp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	cs2, ok := scorp.Cooldowns.Get(2)
	if !ok || cs2.Charges == nil || cs2.Charges.Available != 1 {
		t.Fatalf("expected slot 2 Charges.Available == 1, got %+v", cs2)
	}
	if cs2.NextCharge.AtMS-now != 12000 {
		t.Fatalf("expected 20%% crystal CDR on Space charge regen (12000), got %d", cs2.NextCharge.AtMS-now)
	}
	if pkt := beh.CooldownPacket(ar, scorp, 2, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 2")
	}
	// Advance to Space charge refill and verify Update emits S1572 for slot 2.
	pkts := scorpionAdvanceTo(ar, fc, now+12000)
	if cs2.Charges.Available != 2 || cs2.NextCharge.Active {
		t.Fatalf("expected slot 2 refilled to 2 charges and NextCharge cleared, got %+v", cs2)
	}
	sawSlot2CD := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldown {
			cd, err := arena.DecodeCooldown(p.Payload)
			if err == nil && cd.OwnerID == uint32(scorp.ID) && cd.Slot == 2 && cd.Count == 2 && cd.NextChargeMS == 0 {
				sawSlot2CD = true
			}
		}
	}
	if !sawSlot2CD {
		t.Fatalf("expected Update to emit MsgSBattleCooldown(1572) when Space charge refilled")
	}
}

func TestScorpionParityESwitchPierceWallAndPreContactAbsorb(t *testing.T) {
	ar, fc, scorp, p2 := setupScorpionArena(t, nil)
	cat := ar.Catalog
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	// Position Scorpion north of map 101 inner wall (504,432,936,504) and two enemies south of it.
	scorp.Position = geometry.IntPoint{X: 600, Y: 380}
	p2.Position = geometry.IntPoint{X: 600, Y: 560}
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy3", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 680},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p3, now)
	ar.FlushPackets()

	// Normal basic attack 343100 is stopped by the inner wall at y=432.
	ar.HandleInput(scorp.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 600, SY: 380, DX: 600, DY: 700,
	}), now)
	scorpionAdvanceTo(ar, fc, now+1200)
	if p2.HP.Cmp(p2.MaxHP) != 0 || p3.HP.Cmp(p3.MaxHP) != 0 {
		t.Fatalf("expected unenhanced basic 343100 to stop at wall, got p2=%s p3=%s", p2.HP.String(), p3.HP.String())
	}

	// Cast E (slot 1): must apply 343201..343203 AND emit S1579 + S1572 switching slot 0 to 343211.
	t1 := fc.Now().UnixMilli()
	ar.FlushPackets()
	pkts := ar.HandleInput(scorp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 380,
	}), t1)
	if !scorp.HasBuff(343201, t1) || !scorp.HasBuff(343202, t1) || !scorp.HasBuff(343203, t1) {
		t.Fatalf("expected E buffs 343201..343203 active")
	}
	var sawChg, sawSlot0, sawSlot1 bool
	for _, p := range pkts {
		switch p.MsgID {
		case protocol.MsgSBattleCooldownChg:
			chg, err := arena.DecodeCooldownChg(p.Payload)
			if err == nil && chg.Slot == 0 && chg.SkillID == 343211 {
				sawChg = true
			}
		case protocol.MsgSBattleCooldown:
			cd, err := arena.DecodeCooldown(p.Payload)
			if err == nil && cd.OwnerID == uint32(scorp.ID) {
				if cd.Slot == 0 && cd.SkillID == 343211 {
					sawSlot0 = true
				}
				if cd.Slot == 1 && cd.SkillID == 343201 {
					sawSlot1 = true
				}
			}
		}
	}
	if !sawChg || !sawSlot0 || !sawSlot1 {
		t.Fatalf("expected E cast to emit S1579(343211) + S1572(slot0=343211) + S1572(slot1=343201), got chg=%v slot0=%v slot1=%v", sawChg, sawSlot0, sawSlot1)
	}

	// Enhanced basic 343211 must pierce the wall and hit both p2 and p3, applying 343111 poison.
	t2 := t1 + 100
	ar.HandleInput(scorp.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 600, SY: 380, DX: 600, DY: 700,
	}), t2)
	scorpionAdvanceTo(ar, fc, t2+700)
	if p2.HP.Cmp(p2.MaxHP) >= 0 || p3.HP.Cmp(p3.MaxHP) >= 0 {
		t.Fatalf("expected enhanced basic 343211 to pierce wall and both enemies, got p2=%s p3=%s", p2.HP.String(), p3.HP.String())
	}
	if !p2.HasBuff(343111, t2+700) || !p3.HasBuff(343111, t2+700) {
		t.Fatalf("expected both pierced targets to have 343111 poison")
	}

	// When 343201 expires at t1+3000, slot 0 reverts to 343100 via S1579 + S1572.
	ar.FlushPackets()
	expPkts := scorpionAdvanceTo(ar, fc, t1+3000)
	var sawRevertChg, sawRevertSlot0 bool
	for _, p := range expPkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			chg, err := arena.DecodeCooldownChg(p.Payload)
			if err == nil && chg.Slot == 0 && chg.SkillID == 343100 {
				sawRevertChg = true
			}
		} else if p.MsgID == protocol.MsgSBattleCooldown {
			cd, err := arena.DecodeCooldown(p.Payload)
			if err == nil && cd.OwnerID == uint32(scorp.ID) && cd.Slot == 0 && cd.SkillID == 343100 {
				sawRevertSlot0 = true
			}
		}
	}
	if !sawRevertChg || !sawRevertSlot0 {
		t.Fatalf("expected 343201 expiry to revert slot 0 to 343100 via S1579+S1572, got chg=%v slot0=%v", sawRevertChg, sawRevertSlot0)
	}

	// Pre-contact Aquaman Q-dash absorb: Aquaman 80px off bullet path (>36px contact, <96px absorb).
	sAqua, err := cat.TankStats(10000110, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000110): %v", err)
	}
	ar.RemoveActor(p2.ID)
	ar.RemoveActor(p3.ID)
	scorp.Position = geometry.IntPoint{X: 444, Y: 612}
	aqua := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Aquaman", TankID: 10000110, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 700, Y: 692},
		Stats: sAqua, Behavior: tanks.NewBehavior(10000110, cat),
	})
	t3 := fc.Now().UnixMilli()
	ar.AddActor(aqua, t3)
	ar.HandleInput(aqua.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 400, DY: 692,
	}), t3)
	ar.HandleInput(scorp.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 800, DY: 612,
	}), t3+20)
	scorpionAdvanceTo(ar, fc, t3+500)
	for _, pr := range ar.ActiveProjectiles() {
		if pr.OwnerID == scorp.ID {
			t.Fatalf("expected 343100 bullet to be absorbed by Aquaman dash shield pre-contact")
		}
	}
}

func TestScorpionParityPoisonDOTLifestealWoundAndCleanse(t *testing.T) {
	ar, fc, scorp, p2 := setupScorpionArena(t, nil)
	now := fc.Now().UnixMilli()

	// Damage Scorpion so DOT lifesteal is observable.
	p2.Damage(ar, scorp, pycompat.MustDecimal("200"), arena.DamageOptions{School: combatmath.SchoolTrue}, now)
	scorpHPBefore := scorp.HP

	// Basic hit at now applies 1 stack (343111).
	ar.HandleInput(scorp.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now)
	scorpionAdvanceTo(ar, fc, now+200)
	if !p2.HasBuff(343111, now+200) {
		t.Fatalf("expected 343111 applied on basic hit")
	}
	// Verify absent poison templates did not have BuffVersion bumped.
	if p2.BuffVersion(343115) != 0 {
		t.Fatalf("expected absent poison template 343115 BuffVersion == 0, got %d", p2.BuffVersion(343115))
	}

	// Poisoned target deals 20% less damage to Scorpion vs unpoisoned (343111..343120 owner check).
	scorpBeforeDmg := scorp.HP
	dmgOut, err := p2.Damage(ar, scorp, pycompat.MustDecimal("100"), arena.DamageOptions{School: combatmath.SchoolPhysical, IgnoreArmor: true}, now+200)
	if err != nil {
		t.Fatalf("p2.Damage: %v", err)
	}
	if dmgOut.Result.HPLoss.Cmp(pycompat.MustDecimal("80")) != 0 {
		t.Fatalf("expected poisoned p2 to deal 20%% reduced true damage (80) to Scorpion, got %s (scorpBefore=%s)", dmgOut.Result.HPLoss.String(), scorpBeforeDmg.String())
	}
	// Also verify 30% wound reduces RestoreHP on p2.
	p2BeforeHeal := p2.HP
	res, err := p2.RestoreHP(ar, pycompat.MustDecimal("100"), p2, now+200)
	if err != nil {
		t.Fatalf("RestoreHP: %v", err)
	}
	if res.EffectiveHeal.Cmp(pycompat.MustDecimal("70")) != 0 {
		t.Fatalf("expected 30%% poison wound -> 70 heal from 100, got %s (p2Before=%s)", res.EffectiveHeal.String(), p2BeforeHeal.String())
	}

	// Refresh to 2 stacks via R hit at now+1000? Wait: let's hit at now+800 with R?
	// First check 1st DOT tick at hit+1000ms (bullet hit occurred at ~now+120..140ms).
	scorpHPBeforeDot := scorp.HP
	p2HPBeforeDot := p2.HP
	scorpionAdvanceTo(ar, fc, now+1200)
	if p2.HP.Cmp(p2HPBeforeDot) >= 0 {
		t.Fatalf("expected DOT tick to damage p2 around t+1000ms")
	}
	if scorp.HP.Cmp(scorpHPBeforeDot) <= 0 {
		t.Fatalf("expected DOT tick 50%% lifesteal to heal Scorpion (before=%s, after=%s, initial=%s)", scorpHPBeforeDot.String(), scorp.HP.String(), scorpHPBefore.String())
	}

	// If Scorpion dies, DOT keeps ticking on p2 without healing Scorpion, and natural expiry at end does NOT explode.
	p2HPBeforeDeadDot := p2.HP
	p2.Damage(ar, scorp, pycompat.MustDecimal("999999"), arena.DamageOptions{School: combatmath.SchoolTrue, BypassShield: true}, now+1200)
	if scorp.Alive {
		t.Fatalf("expected Scorpion dead")
	}
	scorpionAdvanceTo(ar, fc, now+2400)
	if p2.HP.Cmp(p2HPBeforeDeadDot) >= 0 {
		t.Fatalf("expected DOT to still tick while Scorpion is dead")
	}
	if scorp.Alive || scorp.HP.Sign() > 0 {
		t.Fatalf("dead Scorpion must not heal from DOT")
	}

	// Cleanse p2's poison buff and ensure subsequent DOT ticks stop.
	tCleanse := fc.Now().UnixMilli()
	p2.RemoveBuffByTemplate(ar, 343111, tCleanse)
	p2AfterCleanse := p2.HP
	scorpionAdvanceTo(ar, fc, tCleanse+5500)
	if p2.HP.Cmp(p2AfterCleanse) != 0 {
		t.Fatalf("expected cleansed poison to stop DOT ticks, hp went %s -> %s", p2AfterCleanse.String(), p2.HP.String())
	}
}

func TestScorpionParitySpaceDetonation10StackAndShiftAll(t *testing.T) {
	ar, fc, scorp, p2 := setupScorpionArena(t, nil)
	cat := ar.Catalog
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	// p3 is within 120px of p2 (at 520,612) to take secondary explosion damage, but >600px from scorp?
	// Wait: put scorp at (444,612), p2 at (600,612) (dist=156<=600), p3 at (680,612) (dist from p2=80<=120).
	p2.Position = geometry.IntPoint{X: 600, Y: 612}
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy3", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 680, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p3, now)

	// Stack 10 poison marks on p2 using R (2 casts -> 10 hits) + basic attacks via R resets or direct attacks.
	// Cast R once (5 hits -> 5 stacks), then basic attacks (5 hits -> 10 stacks) with E atk speed buff.
	ar.HandleInput(scorp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), now)
	ar.HandleInput(scorp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now)
	scorpionAdvanceTo(ar, fc, now+1250)
	for i := 0; i < 5; i++ {
		tAtk := fc.Now().UnixMilli()
		ar.HandleInput(scorp.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID, SX: 444, SY: 612, DX: 600, DY: 612,
		}), tAtk)
		scorpionAdvanceTo(ar, fc, tAtk+350)
	}
	tPreSpace := fc.Now().UnixMilli()
	if !p2.HasBuff(343120, tPreSpace) {
		t.Fatalf("expected p2 to reach 10 poison stacks (343120) before Space")
	}
	// Restore both enemies to full HP to observe Space + 10-stack explosion cleanly.
	p2.HP = p2.MaxHP
	p3.HP = p3.MaxHP
	scorp.Damage(ar, scorp, pycompat.MustDecimal("300"), arena.DamageOptions{School: combatmath.SchoolTrue, AllowFriendly: true}, tPreSpace)
	scorpHPPreSpace := scorp.HP

	ar.FlushPackets()
	spacePkts := ar.HandleInput(scorp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), tPreSpace)

	// Verify 343303 object spawned (S1556), 343120 consumed, 343304 + 343321 + 343322 applied on p2, lifesteal healed scorp.
	sawObj := false
	for _, p := range spacePkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			ev, err := arena.DecodeSpawnObject(p.Payload)
			if err == nil && ev.TemplateID == 343303 {
				sawObj = true
			}
		}
	}
	if !sawObj {
		t.Fatalf("expected Space to emit S1556 object 343303")
	}
	if p2.HasBuff(343120, tPreSpace) {
		t.Fatalf("expected Space to consume 343120 poison mark")
	}
	if !p2.HasBuff(343304, tPreSpace) || !p2.HasBuff(343321, tPreSpace) || !p2.HasBuff(343322, tPreSpace) {
		t.Fatalf("expected 10-stack Space explosion to apply 343304, 343321, 343322 on p2")
	}
	if !p2.Blocked(ar, "move", tPreSpace) || !p2.SkillSealed(ar, 0, tPreSpace) {
		t.Fatalf("expected 343321+343322 to root movement and seal slot 0")
	}
	if scorp.HP.Cmp(scorpHPPreSpace) <= 0 {
		t.Fatalf("expected Space lifesteal to heal Scorpion")
	}
	// p3 took both Space 2.37 AoE and 10-stack explosion AoE (2.5x) from p2.
	if p3.HP.Cmp(p3.MaxHP) >= 0 {
		t.Fatalf("expected p3 within 120px of p2 to take explosion damage")
	}

	// ShiftAll(5000) during Space 15000ms charge regen: charge must NOT refill at tPreSpace+15000, only at tPreSpace+20000.
	fc.Advance(5000 * time.Millisecond)
	ar.ShiftAll(5000)
	beh := scorp.Behavior.(*tanks.ScorpionBehavior)
	_ = beh
	cs2, _ := scorp.Cooldowns.Get(2)
	if cs2.Charges.Available != 1 {
		t.Fatalf("expected 1 charge available before shifted refill, got %d", cs2.Charges.Available)
	}
	scorpionAdvanceTo(ar, fc, tPreSpace+16000)
	if cs2.Charges.Available != 1 {
		t.Fatalf("expected Space charge NOT refilled before shifted deadline, got %d", cs2.Charges.Available)
	}
	scorpionAdvanceTo(ar, fc, tPreSpace+20000)
	if cs2.Charges.Available != 2 {
		t.Fatalf("expected Space charge refilled at shifted deadline (t+20000), got %d", cs2.Charges.Available)
	}
}

func TestScorpionParityRSprayConeInterruptAndOnTargetDeath(t *testing.T) {
	ar, fc, scorp, p2 := setupScorpionArena(t, nil)
	cat := ar.Catalog
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	// p2 directly east within 480px; p3 perpendicular north (outside +-15 deg cone).
	p2.Position = geometry.IntPoint{X: 700, Y: 612}
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "EnemyOutCone", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 444, Y: 480},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p3, now)

	// Cast R toward p2: 5 ticks at 0, 300, 600, 900, 1200 -> 5 poison stacks (343115) on p2, 0 on p3.
	ar.HandleInput(scorp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 700, DY: 612,
	}), now)
	scorpionAdvanceTo(ar, fc, now+1300)
	if !p2.HasBuff(343115, now+1300) {
		t.Fatalf("expected 5-tick R spray to stack 5 poison (343115) on p2")
	}
	if p3.HP.Cmp(p3.MaxHP) != 0 {
		t.Fatalf("expected p3 outside 15-deg cone to take no R damage, got %s", p3.HP.String())
	}

	// Kill p2 -> OnTargetDeath cleans mark; respawn p2 and verify poison restarts at 1 stack (343111).
	scorp.Damage(ar, p2, pycompat.MustDecimal("999999"), arena.DamageOptions{School: combatmath.SchoolTrue, BypassShield: true}, now+1300)
	if p2.Alive {
		t.Fatalf("expected p2 dead")
	}
	scorpionAdvanceTo(ar, fc, now+1300+5000)
	if !p2.Alive {
		t.Fatalf("expected p2 respawned after 5000ms")
	}
	tRespawn := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 600, Y: 612}
	ar.HandleInput(scorp.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 600, DY: 612,
	}), tRespawn)
	scorpionAdvanceTo(ar, fc, tRespawn+400)
	if !p2.HasBuff(343111, tRespawn+400) || p2.HasBuff(343116, tRespawn+400) {
		t.Fatalf("expected poison on respawned target to restart at 1 stack (343111)")
	}

	// Stun interrupts ongoing R spray.
	tSpray2 := tRespawn + 9000
	scorpionAdvanceTo(ar, fc, tSpray2)
	ar.HandleInput(scorp.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), tSpray2)
	// Stun Scorpion after 1st tick (at tSpray2+100ms); remaining ticks at +300..+1200 must not fire.
	scorpionAdvanceTo(ar, fc, tSpray2+100)
	// Remove 1st tick's poison DOT so any HP drop after stun can only come from R spray ticks.
	p2.RemoveBuffByTemplate(ar, 343111, tSpray2+100)
	p2HPAtStun := p2.HP
	scorp.ApplyBuff(ar, arena.BuffSpec{TemplateID: 303131, SourceID: p2.ID, EffectType: 30, DurationMS: 1000, HasDuration: true, Harmful: true}, tSpray2+100)
	pktsAfterStun := scorpionAdvanceTo(ar, fc, tSpray2+1300)
	for _, p := range pktsAfterStun {
		if p.MsgID == protocol.MsgSBattleScene {
			if sc, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
				for _, sk := range sc.Skills {
					if sk.SkillID == 343401 {
						t.Fatalf("expected stun to interrupt R spray; saw unexpected 343401 skill event")
					}
				}
			}
		}
	}
	if p2.HP.Cmp(p2HPAtStun) != 0 {
		t.Fatalf("expected stun to interrupt R spray; p2 HP changed %s -> %s", p2HPAtStun.String(), p2.HP.String())
	}
}
