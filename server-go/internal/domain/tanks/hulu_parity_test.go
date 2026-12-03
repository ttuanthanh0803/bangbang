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
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func huluAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupHuluArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "hulu-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1037, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sHulu, err := cat.TankStats(10000037, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000037): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Hulu", TankID: 10000037, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sHulu, Loadout: loadout, Behavior: tanks.NewBehavior(10000037, cat),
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

func TestHuluBehaviorCapabilitiesAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupHuluArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("HuluBehavior must implement HandlesSlot0Cast() == true")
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
		t.Fatalf("HuluBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 0 (basic energy shot 311100) hits enemy.
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(p1.Position.X),
		SY:      int16(p1.Position.Y),
		DX:      int16(p2.Position.X),
		DY:      int16(p2.Position.Y),
	}), now)
	_ = huluAdvanceTo(ar, fc, now+300)
	if p2.HP.Cmp(p2.MaxHP) >= 0 {
		t.Fatalf("expected Hulu basic energy attack 311100 to damage p2")
	}

	// Slot 1 (E) shield on self with 20% crystal CDR (6000ms -> 4800ms).
	t1 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p1.ID), DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), t1)
	if cdEnd := p1.CooldownEnd(1); cdEnd != t1+4800 {
		t.Fatalf("expected 20%% crystal CDR on slot 1 (%d), got %d", t1+4800, cdEnd)
	}
	if !p1.HasBuff(311201, t1) {
		t.Fatalf("expected Hulu E shield buff 311201")
	}

	// Slot 10 (R) spawns turret 20017 with 20% crystal CDR (8000ms -> 6400ms).
	t2 := t1 + 100
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p1.Position.X + 80), DY: int16(p1.Position.Y),
	}), t2)
	if cdEnd := p1.CooldownEnd(10); cdEnd != t2+6400 {
		t.Fatalf("expected 20%% crystal CDR on slot 10 (%d), got %d", t2+6400, cdEnd)
	}
	_ = huluAdvanceTo(ar, fc, t2+1500)
}

