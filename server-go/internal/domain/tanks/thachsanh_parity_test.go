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

func setupThachSanhArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "thachsanh-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1063, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sTS, err := cat.TankStats(10000063, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000063): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "ThachSanh", TankID: 10000063, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sTS, Loadout: loadout, Behavior: tanks.NewBehavior(10000063, cat),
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

func TestThachSanhParityCrystalCDRAndRejectedSlot0(t *testing.T) {
	ar, fc, ts, _ := setupThachSanhArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := ts.Behavior.(*tanks.ThachSanhBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Rejected slot 0 (start == dest) must preserve stealth 358902.
	ts.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: ts.ID, DurationMS: 5000, HasDuration: true}, now)
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now)
	if !ts.HasBuff(358902, now) {
		t.Fatalf("expected rejected slot 0 cast to preserve stealth")
	}

	// Cast slot 1 (E): 8000ms * 0.8 = 6400ms crystal CDR.
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if ts.CooldownEnd(1)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on E (6400), got %d", ts.CooldownEnd(1)-now)
	}
	if pkt := beh.CooldownPacket(ar, ts, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}

func TestThachSanhSpaceArrowsPierceWalls(t *testing.T) {
	ar, fc, ts, enemy := setupThachSanhArena(t, nil)
	var wall geometry.Rect
	found := false
	for _, w := range ar.Map.Walls {
		if w.Right-w.Left <= 200 && w.Left > 200 && w.Right < float64(ar.Map.Width-200) {
			p1 := geometry.Point{X: w.Left - 80, Y: (w.Top + w.Bottom) / 2}
			p2 := geometry.Point{X: w.Right + 80, Y: (w.Top + w.Bottom) / 2}
			if _, hit := ar.Map.WallContact(p1, p2, 0, nil, false); hit {
				wall = w
				found = true
				break
			}
		}
	}
	if !found {
		t.Fatalf("no suitable wall found on map 101")
	}
	cy := int((wall.Top + wall.Bottom) / 2)
	ts.Position = geometry.IntPoint{X: int(wall.Left) - 80, Y: cy}
	enemy.Position = geometry.IntPoint{X: int(wall.Right) + 80, Y: cy}

	now := fc.Now().UnixMilli()
	initialHP := enemy.HP.String()

	// Normal basic attack (338100) must stop at the wall.
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for step := 0; step < 50; step++ {
		now += 20
		fc.Advance(20 * time.Millisecond)
		ar.Step(now)
	}
	if enemy.HP.String() != initialHP {
		t.Fatalf("expected normal basic attack to be blocked by wall, HP changed %s -> %s", initialHP, enemy.HP.String())
	}

	// Activate Space (338301 - Xuyen Tam Tien), then fire empowered basic attack (338311).
	now = fc.Now().UnixMilli()
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(ts.Position.X), DY: int16(ts.Position.Y),
	}), now)
	if !ts.HasBuff(338302, now) {
		t.Fatalf("expected Space buff 338302 to be active")
	}
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for step := 0; step < 50; step++ {
		now += 20
		fc.Advance(20 * time.Millisecond)
		ar.Step(now)
	}
	if enemy.HP.Cmp(enemy.MaxHP) >= 0 {
		t.Fatalf("expected Space arrow (338311) to pierce wall and damage enemy, HP=%s maxHP=%s", enemy.HP.String(), enemy.MaxHP.String())
	}
}

