package tanks_test

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupPantherArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "panther-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1100, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sPanther, err := cat.TankStats(10000100, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000100): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Panther", TankID: 10000100, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sPanther, Loadout: loadout, Behavior: tanks.NewBehavior(10000100, cat),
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

func TestPantherParityCapabilitiesAndCrystalCDR(t *testing.T) {
	ar, fc, panther, _ := setupPantherArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := panther.Behavior.(*tanks.PantherBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2, 10} {
		if _, ok := panther.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}

	now := fc.Now().UnixMilli()
	// Rejected cast (start == dest) must not set cooldown
	ar.HandleInput(panther.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(panther.Position.X), DY: int16(panther.Position.Y),
	}), now)
	if panther.CooldownEnd(1) != 0 {
		t.Fatalf("expected rejected E cast not to set cooldown, got %d", panther.CooldownEnd(1))
	}

	// Valid E cast (slot 1): 8000ms with 20% crystal CDR -> 6400ms
	ar.HandleInput(panther.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)
	if panther.CooldownEnd(1)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on E cooldown (6400), got %d", panther.CooldownEnd(1)-now)
	}
	if pkt := beh.CooldownPacket(ar, panther, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}

type pantherRectObstacle struct {
	arena.BaseBehavior
	rect geometry.Rect
}

func (o *pantherRectObstacle) CollisionRect() (geometry.Rect, bool) {
	return o.rect, true
}

func encodePantherAimPayload(sceneID uint32, x, y int16) []byte {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], sceneID)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(x))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(y))
	return buf
}

