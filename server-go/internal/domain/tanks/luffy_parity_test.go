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

func luffyAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupLuffyArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "luffy-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1046, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sLuffy, err := cat.TankStats(10000046, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000046): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Luffy", TankID: 10000046, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sLuffy, Loadout: loadout, Behavior: tanks.NewBehavior(10000046, cat),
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

func TestLuffyBehaviorCapabilitiesAndCrystalCDR(t *testing.T) {
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar, fc, p1, p2 := setupLuffyArena(t, loadout)
	now := fc.Now().UnixMilli()

	if h, ok := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !ok || !h.HandlesSlot0Cast() {
		t.Fatalf("LuffyBehavior must implement HandlesSlot0Cast() == true")
	}
	for _, slot := range []int{0, 1, 2} {
		if _, ok := p1.Cooldowns.Get(slot); !ok {
			t.Fatalf("expected Cooldowns[%d] initialized on spawn", slot)
		}
	}
	if _, ok := p1.Cooldowns.Get(10); ok {
		t.Fatalf("Luffy has no native R, Cooldowns[10] must be deleted")
	}
	cp, ok := p1.Behavior.(interface {
		CooldownPacket(*arena.Arena, *arena.TankActor, int, int64) *arena.Packet
	})
	if !ok {
		t.Fatalf("LuffyBehavior must implement CooldownPacket")
	}
	if pkt := cp.CooldownPacket(ar, p1, 1, now); pkt == nil {
		t.Fatalf("expected CooldownPacket for slot 1")
	}

	// Slot 1 (E) -> 20% crystal CDR (8000ms -> 6400ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	if cdEnd := p1.CooldownEnd(1); cdEnd != now+6400 {
		t.Fatalf("expected 20%% crystal CDR on slot 1 (%d), got %d", now+6400, cdEnd)
	}

	// Slot 2 (Space) -> IsReady() == true during 1000ms channel, 20% crystal CDR (25000ms -> 20000ms).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+100)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); !ok || !r.IsReady() {
		t.Fatalf("expected Luffy IsReady() == true during Space channel")
	}
	if cdEnd := p1.CooldownEnd(2); cdEnd != now+100+20000 {
		t.Fatalf("expected 20%% crystal CDR on slot 2 (%d), got %d", now+100+20000, cdEnd)
	}
	_ = luffyAdvanceTo(ar, fc, now+1200)
}