func TestHuluPassiveHealAndEShieldConversionAndBreak(t *testing.T) {
	ar, fc, p1, p2 := setupHuluArena(t, nil)
	cat := loadCatalogForTanks(t)
	sAlly, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats ally: %v", err)
	}
	allyNear := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "AllyNear", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 744, Y: 612}, // 300px <= 360px
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	allyFar := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "AllyFar", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 900, Y: 612}, // 456px > 360px
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(allyNear, now)
	ar.AddActor(allyFar, now)

	// Reduce HP so passive heal (145.500 = 0.5 * 291) is observable.
	p1.HP = pycompat.MustDecimal("2000")
	allyNear.HP = pycompat.MustDecimal("1000")
	allyFar.HP = pycompat.MustDecimal("1000")

	if !p1.HasBuff(311101, now) {
		t.Fatalf("expected passive buff 311101 on spawn")
	}

	pkts := huluAdvanceTo(ar, fc, now+3000)
	if p1.HP.String() != "2145.500" {
		t.Fatalf("expected p1 HP 2145.500 after passive tick, got %s", p1.HP.String())
	}
	if allyNear.HP.String() != "1145.500" {
		t.Fatalf("expected allyNear HP 1145.500 after passive tick, got %s", allyNear.HP.String())
	}
	if allyFar.HP.String() != "1000" {
		t.Fatalf("expected allyFar HP unchanged (1000), got %s", allyFar.HP.String())
	}

	var allyHealCredit uint32
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleCombatText {
			ev, err := arena.DecodeCombatText(pkt.Payload)
			if err == nil && ev.TargetID == uint32(allyNear.ID) && ev.DeltaHP > 0 {
				allyHealCredit = ev.CreditID
			}
		}
	}
	if allyHealCredit != uint32(allyNear.ID) {
		t.Fatalf("expected S1605 heal CreditID == allyNear.ID (%d), got %d", allyNear.ID, allyHealCredit)
	}

	// Reject E on enemy and out-of-range (>480) ally.
	tCast := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(p2.ID), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tCast)
	if p1.CooldownEnd(1) > tCast {
		t.Fatalf("expected E cast on enemy to be rejected")
	}
	allyFar.Position = geometry.IntPoint{X: 960, Y: 612} // 516px > 480px
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(allyFar.ID), DX: int16(allyFar.Position.X), DY: int16(allyFar.Position.Y),
	}), tCast)
	if p1.CooldownEnd(1) > tCast {
		t.Fatalf("expected E cast on >480px ally to be rejected")
	}

	// Cast E on allyNear (300px <= 480px): grants 654.75 shield + 311202/311203/311204 (+10% atk/egAtk).
	baseAtk := allyNear.CombatStat(ar, "iAttack", tCast)
	baseEgAtk := allyNear.CombatStat(ar, "iEgAtk", tCast)
	allyNear.HP = pycompat.MustDecimal("1000")
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(allyNear.ID), DX: int16(allyNear.Position.X), DY: int16(allyNear.Position.Y),
	}), tCast)
	for _, b := range []int{311201, 311202, 311203, 311204} {
		if !allyNear.HasBuff(b, tCast) {
			t.Fatalf("expected buff %d on allyNear after E", b)
		}
	}
	if got := allyNear.CombatStat(ar, "iEgAtk", tCast); got.Cmp(baseEgAtk) <= 0 {
		t.Fatalf("expected +10%% iEgAtk from 311203, base=%s got=%s", baseEgAtk, got)
	}
	if got := allyNear.CombatStat(ar, "iAttack", tCast); got.Cmp(baseAtk) <= 0 {
		t.Fatalf("expected +10%% iAttack from 311202, base=%s got=%s", baseAtk, got)
	}
	if len(allyNear.Shields) == 0 || allyNear.Shields[0].Remaining.String() != "654.750" {
		t.Fatalf("expected 654.750 shield on allyNear, got %+v", allyNear.Shields)
	}

	// Advance through all 5 conversion ticks (+6000ms); note passive also fires at t0+6000ms and t0+9000ms (2 ticks * 145.5).
	// Total healed on allyNear = 5 * 130.95 (654.75) + 2 * 145.5 (291.0) = 945.75 -> 1945.750 HP.
	// At the 5th tick (+6000ms), remaining shield hits 0 before unbuff expiry and emits exactly 1 Shields update.
	pktsConv := huluAdvanceTo(ar, fc, tCast+6000)
	if allyNear.HasBuff(311201, tCast+6000) || allyNear.HasBuff(311202, tCast+6000) || allyNear.HasBuff(311203, tCast+6000) || allyNear.HasBuff(311204, tCast+6000) {
		t.Fatalf("expected E buffs 311201..311204 removed at 5th conversion tick")
	}
	if allyNear.HP.String() != "1945.750" {
		t.Fatalf("expected allyNear HP 1945.750 after 5 conversions + 2 passives, got %s", allyNear.HP.String())
	}
	finalShieldEvents := 0
	for _, pkt := range pktsConv {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, sh := range su.Shields {
					if sh.Owner == uint32(allyNear.ID) && sh.Value == 0 {
						finalShieldEvents++
					}
				}
			}
		}
	}
	if finalShieldEvents != 1 {
		t.Fatalf("expected exactly 1 final shield=0 ValueEvent at 5th conversion, got %d", finalShieldEvents)
	}

	// Verify early shield break removes 311202..311204 and stops future conversions.
	tBreak := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, TargetID: uint32(allyNear.ID), DX: int16(allyNear.Position.X), DY: int16(allyNear.Position.Y),
	}), tBreak)
	allyNear.HP = pycompat.MustDecimal("1000")
	_, _ = p2.Damage(ar, allyNear, pycompat.MustDecimal("5000"), arena.DamageOptions{School: combatmath.SchoolTrue}, tBreak+100)
	if allyNear.HasBuff(311201, tBreak+100) || allyNear.HasBuff(311202, tBreak+100) {
		t.Fatalf("expected breaking E shield to immediately remove 311201..311204")
	}
	hpAfterBreak := allyNear.HP.String()
	_ = huluAdvanceTo(ar, fc, tBreak+1500)
	if allyNear.HP.String() != hpAfterBreak {
		t.Fatalf("expected broken E shield not to convert HP at +1200ms (was %s, now %s)", hpAfterBreak, allyNear.HP.String())
	}

	// Death stops passive; Respawn restarts it.
	p1.RespawnDelayMS = 200
	p1.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, fc.Now().UnixMilli())
	if p1.Alive {
		t.Fatalf("expected p1 dead")
	}
	_ = huluAdvanceTo(ar, fc, fc.Now().UnixMilli()+220)
	if !p1.Alive || !p1.HasBuff(311101, fc.Now().UnixMilli()) {
		t.Fatalf("expected p1 respawned with passive buff 311101")
	}
	p1.HP = pycompat.MustDecimal("2000")
	_ = huluAdvanceTo(ar, fc, fc.Now().UnixMilli()+3000)
	if p1.HP.Cmp(pycompat.MustDecimal("2145")) < 0 {
		t.Fatalf("expected passive heal to resume after respawn, HP=%s", p1.HP.String())
	}
}

func TestHuluSpaceAreaHealingBuffsAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupHuluArena(t, nil)
	now := fc.Now().UnixMilli()

	// Cast Space (slot 2) at p1's position; no instant heal, but grants 311312 (-25% dmg) & 311313 (CC immune).
	p1.HP = pycompat.MustDecimal("1000")
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now)
	if p1.HP.String() != "1000" {
		t.Fatalf("expected Space initial cast not to heal immediately, got HP=%s", p1.HP.String())
	}
	if !p1.HasBuff(311312, now) || !p1.HasBuff(311313, now) {
		t.Fatalf("expected Space buffs 311312 and 311313 on cast")
	}

	// Verify 311313 grants CC immunity (including slow and stun).
	if _, applied := p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 311412, SourceID: p2.ID}, now); applied {
		t.Fatalf("expected 311313 to grant immunity against enemy slow")
	}
	// Verify 311312 reduces incoming damage by 25%.
	hpBefore := p1.HP
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("100"), arena.DamageOptions{School: combatmath.SchoolPhysical, IgnoreArmor: true}, now+100)
	var rawDiff apd.Decimal
	_ = ar.DecCtx.Sub(&rawDiff, hpBefore, p1.HP)
	diff, _ := ar.Calc.Quantize(&rawDiff)
	if diff.String() != "75.000" {
		t.Fatalf("expected 25%% reduction from 311312 (75.000 dmg), got %s", diff.String())
	}

	// ShiftAll (+10_000ms) mid-area: area must NOT expire prematurely!
	const shiftMS = int64(10_000)
	ar.ShiftAll(shiftMS)
	fc.Advance(time.Duration(shiftMS) * time.Millisecond)

	// Advance to cast+500ms shifted (now+shiftMS+500): first healing tick fires (+145.500).
	p1.HP = pycompat.MustDecimal("1000")
	_ = huluAdvanceTo(ar, fc, now+shiftMS+500)
	if p1.HP.String() != "1145.500" {
		t.Fatalf("expected Space 500ms tick after ShiftAll to heal 145.500, got %s", p1.HP.String())
	}
	if !p1.HasBuff(311312, fc.Now().UnixMilli()) {
		t.Fatalf("expected 311312 still refreshed after ShiftAll")
	}

	// Kill Hulu mid-area; the placed Space area must continue ticking until cast+4000ms (shifted).
	p1.RespawnDelayMS = 10_000
	p1.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, fc.Now().UnixMilli())
	cat := loadCatalogForTanks(t)
	sAlly, _ := cat.TankStats(10000019, 5, 0)
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "AllyInArea", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: p1.Position,
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(ally, fc.Now().UnixMilli())
	ally.HP = pycompat.MustDecimal("500")

	pktsEnd := huluAdvanceTo(ar, fc, now+shiftMS+4000)
	// Ticks at +1000..+4000 (7 ticks of 145.5 = 1018.5) plus passive did NOT fire because p1 is dead!
	if ally.HP.String() != "1518.500" {
		t.Fatalf("expected dead Hulu's Space area to heal ally 7 ticks (1518.500), got %s", ally.HP.String())
	}
	var expiredObj bool
	for _, pkt := range pktsEnd {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil && len(su.ExpiredBullets) > 0 {
				expiredObj = true
			}
		}
	}
	if !expiredObj {
		t.Fatalf("expected Space object 311301 to expire at +4000ms after ShiftAll")
	}
}

