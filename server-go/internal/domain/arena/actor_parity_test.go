package arena_test

import (
	"math"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func TestActorParityShieldDebuffs(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "shield-test", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats,
	})
	ar.AddActor(actor, 1000)

	// 1. Hikari E buff 382213 blocks shield completely.
	actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 382213, DurationMS: 2000, HasDuration: true}, 1000)
	ok := actor.AddBuffShield(ar, 999001, pycompat.MustDecimal("100"), actor, 2000, true, 1000)
	if ok {
		t.Fatalf("expected AddBuffShield to be blocked by buff 382213")
	}
	actor.RemoveBuffByTemplate(ar, 382213, 1000)

	// 2. Buff 321114 reduces shield by 50%.
	actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 321114, DurationMS: 2000, HasDuration: true}, 1000)
	ok = actor.AddBuffShield(ar, 999002, pycompat.MustDecimal("200"), actor, 2000, true, 1000)
	if !ok {
		t.Fatalf("expected AddBuffShield to succeed with buff 321114")
	}
	// Total shield ceil should be 100 (200 * 0.5)
	if ceil := actor.ActiveShieldCeil(1000); ceil != 100 {
		t.Fatalf("expected active shield ceil 100, got %d", ceil)
	}
	actor.RemoveBuffByTemplate(ar, 321114, 1000)
	actor.RemoveBuffByTemplate(ar, 999002, 1000)

	// 3. Buff 361112 reduces shield by 30% (retains 70%).
	actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 361112, DurationMS: 2000, HasDuration: true}, 1000)
	ok = actor.AddBuffShield(ar, 999003, pycompat.MustDecimal("100"), actor, 2000, true, 1000)
	if !ok {
		t.Fatalf("expected AddBuffShield to succeed with buff 361112")
	}
	if ceil := actor.ActiveShieldCeil(1000); ceil != 70 {
		t.Fatalf("expected active shield ceil 70, got %d", ceil)
	}
}

func TestActorParityGrootSkillDamageHeal(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "groot-test", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	a1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats,
	})
	a2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, TankID: 10000001, Camp: 2, Position: geometry.IntPoint{X: 468, Y: 612}, Stats: stats,
	})
	ar.AddActor(a1, 1000)
	ar.AddActor(a2, 1000)

	// Injure a2 first
	a2.CommitHP(ar, pycompat.MustDecimal("500"), a1, false, 1000)
	hpBefore := a2.HP.Text('f')

	// Apply Groot buff 416313 on a2
	a2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 416313, DurationMS: 3000, HasDuration: true}, 1000)

	// Non-basic damage should heal a2 instead of damaging
	_, err = a1.Damage(ar, a2, pycompat.MustDecimal("200"), arena.DamageOptions{
		School: combatmath.SchoolPhysical,
		Basic:  false,
	}, 1000)
	if err != nil {
		t.Fatalf("Damage: %v", err)
	}

	hpAfter := a2.HP.Text('f')
	if hpAfter <= hpBefore {
		t.Fatalf("expected HP to increase due to buff 416313, before=%s after=%s", hpBefore, hpAfter)
	}
}

func TestActorParityDefenseBuffAndStripDefenses(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "def-test", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats,
	})
	ar.AddActor(actor, 1000)

	if !arena.DefenseBuff(ar, 304302) {
		t.Fatalf("expected 304302 to be identified as defense buff")
	}
	if !arena.DefenseBuff(ar, 322214) {
		t.Fatalf("expected 322214 to be identified as defense buff")
	}
	if !arena.DefenseBuff(ar, 328233) {
		t.Fatalf("expected 328233 to be identified as defense buff")
	}

	actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 304302, DurationMS: 5000, HasDuration: true}, 1000)
	actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 322214, DurationMS: 5000, HasDuration: true}, 1000)
	if !actor.HasBuff(304302, 1000) || !actor.HasBuff(322214, 1000) {
		t.Fatalf("expected buffs to be active")
	}

	stripped := actor.StripDefenses(ar, 1000)
	if !stripped {
		t.Fatalf("expected StripDefenses to return true")
	}
	if actor.HasBuff(304302, 1000) || actor.HasBuff(322214, 1000) {
		t.Fatalf("expected defense buffs to be removed by StripDefenses")
	}

	// When debuff 416315 is on target, defense buff application is rejected
	actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 416315, DurationMS: 5000, HasDuration: true}, 1000)
	inst, ok := actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 304302, DurationMS: 5000, HasDuration: true}, 1000)
	if ok || inst != nil {
		t.Fatalf("expected defense buff application to be rejected when 416315 is active")
	}
}