func TestThachSanhRewardOnlyTriggersOnHeroKills(t *testing.T) {
	ar, fc, ts, enemy := setupThachSanhArena(t, nil)
	now := fc.Now().UnixMilli()

	// Activate Space (338301) and put slot 10 (R) on cooldown.
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(ts.Position.X), DY: int16(ts.Position.Y),
	}), now)

	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	targets := []arena.TankActorConfig{
		{ID: 10, Name: "Turret", TankID: 10000019, TankLevel: 5, Camp: 2, IsNPC: true, IsMapObject: true, IsMapTurret: true, Position: geometry.IntPoint{X: 500, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat)},
		{ID: 11, Name: "Base", TankID: 10000019, TankLevel: 5, Camp: 2, IsNPC: true, IsMapObject: true, IsBase: true, Position: geometry.IntPoint{X: 500, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat)},
		{ID: 12, Name: "Summon", TankID: 10000019, TankLevel: 5, Camp: 2, IsSummon: true, OwnerID: 2, Position: geometry.IntPoint{X: 500, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat)},
		{ID: 13, Name: "PvEBoss", TankID: 10000019, TankLevel: 5, Camp: 2, IsNPC: true, Position: geometry.IntPoint{X: 500, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat)},
	}
	for _, cfg := range targets {
		ts.SetCooldown(10, 338101, now+8000)
		act := arena.NewTankActor(cfg)
		act.HP = pycompat.DecimalFromInt(1)
		ar.AddActor(act, now)
		ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: ar.SceneID, Slot: 0, DX: int16(act.Position.X), DY: int16(act.Position.Y),
		}), now)
		for step := 0; step < 50; step++ {
			now += 20
			fc.Advance(20 * time.Millisecond)
			ar.Step(now)
		}
		if act.Alive {
			t.Fatalf("expected target %s to die", cfg.Name)
		}
		// Intentional Group 1 bugfix over Python: non-hero kills (turrets, bases, summons, NPCs) do not trigger _reward.
		if ts.HasBuff(338421, now) || ts.HasBuff(338405, now) || ts.HasBuff(338406, now) || ts.CooldownEnd(10) == 0 {
			t.Fatalf("expected killing %s NOT to trigger ThachSanh reward (Group 1 bugfix)", cfg.Name)
		}
	}

	// Eligible target: enemy tank (grants 1 stack of 338421, resets R, and extends Space by +5s).
	ts.SetCooldown(10, 338101, now+8000)
	bSpace, _ := ts.BuffByTemplate(338302, now)
	beforeEnd := bSpace.End.AtMS
	enemy.HP = pycompat.DecimalFromInt(1)
	enemy.Position = geometry.IntPoint{X: 500, Y: 612}
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for step := 0; step < 50; step++ {
		now += 20
		fc.Advance(20 * time.Millisecond)
		ar.Step(now)
	}
	if enemy.Alive {
		t.Fatalf("expected enemy tank to die")
	}
	if ts.CooldownEnd(10) != 0 {
		t.Fatalf("expected killing enemy tank to reset slot 10 cooldown")
	}
	bSpaceAfter, ok := ts.BuffByTemplate(338302, now)
	if !ok || bSpaceAfter.End.AtMS != beforeEnd+5000 {
		t.Fatalf("expected Space buff 338302 extended by +5000ms (%d -> %d), got %+v", beforeEnd, beforeEnd+5000, bSpaceAfter)
	}
	bCrit, ok := ts.BuffByTemplate(338421, now)
	if !ok || bCrit.Stacks != 1 {
		t.Fatalf("expected 1 stack of 338421 after 1 hero kill, got %+v", bCrit)
	}
}

type thachSanhWaterWallStub struct {
	arena.BaseBehavior
	rects []geometry.Rect
}

func (w *thachSanhWaterWallStub) WaterWallRects(_ int64) []geometry.Rect {
	return w.rects
}

type thachSanhAbsorberStub struct {
	arena.BaseBehavior
	radius float64
}

func (ab *thachSanhAbsorberStub) AbsorbProjectile(_ *arena.Arena, self *arena.TankActor, _ *arena.FlightProjectile, start, end geometry.Point, prevMS, nowMS int64) bool {
	_, hit := geometry.CircleContact(start, end, self.PositionAt(prevMS), self.PositionAt(nowMS), ab.radius)
	return hit
}

func thachSanhCountSlotCD(pkts []arena.Packet, owner uint32, slot uint8) (s1572, s1579 int) {
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldown {
			if ev, err := arena.DecodeCooldown(p.Payload); err == nil && ev.OwnerID == owner && ev.Slot == slot {
				s1572++
			}
		} else if p.MsgID == protocol.MsgSBattleCooldownChg && len(p.Payload) >= 5 && p.Payload[4] == slot {
			s1579++
		}
	}
	return s1572, s1579
}

