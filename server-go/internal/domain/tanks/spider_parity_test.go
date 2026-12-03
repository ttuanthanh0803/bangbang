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

func setupSpiderArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "spider-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1008, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSpider, err := cat.TankStats(10000008, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000008): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Spider", TankID: 10000008, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSpider, Loadout: loadout, Behavior: tanks.NewBehavior(10000008, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestSpiderParityChargeSkillAndCrystalCDR(t *testing.T) {
	ar, fc, spd, _ := setupSpiderArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := spd.Behavior.(*tanks.SpiderBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	now := fc.Now().UnixMilli()

	cs10, ok := spd.Cooldowns.Get(10)
	if !ok || cs10 == nil || cs10.Charges == nil {
		t.Fatalf("expected slot 10 charges initialized on spawn, got %+v (ok=%v)", cs10, ok)
	}
	availBefore := cs10.Charges.Available

	ar.HandleInput(spd.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 500, DY: 612,
	}), now)
	cs10After, _ := spd.Cooldowns.Get(10)
	if cs10After.Charges.Available != availBefore-1 {
		t.Fatalf("expected slot 10 charge decrement, before=%d after=%d", availBefore, cs10After.Charges.Available)
	}
	if cs10After.NextCharge.AtMS <= now {
		t.Fatalf("expected slot 10 NextCharge.AtMS > now, got %+v", cs10After.NextCharge)
	}
	if pkt := beh.CooldownPacket(ar, spd, 10, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 10")
	}
}

func TestSpiderParityStealthAoE(t *testing.T) {
	ar, fc, spd, enemy := setupSpiderArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore, _ := enemy.HP.Float64()

	ar.HandleInput(spd.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for i := 0; i < 30; i++ {
		fc.Advance(50 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	hpAfter, _ := enemy.HP.Float64()
	if hpAfter >= hpBefore {
		t.Fatalf("expected Spider field/AoE to hit stealthed enemy, hpBefore=%.0f hpAfter=%.0f", hpBefore, hpAfter)
	}
}

func TestSpiderParitySlot0CooldownSwapOnRandBasic(t *testing.T) {
	ar, fc, spd, _ := setupSpiderArena(t, nil)
	now := fc.Now().UnixMilli()

	// Casting R (slot 10) grants buff 303113 and must emit S1579 swapping slot 0 to 303131.
	pktsR := ar.HandleInput(spd.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 500, DY: 612,
	}), now)
	var sawSwapTo303131 bool
	for _, p := range pktsR {
		if p.MsgID == protocol.MsgSBattleCooldownChg && len(p.Payload) >= 5 && p.Payload[4] == 0 {
			if binary.LittleEndian.Uint32(p.Payload[0:4]) == 303131 {
				sawSwapTo303131 = true
			}
		}
	}
	if !sawSwapTo303131 {
		t.Fatalf("expected S1579 slot 0 -> 303131 after casting R, got packets: %+v", pktsR)
	}

	// Advance past 303112 lock duration (250ms) and fire empowered slot 0; removing 303113 must emit S1579 swapping back to 303100.
	fc.Advance(300 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	pktsBasic := ar.HandleInput(spd.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(spd.Position.X),
		SY:      int16(spd.Position.Y),
		DX:      500,
		DY:      612,
	}), now)
	var sawSwapTo303100 bool
	for _, p := range pktsBasic {
		if p.MsgID == protocol.MsgSBattleCooldownChg && len(p.Payload) >= 5 && p.Payload[4] == 0 {
			if binary.LittleEndian.Uint32(p.Payload[0:4]) == 303100 {
				sawSwapTo303100 = true
			}
		}
	}
	if !sawSwapTo303100 {
		t.Fatalf("expected S1579 slot 0 -> 303100 after empowered basic attack, got packets: %+v", pktsBasic)
	}
}