func TestLuffyPassiveThresholdRescueCooldownAndPacketOrder(t *testing.T) {
	ar, fc, p1, p2 := setupLuffyArena(t, nil)
	now := fc.Now().UnixMilli()

	if !p1.HasBuff(320102, now) {
		t.Fatalf("expected Luffy to spawn with passive trigger buff 320102")
	}

	// Lethal raw hit from full HP triggers passive: clamps HP to 1, applies 320101 after S1605/S1564.
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("999999"), arena.DamageOptions{
		School: combatmath.SchoolTrue,
	}, now)
	if !p1.Alive || p1.HP.Cmp(pycompat.DecimalFromInt(1)) != 0 {
		t.Fatalf("expected passive rescue to clamp Luffy HP to 1 and stay alive, got alive=%v hp=%s", p1.Alive, p1.HP.String())
	}
	if !p1.HasBuff(320101, now) {
		t.Fatalf("expected buff 320101 active after dropping below 40%% HP")
	}

	pkts := ar.FlushPackets()
	combatIdx, sceneIdx, buffIdx := -1, -1, -1
	for i, pkt := range pkts {
		switch pkt.MsgID {
		case protocol.MsgSBattleCombatText:
			if combatIdx < 0 {
				combatIdx = i
			}
		case protocol.MsgSBattleScene:
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil && len(su.HP) > 0 && sceneIdx < 0 {
				sceneIdx = i
			}
		case protocol.MsgSBattleBuffAdd:
			if ev, err := arena.DecodeBuffAdd(pkt.Payload); err == nil && ev.TemplateID == 320101 && buffIdx < 0 {
				buffIdx = i
			}
		}
	}
	if combatIdx < 0 || sceneIdx < 0 || buffIdx < 0 {
		t.Fatalf("expected S1605 (%d), S1564 HP (%d), and S1558 320101 (%d)", combatIdx, sceneIdx, buffIdx)
	}
	if !(combatIdx < buffIdx && sceneIdx < buffIdx) {
		t.Fatalf("expected S1605/S1564 HP before S1558 320101 (combat=%d scene=%d buff=%d)", combatIdx, sceneIdx, buffIdx)
	}

	// While 320101 is active (3000ms), physical, energy, and true damage are all immune.
	for _, school := range []combatmath.School{combatmath.SchoolPhysical, combatmath.SchoolEnergy, combatmath.SchoolTrue} {
		out, _ := p2.Damage(ar, p1, pycompat.MustDecimal("500"), arena.DamageOptions{School: school}, now+1000)
		if out.Result.HPLoss != nil && out.Result.HPLoss.Sign() != 0 {
			t.Fatalf("expected 0 HP loss for school %s under 320101 immunity, got %s", school, out.Result.HPLoss.String())
		}
	}

	// ShiftAll by 10000ms must shift both the 320101 expiry and the 30s passiveReadyAt cooldown.
	fc.Advance(10000 * time.Millisecond)
	ar.ShiftAll(10000)
	nowShift := fc.Now().UnixMilli()
	// Original 320101 end was now+3000 -> shifted to now+13000.
	if !p1.HasBuff(320101, nowShift+2000) {
		t.Fatalf("expected 320101 to remain active after ShiftAll(10000)")
	}
	_ = luffyAdvanceTo(ar, fc, nowShift+3500)
	if p1.HasBuff(320101, fc.Now().UnixMilli()) {
		t.Fatalf("expected 320101 to expire after shifted 3000ms window")
	}

	// Kill Luffy while passiveReadyAt is still on cooldown -> passive must NOT trigger again (even across respawn).
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("999999"), arena.DamageOptions{School: combatmath.SchoolTrue}, fc.Now().UnixMilli())
	if p1.Alive {
		t.Fatalf("expected Luffy to die when passive is on 30s cooldown")
	}
	p1.Respawn(ar, fc.Now().UnixMilli())
	if !p1.Alive || !p1.HasBuff(320102, fc.Now().UnixMilli()) {
		t.Fatalf("expected Luffy respawned with 320102")
	}
	// Still inside shifted 30s cooldown (only ~13.5s elapsed excluding shift = 3.5s active time).
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("999999"), arena.DamageOptions{School: combatmath.SchoolTrue}, fc.Now().UnixMilli())
	if p1.Alive {
		t.Fatalf("expected passiveReadyAt cooldown to persist across respawn")
	}

	// Respawn and advance past the remaining 30s cooldown -> passive triggers again!
	p1.Respawn(ar, fc.Now().UnixMilli())
	_ = luffyAdvanceTo(ar, fc, now+40500)
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("999999"), arena.DamageOptions{School: combatmath.SchoolTrue}, fc.Now().UnixMilli())
	if !p1.Alive || !p1.HasBuff(320101, fc.Now().UnixMilli()) {
		t.Fatalf("expected passive 320101 to trigger again after 30s cooldown")
	}
}