func TestThachSanhNoDuplicateCooldownOrRollMoveEvents(t *testing.T) {
	ar, fc, ts, enemy := setupThachSanhArena(t, nil)
	now := fc.Now().UnixMilli()
	_ = ar.FlushPackets()

	// Slot 0 cast via C510: exactly one S1572 for slot 0.
	pkts := ar.HandleInput(ts.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(ts.Position.X),
		SY:      int16(ts.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), now)
	if s1572, _ := thachSanhCountSlotCD(pkts, uint32(ts.ID), 0); s1572 != 1 {
		t.Fatalf("slot 0 C510 emitted %d S1572 packets, want 1", s1572)
	}

	// Slot 1 cast via C503: exactly one S1572 for slot 1.
	pkts = ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	if s1572, _ := thachSanhCountSlotCD(pkts, uint32(ts.ID), 1); s1572 != 1 {
		t.Fatalf("slot 1 C503 emitted %d S1572 packets, want 1", s1572)
	}

	// Slot 2 (Space) cast via C503: 1x S1572 for slot 2, plus 1x S1579 + 1x S1572 for slot 0 (ID==1).
	pkts = ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(ts.Position.X), DY: int16(ts.Position.Y),
	}), now)
	if s1572, _ := thachSanhCountSlotCD(pkts, uint32(ts.ID), 2); s1572 != 1 {
		t.Fatalf("slot 2 C503 emitted %d S1572 packets for slot 2, want 1", s1572)
	}
	if s0, c0 := thachSanhCountSlotCD(pkts, uint32(ts.ID), 0); s0 != 1 || c0 != 1 {
		t.Fatalf("Space slot 0 switch emitted S1572=%d S1579=%d, want 1 and 1", s0, c0)
	}

	// Slot 10 (R) cast via C503: 1x S1572 for slot 10, 1x S1572 for slot 1 reset, and 1x MoveEvent(Kind=4, Dir=8).
	pkts = ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), now)
	if s10, _ := thachSanhCountSlotCD(pkts, uint32(ts.ID), 10); s10 != 1 {
		t.Fatalf("slot 10 C503 emitted %d S1572 packets for slot 10, want 1", s10)
	}
	if s1, _ := thachSanhCountSlotCD(pkts, uint32(ts.ID), 1); s1 != 1 {
		t.Fatalf("slot 10 E-reset emitted %d S1572 packets for slot 1, want 1", s1)
	}
	var rollMoves []arena.MoveEvent
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
				for _, m := range su.Moves {
					if m.Owner == uint32(ts.ID) {
						rollMoves = append(rollMoves, m)
					}
				}
			}
		}
	}
	if len(rollMoves) != 1 || rollMoves[0].Kind != 4 || rollMoves[0].Direction != 8 || rollMoves[0].Speed != 720 {
		t.Fatalf("expected exactly 1 roll MoveEvent(Kind=4, Dir=8, Speed=720), got %+v", rollMoves)
	}
}

func TestThachSanhCrystalCritAndVampNoDoubleDip(t *testing.T) {
	// Crystal: +100% crit chance (AttrType 27) and +20% basic lifesteal (AttrType 28).
	ar, fc, ts, enemy := setupThachSanhArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{
			{AttrType: 27, ValueType: 2, Value: "1.0"},
			{AttrType: 28, ValueType: 2, Value: "0.2"},
		},
	})
	now := fc.Now().UnixMilli()
	ts.HP = pycompat.DecimalFromInt(500)
	hpBefore := ts.HP.Text('f')
	enemyBefore := enemy.HP.Text('f')

	ar.HandleInput(ts.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(ts.Position.X),
		SY:      int16(ts.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), now)
	for step := 0; step < 30; step++ {
		now += 20
		fc.Advance(20 * time.Millisecond)
		ar.Step(now)
	}

	// Compute expected single 1.5x crit (no second crystal crit) and single 0.2x lifesteal (no double crystal vamp).
	var enemyBeforeDec, hpBeforeDec, dmgDealt, expectedHeal apd.Decimal
	_, _, _ = enemyBeforeDec.SetString(enemyBefore)
	_, _, _ = hpBeforeDec.SetString(hpBefore)
	_ = ar.DecCtx.Sub(&dmgDealt, &enemyBeforeDec, enemy.HP)
	if dmgDealt.Sign() <= 0 {
		t.Fatalf("expected basic attack to damage enemy")
	}
	_ = ar.DecCtx.Mul(&expectedHeal, &dmgDealt, pycompat.MustDecimal("0.2"))
	var actualHeal apd.Decimal
	_ = ar.DecCtx.Sub(&actualHeal, ts.HP, &hpBeforeDec)
	// Expected heal is quantized to 0.001; if crystal vamp were doubled (0.4x), actualHeal would be ~2x expectedHeal.
	var diff apd.Decimal
	_ = ar.DecCtx.Sub(&diff, &actualHeal, &expectedHeal)
	if diff.Abs(&diff); diff.Cmp(pycompat.MustDecimal("0.01")) > 0 {
		t.Fatalf("expected single 20%% basic vamp (~%s), got %s (dmgDealt=%s)", expectedHeal.Text('f'), actualHeal.Text('f'), dmgDealt.Text('f'))
	}
}

