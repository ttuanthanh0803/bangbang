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

func edwinaAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupEdwinaArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "edwina-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1066, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sEdw, err := cat.TankStats(10000066, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000066): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Edwina", TankID: 10000066, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sEdw, Loadout: loadout, Behavior: tanks.NewBehavior(10000066, cat),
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

func TestEdwinaSlot0RejectSpaceStealthFieldAndR(t *testing.T) {
	ar, fc, p1, p2 := setupEdwinaArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()
	if !p1.HasBuff(341101, now) || !p1.HasBuff(341104, now) {
		t.Fatalf("expected spawn buffs 341101..341104")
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

	// Space (slot 2) 500ms ready (IsReady() == true), 20000ms CDR (25000*0.8),
	// ignores stealthed (non-area-targetable) p2 matching Python melee_common.enemies(area=True).
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 2000, HasDuration: true}, now+15)
	p2HPBefore := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 600, DY: 612,
	}), now+20)
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() || p1.CooldownEnd(2) != now+20+20000 {
		t.Fatalf("expected Space IsReady() and 20000ms CDR; cd=%d", p1.CooldownEnd(2))
	}
	if !p1.DamageImmune(ar, p2, arena.DamageOptions{School: combatmath.SchoolPhysical}, now+100) ||
		!p1.CCImmune(ar, true, now+100) || !p1.Blocked(ar, "move", now+100) {
		t.Fatalf("expected Space windup immunities and movement lock")
	}
	// Enemy stun buff during ready must be rejected.
	if _, applied := p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 341312, SourceID: p2.ID, DurationMS: 500, HasDuration: true}, now+100); applied {
		t.Fatalf("expected enemy buff rejected during Space ready")
	}

	edwinaAdvanceTo(ar, fc, now+1100)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected Space ready to finish after 500ms")
	}
	if p2.HP.String() != p2HPBefore || p2.HasBuff(341311, now+1100) {
		t.Fatalf("expected Space to NOT hit stealthed p2 (358902); p2HP=%s (was %s)", p2.HP.String(), p2HPBefore)
	}
	// Edwina standing inside field receives 341313 (30% damage reduction).
	if !p1.HasBuff(341313, now+1100) {
		t.Fatalf("expected Edwina to receive 341313 while inside Space field")
	}
	// Once stealth expires at now+2015, subsequent field ticks hit p2 and apply 341311/341312.
	edwinaAdvanceTo(ar, fc, now+2600)
	if p2.HP.String() == p2HPBefore || !p2.HasBuff(341311, now+2600) || !p2.HasBuff(341312, now+2600) {
		t.Fatalf("expected Space field to hit p2 after stealth expires; p2HP=%s", p2.HP.String())
	}

	// R (slot 10) dash emits a single MoveEvent (dir=8, kind=3) + 8000ms CDR, and works while stunned!
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 300001, SourceID: p2.ID, EffectType: 30, DurationMS: 2000, HasDuration: true}, now+2610)
	ar.FlushPackets()
	rPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), now+2620)
	if !p1.HasBuff(341401, now+2620) || p1.CooldownEnd(10) != now+2620+8000 {
		t.Fatalf("expected R 341401 usable under stun and 8000ms CDR; cd=%d", p1.CooldownEnd(10))
	}
	moveCount := 0
	for _, pkt := range rPkts {
		if pkt.MsgID != protocol.MsgSBattleScene {
			continue
		}
		su, err := arena.DecodeSceneUpdate(pkt.Payload)
		if err != nil {
			t.Fatalf("DecodeSceneUpdate: %v", err)
		}
		for _, mv := range su.Moves {
			if mv.Owner == uint32(p1.ID) {
				moveCount++
				if mv.Direction != 8 || mv.Kind != 3 || mv.Speed != 600 {
					t.Fatalf("unexpected R MoveEvent: %+v", mv)
				}
			}
		}
	}
	if moveCount != 1 {
		t.Fatalf("expected exactly 1 MoveEvent from R dash, got %d", moveCount)
	}

	// R buff 341401 blocks incoming bullets from p2.
	p1HPBeforeShot := p1.HP.String()
	ar.HandleInput(p2.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p2.Position.X), SY: int16(p2.Position.Y),
		DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), now+2640)
	edwinaAdvanceTo(ar, fc, now+3500)
	if p1.HP.String() != p1HPBeforeShot {
		t.Fatalf("expected 341401 to block p2 projectile; hp=%s want=%s", p1.HP.String(), p1HPBeforeShot)
	}
}