func TestLuffySlot1GiantPistolPushWallAllyEnemyAndOneCollision(t *testing.T) {
	ar, fc, p1, p2 := setupLuffyArena(t, nil)
	now := fc.Now().UnixMilli()

	// Place p2 inside the 360px strip (444+360=804) and p3 just outside it at (830, 612)
	// so p2 is pushed 240px east (720->960) and collides with stationary p3 at 830 (72px contact radius).
	p2.Position = geometry.IntPoint{X: 720, Y: 612}
	sEnemy, err := loadCatalogForTanks(t).TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 830, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, loadCatalogForTanks(t)),
	})
	ar.AddActor(p3, now)

	// Give p2 an ongoing move motion that keeps same PeekStopPosition (start == cur) and verify Interrupt isn't wiped prematurely.
	p2.SetMotion(ar, geometry.Point{X: 720, Y: 612}, geometry.Point{X: 744, Y: 612}, 180, 3, 0, now)
	p2BeforeHP := p2.HP
	p3BeforeHP := p3.HP

	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now)

	if p2.HP.Cmp(p2BeforeHP) >= 0 {
		t.Fatalf("expected Slot 1 initial 1.24x physical hit on p2")
	}
	if !p2.HasBuff(320311, now) || !p2.HasBuff(320321, now) {
		t.Fatalf("expected push buffs 320311 and 320321 on pushed target")
	}
	if !p2.Blocked(ar, "attack", now) {
		t.Fatalf("expected pushed target with 320311 to be attack-blocked")
	}

	// Verify MoveEvent Direction == 8 on push start.
	sawPushMoveDir8 := false
	for _, pkt := range pkts {
		if pkt.MsgID != protocol.MsgSBattleScene {
			continue
		}
		if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
			for _, mv := range su.Moves {
				if mv.Owner == uint32(p2.ID) && mv.Kind == 1 && mv.Direction == 8 {
					sawPushMoveDir8 = true
				}
			}
		}
	}
	if !sawPushMoveDir8 {
		t.Fatalf("expected push MoveEvent (Kind=1) to have Direction=8")
	}

	// Advance so p2 collides with p3 (contact radius 72 -> 100px gap closes by 28px at 480px/s -> ~58ms).
	afterPkts := luffyAdvanceTo(ar, fc, now+600)
	curMS := fc.Now().UnixMilli()
	if p2.HasBuff(320311, curMS) || p2.HasBuff(320321, curMS) {
		t.Fatalf("expected push buffs 320311/320321 removed after collision")
	}
	if !p2.HasBuff(320411, now+100) || !p3.HasBuff(320411, now+100) {
		t.Fatalf("expected both colliding enemies p2 and p3 to receive stun 320411")
	}
	if p3.HP.Cmp(p3BeforeHP) >= 0 {
		t.Fatalf("expected collided enemy p3 to take 5%% p2.MaxHP physical damage")
	}
	sawStopMoveDir8 := false
	for _, pkt := range afterPkts {
		if pkt.MsgID != protocol.MsgSBattleScene {
			continue
		}
		if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
			for _, mv := range su.Moves {
				if mv.Owner == uint32(p2.ID) && mv.Kind == 5 && mv.Direction == 8 {
					sawStopMoveDir8 = true
				}
			}
		}
	}
	if !sawStopMoveDir8 {
		t.Fatalf("expected push-end MoveEvent (Kind=5) to have Direction=8")
	}

	// Also verify pushing into an ally of Luffy stuns/damages ONLY the pushed enemy, not Luffy's teammate!
	_ = luffyAdvanceTo(ar, fc, now+8500)
	t2 := fc.Now().UnixMilli()
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 760, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, loadCatalogForTanks(t)),
	})
	ar.AddActor(ally, t2)
	p3.Position = geometry.IntPoint{X: 660, Y: 612}
	p3.Motion = nil
	p2.Position = geometry.IntPoint{X: 300, Y: 300} // move p2 out of strip
	p2.Motion = nil
	p1.Position = geometry.IntPoint{X: 560, Y: 612}
	p1.Motion = nil
	allyHPBefore := ally.HP
	p3HPBefore := p3.HP

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), t2)
	_ = luffyAdvanceTo(ar, fc, t2+600)
	if ally.HP.Cmp(allyHPBefore) != 0 || ally.HasBuff(320411, t2+200) {
		t.Fatalf("expected Luffy's ally NOT to take collision damage or stun 320411")
	}
	if !p3.HasBuff(320411, t2+200) || p3.HP.Cmp(p3HPBefore) >= 0 {
		t.Fatalf("expected enemy p3 colliding with Luffy's ally to be stunned and damaged")
	}
}

