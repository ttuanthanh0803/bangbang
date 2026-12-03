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

func giongAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupGiongArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "giong-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1043, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sGiong, err := cat.TankStats(10000043, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000043): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Giong", TankID: 10000043, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sGiong, Loadout: loadout, Behavior: tanks.NewBehavior(10000043, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 540, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

type giongWaterWallStub struct {
	arena.BaseBehavior
	rects []geometry.Rect
}

func (w *giongWaterWallStub) WaterWallRects(_ int64) []geometry.Rect {
	return w.rects
}

type giongAbsorberStub struct {
	arena.BaseBehavior
	radius float64
	hits   int
}

func (ab *giongAbsorberStub) AbsorbProjectile(a *arena.Arena, self *arena.TankActor, _ *arena.FlightProjectile, start, end geometry.Point, prevMS, nowMS int64) bool {
	if _, ok := arena.ActorContact(start, end, self, prevMS, nowMS, ab.radius); ok {
		ab.hits++
		return true
	}
	return false
}

func giongHasSceneBullet(pkts []arena.Packet, kind string) bool {
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		su, err := arena.DecodeSceneUpdate(p.Payload)
		if err != nil {
			continue
		}
		switch kind {
		case "fire":
			if len(su.Fires) > 0 {
				return true
			}
		case "blown":
			if len(su.BlownBullets) > 0 {
				return true
			}
		case "expired":
			if len(su.ExpiredBullets) > 0 {
				return true
			}
		}
	}
	return false
}

func TestGiongBehaviorCapabilitiesAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupGiongArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("GiongBehavior must implement HandlesSlot0Cast() == true")
	}
	wantOrder := []int{0, 1, 2, 10}
	gotOrder := p1.Cooldowns.Keys()
	if len(gotOrder) != len(wantOrder) {
		t.Fatalf("expected Cooldowns keys %v, got %v", wantOrder, gotOrder)
	}
	for i, s := range wantOrder {
		if gotOrder[i] != s {
			t.Fatalf("expected deterministic Cooldowns slot order %v, got %v", wantOrder, gotOrder)
		}
	}

	cp, ok := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if !ok {
		t.Fatalf("GiongBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Cast slot 1 (E) via HandleInput so ActiveCaster == p1 and CDR applies.
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if len(pkts) == 0 {
		t.Fatalf("expected packets from slot 1 cast")
	}
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+6400 {
		t.Fatalf("expected 20%% crystal CDR on slot 1 (%d), got %d", now+6400, cdEnd)
	}

	// Cast slot 2 (Space) targeted at enemy -> enters ready windup (IsReady() == true), interrupt gives CDR'd 4800ms CD.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(p2.ID), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Giong IsReady() == true during slot 2 windup")
	}
	p1.Behavior.Interrupt(ar, p1, "stun", now+200)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || r.IsReady() {
		t.Fatalf("expected Giong IsReady() == false after Interrupt")
	}
	if got := p1.CooldownEnd(2); got != now+200+4800 {
		t.Fatalf("expected 20%% crystal CDR on interrupted slot 2 (%d), got %d", now+200+4800, got)
	}

	_ = giongAdvanceTo(ar, fc, now+1500)
}

