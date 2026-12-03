package tanks_test

import (
	"encoding/binary"
	"math"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupSupermanArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "superman-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1053, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSup, err := cat.TankStats(10000053, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000053): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Superman", TankID: 10000053, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSup, Loadout: loadout, Behavior: tanks.NewBehavior(10000053, cat),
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

func TestSupermanParitySlot10DeletedAndCrystalCDR(t *testing.T) {
	ar, fc, sup, _ := setupSupermanArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := sup.Behavior.(*tanks.SupermanBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if _, ok := sup.Cooldowns.Get(10); ok {
		t.Fatalf("expected slot 10 deleted on spawn for Superman")
	}

	now := fc.Now().UnixMilli()
	// Cast slot 1 (E): 6000ms * 0.8 = 4800ms crystal CDR.
	ar.HandleInput(sup.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if sup.CooldownEnd(1)-now != 4800 {
		t.Fatalf("expected 20%% crystal CDR on E (4800), got %d", sup.CooldownEnd(1)-now)
	}
}

func TestSupermanPassiveAuraLifecycleAndNPCExclusion(t *testing.T) {
	ar, fc, sup, e1 := setupSupermanArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	// Second enemy player within 408px, plus an NPC within 408px that must be ignored.
	e2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	npc := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, Name: "NPC", TankID: 10000019, TankLevel: 5,
		Camp: 2, IsNPC: true, NPCTemplateID: 9001, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: sEnemy,
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(e2, now)
	ar.AddActor(npc, now)

	// Step at now so queued initial superman_aura fires.
	ar.Step(now)
	if b, ok := sup.BuffByTemplate(328131, now); !ok || b.End.AtMS != math.MaxInt64 {
		t.Fatalf("expected permanent 328131 buff on spawn, got ok=%v buff=%+v", ok, b)
	}
	for _, tmpl := range []int{328102, 328112, 328122} {
		if !sup.HasBuff(tmpl, now) {
			t.Fatalf("expected tier-2 aura buff %d for 2 enemy players (NPC excluded), active=%v", tmpl, sup.HasBuff(tmpl, now))
		}
	}
	if sup.HasBuff(328103, now) {
		t.Fatalf("NPC must not count toward superman aura tier 3")
	}

	// Move e2 out of 408px range and advance 1000ms -> drops to tier 1.
	e2.Position = geometry.IntPoint{X: 1000, Y: 612}
	e2.Motion = nil
	t1 := now + 1000
	fc.Set(time.UnixMilli(t1))
	ar.Step(t1)
	if !sup.HasBuff(328101, t1) || !sup.HasBuff(328111, t1) || !sup.HasBuff(328121, t1) {
		t.Fatalf("expected tier-1 aura buffs after e2 left range")
	}
	if sup.HasBuff(328102, t1) {
		t.Fatalf("expected tier-2 aura buff 328102 removed")
	}

	// Move e1 out as well -> tier 0.
	e1.Position = geometry.IntPoint{X: 1000, Y: 612}
	e1.Motion = nil
	t2 := now + 2000
	fc.Set(time.UnixMilli(t2))
	ar.Step(t2)
	if sup.HasBuff(328101, t2) || sup.HasBuff(328111, t2) || sup.HasBuff(328121, t2) {
		t.Fatalf("expected all aura tier buffs removed when 0 enemies in range")
	}

	// Death clears buffs and respawn restores 328131 + aura loop.
	e1.Position = geometry.IntPoint{X: 520, Y: 612}
	sup.RespawnDelayMS = 1000
	sup.CommitHP(ar, pycompat.MustDecimal("0"), e1, false, t2)
	if sup.Alive {
		t.Fatalf("expected sup dead")
	}
	tRespawn := t2 + 1000
	fc.Set(time.UnixMilli(tRespawn))
	ar.Step(tRespawn)
	if !sup.Alive || !sup.HasBuff(328131, tRespawn) {
		t.Fatalf("expected sup respawned with 328131")
	}
	// Aura queued at tRespawn runs on next Step(tRespawn) or tRespawn+1.
	ar.Step(tRespawn)
	if !sup.HasBuff(328101, tRespawn) {
		t.Fatalf("expected tier-1 aura restored after respawn near e1")
	}
}

func TestSupermanDashE132PercentKnockbackDRStacksAndSingleMoveEvent(t *testing.T) {
	ar, fc, sup, e1 := setupSupermanArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)

	// Place 5 enemy players + 1 NPC along the dash line (444,612 -> 924,612).
	enemies := []*arena.TankActor{e1}
	for i := 0; i < 4; i++ {
		e := arena.NewTankActor(arena.TankActorConfig{
			ID: 10 + i, AcctID: uint32(2010 + i), Name: "E", TankID: 10000019, TankLevel: 5,
			Camp: 2, Human: true, Position: geometry.IntPoint{X: 560 + i*40, Y: 612},
			Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
		})
		enemies = append(enemies, e)
		ar.AddActor(e, fc.Now().UnixMilli())
	}
	npc := arena.NewTankActor(arena.TankActorConfig{
		ID: 20, Name: "NPC", TankID: 10000019, TankLevel: 5,
		Camp: 2, IsNPC: true, NPCTemplateID: 9001, Position: geometry.IntPoint{X: 740, Y: 612},
		Stats: sEnemy,
	})
	ar.AddActor(npc, fc.Now().UnixMilli())

	now := fc.Now().UnixMilli()
	ar.Step(now)
	ar.FlushPackets()

	hpBefore := enemies[0].HP.Text('f')
	pkts := ar.HandleInput(sup.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 924, DY: 612,
	}), now)

	// Verify cast emits exactly one MoveEvent for Superman (Dest=(924,612), Kind=3, Speed=600) and no duplicate from SetMotion.
	supMoves := 0
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate: %v", err)
			}
			for _, mv := range su.Moves {
				if mv.Owner == uint32(sup.ID) {
					supMoves++
					if mv.X != 924 || mv.Y != 612 || mv.Kind != 3 || mv.Speed != 600 {
						t.Fatalf("unexpected superman MoveEvent: %+v", mv)
					}
				}
			}
		}
	}
	if supMoves != 1 {
		t.Fatalf("expected exactly 1 MoveEvent for Superman dash, got %d", supMoves)
	}
	if !sup.HasBuff(328212, now) {
		t.Fatalf("expected dash buff 328212 active during dash")
	}

	// Step through entire 800ms dash and verify knockback MoveEvents have no duplicates from SetMotion.
	kbMoves := make(map[uint32]int)
	stunMoves := make(map[uint32]int)
	for ts := now + 20; ts <= now+800; ts += 20 {
		fc.Set(time.UnixMilli(ts))
		stepPkts := ar.Step(ts)
		for _, p := range stepPkts {
			if p.MsgID == protocol.MsgSBattleScene {
				su, err := arena.DecodeSceneUpdate(p.Payload)
				if err != nil {
					t.Fatalf("DecodeSceneUpdate: %v", err)
				}
				for _, mv := range su.Moves {
					if mv.Owner != uint32(sup.ID) {
						if mv.Kind == 5 && mv.Speed == 0 && mv.Direction == 8 {
							stunMoves[mv.Owner]++
							continue
						}
						kbMoves[mv.Owner]++
						if mv.Kind != 1 || mv.Speed != 480 {
							t.Fatalf("unexpected knockback MoveEvent: %+v", mv)
						}
					}
				}
			}
		}
	}

	endTS := now + 800
	if sup.HasBuff(328212, endTS) {
		t.Fatalf("expected 328212 removed at dash end")
	}
	for _, e := range enemies {
		if e.HP.Text('f') == hpBefore {
			t.Fatalf("expected enemy %d to take dash damage", e.ID)
		}
		if kbMoves[uint32(e.ID)] != 1 || stunMoves[uint32(e.ID)] != 1 {
			t.Fatalf("expected 1 knockback + 1 stun MoveEvent for enemy %d, got kb=%d stun=%d", e.ID, kbMoves[uint32(e.ID)], stunMoves[uint32(e.ID)])
		}
	}
	// 5 enemy players hit -> DR stacks capped at 4 (328234 = 60%), 328235 never applied.
	if !sup.HasBuff(328234, endTS) {
		t.Fatalf("expected DR tier 4 buff 328234 after hitting 5 players")
	}
	if sup.HasBuff(328235, endTS) {
		t.Fatalf("unexpected 328235 buff; DR stacks must cap at 4")
	}

	// Interrupt mid-dash clears dash, motion, and 328212.
	tDash2 := now + 6500
	fc.Set(time.UnixMilli(tDash2))
	ar.Step(tDash2)
	ar.HandleInput(sup.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 500, DY: 612,
	}), tDash2)
	if !sup.HasBuff(328212, tDash2) || sup.Motion == nil {
		t.Fatalf("expected second dash active")
	}
	sup.Behavior.Interrupt(ar, sup, "stun", tDash2+40)
	if sup.HasBuff(328212, tDash2+40) || sup.Motion != nil {
		t.Fatalf("expected Interrupt to clear dash Motion and 328212")
	}
}

