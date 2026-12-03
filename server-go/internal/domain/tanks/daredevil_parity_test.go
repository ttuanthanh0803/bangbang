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

func daredevilAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupDaredevilArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "daredevil-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1115, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sDare, err := cat.TankStats(10000115, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000115): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Daredevil", TankID: 10000115, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sDare, Loadout: loadout, Behavior: tanks.NewBehavior(10000115, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestDaredevilSlot0RejectLedgerSpaceStealthAndChargeCDR(t *testing.T) {
	ar, fc, p1, p2 := setupDaredevilArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(391101, now) || !p1.HasBuff(391105, now) {
		t.Fatalf("expected spawn buffs 391101..391105")
	}

	// Rejected slot 0 (start == dest) must NOT fall back to generic basic or break stealth.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	ar.FlushPackets()
	rej := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now+10)
	if len(rej) != 0 || !p1.HasBuff(358902, now+10) || p1.CooldownEnd(0) != 0 {
		t.Fatalf("rejected slot 0 should be no-op")
	}

	// Space (slot 2) opens ledger (391113), 100ms ready (IsReady()==true), skips stealthed enemy (358902) via IsAreaTargetable, and sets 6400ms charge regen CDR.
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 3000, HasDuration: true}, now+15)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now+20)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() || !p1.HasBuff(391113, now+20) {
		t.Fatalf("expected IsReady() and ledger buff 391113")
	}
	cd := p1.CooldownPacket(ar, 2, now+20)
	dec, err := arena.DecodeCooldown(cd.Payload)
	if err != nil || dec.Count != 2 || dec.NextChargeMS != uint64(now+20+6400) {
		t.Fatalf("unexpected Space cooldown: err=%v dec=%+v", err, dec)
	}
	daredevilAdvanceTo(ar, fc, now+120)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || p2.HP.String() != p2HPBefore || p2.HasBuff(391302, now+120) || !p1.HasBuff(391307, now+120) {
		t.Fatalf("expected Space blast to skip stealthed enemy and grant 391307; p2HP=%s (was %s)", p2.HP.String(), p2HPBefore)
	}

	// ShiftAll (+10000ms) shifts charge regen and ledger end cleanly.
	ar.ShiftAll(10_000)
	fc.Advance(10_000 * time.Millisecond)
	daredevilAdvanceTo(ar, fc, fc.Now().UnixMilli()+7000)
	cdAfter := p1.CooldownPacket(ar, 2, fc.Now().UnixMilli())
	decAfter, _ := arena.DecodeCooldown(cdAfter.Payload)
	if decAfter.Count != 3 || p1.HasBuff(391113, fc.Now().UnixMilli()) {
		t.Fatalf("expected Space charges restored to 3 and ledger settled after ShiftAll, got %+v", decAfter)
	}

	// Second Space while stunned (effect 30) hits visible enemy within 192px.
	t2 := fc.Now().UnixMilli()
	p2.RemoveBuffByTemplate(ar, 358902, t2)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 391302, SourceID: p2.ID, EffectType: 30, Harmful: true, IsCC: true, DurationMS: 500, HasDuration: true}, t2)
	p2HPBefore2 := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), t2+10)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected Space to remain usable while stunned")
	}
	daredevilAdvanceTo(ar, fc, t2+110)
	if p2.HP.String() == p2HPBefore2 || !p2.HasBuff(391302, t2+110) {
		t.Fatalf("expected Space blast to hit visible enemy while stunned; p2HP=%s", p2.HP.String())
	}
}

