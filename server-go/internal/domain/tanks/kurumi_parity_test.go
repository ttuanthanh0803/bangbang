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

func kurumiAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupKurumiArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "kurumi-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1095, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sKurumi, err := cat.TankStats(10000095, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000095): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Kurumi", TankID: 10000095, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sKurumi, Loadout: loadout, Behavior: tanks.NewBehavior(10000095, cat),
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

func TestKurumiBehaviorCapabilitiesAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupKurumiArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("KurumiBehavior must implement HandlesSlot0Cast() == true")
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
		t.Fatalf("KurumiBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 1 (E) -> 20% crystal CDR (6000ms -> 4800ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+4800 {
		t.Fatalf("expected 20%% crystal CDR on slot 1 (%d), got %d", now+4800, cdEnd)
	}

	// Slot 2 (Space) -> IsReady() == true during 50ms windup, 20% crystal CDR (30000ms -> 24000ms).
	_ = kurumiAdvanceTo(ar, fc, now+400)
	now2 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now2)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Kurumi IsReady() == true during slot 2 windup")
	}
	if cdEnd := p1.CooldownEnd(2); cdEnd != now2+24000 {
		t.Fatalf("expected 20%% crystal CDR on slot 2 (%d), got %d", now2+24000, cdEnd)
	}
	_ = kurumiAdvanceTo(ar, fc, now2+400)
}

func TestKurumiEComboBeamThirdCritHealSlowAndDashMoveEvent(t *testing.T) {
	ar, fc, p1, p2 := setupKurumiArena(t, nil)
	now := fc.Now().UnixMilli()

	// Position p2 safely in range and heal p2 between hits so it never dies.
	// Place p2 > 300px from p1 so E dash (max 300px) stops short of p2 (p1.Position != p2.Position).
	p2.Position = geometry.IntPoint{X: 800, Y: 612}
	p2.MaxHP = pycompat.MustDecimal("20000")
	p2.HP = pycompat.MustDecimal("20000")

	// Cast E (slot 1) -> single MoveEvent (Direction: 8, Kind: 4), buffs 370203/370202/370231.
	pktsE1 := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	var moves []arena.MoveEvent
	var has1579 bool
	for _, pkt := range pktsE1 {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				moves = append(moves, su.Moves...)
			}
		}
		if pkt.MsgID == protocol.MsgSBattleCooldownChg {
			info, err := arena.DecodeCooldownChg(pkt.Payload)
			if err == nil && info.Slot == 0 && info.SkillID == 370210 {
				has1579 = true
			}
		}
	}
	if len(moves) != 1 || moves[0].Kind != 4 || moves[0].Direction != 8 || moves[0].Speed != 960 {
		t.Fatalf("expected exactly 1 MoveEvent (Kind=4, Direction=8, Speed=960), got %+v", moves)
	}
	if !has1579 {
		t.Fatalf("expected S1579 switching slot 0 to 370210")
	}
	if !p1.HasBuff(370203, now) || !p1.HasBuff(370202, now) || !p1.HasBuff(370231, now) {
		t.Fatalf("expected E buffs 370203, 370202, 370231 active")
	}

	// Wait for E dash to finish and fire 1st beam (370210) -> hits p2, grants 370205, refunds 500ms E CD.
	_ = kurumiAdvanceTo(ar, fc, now+400)
	t1 := fc.Now().UnixMilli()
	cdBefore := p1.CooldownEnd(1)
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), t1)
	if !p1.HasBuff(370205, t1) {
		t.Fatalf("expected combo buff 370205 after 1st E beam hit")
	}
	if p1.HasBuff(370203, t1) {
		t.Fatalf("expected 370203 consumed by beam")
	}
	if p1.CooldownEnd(1) != cdBefore-500 {
		t.Fatalf("expected 500ms E cooldown refund on beam hit: before=%d after=%d", cdBefore, p1.CooldownEnd(1))
	}

	// Normal basic attack (370100) fires at 1.5x speed (1179) and refunds another 500ms on hit.
	_ = kurumiAdvanceTo(ar, fc, t1+600)
	tBasic := fc.Now().UnixMilli()
	cdBeforeBasic := p1.CooldownEnd(1)
	pktsBasic := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tBasic)
	var fireSpeed int16
	for _, pkt := range pktsBasic {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil && len(su.Fires) > 0 {
				fireSpeed = su.Fires[0].Speed
			}
		}
	}
	if fireSpeed != 1179 {
		t.Fatalf("expected 370100 basic speed 1179 (1.5x), got %d", fireSpeed)
	}
	_ = kurumiAdvanceTo(ar, fc, tBasic+400)
	if p1.CooldownEnd(1) != cdBeforeBasic-500 {
		t.Fatalf("expected 500ms E cooldown refund on 370100 basic hit: before=%d after=%d", cdBeforeBasic, p1.CooldownEnd(1))
	}

	// Wait until E CD finishes, cast 2nd E and hit p2 -> grants 370206.
	_ = kurumiAdvanceTo(ar, fc, p1.CooldownEnd(1)+20)
	tE2 := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 400, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tE2)
	_ = kurumiAdvanceTo(ar, fc, tE2+400)
	tB2 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tB2)
	if !p1.HasBuff(370206, tB2) || p1.HasBuff(370205, tB2) {
		t.Fatalf("expected combo buff 370206 (and 370205 removed) after 2nd E beam hit")
	}

	// Wait until E CD finishes (within 10s combo window), cast 3rd E -> grants 370207 + 370209.
	_ = kurumiAdvanceTo(ar, fc, p1.CooldownEnd(1)+20)
	tE3 := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 800, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tE3)
	if !p1.HasBuff(370207, tE3) || !p1.HasBuff(370209, tE3) {
		t.Fatalf("expected 370207 and 370209 active on 3rd E cast")
	}

	// Damage Kurumi first so we can verify 2.09 * iAttack heal on 3rd E beam hit.
	_ = kurumiAdvanceTo(ar, fc, tE3+400)
	tB3 := fc.Now().UnixMilli()
	p1.CommitHP(ar, pycompat.MustDecimal("1000"), p2, false, tB3)
	hpBefore := p1.HP
	pktsB3 := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tB3)
	if !p2.HasBuff(370221, tB3) {
		t.Fatalf("expected slow buff 370221 on target hit by 3rd E beam")
	}
	if p1.HP.Cmp(hpBefore) <= 0 {
		t.Fatalf("expected Kurumi healed on 3rd E beam hit: before=%s after=%s", hpBefore.String(), p1.HP.String())
	}
	var furySeen bool
	for _, pkt := range pktsB3 {
		if pkt.MsgID == protocol.MsgSBattleCombatText {
			if ct, err := arena.DecodeCombatText(pkt.Payload); err == nil && ct.TargetID == uint32(p2.ID) && ct.FuryFlag == 1 {
				furySeen = true
			}
		}
	}
	if !furySeen {
		t.Fatalf("expected FuryFlag=1 (critical display) on 3rd E beam hit")
	}
}

func TestKurumiSpaceFieldInterruptControlAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupKurumiArena(t, nil)
	now := fc.Now().UnixMilli()

	// 1. Cast Space and interrupt via control buff (type 66 silence) during 50ms ready windup.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if !p1.Blocked(ar, "attack", now) || p1.Speed(ar, now) != 0 {
		t.Fatalf("expected Kurumi blocked and speed=0 during Space windup")
	}
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 370306, SourceID: p2.ID}, now+20)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || r.IsReady() {
		t.Fatalf("expected Space ready interrupted by silence buff 370306")
	}
	pktsInt := ar.Step(now + 20)
	_ = pktsInt
	// Advance past 50ms windup: interrupted ready must NOT fire 370301.
	_ = kurumiAdvanceTo(ar, fc, now+200)
	if len(ar.ActiveProjectiles()) != 0 {
		t.Fatalf("expected interrupted Space windup not to launch projectile")
	}

	// 2. Wait for Space CD (30s), cast Space cleanly, let 370301 land at +750ms, then ShiftAll(+5000ms).
	_ = kurumiAdvanceTo(ar, fc, p1.CooldownEnd(2)+20)
	tCast := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), tCast)
	_ = kurumiAdvanceTo(ar, fc, tCast+760)
	tLand := fc.Now().UnixMilli()
	if !p2.HasBuff(370306, tLand) || !p2.HasBuff(370302, tLand) || !p2.HasBuff(370303, tLand) || !p2.HasBuff(370304, tLand) || !p2.HasBuff(370308, tLand) {
		t.Fatalf("expected Space field to silence (370306) and apply 370302/370303/370304/370308 to enemy")
	}

	// ShiftAll(+5000ms) while field is active: field must survive until tCast+750+3000+5000.
	const shiftMS = int64(5000)
	ar.ShiftAll(shiftMS)
	fc.Advance(time.Duration(shiftMS) * time.Millisecond)

	// Advance 1500ms after resume (still inside shifted 3000ms window): field must still re-apply buffs!
	_ = kurumiAdvanceTo(ar, fc, tLand+shiftMS+1500)
	tMid := fc.Now().UnixMilli()
	if !p2.HasBuff(370302, tMid) || !p2.HasBuff(370308, tMid) {
		t.Fatalf("expected Space field to remain active after ShiftAll(+5000ms) at %d", tMid)
	}

	// Advance past shifted field end -> field expires cleanly and visual 370307 is Removed.
	pktsEnd := kurumiAdvanceTo(ar, fc, tCast+750+3000+shiftMS+200)
	var removedCount, expiredCount int
	for _, pkt := range pktsEnd {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				removedCount += len(su.Removed)
				expiredCount += len(su.ExpiredBullets)
			}
		}
	}
	if removedCount == 0 || expiredCount == 0 {
		t.Fatalf("expected Space visual Removed (%d) and field ExpiredBullets (%d) after shifted expiry", removedCount, expiredCount)
	}
}

