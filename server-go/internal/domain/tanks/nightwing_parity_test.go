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

func nwAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupNightWingArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "nightwing-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1114, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sNW, err := cat.TankStats(10000114, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000114): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "NightWing", TankID: 10000114, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sNW, Loadout: loadout, Behavior: tanks.NewBehavior(10000114, cat),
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

func TestNightWingParityCooldownAndRCharges(t *testing.T) {
	ar, fc, nw, _ := setupNightWingArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := nw.Behavior.(*tanks.NightWingBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	pktsE := ar.HandleInput(nw.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(nw.Position.X), DY: int16(nw.Position.Y),
	}), now)
	var gotSlot0Chg390221 bool
	for _, p := range pktsE {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			pi, err := arena.DecodeCooldownChg(p.Payload)
			if err == nil && pi.Slot == 0 && pi.SkillID == 390221 {
				gotSlot0Chg390221 = true
			}
		}
	}
	if !gotSlot0Chg390221 {
		t.Fatalf("expected S1579 slot 0 swap to 390221 on E cast")
	}
	pkt0 := beh.CooldownPacket(ar, nw, 0, now)
	if pkt0 == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 0")
	}
	if nw.CooldownEnd(1)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on E cooldown (6400), got %d", nw.CooldownEnd(1)-now)
	}

	ar.HandleInput(nw.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during R windup")
	}
	cs10, ok := nw.Cooldowns.Get(10)
	if !ok || cs10.Charges == nil || cs10.Charges.Available != 1 {
		t.Fatalf("expected slot 10 Charges.Available == 1, got %+v", cs10)
	}
	if cs10.NextCharge.AtMS-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on R charge regen (6400), got %d", cs10.NextCharge.AtMS-now)
	}
}

func TestNightWingParityBasicDistanceWoundAndShiftAll(t *testing.T) {
	ar, fc, nw, enemy := setupNightWingArena(t, nil)
	now := fc.Now().UnixMilli()

	// Python oracle check: NW (444,612) -> Enemy (520,612) dist=76 => enemy HP becomes 2591.784
	ar.HandleInput(nw.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(nw.Position.X),
		SY:      int16(nw.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), now)
	nwAdvanceTo(ar, fc, now+180)
	if enemy.HP.String() != "2591.784" {
		t.Fatalf("expected enemy HP 2591.784 after 1 basic hit (matching Python oracle), got %s", enemy.HP.String())
	}
	if !enemy.HasBuff(390111, fc.Now().UnixMilli()) {
		t.Fatalf("expected 1 stack NightWing mark (390111)")
	}

	// Spend MP and verify +5 MP on hit, plus NoelBoxID vs DoraTravel stasis rules.
	nw.MP = 40
	for i := 0; i < 4; i++ {
		ts := fc.Now().UnixMilli()
		nw.SetCooldown(0, 390100, ts)
		ar.HandleInput(nw.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID,
			SX:      int16(nw.Position.X),
			SY:      int16(nw.Position.Y),
			DX:      int16(enemy.Position.X),
			DY:      int16(enemy.Position.Y),
		}), ts)
		nw.DoraTravel = 1 // Must NOT suppress _resource when projectile lands
		nwAdvanceTo(ar, fc, ts+160)
		nw.DoraTravel = 0
	}
	// 4 hits * +5 MP = +20 MP => 60
	if nw.MP != 60 {
		t.Fatalf("expected MP=60 (DoraTravel must not suppress _resource), got %d", nw.MP)
	}
	nw.DoraTravel = 0
	nw.NoelBoxID = 999
	tsBox := fc.Now().UnixMilli()
	nw.SetCooldown(0, 390100, tsBox)
	ar.HandleInput(nw.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(nw.Position.X),
		SY:      int16(nw.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), tsBox)
	nwAdvanceTo(ar, fc, tsBox+160)
	if nw.MP != 60 {
		t.Fatalf("expected NoelBoxID to suppress +5 MP gain, got %d", nw.MP)
	}
	nw.NoelBoxID = 0

	// 5th hit triggered Severe Wound (390115 + 390117). Verify movement tear (100px => true damage) + ShiftAll.
	cur := fc.Now().UnixMilli()
	if !enemy.HasBuff(390115, cur) || !enemy.HasBuff(390117, cur) {
		t.Fatalf("expected Severe Wound buffs 390115 & 390117 after 5th hit")
	}
	hpBeforeMove := enemy.HP.String()
	// Give enemy an active motion segment of 120px over 600ms (200 px/s) and pause via ShiftAll(+5000ms).
	var bDL, eDL arena.Deadline
	bDL.Set(cur)
	eDL.Set(cur + 600)
	enemy.Motion = &arena.MotionState{
		Start: geometry.Point{X: 520, Y: 612},
		Dest:  geometry.Point{X: 640, Y: 612},
		Begin: bDL,
		End:   eDL,
		Speed: 200,
		Kind:  0,
	}
	ar.ShiftAll(5000)
	fc.Set(time.UnixMilli(cur + 5000))
	nwAdvanceTo(ar, fc, cur+5000+620)
	if enemy.HP.String() == hpBeforeMove {
		t.Fatalf("expected Severe Wound movement tear damage after ShiftAll")
	}
}

