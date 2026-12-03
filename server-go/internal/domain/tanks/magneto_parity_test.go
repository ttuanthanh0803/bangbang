package tanks_test

import (
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func magnetoAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupMagnetoArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "magneto-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1097, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sMag, err := cat.TankStats(10000097, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000097): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Magneto", TankID: 10000097, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sMag, Loadout: loadout, Behavior: tanks.NewBehavior(10000097, cat),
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

func TestMagnetoBehaviorCapabilitiesCrystalCDRAndSpeedOverride(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupMagnetoArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("MagnetoBehavior must implement HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := p1.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}
	cp, ok := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if !ok {
		t.Fatalf("MagnetoBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 10 (R) -> IsReady() == true, SpeedOverride (0, true), and 20% crystal CDR (6000ms -> 4800ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Magneto IsReady() == true during R windup")
	}
	if so, ok := p1.Behavior.(interface {
		SpeedOverride(*arena.Arena, *arena.TankActor, int64) (float64, bool)
	}); !ok {
		t.Fatalf("expected MagnetoBehavior to implement SpeedOverride")
	} else if spd, ov := so.SpeedOverride(ar, p1, now); !ov || spd != 0 {
		t.Fatalf("expected SpeedOverride (0, true) during R windup, got (%v, %v)", spd, ov)
	}
	if cdEnd := p1.CooldownEnd(10); cdEnd != now+4800 {
		t.Fatalf("expected 20%% crystal CDR on slot 10 (%d), got %d", now+4800, cdEnd)
	}
	_ = magnetoAdvanceTo(ar, fc, now+1800)
}

func spawnTestEnemy(t *testing.T, ar *arena.Arena, cat *gamedata.Catalog, id, tankID int, pos geometry.IntPoint, now int64) *arena.TankActor {
	t.Helper()
	st, err := cat.TankStats(tankID, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(%d): %v", tankID, err)
	}
	act := arena.NewTankActor(arena.TankActorConfig{
		ID: id, AcctID: uint32(1000 + id), Name: "Enemy", TankID: tankID, TankLevel: 5,
		Camp: 2, Human: true, Position: pos, Stats: st, Behavior: tanks.NewBehavior(tankID, cat),
	})
	ar.AddActor(act, now)
	return act
}

func TestMagnetoBasicAttackAndPassiveExclusion(t *testing.T) {
	ar, fc, p1, p2 := setupMagnetoArena(t, nil)
	now := fc.Now().UnixMilli()
	_ = ar.FlushPackets()
	p2BeforeHP := p2.HP.Text('f')

	// C510 with start == dest must be rejected and not set cooldown.
	rej := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now)
	if len(rej) != 0 || p1.CooldownEnd(0) != 0 {
		t.Fatalf("expected start==dest basic attack rejection, got %d pkts, cd=%d", len(rej), p1.CooldownEnd(0))
	}

	// Valid C510 energy shot (372100).
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if len(pkts) == 0 || p1.CooldownEnd(0) != now+p1.FireIntervalMS(ar, now) {
		t.Fatalf("expected basic attack cooldown %d, got %d", now+p1.FireIntervalMS(ar, now), p1.CooldownEnd(0))
	}
	// Recast while on cooldown must be rejected without falling back to physical shot.
	rejCD := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+20)
	if len(rejCD) != 0 {
		t.Fatalf("expected basic attack on cooldown to be rejected, got %d pkts", len(rejCD))
	}

	_ = magnetoAdvanceTo(ar, fc, now+400)
	if p2.HP.Text('f') == p2BeforeHP {
		t.Fatalf("expected basic attack 372100 to damage p2")
	}
	// Basic attack must NOT trigger skill passive buffs 372102/372103.
	cur := fc.Now().UnixMilli()
	if p1.HasBuff(372102, cur) || p1.HasBuff(372103, cur) {
		t.Fatalf("basic attack must not trigger skill passive 372102/372103")
	}
}