func TestHuluTurretSpawnStatsRevealSlowTauntAttackAndExpiry(t *testing.T) {
	ar, fc, p1, p2 := setupHuluArena(t, nil)
	now := fc.Now().UnixMilli()

	// Add Wolf (10000040) on enemy camp to test TauntAttack on HuluTurret.
	cat := loadCatalogForTanks(t)
	sWolf, err := cat.TankStats(10000040, 5, 0)
	if err != nil {
		t.Fatalf("TankStats wolf: %v", err)
	}
	wolf := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, AcctID: 1005, Name: "Wolf", TankID: 10000040, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sWolf, Behavior: tanks.NewBehavior(10000040, cat),
	})
	ar.AddActor(wolf, now)

	// Give p2 stealth 358902 to verify turret_reveal (311422 within 480px).
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now)
	if !p2.IsUntargetable(ar, now) {
		t.Fatalf("expected p2 untargetable while stealthed before turret spawn")
	}

	// Reject R placement inside a wall / outside playable bounds.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 5, DY: 5,
	}), now)
	if p1.CooldownEnd(10) > now {
		t.Fatalf("expected R placement near map edge to be rejected by ClampTankPosition/WallContact")
	}

	// Cast R at (500, 612) — 56px from p1, 20px from p2, 100px from wolf.
	turretPos := geometry.IntPoint{X: 500, Y: 612}
	pktsSpawn := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(turretPos.X), DY: int16(turretPos.Y),
	}), now)

	var turret *arena.TankActor
	for _, ac := range ar.ActorsInOrder() {
		if ac.ID != p1.ID && ac.OwnerID == p1.ID {
			turret = ac
			break
		}
	}
	if turret == nil {
		t.Fatalf("expected HuluTurret spawned")
	}
	if turret.NPCTemplateID != 20017 {
		t.Fatalf("expected turret.NPCTemplateID == 20017, got %d", turret.NPCTemplateID)
	}
	if turret.MaxHP.String() != "1616.000" && turret.MaxHP.String() != "1616.0" && turret.MaxHP.String() != "1616" {
		t.Fatalf("expected turret MaxHP == 0.5*3232 = 1616, got %s", turret.MaxHP.String())
	}

	// Verify S1556 precedes S1558 (311421/311431) and NO spurious S1554 or S1560 is emitted.
	spawnIdx, buffIdx := -1, -1
	for i, pkt := range pktsSpawn {
		switch pkt.MsgID {
		case protocol.MsgSBattleSpawnObj:
			if ev, err := arena.DecodeSpawnObject(pkt.Payload); err == nil && ev.ObjectID == uint32(turret.ID) {
				spawnIdx = i
				if ev.TemplateID != 20017 || ev.MaxHP != 1616 || ev.HP != 1616 {
					t.Fatalf("unexpected S1556 turret payload: %+v", ev)
				}
			}
		case protocol.MsgSBattleBuffAdd:
			if ev, err := arena.DecodeBuffAdd(pkt.Payload); err == nil && ev.TargetID == uint32(turret.ID) {
				if buffIdx < 0 {
					buffIdx = i
				}
			}
		case protocol.MsgSBattleStopMove:
			if ev, err := arena.DecodeStopMove(pkt.Payload); err == nil && ev.Owner == uint32(turret.ID) {
				t.Fatalf("unexpected S1554 StopMove emitted for turret on spawn")
			}
		case protocol.MsgSBattleAttrSync:
			if ev, err := arena.DecodeAttrSync(pkt.Payload); err == nil && ev.AcctID == 0 {
				t.Fatalf("unexpected S1560 AttrSync emitted with AcctID=0: %+v", ev)
			}
		}
	}
	if spawnIdx < 0 || buffIdx < 0 || spawnIdx > buffIdx {
		t.Fatalf("expected S1556 before S1558 on turret spawn, got spawnIdx=%d buffIdx=%d", spawnIdx, buffIdx)
	}

	// Verify turret_reveal at +250ms reveals p2 (311422).
	_ = huluAdvanceTo(ar, fc, now+260)
	if !p2.HasBuff(311422, now+260) {
		t.Fatalf("expected turret_reveal to apply 311422 on stealthed enemy within 480px")
	}
	if p2.IsUntargetable(ar, now+260) {
		t.Fatalf("expected p2 to become targetable once revealed by 311422")
	}

	// Verify turret_tick at +1000ms drains 2% HP (32.32), fires 311411 laser, damages p2 & wolf, and applies slow 311412.
	p2HPBefore := p2.HP
	wolfHPBefore := wolf.HP
	pktsTick1 := huluAdvanceTo(ar, fc, now+1000)
	if turret.HP.String() != "1583.680" {
		t.Fatalf("expected turret HP 1583.680 after 2%% drain, got %s", turret.HP.String())
	}
	if p2.HP.Cmp(p2HPBefore) >= 0 || wolf.HP.Cmp(wolfHPBefore) >= 0 {
		t.Fatalf("expected turret laser to damage aligned p2 and wolf")
	}
	if !p2.HasBuff(311412, now+1000) {
		t.Fatalf("expected slow buff 311412 on enemy hit by turret laser")
	}
	var sawFire, sawRetarget, sawBlown bool
	for _, pkt := range pktsTick1 {
		if pkt.MsgID == protocol.MsgSBattleRetarget {
			sawRetarget = true
		}
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, f := range su.Fires {
					if f.Owner == uint32(turret.ID) && f.SkillTemplate == 311411 {
						sawFire = true
					}
				}
				if len(su.BlownBullets) > 0 {
					sawBlown = true
				}
			}
		}
	}
	if !sawFire || !sawRetarget || !sawBlown {
		t.Fatalf("expected turret laser Fire(311411)+Retarget+BlownBullets, got fire=%v retarget=%v blown=%v", sawFire, sawRetarget, sawBlown)
	}

	// Verify turret cannot be displaced from spawn even if Position is nudged externally.
	turret.Position = geometry.IntPoint{X: 123, Y: 456}
	if pos := turret.PositionAt(now + 1000); pos.X != float64(turretPos.X) || pos.Y != float64(turretPos.Y) {
		t.Fatalf("expected PositionOverride to pin turret to spawn %v, got %v", turretPos, pos)
	}

	// Wolf taunts turret at +1500ms; passiveReadyAt (now+2000) prevents early attack before +2000ms,
	// then at +2000ms TauntAttack fires and sets passiveReadyAt = now+3000.
	// Move p1 and p2 out of Wolf's Space radius (192px) so only the turret is taunted.
	p1.Position = geometry.IntPoint{X: 300, Y: 612}
	p2.Position = geometry.IntPoint{X: 200, Y: 200}
	_ = huluAdvanceTo(ar, fc, now+1500)
	ar.HandleInput(wolf.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(turretPos.X), DY: int16(turretPos.Y),
	}), now+1500)
	wolfAfterTauntCast := wolf.HP
	_ = huluAdvanceTo(ar, fc, now+1980)
	if wolf.HP.Cmp(wolfAfterTauntCast) != 0 {
		t.Fatalf("expected turret passiveReadyAt ICD to block taunt attack before +2000ms (was %s, got %s)", wolfAfterTauntCast.String(), wolf.HP.String())
	}
	_ = huluAdvanceTo(ar, fc, now+2000)
	if wolf.HP.Cmp(wolfAfterTauntCast) >= 0 {
		t.Fatalf("expected taunted turret to execute TauntAttack at +2000ms (was %s, got %s)", wolfAfterTauntCast.String(), wolf.HP.String())
	}

	// Verify turret expires and emits Removed at tick 10 (+10000ms).
	pktsExpire := huluAdvanceTo(ar, fc, now+10000)
	if turret.Alive {
		t.Fatalf("expected turret to die at tick 10 (+10000ms), HP=%s", turret.HP.String())
	}
	var removedTurret bool
	for _, pkt := range pktsExpire {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, id := range su.Removed {
					if id == uint32(turret.ID) {
						removedTurret = true
					}
				}
			}
		}
	}
	if !removedTurret {
		t.Fatalf("expected turret ID %d in SceneUpdate.Removed at tick 10", turret.ID)
	}
}
