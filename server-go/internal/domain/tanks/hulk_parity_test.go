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

func hulkAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupHulkArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "hulk-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1034, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sHulk, err := cat.TankStats(10000034, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000034): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Hulk", TankID: 10000034, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sHulk, Loadout: loadout, Behavior: tanks.NewBehavior(10000034, cat),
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

func TestHulkBehaviorCapabilitiesCrystalCDRAndStealthAoE(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupHulkArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("HulkBehavior must implement HandlesSlot0Cast() == true")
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
		t.Fatalf("HulkBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Stealth enemy to verify slot 10 AoE and slot 1 landing AoE hit stealthed targets.
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := p2.HP.String()

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(10); cdEnd != now+4800 {
		t.Fatalf("expected 20%% crystal CDR on slot 10 (%d), got %d", now+4800, cdEnd)
	}
	if p2.HP.String() == hpBefore {
		t.Fatalf("expected Hulk slot 10 AoE to damage stealthed enemy, HP stayed %s", hpBefore)
	}

	// Slot 1 leap -> IsReady() == true during windup/jump and lands on stealthed enemy.
	hpBeforeLeap := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Hulk IsReady() == true during leap windup")
	}
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+100+8000 {
		t.Fatalf("expected 20%% crystal CDR on slot 1 (%d), got %d", now+100+8000, cdEnd)
	}
	_ = hulkAdvanceTo(ar, fc, now+1200)
	if p2.HP.String() == hpBeforeLeap {
		t.Fatalf("expected Hulk leap landing to damage stealthed enemy, HP stayed %s", hpBeforeLeap)
	}
}

func TestHulkOracleFullLifecycleAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupHulkArena(t, nil)
	now := fc.Now().UnixMilli()

	// 1. Passive 3s regen from half HP with 308102 healing-received bonus (+25% at 50% HP).
	p1.HP = pycompat.MustDecimal("2864")
	_ = hulkAdvanceTo(ar, fc, now+3000)
	if got := p1.HP.String(); got != "3293.600" {
		t.Fatalf("after 3s passive regen from half HP: got %s, want 3293.600", got)
	}

	// 2. Slot 10 (308401) exact damage and attack/speed debuffs (308402, 308403).
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	t0 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), t0)
	if got := p2.HP.String(); got != "2490.000" {
		t.Fatalf("after slot 10: p2 HP = %s, want 2490.000", got)
	}
	if cd10 := p1.CooldownEnd(10) - t0; cd10 != 6000 {
		t.Fatalf("slot 10 CD = %d, want 6000", cd10)
	}
	if atk := p2.CombatStat(ar, "iAttack", t0).String(); atk != "102.75" {
		t.Fatalf("p2 debuffed iAttack = %s, want 102.75", atk)
	}
	if spd := p2.Speed(ar, t0); spd != 128 {
		t.Fatalf("p2 debuffed speed = %v, want 128", spd)
	}

	// 3. Slot 1 (308501) leap: windup -> single MoveEvent(dir=8, kind=4) -> landing -> 308502 removed on land.
	fc.Advance(100 * time.Millisecond)
	t1 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), t1)
	if p1.Speed(ar, t1) != 0 {
		t.Fatalf("expected speed 0 during ready, got %v", p1.Speed(ar, t1))
	}
	if p1.CooldownEnd(1)-t1 != 10000 {
		t.Fatalf("slot 1 CD = %d, want 10000", p1.CooldownEnd(1)-t1)
	}
	// Advance +100ms to hulk_jump and inspect SceneUpdate moves.
	fc.Advance(100 * time.Millisecond)
	jumpPkts := ar.Step(fc.Now().UnixMilli())
	var moveEvents []arena.MoveEvent
	for _, pkt := range jumpPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate: %v", err)
			}
			moveEvents = append(moveEvents, su.Moves...)
		}
	}
	if len(moveEvents) != 1 {
		t.Fatalf("expected exactly 1 MoveEvent on hulk_jump, got %d: %+v", len(moveEvents), moveEvents)
	}
	mv := moveEvents[0]
	if mv.Owner != uint32(p1.ID) || mv.X != 600 || mv.Y != 612 || mv.Speed != 312 || mv.Direction != 8 || mv.Kind != 4 {
		t.Fatalf("unexpected jump MoveEvent: %+v", mv)
	}
	if !p1.HasBuff(308502, fc.Now().UnixMilli()) {
		t.Fatalf("expected buff 308502 active during jump")
	}
	// Advance to landing (+600ms from t1): 308502 must be removed AFTER landing AoE.
	landMS := t1 + 600
	landPkts := hulkAdvanceTo(ar, fc, landMS)
	if got := p2.HP.String(); got != "2180.000" {
		t.Fatalf("after slot 1 landing: p2 HP = %s, want 2180.000", got)
	}
	if p1.HasBuff(308502, landMS) {
		t.Fatalf("expected buff 308502 removed at landing")
	}
	if !p2.HasBuff(308512, landMS) {
		t.Fatalf("expected enemy stunned with 308512 at landing")
	}
	// Verify S1559 (buff remove 308502) came AFTER combat text S1605 in the landing tick.
	combatIdx, buffRemoveIdx := -1, -1
	for i, pkt := range landPkts {
		if pkt.MsgID == protocol.MsgSBattleCombatText {
			combatIdx = i
		}
		if pkt.MsgID == protocol.MsgSBattleBuffRemove {
			buffRemoveIdx = i
		}
	}
	if combatIdx < 0 || buffRemoveIdx < 0 || buffRemoveIdx < combatIdx {
		t.Fatalf("expected buff remove (idx %d) after landing damage combat text (idx %d)", buffRemoveIdx, combatIdx)
	}

	// 4. Slot 2 (308601) rage: speed 188, OnBasicDamage heal + CD reduction + stack cap, 8th heal tick at +8000ms.
	p1.HP = pycompat.MustDecimal("2864")
	t2 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), t2)
	if spd := p1.Speed(ar, t2); spd != 188 {
		t.Fatalf("rage speed = %v, want 188", spd)
	}
	for _, b := range []int{308601, 308602, 308603, 308604} {
		if !p1.HasBuff(b, t2) {
			t.Fatalf("expected rage buff %d active", b)
		}
	}
	// CC reduction (-50%) via 308603: 1000ms stun becomes 500ms.
	stInst, ok := p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 308321, SourceID: p2.ID}, t2)
	if !ok || stInst == nil || stInst.End.AtMS-t2 != 500 {
		t.Fatalf("expected 308603 to halve 1000ms stun to 500ms, got %+v", stInst)
	}
	p1.RemoveBuff(ar, stInst.InstID, t2)

	// OnBasicDamage during rage.
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("100"), arena.DamageOptions{School: combatmath.SchoolPhysical, Basic: true}, t2)
	if got := p1.HP.String(); got != "2924.821" {
		t.Fatalf("after basic hit in rage: p1 HP = %s, want 2924.821", got)
	}
	if rem1 := p1.CooldownEnd(1) - t2; rem1 != 8460 {
		t.Fatalf("cd1_rem after basic hit = %d, want 8460", rem1)
	}
	if rem10 := p1.CooldownEnd(10) - t2; rem10 != 4770 {
		t.Fatalf("cd10_rem after basic hit = %d, want 4770", rem10)
	}
	if atk := p1.CombatStat(ar, "iAttack", t2).String(); atk != "281.40" {
		t.Fatalf("p1 1-stack rage iAttack = %s, want 281.40", atk)
	}
	if fi := p1.FireIntervalMS(ar, t2); fi != 905 {
		t.Fatalf("p1 1-stack rage FireIntervalMS = %d, want 905", fi)
	}

	// Verify 8th rage heal at +8000ms (with ShiftAll pause/resume in the middle).
	p1.HP = pycompat.MustDecimal("1000")
	_ = hulkAdvanceTo(ar, fc, t2+4000)
	// Pause for 5000ms via ShiftAll.
	const shiftMS = int64(5000)
	fc.Advance(time.Duration(shiftMS) * time.Millisecond)
	ar.ShiftAll(shiftMS)
	_ = hulkAdvanceTo(ar, fc, t2+shiftMS+8000)
	if got := p1.HP.String(); got != "3690.669" {
		t.Fatalf("after 8th rage tick (+8000ms + ShiftAll): p1 HP = %s, want 3690.669", got)
	}
	if p1.HasBuff(308601, fc.Now().UnixMilli()) {
		t.Fatalf("expected 308601 expired after +8000ms")
	}

	// 5. Slot 0 basic shot + stealth break + rejected start==dest preserves stealth.
	tBasic := fc.Now().UnixMilli()
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 5000, HasDuration: true}, tBasic)
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), tBasic)
	if !p1.HasBuff(358902, tBasic) {
		t.Fatalf("rejected slot 0 (start==dest) must preserve stealth")
	}
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tBasic)
	if p1.HasBuff(358902, tBasic) {
		t.Fatalf("valid slot 0 must break stealth 358902")
	}

	// 6. Interrupt during windup via silence (Update) emits S1583, MoveEvent(dir=8, kind=5), restores speed.
	_ = hulkAdvanceTo(ar, fc, tBasic+12000)
	tInt := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 400, DY: 612,
	}), tInt)
	// Silence slot 1 (buff 314303 or silence with EffectType=66) and step so Update interrupts ready.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 314303, SourceID: p2.ID, DurationMS: 1000, HasDuration: true}, tInt)
	intPkts := hulkAdvanceTo(ar, fc, tInt+20)
	gotInterrupt := false
	gotDir8Stop := false
	for _, pkt := range intPkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(pkt.Payload)
			if err == nil && ev.OwnerID == uint32(p1.ID) && ev.SkillID == 308501 {
				gotInterrupt = true
			}
		}
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, m := range su.Moves {
					if m.Owner == uint32(p1.ID) && m.Kind == 5 && m.Direction == 8 && m.Speed == 0 {
						gotDir8Stop = true
					}
				}
			}
		}
	}
	if !gotInterrupt || !gotDir8Stop {
		t.Fatalf("expected S1583 interrupt (%v) and MoveEvent kind=5 dir=8 (%v)", gotInterrupt, gotDir8Stop)
	}
	if r, _ := p1.Behavior.(interface{ IsReady() bool }); r.IsReady() {
		t.Fatalf("expected IsReady() == false after interrupt")
	}
	// Remove silence and verify speed restored.
	p1.RemoveBuffByTemplate(ar, 314303, fc.Now().UnixMilli())
	if p1.Speed(ar, fc.Now().UnixMilli()) != 150 {
		t.Fatalf("expected speed restored to 150 after interrupt, got %v", p1.Speed(ar, fc.Now().UnixMilli()))
	}

	// 7. Death mid-leap interrupts & respawn restarts passive regen with new generation.
	_ = hulkAdvanceTo(ar, fc, fc.Now().UnixMilli()+12000)
	tDie := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 400, DY: 612,
	}), tDie)
	_ = hulkAdvanceTo(ar, fc, tDie+120) // now mid-jump
	genBefore := p1.Generation
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("999999"), arena.DamageOptions{School: combatmath.SchoolTrue, IgnoreArmor: true, IgnoreReductions: true}, fc.Now().UnixMilli())
	if p1.Alive {
		t.Fatalf("expected p1 dead")
	}
	if r, _ := p1.Behavior.(interface{ IsReady() bool }); r.IsReady() {
		t.Fatalf("expected leap cleared on death")
	}
	// Advance past respawn (2000ms) and verify new generation + passive buffs + regen.
	_ = hulkAdvanceTo(ar, fc, fc.Now().UnixMilli()+2500)
	if !p1.Alive || p1.Generation != genBefore+1 {
		t.Fatalf("expected p1 respawned with generation %d, got alive=%v gen=%d", genBefore+1, p1.Alive, p1.Generation)
	}
	if !p1.HasBuff(308101, fc.Now().UnixMilli()) || !p1.HasBuff(308102, fc.Now().UnixMilli()) {
		t.Fatalf("expected passive buffs 308101/308102 reapplied on respawn")
	}
}