func TestMagnetoELiftLandSplashSummonExclusionAndCCImmune(t *testing.T) {
	ar, fc, p1, p2 := setupMagnetoArena(t, nil)
	cat := loadCatalogForTanks(t)
	now := fc.Now().UnixMilli()

	// p3 stands outside initial lift radius (108px from p2, >108px from cast pos? No, cast pos = p2 (520,612)).
	// Place p3 at (640, 612) -> 120px from p2 (outside initial 108px lift), then move p3 to (600, 612) before land.
	p3 := spawnTestEnemy(t, ar, cat, 3, 10000019, geometry.IntPoint{X: 640, Y: 612}, now)
	// p4 is CC-immune inside initial lift zone (490, 612).
	p4 := spawnTestEnemy(t, ar, cat, 4, 10000019, geometry.IntPoint{X: 490, Y: 612}, now)
	p4.ApplyBuff(ar, arena.BuffSpec{TemplateID: 510711, SourceID: p4.ID}, now)

	// Enemy summon (IsSummon=true, IsNPC=false) starts outside initial 108px lift zone at (640, 630),
	// then moves into 108px splash range of p2 at (600, 630) before landing.
	summon, err := ar.SpawnSummon(p2, arena.SummonConfig{
		TankID: 10000019, Level: 5, Camp: 2, Position: geometry.IntPoint{X: 640, Y: 630},
		Behavior: tanks.NewBehavior(10000019, cat),
	}, now)
	if err != nil {
		t.Fatalf("SpawnSummon: %v", err)
	}
	summonStartHP := summon.HP.Text('f')

	// Cast E (slot 1) centered at p2 (520, 612).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if p1.CooldownEnd(1) != now+8000 {
		t.Fatalf("expected E cooldown %d, got %d", now+8000, p1.CooldownEnd(1))
	}

	// Advance past lift (+700ms): p2 lifted (372202+372204), p4 CC-immune not lifted.
	_ = magnetoAdvanceTo(ar, fc, now+720)
	if !p2.HasBuff(372202, now+720) || !p2.HasBuff(372204, now+720) {
		t.Fatalf("expected p2 lifted with 372202 & 372204 at +700ms")
	}
	if p4.HasBuff(372202, now+720) || p4.HasBuff(372204, now+720) {
		t.Fatalf("expected CC-immune p4 not lifted")
	}

	// Move p3 and summon into splash range (<108px from p2) before landing (+2200ms).
	p3.Position = geometry.IntPoint{X: 600, Y: 612}
	summon.Position = geometry.IntPoint{X: 600, Y: 630}
	p2BeforeHP := p2.HP.Text('f')
	p3BeforeHP := p3.HP.Text('f')
	p4BeforeHP := p4.HP.Text('f')

	_ = magnetoAdvanceTo(ar, fc, now+2220)
	landAt := now + 2200
	if p2.HP.Text('f') == p2BeforeHP {
		t.Fatalf("expected direct lifted p2 to take E land damage")
	}
	if p2.HasBuff(372207, landAt+1) {
		t.Fatalf("direct lifted target p2 must NOT be stunned by 372207")
	}
	if p3.HP.Text('f') == p3BeforeHP {
		t.Fatalf("expected splash target p3 to take E land damage")
	}
	if !p3.HasBuff(372207, landAt+1) {
		t.Fatalf("expected splash target p3 to receive 372207 1s stun")
	}
	if p4.HP.Text('f') == p4BeforeHP {
		t.Fatalf("expected CC-immune target p4 in cast.targets to still take E land damage (Python parity)")
	}
	if p4.HasBuff(372207, landAt+1) {
		t.Fatalf("target p4 in direct set must NOT receive 372207 stun")
	}
	if summon.HP.Text('f') != summonStartHP {
		t.Fatalf("enemy summon must NOT be hit by E splash; HP went %s -> %s", summonStartHP, summon.HP.Text('f'))
	}
	if !p1.HasBuff(372102, landAt+1) || !p1.HasBuff(372103, landAt+1) {
		t.Fatalf("expected passive 372102 & 372103 on Magneto after E skill damage")
	}
}

