package tanks_test

import (
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

type optimusAreaOnlyBehavior struct {
	arena.BaseBehavior
}

func (optimusAreaOnlyBehavior) IsUntargetable(_ *arena.Arena, _ *arena.TankActor, _ int64) bool {
	return true
}

func (optimusAreaOnlyBehavior) AreaTargetableWhileUntargetable(_ *arena.Arena, _ *arena.TankActor, _ int64) bool {
	return true
}

func (optimusAreaOnlyBehavior) IsAreaTargetable(_ *arena.Arena, _ *arena.TankActor, _ int64) bool {
	return true
}

type optimusAreaImmuneBehavior struct {
	arena.BaseBehavior
}

func (optimusAreaImmuneBehavior) IsUntargetable(_ *arena.Arena, _ *arena.TankActor, _ int64) bool {
	return false
}

func (optimusAreaImmuneBehavior) IsAreaTargetable(_ *arena.Arena, _ *arena.TankActor, _ int64) bool {
	return false
}

func setupOptimusArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "optimus-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1062, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sOpt, err := cat.TankStats(10000062, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000062): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Optimus", TankID: 10000062, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sOpt, Loadout: loadout, Behavior: tanks.NewBehavior(10000062, cat),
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

func TestOptimusParityCooldownAndStealthAoE(t *testing.T) {
	ar, fc, opt, enemy := setupOptimusArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := opt.Behavior.(*tanks.OptimusBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Cast R (slot 10) onto stealthed enemy
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 390201, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore := enemy.HP.String()
	ar.HandleInput(opt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	if opt.CooldownEnd(10)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on R cooldown (6400), got %d", opt.CooldownEnd(10)-now)
	}
	mulanAdvanceTo(ar, fc, now+600)
	if enemy.HP.String() == hpBefore {
		t.Fatalf("expected Optimus sword land AoE to hit stealthed enemy, HP stayed %s", hpBefore)
	}
	if pkt := beh.CooldownPacket(ar, opt, 0, fc.Now().UnixMilli()); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 0")
	}
}

func optimusHasCooldownChg(pkts []arena.Packet, slot uint8, skillID uint32) bool {
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldownChg {
			if info, err := arena.DecodeCooldownChg(p.Payload); err == nil && info.Slot == slot && info.SkillID == skillID {
				return true
			}
		}
	}
	return false
}

func optimusHasCooldown(pkts []arena.Packet, ownerID uint32, slot uint8, skillID uint32) bool {
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleCooldown {
			if ev, err := arena.DecodeCooldown(p.Payload); err == nil && ev.OwnerID == ownerID && ev.Slot == slot && ev.SkillID == skillID {
				return true
			}
		}
	}
	return false
}

func optimusMoveEventsFor(pkts []arena.Packet, ownerID uint32) []arena.MoveEvent {
	var out []arena.MoveEvent
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		su, err := arena.DecodeSceneUpdate(p.Payload)
		if err != nil {
			continue
		}
		for _, mv := range su.Moves {
			if mv.Owner == ownerID {
				out = append(out, mv)
			}
		}
	}
	return out
}