func TestDaredevilLedgerShieldBreakHealAndDeathFloor(t *testing.T) {
	ar, fc, p1, p2 := setupDaredevilArena(t, nil)
	now := fc.Now().UnixMilli()

	// Give Daredevil a 50-HP shield buff (359201) and death floor.
	p1.DeathFloor = 1
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 359201, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	_ = p1.AddShield(ar, "359201", pycompat.DecimalFromInt(50), combatmath.ShieldAll, 3000, now)

	// Activate Space to open 1000ms ledger (391113) and deduct 15% HP.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now+20)
	if !p1.HasBuff(391113, now+20) {
		t.Fatalf("expected ledger buff 391113")
	}

	// Huge true hit breaks shield 359201 during active ledger; shield buff must be removed immediately and damage deferred by 0.75.
	p1HPAtHit := p1.HP.String()
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(50000), arena.DamageOptions{School: combatmath.SchoolTrue}, now+40)
	if p1.HP.String() != p1HPAtHit {
		t.Fatalf("expected HP unchanged during ledger, got %s -> %s", p1HPAtHit, p1.HP.String())
	}
	if p1.HasBuff(359201, now+40) {
		t.Fatalf("expected broken shield buff 359201 to be removed even during active ledger")
	}

	// Healing during ledger is multiplied by 1.25 and deferred.
	_, _ = p1.RestoreHP(ar, pycompat.DecimalFromInt(100), p1, now+60)
	if p1.HP.String() != p1HPAtHit {
		t.Fatalf("expected heal deferred during ledger")
	}

	// Settle at now+1020: DeathFloor=1 prevents lethal settlement.
	daredevilAdvanceTo(ar, fc, now+1020)
	if p1.HasBuff(391113, now+1020) || !p1.Alive || p1.HP.Cmp(pycompat.DecimalFromInt(1)) != 0 {
		t.Fatalf("expected ledger settled clamped to DeathFloor=1, alive=%v hp=%s", p1.Alive, p1.HP.String())
	}
}

func TestDaredevilRespawnPreservesChargesAndTimers(t *testing.T) {
	ar, fc, p1, p2 := setupDaredevilArena(t, nil)
	now := fc.Now().UnixMilli()

	// Spend 1 E charge (slot 1 -> count 1, nextCharge = now+8000) and 1 R charge (slot 10 -> count 1, nextCharge = now+6000).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+20)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now+40)

	daredevilAdvanceTo(ar, fc, now+1040) // Let ledger settle
	// Kill Daredevil directly.
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(999999), arena.DamageOptions{School: combatmath.SchoolTrue}, fc.Now().UnixMilli())
	if p1.Alive {
		t.Fatalf("expected Daredevil to die")
	}
	// Advance 2500ms so Daredevil respawns (2000ms default respawn delay), well before E's 8000ms recharge completes.
	daredevilAdvanceTo(ar, fc, fc.Now().UnixMilli()+2500)
	if !p1.Alive {
		t.Fatalf("expected Daredevil to respawn")
	}
	decE, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 1, fc.Now().UnixMilli()).Payload)
	if decE.Count != 1 || decE.NextChargeMS != uint64(now+20+8000) {
		t.Fatalf("expected E charge count=1 and nextCharge preserved across respawn, got %+v (want next=%d)", decE, now+20+8000)
	}
}