func TestSupermanThrowSpaceSelectionForceMove1578AndLandingAoE(t *testing.T) {
	ar, fc, sup, e1 := setupSupermanArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)

	// e1 is at (520,612) -> dist 76px. eNear is at (500,612) -> dist 56px (nearest!).
	// eLandingBystander is at (760,612) -> within 120px of landing (760,612), outside 240px cast pickup.
	eNear := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Near", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	eLanding := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Bystander", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 760, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(eNear, now)
	ar.AddActor(eLanding, now)
	ar.Step(now)
	ar.FlushPackets()

	nearHP0 := eNear.HP.Text('f')
	bystanderHP0 := eLanding.HP.Text('f')
	e1HP0 := e1.HP.Text('f')

	// Cast Space (slot 2) toward (760,612) (dist 316 <= 528). Must pick eNear (56px < 76px).
	pkts := ar.HandleInput(sup.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 760, DY: 612,
	}), now)

	saw1578 := false
	saw328311 := false
	for _, p := range pkts {
		if p.MsgID == 1578 {
			if len(p.Payload) != 17 {
				t.Fatalf("expected 17-byte S1578 payload, got %d", len(p.Payload))
			}
			tid := int(binary.LittleEndian.Uint32(p.Payload[0:4]))
			if tid != eNear.ID {
				t.Fatalf("expected S1578 target=%d (nearest), got %d", eNear.ID, tid)
			}
			saw1578 = true
		}
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			if so, err := arena.DecodeSpawnObject(p.Payload); err == nil && so.TemplateID == 328311 {
				saw328311 = true
			}
		}
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate: %v", err)
			}
			for _, mv := range su.Moves {
				if mv.Owner == uint32(eNear.ID) {
					t.Fatalf("unexpected MoveEvent in S1564 for thrown target (must only emit S1578): %+v", mv)
				}
			}
		}
	}
	if !saw1578 || !saw328311 {
		t.Fatalf("expected S1578 (%v) and warning 328311 (%v)", saw1578, saw328311)
	}
	if eNear.HP.Text('f') == nearHP0 {
		t.Fatalf("expected immediate 1.05x throw damage on eNear")
	}
	if !eNear.HasBuff(328303, now) {
		t.Fatalf("expected 328303 buff on thrown target")
	}
	if eLanding.HP.Text('f') != bystanderHP0 {
		t.Fatalf("bystander should not take landing AoE damage before +1000ms")
	}

	// Advance +1000ms: landing triggers 2.62x AoE damage + 328306 stun within 120px of eNear (760,612).
	tLand := now + 1000
	fc.Set(time.UnixMilli(tLand))
	ar.Step(tLand)

	if !eNear.HasBuff(328304, tLand) || !eNear.HasBuff(328307, tLand) || !eNear.HasBuff(328306, tLand) {
		t.Fatalf("expected 328304, 328307, 328306 on thrown target at landing")
	}
	if eLanding.HP.Text('f') == bystanderHP0 || !eLanding.HasBuff(328306, tLand) {
		t.Fatalf("expected landing AoE damage and 328306 stun on bystander within 120px")
	}
	// e1 at (520,612) is > 120px from (760,612) and must remain untouched.
	if e1.HP.Text('f') != e1HP0 {
		t.Fatalf("expected e1 outside 120px landing radius to take no damage, got %s -> %s", e1HP0, e1.HP.Text('f'))
	}

	// Dead-target cancellation: if thrown target dies before +1000ms, warning 328311 is removed and AoE does not fire.
	tCast2 := tLand + 20000
	fc.Set(time.UnixMilli(tCast2))
	ar.Step(tCast2)
	e1.Position = geometry.IntPoint{X: 520, Y: 612}
	e1.Motion = nil
	eNear.Position = geometry.IntPoint{X: 1100, Y: 612}
	eNear.Motion = nil
	eLanding.Position = geometry.IntPoint{X: 760, Y: 612}
	eLanding.Motion = nil
	bystanderHPBefore2 := eLanding.HP.Text('f')
	sup.Position = geometry.IntPoint{X: 444, Y: 612}
	sup.Motion = nil

	ar.HandleInput(sup.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 760, DY: 612,
	}), tCast2)
	e1.CommitHP(ar, pycompat.MustDecimal("0"), sup, false, tCast2+200)
	if e1.Alive {
		t.Fatalf("expected e1 dead before landing")
	}
	tLand2 := tCast2 + 1000
	fc.Set(time.UnixMilli(tLand2))
	land2Pkts := ar.Step(tLand2)
	sawExpired := false
	for _, p := range land2Pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil && len(su.ExpiredBullets) > 0 {
				sawExpired = true
			}
		}
	}
	if !sawExpired {
		t.Fatalf("expected warning object 328311 expired when thrown target died early")
	}
	if eLanding.HP.Text('f') != bystanderHPBefore2 {
		t.Fatalf("expected no landing AoE damage when thrown target died before landing")
	}
}

