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

func elsaAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupElsaArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "elsa-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1106, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sElsa, err := cat.TankStats(10000106, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000106): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Elsa", TankID: 10000106, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sElsa, Loadout: loadout, Behavior: tanks.NewBehavior(10000106, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 520, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func TestElsaSlot0RejectStealthFilterRChargesAndSpaceCancel(t *testing.T) {
	ar, fc, p1, p2 := setupElsaArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(381101, now) || !p1.HasBuff(381105, now) {
		t.Fatalf("expected spawn buffs 381101..381105")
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

	// R (slot 10) uses 6400ms charge regen CDR and 4000ms inter-cast gap; does NOT hit stealthed p2 (matches Python enemies(area=True)).
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 5000, HasDuration: true}, now+15)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now+20)
	cd := p1.CooldownPacket(ar, 10, now+20)
	dec, err := arena.DecodeCooldown(cd.Payload)
	if err != nil || dec.Count != 1 || dec.NextChargeMS != uint64(now+20+6400) || p1.CooldownEnd(10) != now+20+4000 {
		t.Fatalf("unexpected R cooldown: err=%v dec=%+v end=%d", err, dec, p1.CooldownEnd(10))
	}
	elsaAdvanceTo(ar, fc, now+700)
	if p2.HP.String() != p2HPBefore || p2.HasBuff(381111, now+700) {
		t.Fatalf("expected R ring NOT to hit stealthed p2; hp %s -> %s", p2HPBefore, p2.HP.String())
	}

	// Unstealthed R at outer ring (d=100 in (72, 168]) hits p2 and applies 381412 + 381415 + 381111.
	p2.RemoveBuffByTemplate(ar, 358902, now+700)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 620, DY: 612,
	}), now+4050)
	elsaAdvanceTo(ar, fc, now+4750)
	if p2.HP.String() == p2HPBefore || !p2.HasBuff(381412, now+4750) || !p2.HasBuff(381415, now+4750) || !p2.HasBuff(381111, now+4750) {
		t.Fatalf("expected outer R ring to hit and freeze p2; hp=%s buffs 381412=%v 381415=%v 381111=%v",
			p2.HP.String(), p2.HasBuff(381412, now+4750), p2.HasBuff(381415, now+4750), p2.HasBuff(381111, now+4750))
	}

	// Space (slot 2) enters channel (IsReady() == true), locks slot 2 for 1000ms, and cancels via C503 after 1000ms.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+4800)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.CooldownEnd(2) != now+4800+20000 {
		t.Fatalf("expected Space IsReady() and 20000ms CDR; cd=%d", p1.CooldownEnd(2))
	}
	earlyCancel := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+5200)
	if len(earlyCancel) != 0 || !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("Space must not cancel before 1000ms")
	}
	elsaAdvanceTo(ar, fc, now+5850)
	cancelPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+5850)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected manual Space cancel after 1000ms")
	}
	sawInterrupt := false
	for _, pkt := range cancelPkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			sawInterrupt = true
		}
	}
	if !sawInterrupt {
		t.Fatalf("expected S1583 interrupt packet on Space cancel")
	}
}