func TestEdwinaEAuraSlowStackingShiftAllCancelAndMPExhaust(t *testing.T) {
	ar, fc, p1, p2 := setupEdwinaArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	now := fc.Now().UnixMilli()

	// Insufficient MP (< 10) rejects E cast and sets cooldown to now without breaking stealth.
	p1.MP = 9
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, now)
	ar.FlushPackets()
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+10)
	if len(pkts) != 0 || p1.CooldownEnd(1) != now+10 || !p1.HasBuff(358902, now+10) {
		t.Fatalf("expected E with MP<10 to reject cleanly; pkts=%d cd=%d", len(pkts), p1.CooldownEnd(1))
	}

	// Restore MP and activate E.
	p1.MP = 100
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+20)
	if !p1.HasBuff(341201, now+20) || !p1.HasBuff(341204, now+20) {
		t.Fatalf("expected E channel buffs 341201..341204")
	}
	if cdPkt := p1.CooldownPacket(ar, 1, now+20); cdPkt.MsgID != protocol.MsgSBattleCooldown {
		t.Fatalf("expected cooldown packet")
	} else {
		dec, err := arena.DecodeCooldown(cdPkt.Payload)
		if err != nil || dec.SkillID != 341221 {
			t.Fatalf("expected channel cooldown skill 341221, got %+v (err=%v)", dec, err)
		}
	}

	// Advance to first damage tick (now+20+1000 = now+1020) -> stack 1 slow (-30%).
	p1.HP = pycompat.MustDecimal("1000")
	edwinaAdvanceTo(ar, fc, now+1020)
	if p1.MP != 80 {
		t.Fatalf("expected 20 MP spent over 2 ticks, got %d", p1.MP)
	}
	inst1, ok := p2.BuffByTemplate(341212, now+1020)
	if !ok || inst1.Stacks != 1 {
		t.Fatalf("expected 341212 stack 1 at T+1000, got ok=%v inst=%+v", ok, inst1)
	}
	if p1.HP.Cmp(pycompat.MustDecimal("1000")) <= 0 {
		t.Fatalf("expected E 30%% lifesteal heal on hit, HP=%s", p1.HP.String())
	}

	// Pause/resume via ShiftAll(5000): slow stack window must shift so next tick stacks to 2 (-60%).
	const pauseMS = int64(5000)
	ar.ShiftAll(pauseMS)
	fc.Advance(time.Duration(pauseMS) * time.Millisecond)
	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields failed while channeling: %v", err)
	}
	edwinaAdvanceTo(ar, fc, now+1020+pauseMS+1000)
	now2 := fc.Now().UnixMilli()
	inst2, ok := p2.BuffByTemplate(341212, now2)
	if !ok || inst2.Stacks != 2 {
		t.Fatalf("expected 341212 to stack to 2 after ShiftAll, got ok=%v inst=%+v", ok, inst2)
	}
	base := 180.0
	if raw := p2.Stats["iSpeed"]; raw != "" {
		if parsed, err := pycompat.ParseDecimal(raw); err == nil {
			f, _ := parsed.Float64()
			base = f
		}
	}
	if sp := p2.Speed(ar, now2); sp != float64(pycompat.Round(base*0.4)) {
		t.Fatalf("expected -60%% speed (%v), got %v", pycompat.Round(base*0.4), sp)
	}

	// Manual cancel via MsgCBattleSkill (slot 1): emits S1579 + single S1572, applies CDR (1000*0.8 = 800).
	ar.FlushPackets()
	cancelPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 0, DY: 0,
	}), now2+20)
	if p1.HasBuff(341201, now2+20) || p1.CooldownEnd(1) != now2+20+800 {
		t.Fatalf("expected E cancelled and 800ms CDR; cd=%d", p1.CooldownEnd(1))
	}
	s1572Count, s1579Count := 0, 0
	for _, pkt := range cancelPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			s1572Count++
		} else if pkt.MsgID == protocol.MsgSBattleCooldownChg {
			s1579Count++
		}
	}
	if s1572Count != 1 || s1579Count != 1 {
		t.Fatalf("expected 1 S1572 and 1 S1579 on manual E cancel, got S1572=%d S1579=%d", s1572Count, s1579Count)
	}

	// Auto-cancel when MP < 10 on tick.
	edwinaAdvanceTo(ar, fc, now2+900)
	now3 := fc.Now().UnixMilli()
	p1.MP = 15
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now3)
	edwinaAdvanceTo(ar, fc, now3+500)
	if p1.MP != 5 || !p1.HasBuff(341201, now3+500) {
		t.Fatalf("expected MP=5 and channel still active at +500ms; mp=%d", p1.MP)
	}
	edwinaAdvanceTo(ar, fc, now3+1000)
	if p1.HasBuff(341201, now3+1000) {
		t.Fatalf("expected E auto-cancel when MP < 10 at +1000ms")
	}
}