func TestGiongCombatOracleBasicESpaceAndR(t *testing.T) {
	ar, fc, p1, p2 := setupGiongArena(t, nil)
	now := fc.Now().UnixMilli()

	if !p1.HasBuff(317101, now) {
		t.Fatalf("expected passive buff 317101 on spawn")
	}

	// Shot 1 (miss south): misses count toward 3-shot cycle.
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y), DX: int16(p1.Position.X), DY: int16(p1.Position.Y + 88),
	}), now)
	_ = giongAdvanceTo(ar, fc, now+700)
	if p2.HP.String() != "2816" {
		t.Fatalf("expected Enemy HP 2816 after miss 1, got %s", p2.HP.String())
	}

	// Shot 2 (317100 hits p2): Python oracle HP = 2436.455
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), fc.Now().UnixMilli())
	_ = giongAdvanceTo(ar, fc, fc.Now().UnixMilli()+700)
	if p2.HP.String() != "2436.455" {
		t.Fatalf("expected Enemy HP 2436.455 after hit 2, got %s", p2.HP.String())
	}

	// Shot 3 (317102 radial bamboo hits p2): Python oracle HP = 1803.879, applies 317103 for 500ms.
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), fc.Now().UnixMilli())
	_ = giongAdvanceTo(ar, fc, fc.Now().UnixMilli()+120)
	if !p2.HasBuff(317103, fc.Now().UnixMilli()) {
		t.Fatalf("expected 317103 reaction buff on primary target after 3rd-shot bamboo")
	}
	_ = giongAdvanceTo(ar, fc, fc.Now().UnixMilli()+580)
	if p2.HP.String() != "1803.879" {
		t.Fatalf("expected Enemy HP 1803.879 after hit 3 (317102), got %s", p2.HP.String())
	}

	// E skill (slot 1, 317201): Python oracle HP = 1259.864, applies 1s stun 317211.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), fc.Now().UnixMilli())
	_ = giongAdvanceTo(ar, fc, fc.Now().UnixMilli()+200)
	if !p2.HasBuff(317211, fc.Now().UnixMilli()) {
		t.Fatalf("expected 317211 stun buff after E hit")
	}
	_ = giongAdvanceTo(ar, fc, fc.Now().UnixMilli()+800)
	if p2.HP.String() != "1259.864" {
		t.Fatalf("expected Enemy HP 1259.864 after E (317201), got %s", p2.HP.String())
	}

	// Space skill (slot 2, 317301): windup blocks movement/other casts, applies 317311, then blasts for 3x phys + 20% missing HP true -> 189.546.
	tSpace := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(p2.ID), DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tSpace)
	if !p1.Blocked(ar, "move", tSpace) || !p2.HasBuff(317311, tSpace) {
		t.Fatalf("expected Space windup to block movement and apply 317311 lock buff")
	}

	// ShiftAll (+5000ms) mid-windup: windup must still fire 1000ms after shifted start.
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	_ = giongAdvanceTo(ar, fc, fc.Now().UnixMilli()+1500)
	if p2.HP.String() != "189.546" {
		t.Fatalf("expected Enemy HP 189.546 after Space (317301), got %s", p2.HP.String())
	}
	if !p2.HasBuff(317304, fc.Now().UnixMilli()-1200) && p2.BuffVersion(317304) == 0 {
		t.Fatalf("expected 317304 explosion buff on Space blast")
	}

	// R skill (slot 10, 317401): cleanse negative buff, grant 317401/317402/317403, 50ms bamboo doesn't eat enhanced shots; 3 basic shots consume 317402/317403.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 317211, SourceID: p2.ID}, fc.Now().UnixMilli())
	if !p1.HasBuff(317211, fc.Now().UnixMilli()) {
		t.Fatalf("expected 317211 debuff applied to Giong before R cleanse")
	}
	// Stunned: wait for stun to wear off or clear? Note R cannot cast while stunned (blocked('attack')); test cleanse with slow 317304/harmful or non-stun debuff.
	p1.RemoveBuffByTemplate(ar, 317211, fc.Now().UnixMilli())
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 510802, SourceID: p2.ID}, fc.Now().UnixMilli()) // negative aspect -1 slow/weaken
	tR := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(p1.Position.X), DY: int16(p1.Position.Y + 120),
	}), tR)
	if p1.HasBuff(510802, tR) {
		t.Fatalf("expected R cast to cleanse negative buff 510802")
	}
	if !p1.HasBuff(317401, tR) || !p1.HasBuff(317402, tR) || !p1.HasBuff(317403, tR) {
		t.Fatalf("expected R buffs 317401, 317402, 317403 after cast")
	}
	_ = giongAdvanceTo(ar, fc, tR+80)
	if !p1.HasBuff(317402, fc.Now().UnixMilli()) {
		t.Fatalf("expected R active 317401 projectile NOT to consume enhanced count")
	}
	// Fire 3 enhanced basic shots (aim away so we test count consumption cleanly).
	for i := 0; i < 3; i++ {
		tAtk := fc.Now().UnixMilli()
		ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y), DX: int16(p1.Position.X), DY: int16(p1.Position.Y + 120),
		}), tAtk)
		_ = giongAdvanceTo(ar, fc, tAtk+500)
	}
	if p1.HasBuff(317402, fc.Now().UnixMilli()) || p1.HasBuff(317403, fc.Now().UnixMilli()) {
		t.Fatalf("expected 3 enhanced basics to remove 317402 and 317403")
	}
}