func TestNightWingParityEStealthTraceSilenceAndBreak(t *testing.T) {
	ar, fc, nw, enemy := setupNightWingArena(t, nil)
	now := fc.Now().UnixMilli()

	// Cast E (slot 1): costs 15 MP -> 85 MP, gains 390201..390204, becomes untargetable.
	ar.HandleInput(nw.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(nw.Position.X), DY: int16(nw.Position.Y),
	}), now)
	if nw.MP != 85 {
		t.Fatalf("expected MP=85 after E, got %d", nw.MP)
	}
	if !nw.IsUntargetable(ar, now) {
		t.Fatalf("expected NightWing untargetable during 390201 stealth")
	}

	// Move NightWing so night_trace spawns 390211 at +500ms, swaps to 390212 at +1000ms, expires at +1750ms.
	ar.HandleInput(nw.ID, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
		SceneID: ar.SceneID, X: uint16(nw.Position.X), Y: uint16(nw.Position.Y), Direction: 3,
	}), now+20)
	pktsTraceSpawn := nwAdvanceTo(ar, fc, now+500)
	var spawned390211 bool
	for _, p := range pktsTraceSpawn {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			sp, err := arena.DecodeSpawnObject(p.Payload)
			if err == nil && sp.TemplateID == 390211 {
				spawned390211 = true
			}
		}
	}
	if !spawned390211 {
		t.Fatalf("expected trace object 390211 to spawn at +500ms when moved")
	}

	// Enhanced basic (slot 0 while 390204 active): emits S1579 reverting to 390100, breaks stealth, silences+slows enemy, restores +25 +5 MP.
	tShot := fc.Now().UnixMilli()
	pktsBasic := ar.HandleInput(nw.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(nw.Position.X), SY: int16(nw.Position.Y),
		DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), tShot)
	var revertedTo390100 bool
	for _, p := range pktsBasic {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			pi, err := arena.DecodeCooldownChg(p.Payload)
			if err == nil && pi.Slot == 0 && pi.SkillID == 390100 {
				revertedTo390100 = true
			}
		}
	}
	if !revertedTo390100 {
		t.Fatalf("expected S1579 reverting slot 0 to 390100 when 390204 consumed")
	}
	if nw.HasBuff(390201, tShot) || nw.HasBuff(390202, tShot) || nw.HasBuff(390203, tShot) {
		t.Fatalf("expected E stealth and dependent buffs 390202/390203 removed on attack")
	}
	nwAdvanceTo(ar, fc, tShot+200)
	if !enemy.HasBuff(390222, fc.Now().UnixMilli()) || !enemy.HasBuff(390223, fc.Now().UnixMilli()) {
		t.Fatalf("expected enhanced basic 390221 to apply silence (390222) and slow (390223)")
	}
	// 85 + 25 + 5 = 115 -> clamped to 100
	if nw.MP != 100 {
		t.Fatalf("expected MP clamped to 100 after +25 +5 hit, got %d", nw.MP)
	}

	// Taking damage breaks stealth (390201, 390202, 390203) while keeping 390204.
	tE2 := now + 9000
	nwAdvanceTo(ar, fc, tE2)
	ar.HandleInput(nw.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(nw.Position.X), DY: int16(nw.Position.Y),
	}), tE2)
	if !nw.HasBuff(390201, tE2) {
		t.Fatalf("expected second E stealth active")
	}
	_, _ = enemy.Damage(ar, nw, pycompat.DecimalFromInt(50), arena.DamageOptions{School: "physical", Periodic: true}, tE2+20)
	if nw.HasBuff(390201, tE2+20) || nw.HasBuff(390202, tE2+20) || nw.HasBuff(390203, tE2+20) {
		t.Fatalf("expected taking damage to break stealth 390201 and remove 390202/390203")
	}
	if !nw.HasBuff(390204, tE2+20) {
		t.Fatalf("expected 390204 enhanced basic to survive stealth break on damage")
	}
}