func TestOptimusParityPassiveRageCoreBurstAndShiftAll(t *testing.T) {
	ar, fc, opt, enemy := setupOptimusArena(t, nil)
	now := fc.Now().UnixMilli()

	// Spawn applies passive buffs 8190101..8190107, MP=0.
	for tmpl := 8190101; tmpl <= 8190107; tmpl++ {
		if !opt.HasBuff(tmpl, now) {
			t.Fatalf("expected passive buff %d on spawn", tmpl)
		}
	}

	// Taking HP loss grants +5 MP (on_damage), scaling speed & fire interval & dmg reduction.
	_, _ = enemy.Damage(ar, opt, pycompat.MustDecimal("100"), arena.DamageOptions{School: "true"}, now)
	if opt.MP != 5 {
		t.Fatalf("expected MP=5 after taking damage, got %d", opt.MP)
	}

	// Verify 600ms rage decay (-5 MP) and that 357402 stasis does NOT block _resource while NoelBoxID does.
	opt.MP = 20
	opt.ApplyBuff(ar, arena.BuffSpec{TemplateID: 357402, SourceID: enemy.ID, DurationMS: 2000, HasDuration: true}, now)
	mulanAdvanceTo(ar, fc, now+600)
	if opt.MP != 15 {
		t.Fatalf("expected 357402 exile stasis NOT to block rage decay (20->15), got %d", opt.MP)
	}
	opt.RemoveBuffByTemplate(ar, 357402, now+600)

	opt.NoelBoxID = 999
	mulanAdvanceTo(ar, fc, now+1200)
	if opt.MP != 15 {
		t.Fatalf("expected NoelBoxID!=0 to block rage decay (stay 15), got %d", opt.MP)
	}
	opt.NoelBoxID = 0

	// Check Decimal bankers rounding for Speed bonus: with MP=10 and iSpeed=180, 180*0.5*10/200 = 4.5 -> round=4.
	opt.MP = 10
	opt.Stats["iSpeed"] = "180"
	if got := opt.Speed(ar, now+1200); got != 184 {
		t.Fatalf("expected Speed with MP=10, iSpeed=180 to be 184 (bankers round 4.5->4), got %v", got)
	}

	// Basic attack hit triggers +5 MP and 10% current HP true damage core burst (buff 8190113, 6000ms lock).
	t1 := fc.Now().UnixMilli()
	opt.MP = 0
	enemy.HP = pycompat.MustDecimal("2000")
	ar.HandleInput(opt.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(opt.Position.X),
		SY:      int16(opt.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), t1)
	mulanAdvanceTo(ar, fc, t1+200)
	if !enemy.HasBuff(8190113, t1+200) {
		t.Fatalf("expected basic bullet hit to trigger core burst buff 8190113")
	}
	if opt.MP != 5 {
		t.Fatalf("expected basic hit to grant +5 MP, got %d", opt.MP)
	}
	hpAfterFirst := enemy.HP.String()

	// Pause/ShiftAll by +10000ms: 6000ms core-burst procLock MUST shift with ShiftAll so a 2nd hit at t1+1000+10000 does NOT re-proc!
	ar.ShiftAll(10000)
	fc.Advance(10000 * time.Millisecond)
	t2 := fc.Now().UnixMilli()
	// Ensure 8190113 was shifted too and core burst lock in procLocks was shifted.
	if !enemy.HasBuff(8190113, t2) {
		t.Fatalf("expected 8190113 to remain active after ShiftAll")
	}
	// Fire again after fire interval (1000ms): only bullet damage applies, NOT 10% core burst.
	enemy.HP = pycompat.MustDecimal("2000")
	opt.SetCooldown(0, 819010, t2)
	ar.HandleInput(opt.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(opt.Position.X),
		SY:      int16(opt.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), t2)
	mulanAdvanceTo(ar, fc, t2+200)
	// First hit did bullet (203.250) + 200 true damage; second hit with lock shifted must do only bullet damage (firstLoss - 200).
	firstLoss := new(apd.Decimal)
	_ = ar.DecCtx.Sub(firstLoss, pycompat.MustDecimal("2000"), pycompat.MustDecimal(hpAfterFirst))
	secondLoss := new(apd.Decimal)
	_ = ar.DecCtx.Sub(secondLoss, pycompat.MustDecimal("2000"), enemy.HP)
	wantSecondLoss := new(apd.Decimal)
	_ = ar.DecCtx.Sub(wantSecondLoss, firstLoss, pycompat.MustDecimal("200"))
	if secondLoss.Cmp(wantSecondLoss) != 0 {
		t.Fatalf("expected ShiftAll to preserve 6s procLock (no core burst re-proc), firstLoss=%s secondLoss=%s wantSecondLoss=%s", firstLoss.String(), secondLoss.String(), wantSecondLoss.String())
	}
}