func collectSpiderSceneUpdates(t *testing.T, pkts []arena.Packet) []arena.SceneUpdate {
	t.Helper()
	var out []arena.SceneUpdate
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			sc, err := arena.DecodeSceneUpdate(p.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate: %v", err)
			}
			out = append(out, sc)
		}
	}
	return out
}

func TestSpiderParityEDashSingleMoveWebAbsorbAndCooldownReset(t *testing.T) {
	ar, fc, spd, enemy := setupSpiderArena(t, nil)
	now := fc.Now().UnixMilli()

	// Move enemy to (620, 612) and fire R web toward (560, 612) so it stops on enemy or along path.
	enemy.Position = geometry.IntPoint{X: 700, Y: 612}
	ar.HandleInput(spd.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 580, DY: 612,
	}), now)

	var webSpawned bool
	var webID uint32
	for i := 0; i < 60; i++ {
		fc.Advance(20 * time.Millisecond)
		now = fc.Now().UnixMilli()
		pkts := ar.Step(now)
		for _, p := range pkts {
			if p.MsgID == protocol.MsgSBattleSpawnObj {
				ev, err := arena.DecodeSpawnObject(p.Payload)
				if err == nil && ev.TemplateID == 303402 {
					webSpawned = true
					webID = ev.ObjectID
				}
			}
		}
		if webSpawned {
			break
		}
	}
	if !webSpawned || webID == 0 {
		t.Fatalf("expected R web object 303402 to spawn")
	}

	// Hurt Spider slightly to verify E heal (0.75 * iEgAtk), and spend MP so +25 MP on hit is observable.
	spd.HP = pycompat.MustDecimal("1000")
	spd.MP = 40
	enemyHPBefore, _ := enemy.HP.Float64()

	// Cast E (slot 1) through enemy (700, 612) and the spawned web.
	pktsDash := ar.HandleInput(spd.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 800, DY: 612,
	}), now)

	// Verify exactly ONE MoveEvent (Direction=8, Kind=3, Speed=720) — no duplicate Direction=0 move from SetMotion.
	var spiderMoves []arena.MoveEvent
	for _, sc := range collectSpiderSceneUpdates(t, pktsDash) {
		for _, mv := range sc.Moves {
			if mv.Owner == uint32(spd.ID) {
				spiderMoves = append(spiderMoves, mv)
			}
		}
	}
	if len(spiderMoves) != 1 || spiderMoves[0].Kind != 3 || spiderMoves[0].Speed != 720 || spiderMoves[0].X != 804 || spiderMoves[0].Y != 612 {
		t.Fatalf("expected exactly 1 MoveEvent (x=804,y=612,kind=3,speed=720) for E dash, got %+v", spiderMoves)
	}
	if !spd.HasBuff(303111, now) {
		t.Fatalf("expected passive 0.5s direct damage immunity 303111 on E cast")
	}
	if spd.CooldownEnd(1) <= now {
		t.Fatalf("expected E cooldown set after cast")
	}

	// Step through the 500ms dash (360px / 720 px/s = 500ms).
	var webAbsorbed bool
	for i := 0; i < 30; i++ {
		fc.Advance(20 * time.Millisecond)
		now = fc.Now().UnixMilli()
		pkts := ar.Step(now)
		for _, sc := range collectSpiderSceneUpdates(t, pkts) {
			for _, rem := range sc.Removed {
				if rem == webID {
					webAbsorbed = true
				}
			}
		}
	}
	if !webAbsorbed {
		t.Fatalf("expected E dash passing near web %d to absorb and remove it", webID)
	}
	if spd.CooldownEnd(1) > now {
		t.Fatalf("expected E cooldown reset on web absorption, got end=%d now=%d", spd.CooldownEnd(1), now)
	}
	enemyHPAfter, _ := enemy.HP.Float64()
	if enemyHPAfter >= enemyHPBefore {
		t.Fatalf("expected E dash to damage enemy: before=%.1f after=%.1f", enemyHPBefore, enemyHPAfter)
	}
	if !enemy.HasBuff(303213, now) {
		t.Fatalf("expected enemy slowed by 303213 from E dash")
	}
	if !spd.HasBuff(303121, now) || !spd.HasBuff(303122, now) {
		t.Fatalf("expected passive stacks 303121/303122 after E dash hit")
	}
	if hpNow, _ := spd.HP.Float64(); hpNow <= 1000 {
		t.Fatalf("expected E dash hit to heal Spider above 1000, got %.1f", hpNow)
	}
	if spd.MP <= 15 {
		t.Fatalf("expected E dash hit to refund +25 MP (net >= 40), got %d", spd.MP)
	}
}