func TestNightWingParitySpaceChannelBlockInterruptAndRCleave(t *testing.T) {
	ar, fc, nw, enemy := setupNightWingArena(t, nil)
	cat := ar.Catalog
	sBlocker, _ := cat.TankStats(10000019, 5, 0)
	blocker := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Blocker", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: sBlocker,
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(blocker, now)
	enemy.Position = geometry.IntPoint{X: 640, Y: 612}

	// 1. Space windup interrupted by stun emits S1583 and clears IsReady().
	ar.HandleInput(nw.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(enemy.ID), DX: 640, DY: 612,
	}), now)
	beh := nw.Behavior.(*tanks.NightWingBehavior)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during 100ms Space windup")
	}
	if spd := nw.Speed(ar, now); spd != 0 {
		t.Fatalf("expected speed=0 during ready windup, got %v", spd)
	}
	// Apply stun buff (e.g., 318116 or any nEffectType=30 buff; use a standard stun template from catalog or OnControl check)
	nw.ApplyBuff(ar, arena.BuffSpec{TemplateID: 306301, EffectType: 30, SourceID: enemy.ID, DurationMS: 1000, HasDuration: true}, now+20)
	if beh.IsReady() {
		t.Fatalf("expected stun to interrupt Space windup and clear IsReady()")
	}

	// 2. Cast Space uninterrupted after CD expires; blocker intercepts ghosts for 50% damage and heals NW.
	tSpace := now + 26000
	nwAdvanceTo(ar, fc, tSpace)
	nw.HP = pycompat.MustDecimal("1000.000")
	nw.MP = 100
	ar.HandleInput(nw.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(enemy.ID), DX: 640, DY: 612,
	}), tSpace)
	nwAdvanceTo(ar, fc, tSpace+400)
	if !enemy.HasBuff(390305, tSpace+400) || !nw.HasBuff(390304, tSpace+400) {
		t.Fatalf("expected target mark 390305 and NW stealth 390304 after Space windup")
	}
	blockerHPBefore := blocker.HP.String()
	nwAdvanceTo(ar, fc, tSpace+800)
	if blocker.HP.String() == blockerHPBefore {
		t.Fatalf("expected non-marked blocker to intercept 390311 ghost")
	}
	if nw.HP.Cmp(pycompat.MustDecimal("1000.000")) <= 0 {
		t.Fatalf("expected Space ghost hit to heal NightWing, got HP=%s", nw.HP.String())
	}

	// Target cleanse stops further Space ghosts.
	tCleanse := tSpace + 820
	enemy.Cleanse(ar, tCleanse)
	blockerHPAfterCleanse := blocker.HP.String()
	nwAdvanceTo(ar, fc, tCleanse+1000)
	if blocker.HP.String() != blockerHPAfterCleanse {
		t.Fatalf("expected no more Space ghosts after target cleansed 390305")
	}

	// 3. Cast E then R: R hits reduce E cooldown by 10% per hit and regenerate 2 charges across Update.
	tR := tCleanse + 1500
	nwAdvanceTo(ar, fc, tR)
	nw.MP = 100
	ar.HandleInput(nw.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(nw.Position.X), DY: int16(nw.Position.Y),
	}), tR)
	eCDStart := nw.CooldownEnd(1)
	ar.HandleInput(nw.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 640, DY: 612,
	}), tR+20)
	nwAdvanceTo(ar, fc, tR+1100)
	if nw.CooldownEnd(1) >= eCDStart {
		t.Fatalf("expected R dart hits to reduce E cooldown from %d, got %d", eCDStart, nw.CooldownEnd(1))
	}

	// Cast 2nd R charge and verify both charges recover after 16s via Update.
	nwAdvanceTo(ar, fc, tR+4100)
	ar.HandleInput(nw.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 640, DY: 612,
	}), tR+4100)
	cs10, _ := nw.Cooldowns.Get(10)
	if cs10.Charges.Available != 0 {
		t.Fatalf("expected 0 R charges after 2 casts, got %d", cs10.Charges.Available)
	}
	nwAdvanceTo(ar, fc, tR+20000)
	cs10, _ = nw.Cooldowns.Get(10)
	if cs10.Charges.Available != 2 || cs10.NextCharge.Active {
		t.Fatalf("expected 2 R charges and cleared NextCharge after regen, got %+v", cs10)
	}
}