func TestSupermanShiftAllDuringActiveDashAndThrow(t *testing.T) {
	ar, fc, sup, e1 := setupSupermanArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.Step(now)

	// Start E dash at now (444,612 -> 924,612), then ShiftAll(+5000ms) mid-dash at now+20.
	ar.HandleInput(sup.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 924, DY: 612,
	}), now)
	fc.Set(time.UnixMilli(now + 20))
	ar.Step(now + 20)

	const shiftMS = int64(5000)
	ar.ShiftAll(shiftMS)
	shiftedNow := now + 20 + shiftMS
	fc.Set(time.UnixMilli(shiftedNow))

	if b, ok := sup.BuffByTemplate(328131, shiftedNow); !ok || b.End.AtMS != math.MaxInt64 {
		t.Fatalf("ShiftAll corrupted permanent 328131 buff: %+v", b)
	}

	hpBefore := e1.HP.Text('f')
	for ts := shiftedNow; ts <= now+800+shiftMS; ts += 20 {
		fc.Set(time.UnixMilli(ts))
		ar.Step(ts)
	}
	if e1.HP.Text('f') == hpBefore {
		t.Fatalf("expected dash to still hit enemy after ShiftAll(+5000ms)")
	}
	if sup.HasBuff(328212, now+800+shiftMS) {
		t.Fatalf("expected 328212 removed at shifted dash end")
	}

	// Start Space throw, ShiftAll(+5000ms), verify landing fires only at shifted +1000ms.
	tCast := now + 26000
	fc.Set(time.UnixMilli(tCast))
	ar.Step(tCast)
	sup.Position = geometry.IntPoint{X: 444, Y: 612}
	sup.Motion = nil
	e1.Position = geometry.IntPoint{X: 520, Y: 612}
	e1.Motion = nil
	ar.HandleInput(sup.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 760, DY: 612,
	}), tCast)
	ar.ShiftAll(shiftMS)

	// Old unshifted landing time (tCast+1000) must NOT trigger landing.
	fc.Set(time.UnixMilli(tCast + 1000))
	ar.Step(tCast + 1000)
	if e1.HasBuff(328306, tCast+1000) {
		t.Fatalf("landing fired prematurely before shifted deadline")
	}

	// Shifted landing time (tCast+shiftMS+1000) MUST trigger landing.
	tLandShifted := tCast + shiftMS + 1000
	fc.Set(time.UnixMilli(tLandShifted))
	ar.Step(tLandShifted)
	if !e1.HasBuff(328306, tLandShifted) {
		t.Fatalf("expected landing 328306 stun at shifted deadline")
	}
}