func TestDaredevilSpeedStunSlowAndECancel(t *testing.T) {
	ar, fc, p1, p2 := setupDaredevilArena(t, nil)
	now := fc.Now().UnixMilli()

	// Reduce HP to 50%: missingBonus = 0.5 -> +90 speed even when a -100% slow zeros baseSpeed.
	var halfHP apd.Decimal
	_ = ar.DecCtx.Quo(&halfHP, p1.MaxHP, pycompat.DecimalFromInt(2))
	p1.CommitHP(ar, &halfHP, p1, false, now)
	p1.ApplyBuff(ar, arena.BuffSpec{
		TemplateID:  999001,
		SourceID:    p2.ID,
		EffectType:  201,
		TypeParam:   11,
		Harmful:     true,
		SpeedDelta:  pycompat.MustDecimal("-1"),
		DurationMS:  1000,
		HasDuration: true,
	}, now)
	if spd := p1.Speed(ar, now); spd <= 0 {
		t.Fatalf("expected positive missing-HP speed even with -100%% slow, got %v", spd)
	}

	// Stunned Daredevil has blocked('move') == true -> Speed == 0.
	p1.ApplyBuff(ar, arena.BuffSpec{
		TemplateID:  391302,
		SourceID:    p2.ID,
		EffectType:  30,
		Harmful:     true,
		IsCC:        true,
		DurationMS:  400,
		HasDuration: true,
	}, now+10)
	if spd := p1.Speed(ar, now+10); spd != 0 {
		t.Fatalf("expected stunned Daredevil speed=0, got %v", spd)
	}
	daredevilAdvanceTo(ar, fc, now+1100)

	// E hook (391201 -> 391211) hits enemy and emits exactly one MoveEvent (Kind:3, Direction:8) for the pull dash.
	p2.Position = geometry.IntPoint{X: 600, Y: 612}
	ar.FlushPackets()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), fc.Now().UnixMilli())
	pkts := daredevilAdvanceTo(ar, fc, fc.Now().UnixMilli()+200)
	var kind3Count int
	var gotDir uint8 = 255
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if u, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				for _, m := range u.Moves {
					if m.Owner == uint32(p1.ID) && m.Kind == 3 {
						kind3Count++
						gotDir = m.Direction
					}
				}
			}
		}
	}
	if kind3Count != 1 || gotDir != 8 {
		t.Fatalf("expected single Kind=3 MoveEvent with Direction=8, got count=%d dir=%d", kind3Count, gotDir)
	}
}

func TestDaredevilRadarSenseDodgeAndRefund(t *testing.T) {
	ar, fc, p1, p2 := setupDaredevilArena(t, nil)
	ar.RNG = pycompat.NewPythonRandom(1, []float64{0.1, 0.9})
	now := fc.Now().UnixMilli()

	// Without CurrentFlight, DodgeProjectile must return false (matching Python `if not flight`).
	if p1.Behavior.(interface {
		DodgeProjectile(*arena.Arena, *arena.TankActor, int64) bool
	}).DodgeProjectile(ar, p1, now) {
		t.Fatalf("expected DodgeProjectile to return false when CurrentFlight is nil")
	}

	// Put Daredevil at 50% HP and spend E so E has an active recharge timer.
	var halfHP apd.Decimal
	_ = ar.DecCtx.Quo(&halfHP, p1.MaxHP, pycompat.DecimalFromInt(2))
	p1.CommitHP(ar, &halfHP, p1, false, now)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 400, DY: 612, // miss left
	}), now+20)
	hpAfterSpend := p1.HP.String()

	// Enemy shoots basic toward Daredevil; RNG 0.1 < 0.25 triggers dodge, refunds 400ms on E, syncs Cooldowns, heals 5% missing HP, emits 391141.
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	ar.HandleInput(p2.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 520, SY: 612, DX: 444, DY: 612,
	}), now+40)
	pkts := daredevilAdvanceTo(ar, fc, now+1060) // also settles ledger
	if p1.HP.String() == hpAfterSpend {
		t.Fatalf("expected dodge heal and settlement")
	}
	cdE := p1.CooldownPacket(ar, 1, fc.Now().UnixMilli())
	decE, _ := arena.DecodeCooldown(cdE.Payload)
	if decE.NextChargeMS != uint64(now+20+8000-400) {
		t.Fatalf("expected E recharge refunded by 400ms to %d, got %d", now+20+8000-400, decE.NextChargeMS)
	}
	cs1, _ := p1.Cooldowns.Get(1)
	if !cs1.NextCharge.Active || cs1.NextCharge.AtMS != int64(now+20+8000-400) {
		t.Fatalf("expected Cooldowns[1].NextCharge synced to %d, got %+v", now+20+8000-400, cs1.NextCharge)
	}
	saw391141 := false
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if u, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				for _, sk := range u.Skills {
					if sk.Owner == uint32(p1.ID) && sk.SkillID == 391141 {
						saw391141 = true
					}
				}
			}
		}
	}
	if !saw391141 {
		t.Fatalf("expected 391141 skill scene event on Radar Sense dodge")
	}
}
