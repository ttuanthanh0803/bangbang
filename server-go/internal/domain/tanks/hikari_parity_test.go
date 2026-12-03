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

func hikariAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupHikariArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "hikari-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1107, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sHikari, err := cat.TankStats(10000107, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000107): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Hikari", TankID: 10000107, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sHikari, Loadout: loadout, Behavior: tanks.NewBehavior(10000107, cat),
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

func TestHikariBehaviorCapabilitiesCrystalCDRAndSpeedOverride(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupHikariArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("HikariBehavior must implement HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := p1.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}
	if cs, ok := p1.Cooldowns.Get(1); !ok || cs.Charges == nil || cs.Charges.Available != 2 {
		t.Fatalf("expected initial E charges == 2, got %+v", cs)
	}

	// Cast slot 1 (E) -> charge skill inter-cast CD stays 3000ms, while charge regen gets 20% crystal CDR (6000ms -> 4800ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+3000 {
		t.Fatalf("expected charge-skill slot 1 inter-cast CD (%d), got %d", now+3000, cdEnd)
	}
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges == nil || cs.Charges.Available != 1 || cs.NextCharge.AtMS != now+4800 {
		t.Fatalf("expected charge 1 and NextCharge %d, got charges=%v next=%d", now+4800, cs.Charges, cs.NextCharge.AtMS)
	}

	// Cast slot 2 (Space) -> IsReady() == true and SpeedOverride returns (0, true).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now+100)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Hikari IsReady() == true during slot 2 windup")
	}
	if so, ok := p1.Behavior.(interface {
		SpeedOverride(*arena.Arena, *arena.TankActor, int64) (float64, bool)
	}); !ok {
		t.Fatalf("expected HikariBehavior to implement SpeedOverride")
	} else if spd, ov := so.SpeedOverride(ar, p1, now+100); !ov || spd != 0 {
		t.Fatalf("expected SpeedOverride (0, true) during windup, got (%v, %v)", spd, ov)
	}

	p1.Behavior.Interrupt(ar, p1, "stun", now+200)
	if got := p1.CooldownEnd(2); got != now+200+6400 {
		t.Fatalf("expected 20%% crystal CDR on interrupted slot 2 (%d), got %d", now+200+6400, got)
	}
	_ = hikariAdvanceTo(ar, fc, now+600)
}

func TestHikariBasicEInspireMarkWoundAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupHikariArena(t, nil)
	cat := loadCatalogForTanks(t)
	sAlly, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats ally: %v", err)
	}
	allyNear := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "AllyNear", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 300, Y: 612},
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	allyFar := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "AllyFar", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 1100},
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(allyNear, now)
	ar.AddActor(allyFar, now)

	// Rejected slot 0 (start == dest) must not fall back to default physical shot.
	ar.FlushPackets()
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now+10)
	if p1.CooldownEnd(0) > 0 {
		t.Fatalf("expected rejected slot 0 cast not to set cooldown")
	}

	// Valid slot 0 basic attack -> energy damage, no _inspire, no _mark.
	p2StartHP := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+20)
	hikariAdvanceTo(ar, fc, now+240)
	if p2.HP.String() == p2StartHP {
		t.Fatalf("expected basic energy attack to damage p2")
	}
	if p1.HasBuff(382122, now+240) || p1.HasBuff(382121, now+240) || p2.HasBuff(382111, now+240) {
		t.Fatalf("basic attack must not trigger _inspire or _mark")
	}

	// Cast slot 1 (E) -> _inspire grants 382122/382123 to self and 382121 to self & allyNear (within 432px), not allyFar.
	tE := now + 300
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tE)
	if !p1.HasBuff(382122, tE) || !p1.HasBuff(382123, tE) || !p1.HasBuff(382121, tE) {
		t.Fatalf("expected _inspire buffs 382121/382122/382123 on Hikari")
	}
	if !allyNear.HasBuff(382121, tE) || allyFar.HasBuff(382121, tE) {
		t.Fatalf("expected 382121 on allyNear (%v) and not allyFar (%v)", allyNear.HasBuff(382121, tE), allyFar.HasBuff(382121, tE))
	}

	// Enemy basic shot against allyNear while 382121 active should be blocked.
	allyNearBefore := allyNear.HP.String()
	ar.HandleInput(p2.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p2.Position.X), SY: int16(p2.Position.Y),
		DX: int16(allyNear.Position.X), DY: int16(allyNear.Position.Y),
	}), tE+20)

	// Advance so E hits p2 (~76px at 800px/s -> ~100ms).
	hikariAdvanceTo(ar, fc, tE+240)
	if !p2.HasBuff(382213, tE+240) || !p2.HasBuff(382214, tE+240) || !p2.HasBuff(382111, tE+240) {
		t.Fatalf("expected E hit to apply 382213, 382214, and _mark 382111 on p2")
	}
	if allyNear.HP.String() != allyNearBefore {
		t.Fatalf("expected 382121 ward on allyNear to block enemy projectile")
	}

	// Buff 382213 blocks both RestoreHP and AddBuffShield.
	hpBeforeHeal := p2.HP.String()
	_, _ = p2.RestoreHP(ar, pycompat.MustDecimal("500"), p2, tE+240)
	if p2.HP.String() != hpBeforeHeal {
		t.Fatalf("expected 382213 to block healing: before=%s after=%s", hpBeforeHeal, p2.HP.String())
	}
	if p2.AddBuffShield(ar, 323121, pycompat.MustDecimal("300"), p2, 1000, true, tE+240) {
		t.Fatalf("expected 382213 to block AddBuffShield")
	}

	// ShiftAll pause/resume shifts eNextCharge accurately (tE+6000 + 2500 shift = tE+8500).
	ar.ShiftAll(2500)
	fc.Advance(2500 * time.Millisecond)
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges.Available != 1 || cs.NextCharge.AtMS != tE+8500 {
		t.Fatalf("expected shifted NextCharge at %d, got %d", tE+8500, cs.NextCharge.AtMS)
	}
	hikariAdvanceTo(ar, fc, tE+8480)
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges.Available != 1 {
		t.Fatalf("expected 1 charge before shifted recharge deadline, got %d", cs.Charges.Available)
	}
	hikariAdvanceTo(ar, fc, tE+8500)
	if cs, _ := p1.Cooldowns.Get(1); cs.Charges.Available != 2 || cs.NextCharge.Active {
		t.Fatalf("expected 2 charges after shifted recharge deadline, got %+v", cs)
	}
}