func TestMagnetoRWindupInterruptPairedTrueDamageAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupMagnetoArena(t, nil)
	now := fc.Now().UnixMilli()

	// 1. Cast R (slot 10), then interrupt with stun during 300ms windup -> emits S1583, clears ready, restores speed.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected R windup ready=true")
	}
	if !p1.Blocked(ar, "move", now) || !p1.Blocked(ar, "attack", now) {
		t.Fatalf("expected Magneto blocked during R windup")
	}

	// Stun Magneto at now+100ms -> triggers Interrupt.
	fc.Advance(100 * time.Millisecond)
	t100 := fc.Now().UnixMilli()
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 372207, SourceID: p2.ID}, t100)
	pkts := ar.Step(t100)
	if r := p1.Behavior.(interface{ IsReady() bool }); r.IsReady() {
		t.Fatalf("expected ready cleared after stun interrupt")
	}
	foundInterrupt := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(p.Payload)
			if err == nil && int(ev.OwnerID) == p1.ID && ev.SkillID == 372401 {
				foundInterrupt = true
			}
		}
	}
	if !foundInterrupt {
		t.Fatalf("expected MsgSBattleInterrupt(1583) for 372401 on stun during windup")
	}

	// Advance past stun + R cooldown (6000ms), then test ShiftAll + paired hit true damage.
	_ = magnetoAdvanceTo(ar, fc, now+6100)
	tCast := fc.Now().UnixMilli()
	p2.HP = pycompat.DecimalFromInt(2000)
	p2.MaxHP = pycompat.DecimalFromInt(2000)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tCast)

	// Pause for 500ms at tCast+100ms -> ShiftAll(500).
	_ = magnetoAdvanceTo(ar, fc, tCast+100)
	ar.ShiftAll(500)
	fc.Advance(500 * time.Millisecond)
	tPausedResume := fc.Now().UnixMilli() // tCast + 600, shifted ready is at tCast + 800
	pktsEarly := ar.Step(tPausedResume)
	for _, p := range pktsEarly {
		if p.MsgID == protocol.MsgSBattleScene {
			sc, _ := arena.DecodeSceneUpdate(p.Payload)
			if len(sc.Skills) > 0 {
				t.Fatalf("R must not fire before ShiftAll-adjusted deadline")
			}
		}
	}

	// Advance to shifted ready+100ms (tCast + 900ms): visual 372403 should expire into Removed vector.
	pktsReady := magnetoAdvanceTo(ar, fc, tCast+920)
	removedCount := 0
	for _, p := range pktsReady {
		if p.MsgID == protocol.MsgSBattleScene {
			sc, err := arena.DecodeSceneUpdate(p.Payload)
			if err == nil {
				removedCount += len(sc.Removed)
			}
		}
	}
	if removedCount == 0 {
		t.Fatalf("expected 372403 visual prop removed via Removed scene vector")
	}

	// Advance through both rebar hits (+700ms and +1300ms after shifted ready at tCast+800 -> tCast+1500 and tCast+2100).
	_ = magnetoAdvanceTo(ar, fc, tCast+1520)
	hpAfterFirst := p2.HP
	// Expected first hit: energy 1.24 * iEgAtk.
	power := p1.CombatStat(ar, "iEgAtk", tCast)
	var raw1, raw2, rawTrue, sum apd.Decimal
	_ = ar.DecCtx.Mul(&raw1, power, pycompat.MustDecimal("1.24"))
	exp1, err := ar.Calc.DamageAmount(combatmath.DamageInput{
		Raw: &raw1, School: combatmath.SchoolEnergy,
		Armor: p2.CombatStat(ar, "iEgArmor", tCast+1500), ArmorConstant: pycompat.DecimalFromInt(300),
		PenetrationFlat: p1.CombatStat(ar, "iEgCtsis", tCast+1500),
	})
	if err != nil {
		t.Fatalf("DamageAmount 1: %v", err)
	}
	var wantAfter1 apd.Decimal
	_ = ar.DecCtx.Sub(&wantAfter1, pycompat.DecimalFromInt(2000), exp1)
	if hpAfterFirst.Cmp(&wantAfter1) != 0 {
		t.Fatalf("after 1st R rebar HP=%s, want %s", hpAfterFirst.Text('f'), wantAfter1.Text('f'))
	}

	_ = magnetoAdvanceTo(ar, fc, tCast+2120)
	hpAfterSecond := p2.HP
	_ = ar.DecCtx.Mul(&raw2, power, pycompat.MustDecimal("1.83"))
	exp2, err := ar.Calc.DamageAmount(combatmath.DamageInput{
		Raw: &raw2, School: combatmath.SchoolEnergy,
		Armor: p2.CombatStat(ar, "iEgArmor", tCast+2100), ArmorConstant: pycompat.DecimalFromInt(300),
		PenetrationFlat: p1.CombatStat(ar, "iEgCtsis", tCast+2100),
	})
	if err != nil {
		t.Fatalf("DamageAmount 2: %v", err)
	}
	_ = ar.DecCtx.Mul(&rawTrue, p2.MaxHP, pycompat.MustDecimal("0.1"))
	expTrue, err := ar.Calc.DamageAmount(combatmath.DamageInput{
		Raw: &rawTrue, School: combatmath.SchoolTrue,
	})
	if err != nil {
		t.Fatalf("DamageAmount true: %v", err)
	}
	_ = ar.DecCtx.Add(&sum, exp2, expTrue)
	var wantAfter2 apd.Decimal
	_ = ar.DecCtx.Sub(&wantAfter2, hpAfterFirst, &sum)
	if hpAfterSecond.Cmp(&wantAfter2) != 0 {
		t.Fatalf("after 2nd R rebar + 10%% true HP=%s, want %s", hpAfterSecond.Text('f'), wantAfter2.Text('f'))
	}
}