func TestNightWingParityDodgeContextCacheAndBorrowedMode(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	// First RNG float < 0.25 => dodge=true, second RNG float >= 0.25 => dodge=false
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "nw-dodge",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1, []float64{0.10, 0.90}),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sNW, _ := cat.TankStats(10000114, 5, 0)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	nw := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000114, TankLevel: 5, Camp: 1, Human: true,
		Position: geometry.IntPoint{X: 444, Y: 612}, Stats: sNW, Behavior: tanks.NewBehavior(10000114, cat),
	})
	enemy := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, TankID: 10000019, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 520, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(nw, now)
	ar.AddActor(enemy, now)

	// Shared DamageContextID: two hits from enemy inside same cast context both dodge using the single cached roll (without burning 0.90).
	ar.ActiveCaster = enemy
	ar.DamageContextID = 42
	hpBefore := nw.HP.String()
	_, _ = enemy.Damage(ar, nw, pycompat.DecimalFromInt(100), arena.DamageOptions{School: "physical"}, now)
	_, _ = enemy.Damage(ar, nw, pycompat.DecimalFromInt(100), arena.DamageOptions{School: "true"}, now)
	ar.ActiveCaster = nil
	ar.DamageContextID = 0
	if nw.HP.String() != hpBefore {
		t.Fatalf("expected both hits in shared DamageContextID to dodge, HP went from %s to %s", hpBefore, nw.HP.String())
	}
	if !nw.HasBuff(390131, now) {
		t.Fatalf("expected dodge buff 390131")
	}

	// Next hit after 500ms ICD with new context consumes 0.90 => does NOT dodge.
	_, _ = enemy.Damage(ar, nw, pycompat.DecimalFromInt(100), arena.DamageOptions{School: "true"}, now+600)
	if nw.HP.String() == hpBefore {
		t.Fatalf("expected hit with 0.90 roll after ICD to land")
	}

	// Borrowed mode isolation: SetBorrowedMode(true) disables distance scaling, passive marks, and +5 MP,
	// while still applying 390222/390223 and +25 MP without clamping to 100.
	donor := tanks.NewBehavior(10000114, cat)
	bb, ok := donor.(arena.BorrowableBehavior)
	if !ok {
		t.Fatalf("expected NightWingBehavior to implement arena.BorrowableBehavior")
	}
	bb.SetBorrowedMode(true)
	ar2, _ := arena.NewArena(arena.ArenaConfig{
		MatchID: "nw-borrow", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	sKK, _ := cat.TankStats(10000055, 5, 0)
	host := arena.NewTankActor(arena.TankActorConfig{
		ID: 10, TankID: 10000055, TankLevel: 5, Camp: 1, Human: true,
		Position: geometry.IntPoint{X: 444, Y: 612}, Stats: sKK, Behavior: donor,
	})
	target := arena.NewTankActor(arena.TankActorConfig{
		ID: 20, TankID: 10000019, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 520, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	tB := fc.Now().UnixMilli()
	ar2.AddActor(host, tB)
	ar2.AddActor(target, tB)
	host.MaxMP = 150
	host.MP = 130
	host.Behavior.Cast(ar2, host, arena.CastRequest{Slot: 1, Start: host.Position, Dest: host.Position}, tB)
	if host.MP != 115 {
		t.Fatalf("expected borrowed E cost -15 on host MP=130 => 115 (not clamped to 100), got %d", host.MP)
	}
	host.Behavior.Cast(ar2, host, arena.CastRequest{Slot: 0, Start: host.Position, Dest: target.Position}, tB+20)
	nwAdvanceTo(ar2, fc, tB+200)
	if host.MP != 140 {
		t.Fatalf("expected borrowed 390221 hit to add +25 MP (no +5 passive) => 140, got %d", host.MP)
	}
	if target.HasBuff(390111, fc.Now().UnixMilli()) {
		t.Fatalf("expected borrowed 390221 NOT to apply NightWing passive mark 390111")
	}
	if !target.HasBuff(390222, fc.Now().UnixMilli()) || !target.HasBuff(390223, fc.Now().UnixMilli()) {
		t.Fatalf("expected borrowed 390221 to apply 390222 and 390223")
	}
}