func TestHikariSpaceWindupSilencePulsesPullAndDeath(t *testing.T) {
	ar, fc, p1, p2 := setupHikariArena(t, nil)
	cat := loadCatalogForTanks(t)
	sAlly, _ := cat.TankStats(10000019, 5, 0)
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 400, Y: 612},
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(ally, now)

	// 1. Cast Space (slot 2) -> silences p2 (382321), applies 382322, speed=0.
	// Silence Hikari during windup -> cancels ready, sets 8000ms CD, removes 382322.
	hikariAdvanceTo(ar, fc, now+20)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now+20)
	if !p2.HasBuff(382321, now+20) || !p1.HasBuff(382322, now+20) {
		t.Fatalf("expected Space windup to silence p2 (382321) and mark self (382322)")
	}
	hikariAdvanceTo(ar, fc, now+200)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 382321, SourceID: p2.ID}, now+200)
	hikariAdvanceTo(ar, fc, now+220)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.HasBuff(382322, now+220) {
		t.Fatalf("expected silence during Space windup to interrupt ready state")
	}
	if got := p1.CooldownEnd(2); got != now+220+8000 {
		t.Fatalf("expected interrupted Space CD %d, got %d", now+220+8000, got)
	}

	// 2. Full Space lifecycle: windup (1000ms) -> 3 pulses (+0, +1500, +3000ms).
	tSpace := now + 9000
	hikariAdvanceTo(ar, fc, tSpace)
	ally.HP = pycompat.MustDecimal("1000")
	ally.ApplyBuff(ar, arena.BuffSpec{TemplateID: 382214, SourceID: p2.ID}, tSpace) // harmful debuff to cleanse
	p2.HP = pycompat.MustDecimal("1816")                                            // 1000 missing HP
	p2.Position = geometry.IntPoint{X: 700, Y: 612}
	// Give p2 an open-space motion to verify pullTarget uses PeekStopPosition (doesn't wipe Motion before Interrupt).
	p2.SetMotion(ar, geometry.Point{X: 700, Y: 612}, geometry.Point{X: 748, Y: 612}, 200, 8, 0, tSpace+980)

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), tSpace)
	// During active temple (after T+1000), CooldownPacket(2) must report end == 0.
	hikariAdvanceTo(ar, fc, tSpace+1000)
	if !p1.HasBuff(382301, tSpace+1000) || !p1.HasBuff(382303, tSpace+1000) {
		t.Fatalf("expected temple buffs 382301..382304 at pulse 1")
	}
	cdActive, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 2, tSpace+1000).Payload)
	if cdActive.EndMS != 0 {
		t.Fatalf("expected Space CooldownPacket endMS == 0 during active temple, got %d", cdActive.EndMS)
	}
	if ally.HasBuff(382214, tSpace+1000) {
		t.Fatalf("expected pulse 1 to cleanse ally harmful buff 382214")
	}
	if !ally.HasBuff(382121, tSpace+1000) || ally.HP.Cmp(pycompat.MustDecimal("1000")) <= 0 {
		t.Fatalf("expected pulse 1 to grant 382121 and heal ally, HP=%s", ally.HP.String())
	}
	// Enemy pulled toward Hikari (within 120px step), marked, and debuffed with 382605..382608.
	if !p2.HasBuff(382605, tSpace+1000) || !p2.HasBuff(382111, tSpace+1000) {
		t.Fatalf("expected pulse 1 to apply 382605 and _mark 382111 on p2")
	}
	if p2.Motion == nil || p2.Motion.Kind != 1 || p2.Position.X >= 700 {
		t.Fatalf("expected pulse 1 to pull p2 toward Hikari (Kind=1), got motion=%+v pos=%+v", p2.Motion, p2.Position)
	}

	// Pulse 2 at T+2500 stacks 382605 to 2; Pulse 3 at T+4000 stacks 382605 to 3 and ends temple with 30000ms CD + 382331.
	hikariAdvanceTo(ar, fc, tSpace+2500)
	if b, ok := p2.BuffByTemplate(382605, tSpace+2500); !ok || b.Stacks != 2 {
		t.Fatalf("expected 382605 at 2 stacks after pulse 2, got ok=%v b=%+v", ok, b)
	}
	hikariAdvanceTo(ar, fc, tSpace+4000)
	if b, ok := p2.BuffByTemplate(382605, tSpace+4000); !ok || b.Stacks != 3 {
		t.Fatalf("expected 382605 at 3 stacks after pulse 3, got ok=%v b=%+v", ok, b)
	}
	if !p1.HasBuff(382331, tSpace+4000) || p1.HasBuff(382302, tSpace+4000) {
		t.Fatalf("expected endTemple to remove 382302 and apply 382331")
	}
	if got := p1.CooldownEnd(2); got != tSpace+4000+30000 {
		t.Fatalf("expected endTemple CD %d, got %d", tSpace+4000+30000, got)
	}

	// 3. Death during active temple ends temple cleanly and prevents remaining pulses.
	tDeath := tSpace + 35000
	hikariAdvanceTo(ar, fc, tDeath)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), tDeath)
	hikariAdvanceTo(ar, fc, tDeath+1200)
	p2HPBefore := p2.HP.String()
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("999999"), arena.DamageOptions{School: combatmath.SchoolTrue}, tDeath+1200)
	if p1.Alive {
		t.Fatalf("expected p1 dead")
	}
	if got := p1.CooldownEnd(2); got != tDeath+1200+30000 {
		t.Fatalf("expected death during temple to set Space CD %d, got %d", tDeath+1200+30000, got)
	}
	hikariAdvanceTo(ar, fc, tDeath+4500)
	if p2.HP.String() != p2HPBefore {
		t.Fatalf("expected dead Hikari temple not to fire further pulses, p2 HP changed %s -> %s", p2HPBefore, p2.HP.String())
	}
}