func TestKurumiCloneSpawnVisibilityWolfTauntEmpoweredBeamAndExplosion(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "kurumi-clone",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1095, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sKurumi, _ := cat.TankStats(10000095, 5, 0)
	sWolf, _ := cat.TankStats(10000040, 5, 0)
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Kurumi", TankID: 10000095, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sKurumi, Behavior: tanks.NewBehavior(10000095, cat),
	})
	wolf := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Wolf", TankID: 10000040, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 560, Y: 612},
		Stats: sWolf, Behavior: tanks.NewBehavior(10000040, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(wolf, now)
	wolf.MaxHP = pycompat.MustDecimal("20000")
	wolf.HP = pycompat.MustDecimal("20000")

	// Cast R (slot 10) at (500, 612), then watch clone spawn at +500ms without bogus S1560.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 500, DY: 612,
	}), now)
	spawnPkts := kurumiAdvanceTo(ar, fc, now+520)
	for _, pkt := range spawnPkts {
		if pkt.MsgID == protocol.MsgSBattleAttrSync {
			t.Fatalf("unexpected S1560 attribute sync packet on clone spawn")
		}
	}

	var clone *arena.TankActor
	for _, act := range ar.ActorsInOrder() {
		if act.IsSummon && act.OwnerID == p1.ID {
			clone = act
			break
		}
	}
	if clone == nil {
		t.Fatalf("expected Kurumi clone to spawn at +500ms")
	}
	if clone.NPCTemplateID != 370402 {
		t.Fatalf("expected clone.NPCTemplateID == 370402, got %d", clone.NPCTemplateID)
	}
	if clone.LastSpeed != 150 || clone.LastInterval != 1000 {
		t.Fatalf("expected clone LastSpeed=150, LastInterval=1000, got %d, %d", clone.LastSpeed, clone.LastInterval)
	}

	// Verify 200% incoming damage via LimitHit.
	hpBeforeHit := clone.HP
	_, _ = wolf.Damage(ar, clone, pycompat.MustDecimal("100"), arena.DamageOptions{
		School: combatmath.SchoolTrue,
	}, fc.Now().UnixMilli())
	dmgTaken, _ := pycompat.ParseDecimal("0")
	_ = ar.DecCtx.Sub(dmgTaken, hpBeforeHit, clone.HP)
	if dmgTaken.Cmp(pycompat.MustDecimal("200")) != 0 {
		t.Fatalf("expected clone to take 200%% true damage (200), got %s", dmgTaken.String())
	}

	// Cast E (slot 1) -> grants 370204 to clone, clone AI fires 370211 beam and refunds owner E CD!
	tE := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 400, DY: 612,
	}), tE)
	if !clone.HasBuff(370204, tE) {
		t.Fatalf("expected clone to receive 370204 when Kurumi casts E")
	}
	cdBeforeCloneBeam := p1.CooldownEnd(1)
	_ = kurumiAdvanceTo(ar, fc, tE+140)
	if clone.HasBuff(370204, fc.Now().UnixMilli()) {
		t.Fatalf("expected clone AI to fire 370211 beam and consume 370204")
	}
	if p1.CooldownEnd(1) != cdBeforeCloneBeam-500 {
		t.Fatalf("expected clone 370211 beam hit to refund 500ms of owner E CD: before=%d after=%d", cdBeforeCloneBeam, p1.CooldownEnd(1))
	}

	// Test clone self-visibility when owner Kurumi is dead: kill Kurumi, verify clone still attacks Wolf!
	p1.CommitHP(ar, pycompat.MustDecimal("0"), wolf, false, fc.Now().UnixMilli())
	if p1.Alive {
		t.Fatalf("expected Kurumi dead")
	}
	_ = ar.FlushPackets()
	afterDeathPkts := kurumiAdvanceTo(ar, fc, fc.Now().UnixMilli()+1200)
	var cloneFired, cloneDamagedWolf bool
	for _, pkt := range afterDeathPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				for _, f := range su.Fires {
					if f.Owner == uint32(clone.ID) && f.SkillTemplate == 370100 {
						cloneFired = true
					}
				}
			}
		}
		if pkt.MsgID == protocol.MsgSBattleCombatText {
			if ct, err := arena.DecodeCombatText(pkt.Payload); err == nil && ct.TargetID == uint32(wolf.ID) && ct.CreditID == uint32(clone.ID) && ct.DeltaHP < 0 {
				cloneDamagedWolf = true
			}
		}
	}
	if !cloneFired || !cloneDamagedWolf {
		t.Fatalf("expected clone to still see and attack Wolf while owner Kurumi is dead (fired=%v damaged=%v)", cloneFired, cloneDamagedWolf)
	}

	// Test Wolf taunt (slot 2 -> buff 314303) on KurumiClone: verify TauntMobile pull and TauntAttack.
	if mp, ok := clone.Behavior.(interface{ TauntMobile() bool }); !ok || !mp.TauntMobile() {
		t.Fatalf("expected kurumiCloneBehavior to implement TauntMobile() == true")
	}
	_ = kurumiAdvanceTo(ar, fc, fc.Now().UnixMilli()+1050)
	wolf.Position = geometry.IntPoint{X: 700, Y: 612}
	clone.Position = geometry.IntPoint{X: 520, Y: 612}
	tTaunt := fc.Now().UnixMilli()
	ar.HandleInput(wolf.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(clone.ID), DX: int16(clone.Position.X), DY: int16(clone.Position.Y),
	}), tTaunt)
	_ = ar.FlushPackets()
	tauntPkts := kurumiAdvanceTo(ar, fc, tTaunt+1050)
	if !clone.HasBuff(314303, fc.Now().UnixMilli()) {
		t.Fatalf("expected clone to be taunted by Wolf (314303)")
	}
	if clone.Position.X <= 520 {
		t.Fatalf("expected taunted clone (TauntMobile) to be pulled toward Wolf (X > 520), got X=%d", clone.Position.X)
	}
	var tauntFired, tauntDamagedWolf bool
	for _, pkt := range tauntPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				for _, f := range su.Fires {
					if f.Owner == uint32(clone.ID) && f.SkillTemplate == 370100 {
						tauntFired = true
					}
				}
			}
		}
		if pkt.MsgID == protocol.MsgSBattleCombatText {
			if ct, err := arena.DecodeCombatText(pkt.Payload); err == nil && ct.TargetID == uint32(wolf.ID) && ct.CreditID == uint32(clone.ID) && ct.DeltaHP < 0 {
				tauntDamagedWolf = true
			}
		}
	}
	if !tauntFired || !tauntDamagedWolf {
		t.Fatalf("expected taunted clone to execute TauntAttack against Wolf (fired=%v damaged=%v)", tauntFired, tauntDamagedWolf)
	}

	// Kill clone and verify explosion skill 370411 packet precedes HP=0/Removed and deals 2.07 * iAttack damage.
	wolfBeforeExplode := wolf.HP
	clone.Position = geometry.IntPoint{X: 520, Y: 612}
	wolf.Position = geometry.IntPoint{X: 560, Y: 612}
	tKill := fc.Now().UnixMilli()
	_ = ar.FlushPackets()
	clone.CommitHP(ar, pycompat.MustDecimal("0"), wolf, false, tKill)
	deathPkts := ar.FlushPackets()
	deathPkts = append(deathPkts, ar.Step(tKill)...)
	skillIdx, removedIdx := -1, -1
	for i, pkt := range deathPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				for _, sk := range su.Skills {
					if sk.SkillID == 370411 {
						skillIdx = i
					}
				}
				for _, rid := range su.Removed {
					if rid == uint32(clone.ID) {
						removedIdx = i
					}
				}
			}
		}
	}
	if skillIdx == -1 || removedIdx == -1 || skillIdx >= removedIdx {
		t.Fatalf("expected 370411 skill scene packet strictly before Removed packet (skillIdx=%d removedIdx=%d)", skillIdx, removedIdx)
	}
	if wolf.HP.Cmp(wolfBeforeExplode) >= 0 {
		t.Fatalf("expected clone death explosion (370411) to damage nearby Wolf")
	}
}