func TestActorParityDamageImmunity(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "immune-test", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats,
	})
	ar.AddActor(actor, 1000)

	// Buff 303136 grants complete damage immunity
	actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 303136, DurationMS: 3000, HasDuration: true}, 1000)
	if !actor.DamageImmune(ar, nil, arena.DamageOptions{School: combatmath.SchoolPhysical}, 1000) {
		t.Fatalf("expected DamageImmune with buff 303136")
	}
	actor.RemoveBuffByTemplate(ar, 303136, 1000)

	// Buff 303111 grants non-periodic damage immunity
	actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 303111, DurationMS: 3000, HasDuration: true}, 1000)
	if !actor.DamageImmune(ar, nil, arena.DamageOptions{School: combatmath.SchoolPhysical, Periodic: false}, 1000) {
		t.Fatalf("expected DamageImmune with buff 303111 when not periodic")
	}
	if actor.DamageImmune(ar, nil, arena.DamageOptions{School: combatmath.SchoolPhysical, Periodic: true}, 1000) {
		t.Fatalf("expected periodic damage not to be immune with buff 303111")
	}
}

func TestActorParityEnemySelection(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "enemy-test", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	me := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 100, Y: 100}, Stats: stats,
	})
	e1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, TankID: 10000001, Camp: 2, Position: geometry.IntPoint{X: 500, Y: 100}, Stats: stats,
	})
	e2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, TankID: 10000001, Camp: 2, Position: geometry.IntPoint{X: 200, Y: 100}, Stats: stats,
	})
	ar.AddActor(me, 1000)
	ar.AddActor(e1, 1000)
	ar.AddActor(e2, 1000)

	// e2 is closer (dist 100 vs 400), both alive and targetable
	tgt := me.Enemy(ar, 1000)
	if tgt == nil || tgt.ID != 3 {
		t.Fatalf("expected closest enemy e2 (ID 3), got %+v", tgt)
	}

	// Make e2 untargetable -> should target e1
	e2.UntargetableFlag = true
	tgt = me.Enemy(ar, 1000)
	if tgt == nil || tgt.ID != 2 {
		t.Fatalf("expected targetable enemy e1 (ID 2), got %+v", tgt)
	}
}

func TestActorParityDeathPositionUpdate(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "death-pos-test", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats,
	})
	ar.AddActor(actor, 1000)

	// Start motion: 444 to 544 over 1000ms (speed 100)
	actor.SetMotion(ar, geometry.Point{X: 444, Y: 612}, geometry.Point{X: 544, Y: 612}, 100, 3, 0, 1000)

	// Kill actor halfway at 1500ms
	actor.CommitHP(ar, pycompat.DecimalFromInt(0), nil, false, 1500)

	if actor.Alive {
		t.Fatalf("expected actor to be dead")
	}
	if actor.Motion != nil {
		t.Fatalf("expected motion to be cleared")
	}
	// Position should be updated to interpolated midpoint (X=494, Y=612), not original (444, 612)
	if actor.Position.X < 490 || actor.Position.X > 500 {
		t.Fatalf("expected death position around 494, got %d", actor.Position.X)
	}
}

func TestActorParityStealthBreakOnDamageAndCast(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "stealth-test", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	a1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats,
	})
	a2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, TankID: 10000001, Camp: 2, Position: geometry.IntPoint{X: 468, Y: 612}, Stats: stats,
	})
	ar.AddActor(a1, 1000)
	ar.AddActor(a2, 1000)

	// Give a2 stealth buff 358902
	a2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, DurationMS: 5000, HasDuration: true}, 1000)
	if !a2.IsUntargetable(ar, 1000) {
		t.Fatalf("expected a2 to be untargetable while having buff 358902")
	}

	// Dealing damage to a2 preserves buff 358902 (only attacking breaks it)
	_, _ = a1.Damage(ar, a2, pycompat.MustDecimal("100"), arena.DamageOptions{School: combatmath.SchoolPhysical}, 1000)
	if !a2.HasBuff(358902, 1000) {
		t.Fatalf("expected buff 358902 to remain active upon taking damage")
	}

	// Give a1 rune stealth buff 30105
	a1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 30105, DurationMS: 5000, HasDuration: true}, 1000)
	if !a1.HasBuff(30105, 1000) {
		t.Fatalf("expected buff 30105")
	}
	// Casting basic attack preserves rune stealth buff 30105 until its countdown expires
	a1.HandleInput(ar, protocol.MsgCBattleAttack, []byte{
		0x01, 0x00, 0x00, 0x00, // sceneID: 1
		0xbc, 0x01, 0x64, 0x02, // sx: 444, sy: 612
		0xd4, 0x01, 0x64, 0x02, // dx: 468, dy: 612
	}, 1000)
	if !a1.HasBuff(30105, 1000) {
		t.Fatalf("expected buff 30105 to remain active upon attack until duration expires")
	}
}