func TestGiongWallsWaterWallsAbsorbAndInterception(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}

	// 1. Static wall stops 317102 without bamboo AoE explosion; 317201 (E) passes through static wall; WaterWallRects blocks 317201.
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "giong-walls", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc, RNG: pycompat.NewPythonRandom(1, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sG, _ := cat.TankStats(10000043, 5, 0)
	sE, _ := cat.TankStats(10000019, 5, 0)
	// Map 101 inner wall is (504, 432, 936, 504). Place Giong north at (720, 360) and Enemy south at (720, 560).
	giong := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Giong", TankID: 10000043, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 720, Y: 360},
		Stats: sG, Behavior: tanks.NewBehavior(10000043, cat),
	})
	enemy := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 720, Y: 560},
		Stats: sE, Behavior: tanks.NewBehavior(10000019, cat),
	})
	// Place enemy close enough to wall edge? (720, 560) is within 144px of wall center (720, 468); if 317102 exploded on wall it would hit enemy, so it MUST NOT explode.
	wallMaker := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Water", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 300, Y: 300},
		Stats: sE, Behavior: &giongWaterWallStub{},
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(giong, now)
	ar.AddActor(enemy, now)
	ar.AddActor(wallMaker, now)

	// Prime 2 misses so 3rd basic shot is 317102 aimed across inner wall at enemy.
	for i := 0; i < 3; i++ {
		tA := fc.Now().UnixMilli()
		pkts := ar.HandleInput(giong.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID, SX: 720, SY: 360, DX: 720, DY: 560,
		}), tA)
		_ = pkts
		_ = giongAdvanceTo(ar, fc, tA+600)
	}
	if enemy.HP.String() != "2816" {
		t.Fatalf("expected 317102 stopped by static wall without AoE explosion, enemy HP=%s", enemy.HP.String())
	}

	// E (317201) has ThroughWalls=true -> passes static wall and hits enemy!
	tE := fc.Now().UnixMilli()
	ar.HandleInput(giong.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 720, DY: 560,
	}), tE)
	_ = giongAdvanceTo(ar, fc, tE+1000)
	if enemy.HP.String() == "2816" {
		t.Fatalf("expected E (317201) to pass static wall and damage enemy")
	}

	// Now place a temporary WaterWall at y=[410..430] across x=[650..790] -> blocks E (317201) with ExpiredBullets!
	hpAfterE := enemy.HP.String()
	wallMaker.Behavior.(*giongWaterWallStub).rects = []geometry.Rect{{Left: 650, Top: 410, Right: 790, Bottom: 430}}
	_ = giongAdvanceTo(ar, fc, fc.Now().UnixMilli()+8000)
	tE2 := fc.Now().UnixMilli()
	ar.HandleInput(giong.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 720, DY: 560,
	}), tE2)
	pkts := giongAdvanceTo(ar, fc, tE2+1000)
	if !giongHasSceneBullet(pkts, "expired") {
		t.Fatalf("expected WaterWallRects to expire 317201 bullet")
	}
	if enemy.HP.String() != hpAfterE {
		t.Fatalf("expected enemy behind water wall not to take damage, got %s vs %s", enemy.HP.String(), hpAfterE)
	}

	// 2. CheckAbsorbed (e.g. Aquaman 96px shield) intercepts 317100 before hitting enemy behind/overlapping.
	wallMaker.Behavior.(*giongWaterWallStub).rects = nil
	absStub := &giongAbsorberStub{radius: 96}
	absorber := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Absorber", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 780, Y: 360},
		Stats: sE, Behavior: absStub,
	})
	ar.AddActor(absorber, fc.Now().UnixMilli())
	// Move enemy at (830, 360), absorber is closer at (780, 360) and offset? Wait: test absorber offset by 60px (outside 36px contact, inside 96px absorb).
	absorber.Position = geometry.IntPoint{X: 780, Y: 420}
	enemy.Position = geometry.IntPoint{X: 830, Y: 360}
	hpBeforeAbs := enemy.HP.String()
	tAbs := fc.Now().UnixMilli()
	ar.HandleInput(giong.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 720, SY: 360, DX: 830, DY: 360,
	}), tAbs)
	pktsAbs := giongAdvanceTo(ar, fc, tAbs+500)
	if absStub.hits == 0 || !giongHasSceneBullet(pktsAbs, "expired") {
		t.Fatalf("expected CheckAbsorbed to intercept 317100 at 96px and emit ExpiredBullets, hits=%d", absStub.hits)
	}
	if enemy.HP.String() != hpBeforeAbs {
		t.Fatalf("expected absorbed shot not to hit enemy behind absorber, got %s vs %s", enemy.HP.String(), hpBeforeAbs)
	}
}