func TestMagnetoSpaceStormGlobalInvisHitVanishAndSummonSkip(t *testing.T) {
	ar, fc, p1, p2 := setupMagnetoArena(t, nil)
	cat := loadCatalogForTanks(t)
	now := fc.Now().UnixMilli()

	// p2 is close (<=360px).
	// p3 is far (>360px) and invisible (Assassin with 322201 buff type 26 + UntargetableFlag=true): MUST BE HIT.
	p3 := spawnTestEnemy(t, ar, cat, 3, 10000048, geometry.IntPoint{X: 1100, Y: 612}, now)
	p3.ApplyBuff(ar, arena.BuffSpec{TemplateID: 322201, SourceID: p3.ID, DurationMS: 10000, HasDuration: true}, now)
	p3.UntargetableFlag = true

	// p4 is Kirito (10000096) during Space vanish (IsUntargetable=true, NO buff 26): MUST BE SKIPPED.
	p4 := spawnTestEnemy(t, ar, cat, 4, 10000096, geometry.IntPoint{X: 460, Y: 612}, now)
	ar.HandleInput(p4.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now)
	if !p4.IsUntargetable(ar, now+50) {
		t.Fatalf("expected Kirito Space vanish to make p4 IsUntargetable")
	}

	// Enemy summon (IsSummon=true, IsNPC=false) within 360px: MUST BE SKIPPED.
	summon, err := ar.SpawnSummon(p2, arena.SummonConfig{
		TankID: 10000019, Level: 5, Camp: 2, Position: geometry.IntPoint{X: 460, Y: 650},
		Behavior: tanks.NewBehavior(10000019, cat),
	}, now)
	if err != nil {
		t.Fatalf("SpawnSummon: %v", err)
	}

	p2Start := p2.HP.Text('f')
	p3Start := p3.HP.Text('f')
	p4Start := p4.HP.Text('f')
	summonStart := summon.HP.Text('f')

	// Cast Space (slot 2).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now)
	if !p1.HasBuff(372301, now) || !p1.HasBuff(372302, now) {
		t.Fatalf("expected Space buffs 372301 & 372302 on Magneto")
	}

	// Advance through tick 1 (now + 750ms).
	_ = magnetoAdvanceTo(ar, fc, now+760)
	if p2.HP.Text('f') == p2Start {
		t.Fatalf("expected close enemy p2 to take enhanced 1.5x Space tick")
	}
	if !p2.HasBuff(372316, now+760) {
		t.Fatalf("expected enhanced buff 372316 on close target p2")
	}
	if p3.HP.Text('f') == p3Start {
		t.Fatalf("expected global invisible enemy p3 (with EffectType 26) to be hit by Space")
	}
	if !p3.HasBuff(372306, now+760) {
		t.Fatalf("expected non-enhanced buff 372306 on global invisible target p3")
	}
	if p4.HP.Text('f') != p4Start || p4.HasBuff(372306, now+760) || p4.HasBuff(372316, now+760) {
		t.Fatalf("expected vanished Kirito p4 to be skipped by Space (HP %s->%s)", p4Start, p4.HP.Text('f'))
	}
	if summon.HP.Text('f') != summonStart || summon.HasBuff(372306, now+760) || summon.HasBuff(372316, now+760) {
		t.Fatalf("expected enemy summon to be skipped by Space (HP %s->%s)", summonStart, summon.HP.Text('f'))
	}

	// Kill Magneto before tick 2 (now+1500ms) -> remaining storm ticks must stop.
	p2BeforeTick2 := p2.HP.Text('f')
	p1.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, now+800)
	_ = magnetoAdvanceTo(ar, fc, now+1600)
	if p2.HP.Text('f') != p2BeforeTick2 {
		t.Fatalf("expected dead Magneto's Space storm ticks to stop")
	}
}