func TestSpiderParityRWebAquaman96pxAbsorbAndChargeShiftAll(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "spider-aqua",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1008, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSpider, _ := cat.TankStats(10000008, 5, 0)
	sAqua, _ := cat.TankStats(10000110, 5, 0)
	spd := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Spider", TankID: 10000008, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSpider, Behavior: tanks.NewBehavior(10000008, cat),
	})
	aqua := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Aquaman", TankID: 10000110, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 552},
		Stats: sAqua, Behavior: tanks.NewBehavior(10000110, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(spd, now)
	ar.AddActor(aqua, now)

	// Spider casts R along y=612.
	ar.HandleInput(spd.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 800, DY: 612,
	}), now)

	// Advance 200ms (100ms windup + 100ms flight -> R at x~492), then Aquaman dashes horizontally at y=552 (60px away: outside 36px body, inside 96px absorb).
	for i := 0; i < 10; i++ {
		fc.Advance(20 * time.Millisecond)
		now = fc.Now().UnixMilli()
		ar.Step(now)
	}
	aqua.Position = geometry.IntPoint{X: 520, Y: 552}
	ar.HandleInput(aqua.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 552,
	}), now)

	aquaHPBefore, _ := aqua.HP.Float64()
	var expiredBullet, blownBullet, webSpawned bool
	for i := 0; i < 60; i++ {
		fc.Advance(20 * time.Millisecond)
		now = fc.Now().UnixMilli()
		pkts := ar.Step(now)
		for _, p := range pkts {
			if p.MsgID == protocol.MsgSBattleSpawnObj {
				ev, err := arena.DecodeSpawnObject(p.Payload)
				if err == nil && ev.TemplateID == 303402 {
					webSpawned = true
				}
			}
		}
		for _, sc := range collectSpiderSceneUpdates(t, pkts) {
			if len(sc.ExpiredBullets) > 0 {
				expiredBullet = true
			}
			if len(sc.BlownBullets) > 0 {
				blownBullet = true
			}
		}
	}
	if !expiredBullet || blownBullet || webSpawned {
		t.Fatalf("expected 303401 to be absorbed at 96px (expired=%v blown=%v web=%v)", expiredBullet, blownBullet, webSpawned)
	}
	if hpAfter, _ := aqua.HP.Float64(); hpAfter != aquaHPBefore {
		t.Fatalf("expected Aquaman to take 0 damage when absorbing, before=%.1f after=%.1f", aquaHPBefore, hpAfter)
	}

	// Verify R charge refill respects ShiftAll pause/resume.
	cs10, _ := spd.Cooldowns.Get(10)
	if cs10.Charges.Available != 2 {
		t.Fatalf("expected 2 charges remaining, got %d", cs10.Charges.Available)
	}
	ar.ShiftAll(10_000)
	fc.Advance(10 * time.Second)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	if cs10.Charges.Available != 2 {
		t.Fatalf("expected ShiftAll pause to preserve remaining refill time, got charges=%d", cs10.Charges.Available)
	}
	// Advance past 6000ms total refill from R cast (~800ms already elapsed -> 5200ms more).
	fc.Advance(5500 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	if cs10.Charges.Available != 3 || cs10.NextCharge.Active {
		t.Fatalf("expected R charge to refill to 3 after shifted deadline, got avail=%d next=%+v", cs10.Charges.Available, cs10.NextCharge)
	}
}