func TestThachSanhECapSlowSpaceLifecycleRStunCleanseAndShiftAll(t *testing.T) {
	ar, fc, ts, enemy := setupThachSanhArena(t, nil)
	now := fc.Now().UnixMilli()

	// Point-blank E cast so all 5 fanned arrows hit enemy -> raw capped at 2.25 * power.
	enemy.Position = geometry.IntPoint{X: 460, Y: 612}
	enemy.MaxHP = pycompat.DecimalFromInt(50000)
	enemy.HP = pycompat.DecimalFromInt(50000)
	power := ts.CombatStat(ar, "iAttack", now)
	rawCap := new(apd.Decimal)
	_ = ar.DecCtx.Mul(rawCap, power, pycompat.MustDecimal("2.25"))
	expectedOut, _ := ar.Calc.DamageAmount(combatmath.DamageInput{
		Raw:             rawCap,
		School:          combatmath.SchoolPhysical,
		Armor:           enemy.CombatStat(ar, "iArmor", now),
		PenetrationFlat: ts.CombatStat(ar, "iCentesis", now),
	})

	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for step := 0; step < 30; step++ {
		now += 20
		fc.Advance(20 * time.Millisecond)
		ar.Step(now)
	}
	var actualLoss apd.Decimal
	_ = ar.DecCtx.Sub(&actualLoss, pycompat.DecimalFromInt(50000), enemy.HP)
	if actualLoss.Cmp(expectedOut) != 0 {
		t.Fatalf("expected E 5-arrow total damage capped at 2.25*power (%s), got %s", expectedOut.Text('f'), actualLoss.Text('f'))
	}
	if !enemy.HasBuff(338202, now) {
		t.Fatalf("expected E slow buff 338202 on enemy")
	}

	// Space cast heals 25% MaxHP and activates 338302..338306; ShiftAll(2000) shifts expiry cleanly.
	ts.HP = pycompat.DecimalFromInt(100)
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(ts.Position.X), DY: int16(ts.Position.Y),
	}), now)
	if ts.HP.Cmp(pycompat.DecimalFromInt(100)) <= 0 {
		t.Fatalf("expected Space cast to heal 25%% MaxHP, HP=%s", ts.HP.Text('f'))
	}
	bSpace, ok := ts.BuffByTemplate(338302, now)
	if !ok {
		t.Fatalf("expected 338302 active")
	}
	origSpaceEnd := bSpace.End.AtMS
	ar.ShiftAll(2000)
	now += 2000
	fc.Advance(2000 * time.Millisecond)
	bSpaceShifted, ok := ts.BuffByTemplate(338302, now)
	if !ok || bSpaceShifted.End.AtMS != origSpaceEnd+2000 {
		t.Fatalf("expected ShiftAll(2000) to shift 338302 end to %d, got %+v", origSpaceEnd+2000, bSpaceShifted)
	}

	// Apply stun (371232 / effect 30, iAspect=-1) and slow (338202) while E is on CD; cast R (slot 10) during stun.
	ts.ApplyBuff(ar, arena.BuffSpec{TemplateID: 371232, SourceID: enemy.ID, EffectType: 30, Harmful: true, DurationMS: 2000, HasDuration: true}, now)
	ts.ApplyBuff(ar, arena.BuffSpec{TemplateID: 338202, SourceID: enemy.ID, Harmful: true}, now)
	if !ts.Blocked(ar, "attack", now) {
		t.Fatalf("expected stun to block normal attacks")
	}
	_ = ar.FlushPackets()
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), now)
	if ts.HasBuff(371232, now) || ts.HasBuff(338202, now) {
		t.Fatalf("expected R cast to cleanse stun/slow")
	}
	if ts.CooldownEnd(1) != 0 {
		t.Fatalf("expected R cast to reset E cooldown")
	}
	if !ts.HasBuff(338103, now) || !ts.HasBuff(338104, now) || !ts.HasBuff(338105, now) || !ts.HasBuff(338106, now) {
		t.Fatalf("expected R roll buffs 338103..338106 to be active")
	}
	// Roll blocks basic attacks and movement until roll finishes; expires 338106 on completion.
	if !ts.Blocked(ar, "attack", now) || !ts.Blocked(ar, "move", now) {
		t.Fatalf("expected active roll to block attack and move")
	}
	for step := 0; step < 30; step++ {
		now += 20
		fc.Advance(20 * time.Millisecond)
		ar.Step(now)
	}
	if ts.HasBuff(338106, now) || ts.Blocked(ar, "attack", now) {
		t.Fatalf("expected roll completion to clear 338106 and unblock actor")
	}
}