func TestPantherParityE1E2CarryShiftAllAndBuffVersions(t *testing.T) {
	ar, fc, panther, enemy := setupPantherArena(t, nil)
	now := fc.Now().UnixMilli()

	ar.HandleInput(panther.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)

	// Step +100ms: E1 hits enemy, enters e_wait.
	fc.Advance(100 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if got := enemy.HP.Text('f'); got != "2501.705" {
		t.Fatalf("E1 enemy HP = %s, want 2501.705", got)
	}
	if p := panther.PositionAt(fc.Now().UnixMilli()); p.X != 484 || p.Y != 612 {
		t.Fatalf("E1 panther pos = %+v, want (484,612)", p)
	}

	// Pause/resume (+5000ms) mid e_wait via ShiftAll.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)

	// Advance +200ms for E2 start, then +400ms through E2 carry finish.
	for i := 0; i < 30; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	cur := fc.Now().UnixMilli()
	if got := enemy.HP.Text('f'); got != "2086.836" {
		t.Fatalf("E2 enemy HP = %s, want 2086.836", got)
	}
	if p := panther.PositionAt(cur); p.X != 724 || p.Y != 612 {
		t.Fatalf("E2 end panther pos = %+v, want (724,612)", p)
	}
	if ep := enemy.PositionAt(cur); ep.X != 724 || ep.Y != 612 {
		t.Fatalf("E2 end carried enemy pos = %+v, want (724,612)", ep)
	}
	if panther.Blocked(ar, "attack", cur) {
		t.Fatalf("expected panther combo finished and unblocked")
	}
	// finish() must not pollute BuffVersions for absent buffs like 375404.
	if v := panther.BuffVersion(375404); v != 0 {
		t.Fatalf("expected BuffVersion(375404) == 0, got %d", v)
	}
}

func TestPantherParitySpace7HitsHealShieldDebuffAndEarlyFinal(t *testing.T) {
	ar, fc, panther, enemy := setupPantherArena(t, nil)
	enemy.MaxHP = pycompat.MustDecimal("20000")
	enemy.HP = pycompat.MustDecimal("20000")
	now := fc.Now().UnixMilli()

	ar.HandleInput(panther.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(enemy.ID), DX: 520, DY: 612,
	}), now)

	// Advance to +600ms (first hit).
	for i := 0; i < 30; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	cur := fc.Now().UnixMilli()
	if got := enemy.HP.Text('f'); got != "19441.812" {
		t.Fatalf("Space hit 0 HP = %s, want 19441.812", got)
	}
	if !panther.IsUntargetable(ar, cur) || !panther.HasBuff(375306, cur) {
		t.Fatalf("expected panther untargetable with 375306 at +600ms")
	}

	// Pause/resume via ShiftAll mid-Space.
	ar.ShiftAll(2000)
	fc.Advance(2000 * time.Millisecond)

	// Advance +3200ms (total +3800ms): 375306 must still be active (3800ms duration, not XML 3700ms).
	for i := 0; i < 160; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	cur = fc.Now().UnixMilli()
	if !panther.HasBuff(375306, cur) || !panther.IsUntargetable(ar, cur) {
		t.Fatalf("expected 375306 active at +3800ms (600+3200)")
	}

	// Advance +600ms (total +4400ms): 7th hit + finish.
	for i := 0; i < 30; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	cur = fc.Now().UnixMilli()
	if got := enemy.HP.Text('f'); got != "15377.345" {
		t.Fatalf("Space final HP = %s, want 15377.345", got)
	}
	if panther.IsUntargetable(ar, cur) || panther.HasBuff(375306, cur) {
		t.Fatalf("expected panther targetable and 375306 cleared after Space final")
	}
	if !enemy.HasBuff(375309, cur) {
		t.Fatalf("expected enemy to have 375309 debuff")
	}

	// 375309 halves both heal and shield.
	if _, err := enemy.RestoreHP(ar, pycompat.MustDecimal("200"), enemy, cur); err != nil {
		t.Fatalf("RestoreHP: %v", err)
	}
	if got := enemy.HP.Text('f'); got != "15477.345" {
		t.Fatalf("expected 50%% healed HP 15477.345, got %s", got)
	}
	if !enemy.AddBuffShield(ar, 30101, pycompat.MustDecimal("200"), enemy, 0, false, cur) {
		t.Fatalf("expected AddBuffShield to succeed")
	}
	if got := enemy.ActiveShieldCeil(cur); got != 100 {
		t.Fatalf("expected 50%% halved shield 100, got %d", got)
	}

	// +200ms later knockback reaches (664, 612).
	fc.Advance(200 * time.Millisecond)
	ar.Step(fc.Now().UnixMilli())
	if ep := enemy.PositionAt(fc.Now().UnixMilli()); ep.X != 664 || ep.Y != 612 {
		t.Fatalf("expected knockback endpoint (664,612), got %+v", ep)
	}

	// Early OnTargetDeath finale when sole enemy dies before Space finishes.
	ar2, fc2, p1, p2 := setupPantherArena(t, nil)
	p2.HP = pycompat.MustDecimal("10")
	t2 := fc2.Now().UnixMilli()
	ar2.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 2, TargetID: uint32(p2.ID), DX: 520, DY: 612,
	}), t2)
	for i := 0; i < 30; i++ {
		fc2.Advance(20 * time.Millisecond)
		ar2.Step(fc2.Now().UnixMilli())
	}
	t2 = fc2.Now().UnixMilli()
	if p2.Alive {
		t.Fatalf("expected enemy killed on Space hit 0")
	}
	if p1.IsUntargetable(ar2, t2) || p1.Blocked(ar2, "attack", t2) {
		t.Fatalf("expected Space to finish early with final slash when sole enemy dies")
	}
}