func TestEdwinaCombatSuppressesIdleRegenAndDeathRespawn(t *testing.T) {
	ar, fc, p1, p2 := setupEdwinaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Passive basic hit restores 5 MP and puts Edwina into combat (OnDamageDealt).
	p1.MP = 50
	p1.HP = pycompat.MustDecimal("1000")
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: int16(p1.Position.X), SY: int16(p1.Position.Y),
		DX: int16(p2.Position.X), DY: int16(p2.Position.Y),
	}), now+20)
	edwinaAdvanceTo(ar, fc, now+2100)
	if p1.MP != 55 {
		t.Fatalf("expected +5 MP from basic hit, got %d", p1.MP)
	}
	if p1.HasBuff(341111, now+2100) || p1.HP.String() != "1000" {
		t.Fatalf("expected dealing damage to suppress out-of-combat regen for 5s; hp=%s", p1.HP.String())
	}

	// After 5s out of combat (last hit ~now+200 -> out of combat by now+6000), idle regen resumes.
	edwinaAdvanceTo(ar, fc, now+6000)
	if !p1.HasBuff(341111, now+6000) || p1.HP.Cmp(pycompat.MustDecimal("1000")) <= 0 || p1.MP <= 55 {
		t.Fatalf("expected idle regen after 5s out of combat; hp=%s mp=%d", p1.HP.String(), p1.MP)
	}

	// NoelBox suppresses _resource, while non-Noel stasis (357402) does not suppress _resource.
	mpBefore := p1.MP
	p1.NoelBoxID = 99
	p2.Damage(ar, p1, pycompat.DecimalFromInt(1), arena.DamageOptions{School: combatmath.SchoolTrue}, now+6020)
	// Trigger on_bullet_hit via direct behavior check using NoelBox vs 357402.
	p1.Behavior.OnBulletHit(ar, p1, p2, &arena.FlightProjectile{SourceGeneration: p1.Generation}, arena.HitOutcome{}, now+6020)
	if p1.MP != mpBefore {
		t.Fatalf("expected NoelBoxID != 0 to suppress _resource; got %d want %d", p1.MP, mpBefore)
	}
	p1.NoelBoxID = 0
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 357402, SourceID: p2.ID, DurationMS: 1000, HasDuration: true}, now+6020)
	p1.Behavior.OnBulletHit(ar, p1, p2, &arena.FlightProjectile{SourceGeneration: p1.Generation}, arena.HitOutcome{}, now+6020)
	if p1.MP != mpBefore+5 {
		t.Fatalf("expected non-Noel stasis (357402) NOT to suppress _resource; got %d want %d", p1.MP, mpBefore+5)
	}
	p1.RemoveBuffByTemplate(ar, 357402, now+6020)

	// Death while E is active cleans up channel, and respawn starts fresh generation.
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+6040)
	if !p1.HasBuff(341201, now+6040) {
		t.Fatalf("expected E active before death")
	}
	p1.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, now+6060)
	if p1.Alive || p1.HasBuff(341201, now+6060) {
		t.Fatalf("expected death to clean up E channel")
	}
	edwinaAdvanceTo(ar, fc, now+8200)
	if !p1.Alive || p1.Generation <= 0 || !p1.HasBuff(341101, now+8200) {
		t.Fatalf("expected respawn and re-applied passive buffs; alive=%v gen=%d", p1.Alive, p1.Generation)
	}
}