func TestSpiderParityEmpoweredBasicPullAndWebRoot(t *testing.T) {
	ar, fc, spd, enemy := setupSpiderArena(t, nil)
	now := fc.Now().UnixMilli()

	// Place enemy at (744, 612) so R web (100ms windup + 625ms travel) hits and spawns web 303402 at (744, 612) within 800ms.
	enemy.Position = geometry.IntPoint{X: 744, Y: 612}
	ar.HandleInput(spd.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 744, DY: 612,
	}), now)
	for i := 0; i < 40; i++ {
		fc.Advance(20 * time.Millisecond)
		now = fc.Now().UnixMilli()
		ar.Step(now)
	}
	// Move enemy beyond the web to (940, 612) so pull brings enemy through web at ~744, 612.
	enemy.Position = geometry.IntPoint{X: 940, Y: 612}
	enemy.Motion = nil

	pktsBasic := ar.HandleInput(spd.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(spd.Position.X),
		SY:      int16(spd.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), now)
	if len(pktsBasic) == 0 {
		t.Fatalf("expected empowered basic cast packets")
	}

	var spiderPullMoves, enemyPullMoves int
	var rooted, saw303136 bool
	for i := 0; i < 60; i++ {
		fc.Advance(20 * time.Millisecond)
		now = fc.Now().UnixMilli()
		pkts := ar.Step(now)
		for _, sc := range collectSpiderSceneUpdates(t, pkts) {
			for _, mv := range sc.Moves {
				if mv.Kind == 3 && mv.Speed == 720 {
					if mv.Owner == uint32(spd.ID) {
						spiderPullMoves++
					} else if mv.Owner == uint32(enemy.ID) {
						enemyPullMoves++
					}
				}
			}
		}
		if spd.HasBuff(303136, now) {
			saw303136 = true
		}
		if enemy.HasBuff(303141, now) {
			rooted = true
		}
	}
	if spiderPullMoves != 1 || enemyPullMoves != 1 {
		t.Fatalf("expected exactly 1 pull MoveEvent for spider and 1 for enemy, got spider=%d enemy=%d", spiderPullMoves, enemyPullMoves)
	}
	if !saw303136 {
		t.Fatalf("expected Spider to receive all-damage immunity buff 303136 on empowered basic hit")
	}
	if !rooted {
		t.Fatalf("expected enemy pulled across web to receive root buff 303141")
	}
	dist := geometry.Dist(spd.PositionAt(now), enemy.PositionAt(now))
	if dist > 150.0 || dist < 60.0 {
		t.Fatalf("expected Spider and enemy pulled toward each other and enemy stopped by web root, got dist=%.2f (spd=%+v enemy=%+v)", dist, spd.PositionAt(now), enemy.PositionAt(now))
	}
	if spd.Position.X >= enemy.Position.X {
		t.Fatalf("expected Spider and enemy not to swap positions, spd.X=%d enemy.X=%d", spd.Position.X, enemy.Position.X)
	}
}