func TestPantherParityRJumpAimSteeringBombsAndInterrupt(t *testing.T) {
	ar, fc, panther, enemy := setupPantherArena(t, nil)
	enemy.Position = geometry.IntPoint{X: 600, Y: 612}
	enemy.MaxHP = pycompat.MustDecimal("20000")
	enemy.HP = pycompat.MustDecimal("20000")
	now := fc.Now().UnixMilli()

	ar.HandleInput(panther.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, TargetID: uint32(enemy.ID), DX: 600, DY: 612,
	}), now)

	// Advance +120ms until R homing hits.
	for i := 0; i < 6; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	cur := fc.Now().UnixMilli()
	if got := enemy.HP.Text('f'); got != "19635.418" {
		t.Fatalf("R initial hit HP = %s, want 19635.418", got)
	}
	if !enemy.HasBuff(375430, cur) || enemy.Speed(ar, cur) != 0 {
		t.Fatalf("expected enemy rooted (375430) after R hit")
	}

	// Send valid 8-byte C514 aim toward (700, 612), then invalid 9-byte C514 toward (100, 100) which must be ignored.
	fc.Advance(80 * time.Millisecond)
	cur = fc.Now().UnixMilli()
	ar.HandleInput(panther.ID, protocol.MsgCBattleAim, encodePantherAimPayload(ar.SceneID, 700, 612), cur)
	badPayload := append(encodePantherAimPayload(ar.SceneID, 100, 100), 1)
	ar.HandleInput(panther.ID, protocol.MsgCBattleAim, badPayload, cur)

	// Pause/resume via ShiftAll mid-jump.
	ar.ShiftAll(3000)
	fc.Advance(3000 * time.Millisecond)

	// Advance +1300ms for jump finish (+700ms), bomb launch (+800ms), and bomb impact.
	for i := 0; i < 65; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	cur = fc.Now().UnixMilli()
	if got := enemy.HP.Text('f'); got != "19147.632" {
		t.Fatalf("R bomb impact HP = %s, want 19147.632", got)
	}
	if !enemy.HasBuff(375421, cur) || pycompat.Round(enemy.Speed(ar, cur)) != 85 {
		t.Fatalf("expected 50%% slow (375421, speed 85), got hasBuff=%v speed=%v", enemy.HasBuff(375421, cur), enemy.Speed(ar, cur))
	}
	if panther.Blocked(ar, "attack", cur) {
		t.Fatalf("expected panther combo cleared after bombs launch")
	}

	// Verify Interrupt cleans up active R combo and 375407 lock.
	fc.Advance(6000 * time.Millisecond)
	cur = fc.Now().UnixMilli()
	enemy.Position = geometry.IntPoint{X: 400, Y: 612}
	ar.HandleInput(panther.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, TargetID: uint32(enemy.ID), DX: 400, DY: 612,
	}), cur)
	for i := 0; i < 10; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	cur = fc.Now().UnixMilli()
	panther.Behavior.Interrupt(ar, panther, "stun", cur)
	if panther.Blocked(ar, "attack", cur) || panther.HasBuff(375407, cur) {
		t.Fatalf("expected Interrupt to clear active R combo and 375407")
	}
}

func TestPantherParityMapActorRectContact(t *testing.T) {
	ar, fc, panther, enemy := setupPantherArena(t, nil)
	now := fc.Now().UnixMilli()
	// Replace enemy behavior with a wide MapActorRect obstacle far from center (600, 612)
	// whose left edge sits at x=520 (outside 36px circle radius from 600, inside rect).
	enemy.Position = geometry.IntPoint{X: 600, Y: 612}
	enemy.IsNPC = true
	enemy.IsMapObject = true
	enemy.Behavior = &pantherRectObstacle{
		rect: geometry.Rect{Left: 520, Top: 576, Right: 680, Bottom: 648},
	}

	// E1 dash from (444, 612) toward (700, 612) stops at 408px max range (852, 612).
	// CircleContact at center 600 wouldn't trigger until x=564, whereas ActorContact hits rect edge at x=520.
	ar.HandleInput(panther.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now)
	for i := 0; i < 5; i++ {
		fc.Advance(20 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	// At +100ms (84px travel from 444 -> 528), ActorContact already hit rect Left=520, dealing 1.25*AD.
	if enemy.HP.Cmp(enemy.MaxHP) >= 0 {
		t.Fatalf("expected E1 dash ActorContact to hit MapActorRect edge at x=520 by +100ms, HP=%s", enemy.HP.Text('f'))
	}
}