func TestSupermanBasicAttackAndInvalidCastGuards(t *testing.T) {
	ar, fc, sup, e1 := setupSupermanArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.Step(now)

	// Invalid basic attack (start == dest) must be rejected without setting cooldown or firing.
	badPkts := ar.HandleInput(sup.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 444, DY: 612,
	}), now)
	if len(badPkts) != 0 || sup.CooldownEnd(0) != 0 {
		t.Fatalf("expected start==dest basic attack rejected cleanly, pkts=%d cd=%d", len(badPkts), sup.CooldownEnd(0))
	}

	// Valid basic attack fires 328100 and hits e1 at (520,612).
	hpBefore := e1.HP.Text('f')
	pkts := ar.HandleInput(sup.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now)
	if sup.CooldownEnd(0) <= now {
		t.Fatalf("expected slot 0 cooldown set after basic attack")
	}
	sawFire := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
				for _, f := range su.Fires {
					if f.SkillTemplate == 328100 && f.Owner == uint32(sup.ID) {
						sawFire = true
					}
				}
			}
		}
	}
	if !sawFire {
		t.Fatalf("expected 328100 FireEvent on basic attack")
	}
	for ts := now + 20; ts <= now+600; ts += 20 {
		fc.Set(time.UnixMilli(ts))
		ar.Step(ts)
	}
	if e1.HP.Text('f') == hpBefore {
		t.Fatalf("expected 328100 basic bullet to hit e1")
	}
}