func TestOptimusParitySwordAreaTargetableAndDashMoveEvent(t *testing.T) {
	ar, fc, opt, enemy := setupOptimusArena(t, nil)
	cat := loadCatalogForTanks(t)
	sOther, _ := cat.TankStats(10000019, 5, 0)

	// Add an ally (camp 1), an area-only targetable enemy (untarg=true, area=true), and an area-immune enemy (untarg=false, area=false).
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sOther, Behavior: &arena.BaseBehavior{},
	})
	areaOnlyEnemy := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "AreaOnly", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sOther, Behavior: &optimusAreaOnlyBehavior{},
	})
	areaImmuneEnemy := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, AcctID: 1005, Name: "AreaImmune", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sOther, Behavior: &optimusAreaImmuneBehavior{},
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(ally, now)
	ar.AddActor(areaOnlyEnemy, now)
	ar.AddActor(areaImmuneEnemy, now)

	// Cast R (slot 10) at (600, 612).
	areaOnlyBefore := areaOnlyEnemy.HP.String()
	areaImmuneBefore := areaImmuneEnemy.HP.String()
	ar.HandleInput(opt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), now)

	// Advance past landing (now + 500): sword lands -> AoE uses IsAreaTargetable!
	mulanAdvanceTo(ar, fc, now+500)
	if areaOnlyEnemy.HP.String() == areaOnlyBefore {
		t.Fatalf("expected sword land AoE to hit IsAreaTargetable enemy (even if IsUntargetable=true)")
	}
	if areaImmuneEnemy.HP.String() != areaImmuneBefore {
		t.Fatalf("expected sword land AoE to skip !IsAreaTargetable enemy (even if IsUntargetable=false)")
	}
	if !ally.HasBuff(8190422, now+500) {
		t.Fatalf("expected ally in sword area to receive 8190422")
	}
	_ = enemy

	// Move Optimus within 192 of (600, 612) -> actually test at next 500ms tick (now+1000) via position, or cast E toward sword!
	// Place enemy at (520, 612) in dash path and cast E (slot 1) toward (600, 612).
	t1 := fc.Now().UnixMilli()
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	enemyHPBefore := enemy.HP.String()
	pkts := ar.HandleInput(opt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), t1)

	// Exactly ONE MoveEvent for opt with Kind=3, Speed=960, and destination=(600, 612)!
	mvs := optimusMoveEventsFor(pkts, uint32(opt.ID))
	if len(mvs) != 1 || mvs[0].Kind != 3 || mvs[0].Speed != 960 || mvs[0].X != 600 || mvs[0].Y != 612 {
		t.Fatalf("expected exactly 1 dash MoveEvent to (600,612) kind=3 speed=960, got %+v", mvs)
	}
	if !opt.HasBuff(8190215, t1) || !opt.HasBuff(8190221, t1) {
		t.Fatalf("expected unstoppable 8190215 and dash collision 8190221")
	}

	// Advance dash to completion -> hits enemy (8190222) and grants 8190421 to Optimus inside sword area at t1+500.
	mulanAdvanceTo(ar, fc, t1+500)
	if enemy.HP.String() == enemyHPBefore || !enemy.HasBuff(8190222, t1+500) {
		t.Fatalf("expected dash to hit enemy and apply 8190222")
	}
	if !opt.HasBuff(8190421, t1+500) {
		t.Fatalf("expected Optimus in own sword area to receive 8190421")
	}

	// Sword expires at now + 2500 -> buffs end cleanly.
	mulanAdvanceTo(ar, fc, now+2600)
	if opt.HasBuff(8190421, now+2600) {
		t.Fatalf("expected 8190421 to expire after sword duration")
	}
}