func TestThachSanhWaterWallAquamanAbsorbAndBorrowedE(t *testing.T) {
	ar, fc, ts, enemy := setupThachSanhArena(t, nil)
	cat := loadCatalogForTanks(t)
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	now := fc.Now().UnixMilli()

	// 1. Water wall blocks piercing Space arrow (338311).
	wallOwner := arena.NewTankActor(arena.TankActorConfig{
		ID: 20, Name: "WaterStub", TankID: 10000019, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 100, Y: 100}, Stats: sEnemy,
		Behavior: &thachSanhWaterWallStub{rects: []geometry.Rect{{Left: 490, Top: 560, Right: 510, Bottom: 660}}},
	})
	ar.AddActor(wallOwner, now)
	enemy.Position = geometry.IntPoint{X: 560, Y: 612}
	enemyHP := enemy.HP.Text('f')

	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(ts.Position.X), DY: int16(ts.Position.Y),
	}), now)
	_ = ar.FlushPackets()
	var pkts []arena.Packet
	pkts = append(pkts, ar.HandleInput(ts.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(ts.Position.X), SY: int16(ts.Position.Y),
		DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)...)
	for step := 0; step < 30; step++ {
		now += 20
		fc.Advance(20 * time.Millisecond)
		pkts = append(pkts, ar.Step(now)...)
	}
	if enemy.HP.Text('f') != enemyHP {
		t.Fatalf("expected water wall to block Space arrow 338311, enemy HP changed %s -> %s", enemyHP, enemy.HP.Text('f'))
	}
	expiredFound := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil && len(su.ExpiredBullets) > 0 {
				expiredFound = true
			}
		}
	}
	if !expiredFound {
		t.Fatalf("expected water-wall-blocked 338311 to emit ExpiredBullets")
	}

	// 2. Aquaman dash shield (96px radius) absorbs 338311 in open space (outside 36px TankContactRadius).
	ar.RemoveActor(wallOwner.ID)
	absorber := arena.NewTankActor(arena.TankActorConfig{
		ID: 21, Name: "AquamanStub", TankID: 10000110, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 500, Y: 680}, Stats: sEnemy, // 68px from y=612: inside 96px absorb, outside 36px contact!
		Behavior: &thachSanhAbsorberStub{radius: 96},
	})
	ar.AddActor(absorber, now)
	ts.SetCooldown(0, 338311, 0)
	_ = ar.FlushPackets()
	ar.HandleInput(ts.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(ts.Position.X), SY: int16(ts.Position.Y),
		DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for step := 0; step < 30; step++ {
		now += 20
		fc.Advance(20 * time.Millisecond)
		ar.Step(now)
	}
	if enemy.HP.Text('f') != enemyHP {
		t.Fatalf("expected Aquaman open-space 96px shield to absorb 338311 before reaching enemy")
	}

	// 3. Kakashi borrowing ThachSanh E (10000063): SetBorrowedMode(true) suppresses _reward (338421) and direct slot 1 S1572.
	ar2, fc2, ts2, victim := setupThachSanhArena(t, nil)
	now2 := fc2.Now().UnixMilli()
	sKak, err := cat.TankStats(10000055, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000055): %v", err)
	}
	kakashi := arena.NewTankActor(arena.TankActorConfig{
		ID: 30, AcctID: 1030, Name: "Kakashi", TankID: 10000055, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sKak, Behavior: tanks.NewBehavior(10000055, cat),
	})
	ar2.AddActor(kakashi, now2)
	victim.HP = pycompat.DecimalFromInt(1)
	victim.Position = geometry.IntPoint{X: 520, Y: 612}

	// Copy ThachSanh E (slot 1 targeting ts2).
	ar2.HandleInput(kakashi.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, TargetID: uint32(ts2.ID), Slot: 1, DX: int16(ts2.Position.X), DY: int16(ts2.Position.Y),
	}), now2)
	// Cast copied ThachSanh E at low-HP victim.
	ar2.HandleInput(kakashi.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: int16(victim.Position.X), DY: int16(victim.Position.Y),
	}), now2)
	for step := 0; step < 30; step++ {
		now2 += 20
		fc2.Advance(20 * time.Millisecond)
		ar2.Step(now2)
	}
	if victim.Alive {
		t.Fatalf("expected Kakashi borrowed ThachSanh E to kill 1HP enemy")
	}
	if kakashi.HasBuff(338421, now2) {
		t.Fatalf("expected borrowed ThachSanh E NOT to grant _reward buff 338421 to Kakashi")
	}
	if _, ok := ts2.Behavior.(arena.BorrowableBehavior); !ok {
		t.Fatalf("expected ThachSanhBehavior to implement arena.BorrowableBehavior")
	}
}