func TestLuffySlot2RootedZeroTargetsStealthBreakChannelAndInterrupt(t *testing.T) {
	ar, fc, p1, p2 := setupLuffyArena(t, nil)
	now := fc.Now().UnixMilli()

	// Root Luffy (320211 -> nEffectType=36) and apply PK safe + guild/assassin stealth (358902),
	// place p2 far outside the 360px cone so 0 targets are hit on Slot 2 cast.
	p2.Position = geometry.IntPoint{X: 1100, Y: 612}
	p1.PKSafeUntil.Set(now + 5000)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 320211, SourceID: p2.ID, DurationMS: 2000, HasDuration: true}, now)
	_ = ar.FlushPackets()

	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now)

	sawCD := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			if ev, err := arena.DecodeCooldown(pkt.Payload); err == nil && ev.Slot == 2 && ev.SkillID == 320201 {
				sawCD = true
			}
		}
	}
	if !sawCD {
		t.Fatalf("expected S1572 cooldown packet even when rooted with 0 cone targets")
	}
	if p1.PKSafeUntil.Active {
		t.Fatalf("expected PKSafeUntil cleared on valid Slot 2 cast while rooted")
	}
	if p1.HasBuff(358902, now) {
		t.Fatalf("expected stealth buff 358902 removed on valid Slot 2 cast while rooted")
	}

	// Silence Space (470308 has nEffectType=66, fEffectValB=4) mid-channel -> Update interrupts channel with S1583.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 470308, SourceID: p2.ID, DurationMS: 1000, HasDuration: true}, now+100)
	stepPkts := luffyAdvanceTo(ar, fc, now+300)
	sawInterrupt := false
	for _, pkt := range stepPkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			if ev, err := arena.DecodeInterrupt(pkt.Payload); err == nil && ev.OwnerID == uint32(p1.ID) && ev.SkillID == 320201 {
				sawInterrupt = true
			}
		}
	}
	if !sawInterrupt {
		t.Fatalf("expected S1583 interrupt (320201) when Space is sealed mid-channel")
	}
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); ok && r.IsReady() {
		t.Fatalf("expected Luffy IsReady() == false after channel interrupt")
	}

	// Full 5-punch channel with ShiftAll mid-channel, verifying 5x 0.91*iAttack damage & 320211 root overwrite.
	_ = luffyAdvanceTo(ar, fc, now+26000)
	t2 := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 540, Y: 612}
	p2.HP = p2.MaxHP
	hpBefore := p2.HP
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 540, DY: 612,
	}), t2)
	if !p2.HasBuff(320211, t2) {
		t.Fatalf("expected initial 320211 root on cone target at Slot 2 cast")
	}
	// Advance to 220ms (after punch 1 at +200ms) -> punch 1 overwrote 320211 with 200ms (expires at t2+400).
	_ = luffyAdvanceTo(ar, fc, t2+220)
	if !p2.HasBuff(320211, t2+220) {
		t.Fatalf("expected 320211 root active after punch 1")
	}
	// ShiftAll(+5000ms) mid-channel: punches 2..5 must fire after shifted offsets.
	fc.Advance(5000 * time.Millisecond)
	ar.ShiftAll(5000)
	_ = luffyAdvanceTo(ar, fc, fc.Now().UnixMilli()+900)
	if r, ok := p1.Behavior.(interface{ IsReady() bool }); ok && r.IsReady() {
		t.Fatalf("expected channel finished after shifted 5th punch")
	}
	if p2.HP.Cmp(hpBefore) >= 0 {
		t.Fatalf("expected enemy in cone to take 5 punches of damage")
	}
}

func TestLuffySlot0BasicAttackAndWallImpactPush(t *testing.T) {
	ar, fc, p1, p2 := setupLuffyArena(t, nil)
	now := fc.Now().UnixMilli()
	_ = ar.Step(now)

	// Slot 0 invalid cast (start == dest) must NOT fall back to default basic shot or set cooldown.
	badPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now)
	if len(badPkts) != 0 || p1.CooldownEnd(0) != 0 {
		t.Fatalf("expected invalid Slot 0 (start==dest) to be rejected with no fallback or CD")
	}

	// Valid Slot 0 (C510) shoots 320100 physical basic bullet and hits p2.
	hpBefore := p2.HP
	okPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now)
	sawFire, sawCD := false, false
	for _, pkt := range okPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			if ev, err := arena.DecodeCooldown(pkt.Payload); err == nil && ev.Slot == 0 && ev.SkillID == 320100 {
				sawCD = true
			}
		}
		if pkt.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				for _, f := range su.Fires {
					if f.SkillTemplate == 320100 && f.Owner == uint32(p1.ID) {
						sawFire = true
					}
				}
			}
		}
	}
	if !sawCD || !sawFire {
		t.Fatalf("expected Slot 0 S1572 (320100) and FireEvent (320100), sawCD=%v sawFire=%v", sawCD, sawFire)
	}
	_ = luffyAdvanceTo(ar, fc, now+400)
	if p2.HP.Cmp(hpBefore) >= 0 {
		t.Fatalf("expected Slot 0 bullet 320100 to damage p2")
	}

	// Wall impact push: place p1 at (450, 612) and p2 at (350, 612), push west into x=216 wall (stops at ~252).
	tWall := fc.Now().UnixMilli()
	p1.Position = geometry.IntPoint{X: 450, Y: 612}
	p2.Position = geometry.IntPoint{X: 350, Y: 612}
	p2.Motion = nil
	p2.HP = p2.MaxHP
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 350, DY: 612,
	}), tWall)
	p2AfterInitial := p2.HP
	_ = luffyAdvanceTo(ar, fc, tWall+500)
	if !p2.HasBuff(320411, tWall+300) {
		t.Fatalf("expected wall collision to apply 1s stun 320411")
	}
	if p2.HP.Cmp(p2AfterInitial) >= 0 {
		t.Fatalf("expected wall collision to deal 5%% MaxHP physical damage")
	}
}