func TestSpiderParitySpaceFieldAmpAccelDeathCleanupAndShiftAll(t *testing.T) {
	ar, fc, spd, enemy := setupSpiderArena(t, nil)
	now := fc.Now().UnixMilli()

	// Put E (slot 1) and R (slot 10) on cooldown/recharge so Space 3x (+200%) acceleration is measurable.
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	ar.HandleInput(spd.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 800, DY: 612,
	}), now)
	ar.HandleInput(spd.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 700,
	}), now)

	// Wait 520ms for E dash to finish, then cast Space (slot 2).
	for i := 0; i < 26; i++ {
		fc.Advance(20 * time.Millisecond)
		now = fc.Now().UnixMilli()
		ar.Step(now)
	}
	spd.MP = 20
	eEndBefore := spd.CooldownEnd(1)
	ar.HandleInput(spd.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(spd.Position.X), DY: int16(spd.Position.Y),
	}), now)

	// Advance 500ms windup -> 303301 opens, enemy within 300px receives 303303 & 303305 (+30% damage amp).
	for i := 0; i < 25; i++ {
		fc.Advance(20 * time.Millisecond)
		now = fc.Now().UnixMilli()
		ar.Step(now)
	}
	if !enemy.HasBuff(303303, now) || !enemy.HasBuff(303305, now) {
		t.Fatalf("expected enemy in 300px Space field to have 303303 and 303305")
	}

	// Verify 303305 amplifies incoming non-true damage by +30% and external non-basic damage grants 303121/303122 via OnDamageDealt.
	enemy.HP = pycompat.MustDecimal("5000")
	outAmp, err := spd.Damage(ar, enemy, pycompat.DecimalFromInt(100), arena.DamageOptions{School: combatmath.SchoolEnergy, IgnoreArmor: true}, now)
	if err != nil || !outAmp.Applied {
		t.Fatalf("Damage err=%v", err)
	}
	if outAmp.Result.HPLoss.Cmp(pycompat.DecimalFromInt(130)) != 0 {
		t.Fatalf("expected +30%% amplified damage = 130, got %s", outAmp.Result.HPLoss.String())
	}
	if !spd.HasBuff(303121, now) || !spd.HasBuff(303122, now) {
		t.Fatalf("expected non-basic damage via OnDamageDealt to grant 303121/303122")
	}

	// Pause/ShiftAll by 20s mid-field and verify field continues accurately for remaining ticks + 3x CDR.
	ar.ShiftAll(20_000)
	fc.Advance(20 * time.Second)
	now = fc.Now().UnixMilli()
	ar.Step(now)

	// Advance 2500ms inside field -> 2s damage ticks + 2*20 MP regen + 3x cooldown acceleration (2500ms real -> 7500ms CD elapsed!).
	mpBefore := spd.MP
	hpBefore, _ := enemy.HP.Float64()
	for i := 0; i < 125; i++ {
		fc.Advance(20 * time.Millisecond)
		now = fc.Now().UnixMilli()
		ar.Step(now)
	}
	hpAfter, _ := enemy.HP.Float64()
	if hpAfter >= hpBefore {
		t.Fatalf("expected Space field periodic damage after ShiftAll, before=%.1f after=%.1f", hpBefore, hpAfter)
	}
	if spd.MP <= mpBefore {
		t.Fatalf("expected Space field MP regen inside 300px, before=%d after=%d", mpBefore, spd.MP)
	}
	if spd.CooldownEnd(1) > now && spd.CooldownEnd(1) == eEndBefore+20_000 {
		t.Fatalf("expected E cooldown accelerated inside Space field")
	}
	cs10, _ := spd.Cooldowns.Get(10)
	if cs10.Charges.Available != 3 {
		t.Fatalf("expected R charge accelerated to full 3 charges inside Space field, got %d", cs10.Charges.Available)
	}

	// Kill Spider while field is active -> Interrupt must remove field object and prevent further ticks.
	_, _ = enemy.Damage(ar, spd, pycompat.DecimalFromInt(999999), arena.DamageOptions{School: combatmath.SchoolTrue}, now)
	if spd.Alive {
		t.Fatalf("expected Spider dead")
	}
	hpDeadCheck, _ := enemy.HP.Float64()
	fc.Advance(2000 * time.Millisecond)
	now = fc.Now().UnixMilli()
	ar.Step(now)
	if hpLater, _ := enemy.HP.Float64(); hpLater != hpDeadCheck {
		t.Fatalf("expected dead Spider's Space field cleaned up, hp changed %.1f -> %.1f", hpDeadCheck, hpLater)
	}

	// Respawn Spider -> MP restored and passive buffs 303101/303102 re-applied.
	spd.Respawn(ar, now)
	if !spd.Alive || spd.MP != 100 || !spd.HasBuff(303101, now) || !spd.HasBuff(303102, now) {
		t.Fatalf("expected Spider respawn to restore MP=100 and passives 303101/303102, alive=%v mp=%d", spd.Alive, spd.MP)
	}
}