func TestOptimusParitySpaceFormSwingS1579AndDeathEndForm(t *testing.T) {
	ar, fc, opt, enemy := setupOptimusArena(t, nil)
	cat := loadCatalogForTanks(t)
	sOther, _ := cat.TankStats(10000019, 5, 0)
	areaOnly := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "AreaOnly", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: sOther, Behavior: &optimusAreaOnlyBehavior{},
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(areaOnly, now)

	// Cannot cast Space (slot 2) below 100 MP.
	ar.HandleInput(opt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now)
	if opt.HasBuff(8190311, now) {
		t.Fatalf("expected Space cast to fail when MP < 100")
	}

	// Grant 120 MP and cast Space (slot 2).
	opt.MP = 120
	areaOnlyBefore := areaOnly.HP.String()
	pkts := ar.HandleInput(opt.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now)

	if opt.MP != 70 { // 120 - 100 + 25 (enemy) + 25 (areaOnly) -> clamped? Wait: two hits = +50 -> 70!
		t.Fatalf("expected MP=70 (120 - 100 + 25*2 hits), got %d", opt.MP)
	}
	if areaOnly.HP.String() == areaOnlyBefore {
		t.Fatalf("expected Space burst to hit IsAreaTargetable enemy")
	}
	if !opt.HasBuff(8190311, now) || !opt.HasBuff(8190312, now) || !opt.HasBuff(8190315, now) || !opt.HasBuff(8190316, now) {
		t.Fatalf("expected Space transform buffs 8190311/8190312/8190315/8190316")
	}
	if !enemy.HasBuff(8190313, now) || !enemy.HasBuff(8190317, now) {
		t.Fatalf("expected Space enemy debuffs 8190313/8190317")
	}
	if !optimusHasCooldownChg(pkts, 0, 819012) {
		t.Fatalf("expected S1579 slot 0 update to 819012 on Space transform")
	}
	if !optimusHasCooldown(pkts, uint32(opt.ID), 2, 819031) {
		t.Fatalf("expected S1572 for slot 2 on Space transform")
	}

	// Slot 2 is sealed while in form.
	if !opt.SkillSealed(ar, 2, now) {
		t.Fatalf("expected slot 2 sealed during Space form via 8190316")
	}

	// Melee slot 0 swing 1 -> 819012, switches slot 0 to 819013 via S1579, hits areaOnly in cone!
	t1 := now + 100
	areaOnlyBeforeMelee := areaOnly.HP.String()
	pktsMelee1 := ar.HandleInput(opt.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID,
		SX:      int16(opt.Position.X),
		SY:      int16(opt.Position.Y),
		DX:      int16(enemy.Position.X),
		DY:      int16(enemy.Position.Y),
	}), t1)
	if areaOnly.HP.String() == areaOnlyBeforeMelee {
		t.Fatalf("expected melee cone to hit IsAreaTargetable enemy")
	}
	if !optimusHasCooldownChg(pktsMelee1, 0, 819013) {
		t.Fatalf("expected S1579 slot 0 update to 819013 after swing 1")
	}
	if !optimusHasCooldown(pktsMelee1, uint32(opt.ID), 0, 819013) {
		t.Fatalf("expected S1572 slot 0 update to 819013 after swing 1")
	}

	// Kill Optimus while in form -> Interrupt calls endForm, restores slot 0 (819010) and puts slot 2 on 25000ms CD.
	t2 := now + 2000
	mulanAdvanceTo(ar, fc, t2)
	_, _ = enemy.Damage(ar, opt, pycompat.MustDecimal("999999"), arena.DamageOptions{School: "true"}, t2)
	deathPkts := ar.FlushPackets()
	if opt.Alive {
		t.Fatalf("expected Optimus to die")
	}
	if !optimusHasCooldownChg(deathPkts, 0, 819010) {
		t.Fatalf("expected death Interrupt -> endForm to emit S1579 slot 0 reset to 819010")
	}
	if opt.CooldownEnd(2) != t2+25000 {
		t.Fatalf("expected slot 2 cooldown end = %d, got %d", t2+25000, opt.CooldownEnd(2))
	}
}