type cancelWhileBlockedBehavior struct {
	arena.BaseBehavior
	channeling   bool
	cancelCalled bool
	rejectCast   bool
}

func (b *cancelWhileBlockedBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return b.channeling
}

func (b *cancelWhileBlockedBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	if b.rejectCast {
		// Mimics tanks that override slot 0/skills and return true on rejection to suppress fallback.
		return true
	}
	if req.Slot == 2 && b.channeling {
		b.channeling = false
		b.cancelCalled = true
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 363601))
		return true
	}
	return false
}

func TestActorParityHandleInputSkillNotBlockedAndRejectedCastPreservesStealth(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "skill-guard-test", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	beh := &cancelWhileBlockedBehavior{channeling: true}
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats, Behavior: beh,
	})
	ar.AddActor(actor, 1000)

	// 1. Even while Blocked returns true, C503 reaches Cast so cancel/recast succeeds.
	pkts := ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 0, Slot: 2, DX: 500, DY: 612,
	}), 1000)
	if !beh.cancelCalled {
		t.Fatalf("expected HandleInput(C503) to reach Cast while Blocked=true")
	}
	if len(pkts) == 0 || pkts[0].MsgID != protocol.MsgSBattleInterrupt {
		t.Fatalf("expected interrupt packet from cancel, got %+v", pkts)
	}

	// 2. Rejected Cast returning true with zero emitted packets/scene updates must NOT strip stealth 358902/30105.
	actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, DurationMS: 5000, HasDuration: true}, 1020)
	actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 30105, DurationMS: 5000, HasDuration: true}, 1020)
	beh.rejectCast = true
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: 1, TargetID: 0, Slot: 1, DX: 500, DY: 612,
	}), 1020)
	if !actor.HasBuff(358902, 1020) || !actor.HasBuff(30105, 1020) {
		t.Fatalf("rejected Cast must not strip 358902 or 30105 stealth buffs")
	}
}

type shieldBreakAliveCheckBehavior struct {
	arena.BaseBehavior
	sawAlive bool
	called   bool
}

func (b *shieldBreakAliveCheckBehavior) OnShieldBreak(_ *arena.Arena, self *arena.TankActor, _ string, _ int64) {
	b.called = true
	b.sawAlive = self.Alive
}

func TestActorParityLethalShieldBreakSeesAliveFalse(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "lethal-shield-test", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	beh := &shieldBreakAliveCheckBehavior{}
	a1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats,
	})
	a2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, TankID: 10000001, Camp: 2, Position: geometry.IntPoint{X: 468, Y: 612}, Stats: stats, Behavior: beh,
	})
	ar.AddActor(a1, 1000)
	ar.AddActor(a2, 1000)

	if !a2.AddBuffShield(ar, 363102, pycompat.MustDecimal("100"), a2, -1, true, 1000) {
		t.Fatalf("expected AddBuffShield to succeed")
	}
	// Lethal true damage breaks the 100 shield AND kills a2.
	out, err := a1.Damage(ar, a2, pycompat.MustDecimal("50000"), arena.DamageOptions{School: combatmath.SchoolTrue}, 1000)
	if err != nil || !out.Killed {
		t.Fatalf("expected lethal hit, got out=%+v err=%v", out, err)
	}
	if !beh.called {
		t.Fatalf("expected OnShieldBreak to be called")
	}
	if beh.sawAlive {
		t.Fatalf("OnShieldBreak saw Alive=true on lethal hit; CommitHP must run before OnShieldBreak")
	}
}