func TestElsaPythonOracleValuesEKnockbackSpaceWavesAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupElsaArena(t, nil)
	now := fc.Now().UnixMilli()

	// E (slot 1): 200ms ready windup -> roots Elsa, deals 1.88*iEgAtk, pushes p2 +216px, emits single MoveEvent(dir=8,kind=1).
	ar.FlushPackets()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+20)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.Speed(ar, now+20) != 0 || !p1.Blocked(ar, "move", now+20) {
		t.Fatalf("expected Elsa rooted/blocked during E windup")
	}
	pkts := elsaAdvanceTo(ar, fc, now+220)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected E ready windup to clear at +200ms")
	}
	if p2.HP.String() != "2341.853" {
		t.Fatalf("E damage mismatch vs Python oracle: got hp=%s want 2341.853", p2.HP.String())
	}
	if p2.Position.X != 736 || p2.Position.Y != 612 {
		t.Fatalf("E knockback dest mismatch: got %+v want (736,612)", p2.Position)
	}
	if !p2.HasBuff(381203, now+220) || !p2.HasBuff(381204, now+220) || !p2.HasBuff(381114, now+220) {
		t.Fatalf("expected E debuffs 381203/381204 and mark 381114 on p2")
	}
	moveCount := 0
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate: %v", err)
			}
			for _, mv := range su.Moves {
				if mv.Owner == uint32(p2.ID) {
					moveCount++
					if mv.Kind != 1 || mv.Direction != 8 || mv.Speed != 480 || mv.X != 736 || mv.Y != 612 {
						t.Fatalf("unexpected knockback MoveEvent: %+v", mv)
					}
				}
			}
		}
	}
	if moveCount != 1 {
		t.Fatalf("expected exactly 1 knockback MoveEvent for p2, got %d", moveCount)
	}

	// Marked R at outer ring (d=100): Python oracle p2.hp = 1445.261.
	elsaAdvanceTo(ar, fc, now+650)
	p2.Position = geometry.IntPoint{X: 520, Y: 612}
	p2.Motion = nil
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 620, DY: 612,
	}), now+650)
	elsaAdvanceTo(ar, fc, now+1300)
	if p2.HP.String() != "1445.261" {
		t.Fatalf("marked R damage mismatch vs Python oracle: got hp=%s want 1445.261", p2.HP.String())
	}
	if !p2.HasBuff(381412, now+1300) || !p2.HasBuff(381415, now+1300) {
		t.Fatalf("expected outer ring freeze 381412 + 381415")
	}

	// Pause/resume ShiftAll during R recharge and Space channel.
	// At now+650 R started an 8000ms charge regen (due at now+8650). Advance to now+1400, cast Space, then ShiftAll(+5000).
	elsaAdvanceTo(ar, fc, now+1400)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now+1400)
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	shiftedNow := fc.Now().UnixMilli()
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("Space channel should still be active immediately after ShiftAll")
	}
	// Space cancel must remain locked until shiftedNow + 1000 (not unlocked early before shifted begin+1000).
	elsaAdvanceTo(ar, fc, shiftedNow+500)
	if pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), shiftedNow+500); len(pkts) != 0 {
		t.Fatalf("expected Space cancel still locked at +500ms after ShiftAll")
	}
	// Advance through all 5 waves (+3750ms from shiftedNow) -> Space ends cleanly at shiftedNow+3750.
	elsaAdvanceTo(ar, fc, shiftedNow+3750)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected Space channel to finish after 5th wave at shifted +3750ms")
	}
	// R charge regen should complete at now+8650+5000 = now+13650 (= shiftedNow+7250).
	elsaAdvanceTo(ar, fc, shiftedNow+7300)
	decR, err := arena.DecodeCooldown(p1.CooldownPacket(ar, 10, shiftedNow+7300).Payload)
	if err != nil || decR.Count != 2 || decR.NextChargeMS != 0 {
		t.Fatalf("expected 2 R charges after shifted regen deadline, got err=%v dec=%+v", err, decR)
	}
}

func TestElsaLimitHitOnSkillDamageOnControlBuildingAndRespawn(t *testing.T) {
	ar, fc, p1, p2 := setupElsaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Add an enemy building (NPCTemplateID 20017) inside Space radius to verify 0.25x building damage.
	sTower, err := loadCatalogForTanks(t).TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	tower := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 0, Name: "Tower", TankID: 10000019, TankLevel: 5,
		Camp: 2, IsNPC: true, NPCTemplateID: 20017,
		Position: geometry.IntPoint{X: 500, Y: 612}, Stats: sTower,
	})
	ar.AddActor(tower, now)

	// LimitHit caps single incoming skill hit to 15% of Elsa's MaxHP (483.900) and OnSkillDamage marks attacker & buffs Elsa.
	p1HPBefore := p1.HP.String()
	p2.Damage(ar, p1, pycompat.MustDecimal("5000"), arena.DamageOptions{School: combatmath.SchoolEnergy}, now+10)
	expectedCap := "2742.100" // 3226 - 483.900
	if p1.HP.String() != expectedCap {
		t.Fatalf("LimitHit cap mismatch: got hp=%s want %s (from %s)", p1.HP.String(), expectedCap, p1HPBefore)
	}
	if !p1.HasBuff(381121, now+10) || !p1.HasBuff(381122, now+10) || !p2.HasBuff(381111, now+10) {
		t.Fatalf("expected OnSkillDamage to apply 381121/381122 on Elsa and mark source p2")
	}

	// Space wave 1 deals 0.25x damage to building (tower) vs full damage to tank (p2).
	p2.Position = geometry.IntPoint{X: 900, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 500, DY: 612,
	}), now+20)
	elsaAdvanceTo(ar, fc, now+800)
	if tower.HP.Cmp(pycompat.MustDecimal("2650")) <= 0 || tower.HP.Cmp(pycompat.MustDecimal("2816")) >= 0 {
		t.Fatalf("expected 0.25x Space damage on building 20017 (in (2650, 2816)), got tower.HP=%s", tower.HP.String())
	}

	// Silence buff (nEffectType=66, fEffectValB=4) interrupts Space channel via OnControl.
	p1.ApplyBuff(ar, arena.BuffSpec{
		TemplateID: 381308, SourceID: p2.ID, DurationMS: 500, HasDuration: true,
	}, now+810)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected enemy silence buff with mask&4 to interrupt Space channel via OnControl")
	}

	// Death during E ready windup cleans up ready state, and Respawn restores passive buffs.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+820)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected E ready windup")
	}
	p1.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, now+830)
	if p1.Alive || p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected death to interrupt E ready windup")
	}
	elsaAdvanceTo(ar, fc, now+6000)
	if !p1.Alive || !p1.HasBuff(381101, now+6000) || !p1.HasBuff(381105, now+6000) {
		t.Fatalf("expected Elsa to respawn with passive buffs 381101..381105")
	}
}