func TestHikariUltEyePeriodicTicksAndCleanse(t *testing.T) {
	ar, fc, p1, p2 := setupHikariArena(t, nil)
	now := fc.Now().UnixMilli()
	// Place enemy 700px away; R clamps to 600px (X=1044), so 168px AoE still hits enemy at X=1100.
	p2.Position = geometry.IntPoint{X: 1100, Y: 612}
	p2.HP = pycompat.MustDecimal("2000")

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 1200, DY: 612,
	}), now+20)
	if p2.HasBuff(382412, now+740) {
		t.Fatalf("expected R eye not to detonate before 750ms")
	}

	// Detonation at T+770 -> energy damage + 382412.
	hikariAdvanceTo(ar, fc, now+770)
	if !p2.HasBuff(382412, now+770) || !p2.HasBuff(382111, now+770) {
		t.Fatalf("expected R detonation to apply 382412 and _mark 382111")
	}

	// Tick 1 at T+2270 -> periodic true damage + 382422 slow (250ms).
	hpBeforeTick1 := p2.HP.String()
	hikariAdvanceTo(ar, fc, now+2270)
	if p2.HP.String() == hpBeforeTick1 || !p2.HasBuff(382422, now+2270) {
		t.Fatalf("expected R tick 1 periodic damage and 382422 slow")
	}

	// Cleanse 382412 before tick 2 -> tick 2 & 3 must not deal damage or apply 382422.
	p2.Cleanse(ar, now+2600)
	hpAfterCleanse := p2.HP.String()
	hikariAdvanceTo(ar, fc, now+5500)
	if p2.HP.String() != hpAfterCleanse || p2.HasBuff(382422, now+5270) {
		t.Fatalf("expected cleansed 382412 to cancel remaining R ticks")
	}
}

func TestHikariGuild3300AndBorrowedIsolation(t *testing.T) {
	ar, fc, p1, p2 := setupHikariArena(t, nil)
	now := fc.Now().UnixMilli()

	// 1. Guild 3300 ENextChargeReducer advances Hikari eNextCharge and refills charge on Update.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+10)
	hikariAdvanceTo(ar, fc, now+200)
	red, ok := p1.Behavior.(arena.ENextChargeReducer)
	if !ok {
		t.Fatalf("expected HikariBehavior to implement arena.ENextChargeReducer")
	}
	if !red.ReduceENextCharge(ar, p1, 10_000, now+200) {
		t.Fatalf("expected ReduceENextCharge to return true")
	}
	p1.Update(ar, now+200)
	cdAfter, err := arena.DecodeCooldown(p1.CooldownPacket(ar, 1, now+200).Payload)
	if err != nil || cdAfter.Count != 2 || cdAfter.NextChargeMS != 0 {
		t.Fatalf("expected E charges refilled to 2 after Guild 3300 reduction, got %+v err=%v", cdAfter, err)
	}

	// 2. Borrowed mode (SetBorrowedMode(true)) disables _inspire, _mark, OnSpawn passives, and host slot overwrite.
	cat := loadCatalogForTanks(t)
	donor := tanks.NewBehavior(10000107, cat)
	bb, ok := donor.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("expected HikariBehavior to implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)
	host := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "KakashiHost", TankID: 10000055, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 640},
		Stats: p1.Stats, Behavior: donor,
	})
	ar.AddActor(host, now+200)
	if host.HasBuff(382101, now+200) || host.HasBuff(382102, now+200) {
		t.Fatalf("borrowed OnSpawn must not apply Hikari passives 382101/382102")
	}
	host.SetCooldown(1, 330201, now+200)
	p2.Position = geometry.IntPoint{X: 520, Y: 640}
	p2.Cleanse(ar, now+200)
	ar.FlushPackets()

	donor.Cast(ar, host, arena.CastRequest{
		Slot: 1, Start: host.Position, Dest: p2.Position,
	}, now+210)
	pkts := hikariAdvanceTo(ar, fc, now+450)
	if host.HasBuff(382121, now+450) || host.HasBuff(382122, now+450) || host.HasBuff(382123, now+450) {
		t.Fatalf("borrowed Hikari E must not trigger _inspire buffs")
	}
	if p2.HasBuff(382111, now+450) || p2.HasBuff(382112, now+450) || p2.HasBuff(382113, now+450) {
		t.Fatalf("borrowed Hikari E must not apply _mark buffs 382111..382113")
	}
	if !p2.HasBuff(382213, now+450) || !p2.HasBuff(382214, now+450) {
		t.Fatalf("borrowed Hikari E must still apply native E debuffs 382213/382214")
	}
	if cs, ok := host.Cooldowns.Get(1); ok && cs.Charges != nil {
		t.Fatalf("borrowed Hikari E must not overwrite host Cooldowns[1].Charges, got %+v", cs.Charges)
	}
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			if dc, err := arena.DecodeCooldown(pkt.Payload); err == nil && dc.OwnerID == uint32(host.ID) {
				t.Fatalf("borrowed Hikari E must not emit Hikari S1572 for host")
			}
		}
	}
}