func TestActorParityPermanentBuffDurationAndSyncSpeed(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "perm-buff-test", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 101, TankID: 10000001, Camp: 1, Human: true,
		Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats,
	})
	ar.AddActor(actor, 1000)

	// Apply permanent buff (-1 duration) -> S1558 must encode 0xFFFFFFFF and End.AtMS == MaxInt64.
	inst, ok := actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: 1, DurationMS: -1, HasDuration: true}, 1000)
	if !ok || inst.End.AtMS != math.MaxInt64 {
		t.Fatalf("expected permanent buff End=MaxInt64, got %+v ok=%v", inst, ok)
	}
	var sawAllOnes bool
	for _, p := range ar.FlushPackets() {
		if p.MsgID == protocol.MsgSBattleBuffAdd {
			ev, err := arena.DecodeBuffAdd(p.Payload)
			if err == nil && ev.TemplateID == 358902 && ev.DurationMS == 0xFFFFFFFF {
				sawAllOnes = true
			}
		}
	}
	if !sawAllOnes {
		t.Fatalf("expected S1558 DurationMS=0xFFFFFFFF for permanent buff")
	}

	// PrepareDisplacement with unclipped dash (open space) must not clear t.Motion.
	actor.SetMotion(ar, geometry.Point{X: 444, Y: 612}, geometry.Point{X: 540, Y: 612}, 200, 0, 1, 1000)
	ar.FlushPackets()
	actor.PrepareDisplacement(ar, 1020, false, false)
	if actor.Motion == nil {
		t.Fatalf("PrepareDisplacement must not clear Motion when PeekStopPosition == PositionAt")
	}

	// SyncSpeed when speed drops to 0 while Motion == nil must emit S1554 StopMove.
	actor.Motion = nil
	actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 366801, SourceID: 1, DurationMS: 2000, HasDuration: true}, 1040)
	var sawStop bool
	for _, p := range ar.FlushPackets() {
		if p.MsgID == protocol.MsgSBattleStopMove {
			sawStop = true
		}
	}
	if !sawStop {
		t.Fatalf("expected S1554 StopMove when speed drops to 0 even with Motion == nil")
	}

	// RemoveBuffByTemplate on an absent buff must still call SyncSpeed (emitting S1560 when speed recovers).
	// Force speed mismatch without removing via RemoveBuff to verify RemoveBuffByTemplate calls SyncSpeed.
	actor.LastSpeed = 123
	actor.RemoveBuffByTemplate(ar, 9999999, 1060)
	var sawAttr bool
	for _, p := range ar.FlushPackets() {
		if p.MsgID == protocol.MsgSBattleAttrSync {
			sawAttr = true
		}
	}
	if !sawAttr {
		t.Fatalf("expected RemoveBuffByTemplate on absent buff to still invoke SyncSpeed")
	}
}

func TestActorParityBuff8190103AndSkillSealed314303(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "misc-parity-test", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	a1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats,
	})
	a2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, TankID: 10000001, Camp: 2, Position: geometry.IntPoint{X: 468, Y: 612}, Stats: stats,
	})
	ar.AddActor(a1, 1000)
	ar.AddActor(a2, 1000)

	// 1. Buff 314303 seals all skills except slot 0 when ForcedBasicActor == a2.ID.
	a2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 314303, SourceID: 1, DurationMS: 3000, HasDuration: true}, 1000)
	if !a2.SkillSealed(ar, 0, 1000) || !a2.SkillSealed(ar, 1, 1000) {
		t.Fatalf("expected buff 314303 to seal slots 0 and 1")
	}
	ar.ForcedBasicActor = a2.ID
	if a2.SkillSealed(ar, 0, 1000) {
		t.Fatalf("expected slot 0 to be unsealed when ForcedBasicActor == a2.ID")
	}
	if !a2.SkillSealed(ar, 1, 1000) {
		t.Fatalf("expected slot 1 to remain sealed even when ForcedBasicActor == a2.ID")
	}

	// 2. Buff 8190103 reduces damage by 0.5 * MP / 200 (with MP=200 -> 50% reduction).
	a2.MP = 200
	a2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 8190103, SourceID: 2, DurationMS: 3000, HasDuration: true}, 1000)
	out, err := a1.Damage(ar, a2, pycompat.DecimalFromInt(100), arena.DamageOptions{
		School:      combatmath.SchoolPhysical,
		IgnoreArmor: true,
	}, 1000)
	if err != nil {
		t.Fatalf("Damage: %v", err)
	}
	if out.Result.HPLoss.String() != "50.000" {
		t.Fatalf("expected 50.000 HP loss with 8190103 at 200 MP, got %s", out.Result.HPLoss.String())
	}
}