func TestGiongSpaceBodyBlockAndDeathRespawn(t *testing.T) {
	ar, fc, p1, p2 := setupGiongArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	blocker := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Blocker", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	// Place locked target p2 further east at (720, 612), blocker between Giong (444,612) and p2 at (520,612) (200px > 168px from p2).
	p2.Position = geometry.IntPoint{X: 720, Y: 612}
	now := fc.Now().UnixMilli()
	ar.AddActor(blocker, now)

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(p2.ID), DX: 720, DY: 612,
	}), now)
	_ = giongAdvanceTo(ar, fc, now+1500)
	// Blocker intercepts the giant bamboo -> blocker takes 2x physical + 317304, p2 (>168px from blocker) takes 0 damage!
	if blocker.HP.String() == "2816" {
		t.Fatalf("expected blocker to intercept Space giant bamboo")
	}
	if p2.HP.String() != "2816" {
		t.Fatalf("expected locked target out of blast radius from blocker to take 0 damage, got %s", p2.HP.String())
	}

	// Test target death during Space windup -> interrupts Giong with 6000ms CD.
	_ = giongAdvanceTo(ar, fc, fc.Now().UnixMilli()+25000)
	tCast := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(p2.ID), DX: 720, DY: 612,
	}), tCast)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected IsReady() during Space windup")
	}
	_, _ = p1.Damage(ar, p2, pycompat.DecimalFromInt(999999), arena.DamageOptions{School: "true"}, tCast+200)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected target death to interrupt Space windup")
	}
	if p1.CooldownEnd(2) != tCast+200+6000 {
		t.Fatalf("expected interrupted Space CD %d, got %d", tCast+200+6000, p1.CooldownEnd(2))
	}

	// Test Giong death & respawn resets passive cycle and re-applies 317101.
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(999999), arena.DamageOptions{School: "true"}, tCast+300)
	_ = giongAdvanceTo(ar, fc, tCast+6000)
	if !p1.Alive || !p1.HasBuff(317101, fc.Now().UnixMilli()) {
		t.Fatalf("expected Giong respawned with passive 317101")
	}
}