type testCleanseObserver struct {
	arena.BaseBehavior
	cleansedTargetID int
}

func (o *testCleanseObserver) OnTargetCleanse(_ *arena.Arena, _ *arena.TankActor, target *arena.TankActor, _ int64) {
	if target != nil {
		o.cleansedTargetID = target.ID
	}
}

type testEmergencyReactor struct {
	arena.BaseBehavior
	emergencyTriggered bool
}

func (e *testEmergencyReactor) EmergencyCheck(_ *arena.Arena, _ *arena.TankActor, _ int64) {
	e.emergencyTriggered = true
}

func TestActorCleanseObserverWorldBossBeamAndEmergencyReactor(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "actor-fixes-test", SceneID: 1, MapID: 40002, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	obs := &testCleanseObserver{}
	emer := &testEmergencyReactor{}
	a1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats, Behavior: emer,
	})
	a2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, TankID: 10000001, Camp: 2, Position: geometry.IntPoint{X: 468, Y: 612}, Stats: stats, Behavior: obs,
	})
	ar.AddActor(a1, 1000)
	ar.AddActor(a2, 1000)

	// 1. Cleanse on a1 notifies CleanseTargetObserver on a2.
	a1.Cleanse(ar, 1010)
	if obs.cleansedTargetID != a1.ID {
		t.Fatalf("expected Cleanse to notify CleanseTargetObserver with target a1 (ID=1), got %d", obs.cleansedTargetID)
	}

	// 2. World Boss beam buff 10200994 in map 40002 sets Blocked, SkillSealed, and DamageImmune.
	if a1.Blocked(ar, "attack", 1020) || a1.Blocked(ar, "move", 1020) {
		t.Fatalf("a1 should not be blocked prior to beam buff")
	}
	if a1.SkillSealed(ar, 1, 1020) {
		t.Fatalf("a1 should not be skill sealed prior to beam buff")
	}
	if a1.DamageImmune(ar, a2, arena.DamageOptions{School: combatmath.SchoolPhysical}, 1020) {
		t.Fatalf("a1 should not be damage immune prior to beam buff")
	}

	a1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 10200994, SourceID: a1.ID, DurationMS: 3000, HasDuration: true}, 1020)
	if !a1.Blocked(ar, "attack", 1030) || !a1.Blocked(ar, "move", 1030) {
		t.Fatalf("expected World Boss beam buff 10200994 to block attack and move")
	}
	if !a1.SkillSealed(ar, 1, 1030) || !a1.SkillSealed(ar, 0, 1030) {
		t.Fatalf("expected World Boss beam buff 10200994 to seal all skill slots")
	}
	if !a1.DamageImmune(ar, a2, arena.DamageOptions{School: combatmath.SchoolPhysical}, 1030) {
		t.Fatalf("expected World Boss beam buff 10200994 to grant damage immunity")
	}

	// 3. EmergencyReactor is triggered on damage resolution.
	if emer.emergencyTriggered {
		t.Fatalf("emergency should not have fired before damage")
	}
	_, _ = a2.Damage(ar, a1, pycompat.DecimalFromInt(10), arena.DamageOptions{School: combatmath.SchoolPhysical}, 1040)
	if !emer.emergencyTriggered {
		t.Fatalf("expected Damage resolution to trigger EmergencyCheck on EmergencyReactor")
	}
}

func TestActorParityRemoveBuffByTemplateCleansUpDependentsWhenParentAbsent(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "remove-dependent-fallback", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	a1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats,
	})
	ar.AddActor(a1, 1000)

	a1.MapShieldHits = 3
	a1.RemoveBuffByTemplate(ar, 30101, 1000)
	if a1.MapShieldHits != 0 {
		t.Fatalf("expected MapShieldHits reset to 0 when 30101 removed while absent, got %d", a1.MapShieldHits)
	}

	a1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 30108, SourceID: 1, DurationMS: 5000, HasDuration: true}, 1000)
	a1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 30109, SourceID: 1, DurationMS: 5000, HasDuration: true}, 1000)
	a1.RemoveBuffByTemplate(ar, 30102, 1000)
	if a1.HasBuff(30108, 1000) || a1.HasBuff(30109, 1000) {
		t.Fatalf("expected dependent buffs 30108/30109 removed when 30102 removed while absent")
	}
}
