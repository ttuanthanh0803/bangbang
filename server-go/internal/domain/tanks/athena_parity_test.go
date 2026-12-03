package tanks_test

import (
	"math"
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

func setupAthenaArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "athena-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1085, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sAth, err := cat.TankStats(10000085, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000085): %v", err)
	}
	sGun, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Athena", TankID: 10000085, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sAth, Loadout: loadout, Behavior: tanks.NewBehavior(10000085, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	ar.AddActor(p3, now)
	return ar, fc, p1, p2, p3
}

func athenaAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var all []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		cur := fc.Now().UnixMilli()
		next := cur + 20
		if next > targetMS {
			next = targetMS
		}
		fc.Advance(time.Duration(next-cur) * time.Millisecond)
		all = append(all, ar.Step(next)...)
	}
	return all
}

func TestAthenaSpawnMPRegenBasicAndSlot0StealthReject(t *testing.T) {
	ar, fc, p1, p2, _ := setupAthenaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Permanent 359101 passive buff on spawn, MP=150, MaxMP=150.
	b359101, ok := p1.BuffByTemplate(359101, now)
	if !ok || b359101.End.AtMS != math.MaxInt64 {
		t.Fatalf("expected permanent 359101 buff on spawn, got %+v ok=%v", b359101, ok)
	}
	if p1.MP != 150 || p1.MaxMP != 150 {
		t.Fatalf("spawn MP/MaxMP = %d/%d, want 150/150", p1.MP, p1.MaxMP)
	}

	spawnPkts := ar.FlushPackets()
	sawMP := false
	for _, pkt := range spawnPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil {
				for _, mv := range su.MP {
					if mv.Owner == uint32(p1.ID) && mv.Value == 150 {
						sawMP = true
					}
				}
			}
		}
	}
	if !sawMP {
		t.Fatalf("expected initial MP=150 in spawn scene update")
	}

	// CooldownPacket override on slots [0, 1, 2, 10] immediately after spawn.
	wantCDs := []struct {
		slot    int
		skillID uint32
		count   int8
	}{
		{0, 359100, -1},
		{1, 359201, -1},
		{2, 359301, -1},
		{10, 359401, 3},
	}
	for _, w := range wantCDs {
		pkt := p1.CooldownPacket(ar, w.slot, now)
		if pkt.MsgID != protocol.MsgSBattleCooldown || len(pkt.Payload) != 26 {
			t.Fatalf("CooldownPacket(%d) header=(%d len=%d), want (1572 len=26)", w.slot, pkt.MsgID, len(pkt.Payload))
		}
		dec, err := arena.DecodeCooldown(pkt.Payload)
		if err != nil {
			t.Fatalf("DecodeCooldown(%d): %v", w.slot, err)
		}
		if dec.SkillID != w.skillID || dec.Slot != uint8(w.slot) || dec.Count != w.count || dec.EndMS != 0 || dec.NextChargeMS != 0 || dec.OwnerID != uint32(p1.ID) {
			t.Fatalf("CooldownPacket(%d) = %+v, want skill=%d count=%d end=0 next=0 owner=1", w.slot, dec, w.skillID, w.count)
		}
	}

	// Stealth 358902 and PKSafeUntil must stay intact on rejected slot-0 casts (HandlesSlot0Cast).
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 5000, HasDuration: true}, now)
	p1.PKSafeUntil.Set(now + 2000)
	ar.FlushPackets()

	rejCases := []struct {
		name string
		msg  uint16
		body []byte
	}{
		{"C510 start==dest", protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{SceneID: ar.SceneID, SX: 444, SY: 612, DX: 444, DY: 612})},
		{"C510 out of bounds", protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{SceneID: ar.SceneID, SX: 444, SY: 612, DX: -400, DY: -400})},
		{"C503 slot0 start==dest", protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612})},
	}
	for _, tc := range rejCases {
		pkts := ar.HandleInput(p1.ID, tc.msg, tc.body, now)
		if len(pkts) != 0 {
			t.Fatalf("%s emitted %d packets, want 0", tc.name, len(pkts))
		}
		if !p1.HasBuff(358902, now) {
			t.Fatalf("%s broke stealth 358902", tc.name)
		}
		if !p1.PKSafeUntil.Active || p1.PKSafeUntil.AtMS != now+2000 {
			t.Fatalf("%s cleared PKSafeUntil: %+v", tc.name, p1.PKSafeUntil)
		}
		if p1.CooldownEnd(0) != 0 {
			t.Fatalf("%s mutated slot 0 cooldown to %d", tc.name, p1.CooldownEnd(0))
		}
	}

	// Valid C510 energy basic (359100) hits Gundam -> exact Python HP 2602.131.
	tCast := now + 40
	fc.Set(time.UnixMilli(tCast))
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), tCast)
	if p1.HasBuff(358902, tCast) {
		t.Fatalf("valid C510 did not break stealth 358902")
	}
	if p1.CooldownEnd(0) != tCast+1000 {
		t.Fatalf("slot 0 cooldown end = %d, want %d", p1.CooldownEnd(0), tCast+1000)
	}
	s1572Count := 0
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			s1572Count++
			dec, _ := arena.DecodeCooldown(pkt.Payload)
			if dec.Slot != 0 || dec.SkillID != 359100 || dec.EndMS != uint64(tCast+1000) {
				t.Fatalf("unexpected slot 0 S1572: %+v", dec)
			}
		}
	}
	if s1572Count != 1 {
		t.Fatalf("expected exactly 1 S1572 on valid slot 0 cast, got %d", s1572Count)
	}
	athenaAdvanceTo(ar, fc, now+400)
	if got := pycompat.FormatString(p2.HP); got != "2602.131" {
		t.Fatalf("after basic 359100 p2.HP = %s, want 2602.131", got)
	}

	// Passive MP regen (+10 every 3000ms) & NoelBox stasis suppression.
	rp := p1.Behavior.(arena.ResourceProvider)
	rp.AddResource(ar, p1, -30, now+400)
	if p1.MP != 120 {
		t.Fatalf("AddResource(-30) MP = %d, want 120", p1.MP)
	}
	p1.NoelBoxID = 999
	rp.AddResource(ar, p1, 15, now+400)
	if p1.MP != 120 {
		t.Fatalf("AddResource in stasis modified MP to %d, want 120", p1.MP)
	}
	athenaAdvanceTo(ar, fc, now+3020) // passes first 3000ms MP tick while in stasis
	if p1.MP != 120 {
		t.Fatalf("stepMP in stasis modified MP to %d, want 120", p1.MP)
	}
	p1.NoelBoxID = 0
	athenaAdvanceTo(ar, fc, now+6020) // next 3000ms MP tick while free
	if p1.MP != 130 {
		t.Fatalf("stepMP after stasis MP = %d, want 130", p1.MP)
	}
}

func TestAthenaEReadyCleanseShieldMPRefundAndPassive(t *testing.T) {
	ar, fc, p1, p2, p3 := setupAthenaArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.FlushPackets()

	// Reject E on enemy or out-of-range ally (> 480px).
	if len(ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 1, DX: 564, DY: 612,
	}), now)) != 0 {
		t.Fatalf("expected E on enemy to be rejected")
	}
	p3.Position = geometry.IntPoint{X: 1000, Y: 612}
	if len(ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p3.ID), Slot: 1, DX: 1000, DY: 612,
	}), now)) != 0 {
		t.Fatalf("expected E on out-of-range ally to be rejected")
	}
	p3.Position = geometry.IntPoint{X: 500, Y: 612}

	// Spawn allied summon (ID >> 26 != 0, IsSummon=true, IsNPC=false) with lower HP% than p3.
	// Passive 359111 must ignore the summon and heal p3 instead!
	sumBeh := arena.BaseBehavior{}
	summon, err := ar.SpawnSummon(p1, arena.SummonConfig{
		TankID: 10000019, Camp: 1, Position: geometry.IntPoint{X: 480, Y: 612},
		DurationMS: 10000, Behavior: &sumBeh,
	}, now)
	if err != nil {
		t.Fatalf("SpawnSummon: %v", err)
	}
	summon.HP = pycompat.MustDecimal("100")
	p3.HP = pycompat.MustDecimal("1500")
	p1.HP = pycompat.MustDecimal("2000")

	// Apply cleansable debuffs to p3 (336702 stun + 50349 silence, both iAspect=-1).
	p3.ApplyBuff(ar, arena.BuffSpec{TemplateID: 336702, SourceID: p2.ID}, now)
	p3.ApplyBuff(ar, arena.BuffSpec{TemplateID: 50349, SourceID: p2.ID}, now)
	if !p3.HasBuff(336702, now) || !p3.HasBuff(50349, now) {
		t.Fatalf("failed to apply debuffs before cleanse test")
	}
	ar.FlushPackets()

	tE := now + 100
	fc.Set(time.UnixMilli(tE))
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p3.ID), Slot: 1, DX: 500, DY: 612,
	}), tE)
	if p1.CooldownEnd(1) != tE+8000 {
		t.Fatalf("slot 1 CD end = %d, want %d", p1.CooldownEnd(1), tE+8000)
	}
	if p1.Speed(ar, tE) != 0 || !p1.Blocked(ar, "attack", tE) || !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected speed=0 & blocked & ready during 50ms E windup; speed=%v blocked=%v ready=%v", p1.Speed(ar, tE), p1.Blocked(ar, "attack", tE), p1.Behavior.(interface{ IsReady() bool }).IsReady())
	}
	sawReady, cdCount := false, 0
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			cdCount++
		}
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			for _, sk := range su.Skills {
				if sk.SkillID == 359201 && sk.Ready == 1 && sk.Target == uint32(p3.ID) {
					sawReady = true
				}
			}
		}
	}
	if !sawReady || cdCount != 1 {
		t.Fatalf("E ready check failed: sawReady=%v cdCount=%d", sawReady, cdCount)
	}

	// During ready windup, C501/C510/C503(0/2/10) are rejected without breaking stealth or mutating cooldowns.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, tE)
	ar.FlushPackets()
	if len(ar.HandleInput(p1.ID, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{X: 444, Y: 612, Direction: 3, SceneID: ar.SceneID}), tE+10)) != 0 {
		t.Fatalf("expected C501 move rejected during E ready")
	}
	if len(ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{SceneID: ar.SceneID, SX: 444, SY: 612, DX: 564, DY: 612}), tE+10)) != 0 {
		t.Fatalf("expected C510 basic rejected during E ready")
	}
	if !p1.HasBuff(358902, tE+10) || p1.CooldownEnd(0) != 0 {
		t.Fatalf("rejected cast during E ready broke stealth or set slot 0 CD")
	}

	// Advance to T+50ms -> athena_e resolves.
	athenaAdvanceTo(ar, fc, tE+50)
	if p1.Speed(ar, tE+50) != 160 || p1.Blocked(ar, "attack", tE+50) || p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected speed=160 & unblocked & !ready after E resolution, speed=%v ready=%v", p1.Speed(ar, tE+50), p1.Behavior.(interface{ IsReady() bool }).IsReady())
	}
	if p3.HasBuff(336702, tE+50) || p3.HasBuff(50349, tE+50) {
		t.Fatalf("expected E to cleanse 336702 and 50349 on p3")
	}
	if !p3.HasBuff(359201, tE+50) || len(p3.Shields) != 1 || pycompat.FormatString(p3.Shields[0].Remaining) != "1008.000" {
		t.Fatalf("expected 359201 shield 1008.000 on p3, got buff=%v shields=%+v", p3.HasBuff(359201, tE+50), p3.Shields)
	}
	if pycompat.FormatString(p3.HP) != "1939.500" {
		t.Fatalf("p3 HP after passive 359111 = %s, want 1939.500", pycompat.FormatString(p3.HP))
	}
	if pycompat.FormatString(summon.HP) != "100" {
		t.Fatalf("allied summon should NOT be healed by passive 359111, got HP=%s", pycompat.FormatString(summon.HP))
	}
	if !p1.HasBuff(359113, tE+50) {
		t.Fatalf("expected passive HoT buff 359113 on Athena")
	}

	// Test Athena shield MP refund (+15 MP per 100.8 absorbed) & non-Athena shield exclusion.
	p1.MP = 50
	_ = p3.AddShield(ar, "999999", pycompat.MustDecimal("100"), combatmath.ShieldAll, 1500, tE+50)
	_, _ = p2.Damage(ar, p3, pycompat.MustDecimal("100"), arena.DamageOptions{School: "true"}, tE+60)
	if p1.MP != 50 {
		t.Fatalf("non-Athena shield absorption wrongly refunded Athena MP: got %d, want 50", p1.MP)
	}
	// Now hit 250 true damage onto 359201 shield -> 250/100.8 = 2 -> +30 MP (50 -> 80), rem=758.000.
	_, _ = p2.Damage(ar, p3, pycompat.MustDecimal("250"), arena.DamageOptions{School: "true"}, tE+60)
	if p1.MP != 80 || len(p3.Shields) != 1 || pycompat.FormatString(p3.Shields[0].Remaining) != "758.000" {
		t.Fatalf("after 250 shield absorb: p1.MP=%d shields=%+v, want MP=80 rem=758.000", p1.MP, p3.Shields)
	}
	// Hit 800 true damage -> breaks shield (758 absorbed + 42 HP loss -> 1897.500), refunds remaining up to cap 150, clears AthenaShield.
	_, _ = p2.Damage(ar, p3, pycompat.MustDecimal("800"), arena.DamageOptions{School: "true"}, tE+80)
	if pycompat.FormatString(p3.HP) != "1897.500" || p1.MP != 150 || p3.AthenaShield != nil || p3.HasBuff(359201, tE+80) {
		t.Fatalf("after shield break: p3.HP=%s p1.MP=%d AthenaShield=%v hasBuff=%v", pycompat.FormatString(p3.HP), p1.MP, p3.AthenaShield, p3.HasBuff(359201, tE+80))
	}

	// Verify all 5 passive HoT ticks (+87.900 each, including 5th tick on same tick 359113 expires).
	wantHoT := []struct {
		atMS int64
		hp   string
		buff bool
	}{
		{tE + 450, "2087.900", true},
		{tE + 850, "2175.800", true},
		{tE + 1250, "2263.700", true},
		{tE + 1650, "2351.600", true},
		{tE + 2050, "2439.500", false},
	}
	for _, w := range wantHoT {
		athenaAdvanceTo(ar, fc, w.atMS)
		if pycompat.FormatString(p1.HP) != w.hp || p1.HasBuff(359113, w.atMS) != w.buff {
			t.Fatalf("HoT @ %d: HP=%s (want %s) has359113=%v (want %v)", w.atMS, pycompat.FormatString(p1.HP), w.hp, p1.HasBuff(359113, w.atMS), w.buff)
		}
	}

	// Second Athena overwriting 359201 transfers AthenaShield owner to second Athena; first Athena gets 0 MP.
	sAth, _ := ar.Catalog.TankStats(10000085, 5, 0)
	p4 := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Athena2", TankID: 10000085, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sAth, Behavior: tanks.NewBehavior(10000085, ar.Catalog),
	})
	tOv := tE + 9000
	athenaAdvanceTo(ar, fc, tOv)
	ar.AddActor(p4, tOv)
	p1.MP = 40
	p4.MP = 40
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p3.ID), Slot: 1, DX: 500, DY: 612,
	}), tOv)
	athenaAdvanceTo(ar, fc, tOv+60)
	ar.HandleInput(p4.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p3.ID), Slot: 1, DX: 500, DY: 612,
	}), tOv+60)
	athenaAdvanceTo(ar, fc, tOv+120)
	_, _ = p2.Damage(ar, p3, pycompat.MustDecimal("250"), arena.DamageOptions{School: "true"}, tOv+120)
	if p1.MP != 40 || p4.MP != 70 {
		t.Fatalf("overwritten 359201 shield MP refund mismatch: p1.MP=%d (want 40) p4.MP=%d (want 70)", p1.MP, p4.MP)
	}
}

func TestAthenaEInterruptCharmSealTargetDeathAndBorrowedE(t *testing.T) {
	// Subtest 1: Interrupt by Stun (336702), Silence/Seal (50349), Charm (303132), and Target Death during 50ms windup.
	for _, tc := range []struct {
		name     string
		trigger  func(ar *arena.Arena, p1, p2, p3 *arena.TankActor, tCast int64)
		want1583 bool
	}{
		{
			name: "stun_effect_30",
			trigger: func(ar *arena.Arena, p1, p2, _ *arena.TankActor, tCast int64) {
				p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 336702, SourceID: p2.ID}, tCast+10)
			},
			want1583: true,
		},
		{
			name: "seal_effect_35_in_update",
			trigger: func(ar *arena.Arena, p1, p2, _ *arena.TankActor, tCast int64) {
				p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 50349, SourceID: p2.ID}, tCast+10)
			},
			want1583: true,
		},
		{
			name: "charm_effect_62_at_50ms",
			trigger: func(ar *arena.Arena, p1, p2, _ *arena.TankActor, tCast int64) {
				p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 303132, SourceID: p2.ID}, tCast+10)
			},
			want1583: true,
		},
		{
			name: "noel_stasis_at_50ms",
			trigger: func(_ *arena.Arena, p1, _, _ *arena.TankActor, _ int64) {
				p1.NoelBoxID = 777
			},
			want1583: true,
		},
		{
			name: "target_death_during_windup",
			trigger: func(ar *arena.Arena, _, p2, p3 *arena.TankActor, tCast int64) {
				_, _ = p2.Damage(ar, p3, pycompat.MustDecimal("10000"), arena.DamageOptions{School: "true"}, tCast+10)
			},
			want1583: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ar, fc, p1, p2, p3 := setupAthenaArena(t, nil)
			tCast := fc.Now().UnixMilli() + 20
			fc.Set(time.UnixMilli(tCast))
			p3.HP = pycompat.MustDecimal("1500")
			ar.FlushPackets()

			ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
				SceneID: ar.SceneID, TargetID: uint32(p3.ID), Slot: 1, DX: 500, DY: 612,
			}), tCast)
			ar.FlushPackets()

			tc.trigger(ar, p1, p2, p3, tCast)
			pkts := athenaAdvanceTo(ar, fc, tCast+60)

			saw1583 := false
			for _, pkt := range pkts {
				if pkt.MsgID == protocol.MsgSBattleInterrupt {
					saw1583 = true
				}
			}
			if saw1583 != tc.want1583 {
				t.Fatalf("%s: saw1583=%v, want %v", tc.name, saw1583, tc.want1583)
			}
			if p3.HasBuff(359201, tCast+60) || len(p3.Shields) != 0 {
				t.Fatalf("%s: E should not grant shield after interrupt/target death", tc.name)
			}
			if p1.HasBuff(359113, tCast+60) {
				t.Fatalf("%s: E should not trigger passive 359113 after interrupt/target death", tc.name)
			}
			if p1.Blocked(ar, "attack", tCast+60) {
				// Clear charm/stun/seal/stasis to verify Athena's own `ready` lock is cleared.
				p1.NoelBoxID = 0
				p1.Cleanse(ar, tCast+60)
				if p1.Blocked(ar, "attack", tCast+60) {
					t.Fatalf("%s: Athena remained blocked after E windup ended/interrupted", tc.name)
				}
			}
		})
	}

	// Subtest 2: Kakashi borrowing Athena's E (SetBorrowedMode disables _passive and suppresses Athena S1572, freezes speed).
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(4_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "kakashi-athena-e", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sKak, _ := cat.TankStats(10000055, 5, 0)
	sAth, _ := cat.TankStats(10000085, 5, 0)
	sGun, _ := cat.TankStats(10000019, 5, 0)
	kActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Kakashi", TankID: 10000055, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sKak, Behavior: tanks.NewBehavior(10000055, cat),
	})
	enemyAth := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "EnemyAthena", TankID: 10000085, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sAth, Behavior: tanks.NewBehavior(10000085, cat),
	})
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(kActor, 4_000_000)
	ar.AddActor(enemyAth, 4_000_000)
	ar.AddActor(ally, 4_000_000)
	ally.HP = pycompat.MustDecimal("1500")
	kActor.HP = pycompat.MustDecimal("2000")
	ar.FlushPackets()

	// Copy Athena E, then cast borrowed Athena E on ally.
	ar.HandleInput(kActor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(enemyAth.ID), Slot: 1, DX: 564, DY: 612,
	}), 4_000_020)
	ar.FlushPackets()

	castPkts := ar.HandleInput(kActor.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(ally.ID), Slot: 1, DX: 500, DY: 612,
	}), 4_000_040)
	if kActor.Speed(ar, 4_000_040) != 0 {
		t.Fatalf("expected Kakashi speed=0 during borrowed Athena E windup, got %v", kActor.Speed(ar, 4_000_040))
	}
	s1572Borrowed := 0
	for _, pkt := range castPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			s1572Borrowed++
			dec, _ := arena.DecodeCooldown(pkt.Payload)
			if dec.SkillID != 359201 || dec.EndMS != 4_008_040 {
				t.Fatalf("borrowed Athena E cast expected active borrowed cooldown (skill=359201, end=4008040), got %+v", dec)
			}
		}
	}
	if s1572Borrowed != 1 {
		t.Fatalf("expected 1 S1572 on Kakashi borrowed Athena E cast, got %d", s1572Borrowed)
	}
	if gotCD := kActor.CooldownEnd(1); gotCD != 4_010_020 {
		t.Fatalf("borrowed Athena E overwrote Kakashi real slot-1 cooldown: got %d, want 4010020", gotCD)
	}
	athenaAdvanceTo(ar, fc, 4_000_100)
	if pkt := kActor.Behavior.CooldownPacket(ar, kActor, 1, 4_000_100); pkt == nil {
		t.Fatalf("expected non-nil Kakashi slot-1 CooldownPacket after borrowed Athena E windup")
	} else if dec, err := arena.DecodeCooldown(pkt.Payload); err != nil || dec.SkillID != 330201 || dec.EndMS != 4_010_020 {
		t.Fatalf("expected Kakashi slot-1 cooldown to revert to 330201 (end=4010020) after windup, got %+v (err=%v)", dec, err)
	}
	if len(ally.Shields) != 1 || pycompat.FormatString(ally.Shields[0].Remaining) != "854.400" {
		t.Fatalf("expected Kakashi borrowed Athena E shield 854.400 on ally, got %+v", ally.Shields)
	}
	if pycompat.FormatString(ally.HP) != "1500" {
		t.Fatalf("borrowed Athena E must NOT run _passive heal on ally, got HP=%s", pycompat.FormatString(ally.HP))
	}
	if pycompat.FormatString(kActor.HP) != "2000" || kActor.HasBuff(359113, 4_000_100) {
		t.Fatalf("borrowed Athena E must NOT apply 359113/HoT to Kakashi")
	}
}

func TestAthenaSpaceDeathFloorBlessingAndTeamSpaceCooldown(t *testing.T) {
	ar, fc, p1, p2, p3 := setupAthenaArena(t, nil)
	now := fc.Now().UnixMilli()
	ar.FlushPackets()

	// Reject Space on enemy or out-of-range ally.
	if len(ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 2, DX: 564, DY: 612,
	}), now)) != 0 {
		t.Fatalf("expected Space on enemy to be rejected")
	}
	p3.Position = geometry.IntPoint{X: 1000, Y: 612}
	if len(ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p3.ID), Slot: 2, DX: 1000, DY: 612,
	}), now)) != 0 {
		t.Fatalf("expected Space on out-of-range ally to be rejected")
	}
	p3.Position = geometry.IntPoint{X: 500, Y: 612}
	p3.HP = pycompat.MustDecimal("500")
	ar.FlushPackets()

	tSpace := now + 100
	fc.Set(time.UnixMilli(tSpace))
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p3.ID), Slot: 2, DX: 500, DY: 612,
	}), tSpace)
	if p1.CooldownEnd(2) != tSpace+25000 {
		t.Fatalf("slot 2 CD end = %d, want %d", p1.CooldownEnd(2), tSpace+25000)
	}
	if pycompat.FormatString(p3.HP) != "939.500" {
		t.Fatalf("p3 HP after Space passive = %s, want 939.500", pycompat.FormatString(p3.HP))
	}
	b359301, ok1 := p3.BuffByTemplate(359301, tSpace)
	b359302, ok2 := p3.BuffByTemplate(359302, tSpace)
	if !ok1 || !ok2 || b359301.End.AtMS != tSpace+3000 || b359302.End.AtMS != tSpace+3000 {
		t.Fatalf("expected 359301/359302 duration=3000ms ending at %d, got %+v %+v", tSpace+3000, b359301, b359302)
	}

	// TeamSpaceCooldowns wires slot-2 cooldown packet for teammate portrait.
	filtered := arena.TeamSpaceCooldowns(pkts, ar, p3)
	sawTeamCD := false
	for _, pkt := range filtered {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			dec, _ := arena.DecodeCooldown(pkt.Payload)
			if dec.OwnerID == uint32(p1.ID) && dec.Slot == 2 && dec.SkillID == 359301 && dec.EndMS == uint64(tSpace+25000) {
				sawTeamCD = true
			}
		}
	}
	if !sawTeamCD {
		t.Fatalf("TeamSpaceCooldowns did not forward Athena slot 2 cooldown to ally p3")
	}

	// Lethal damage under 359301 clamps HP to 1.000 (Alive=true).
	_, _ = p2.Damage(ar, p3, pycompat.MustDecimal("5000"), arena.DamageOptions{School: "true"}, tSpace+400)
	if !p3.Alive || pycompat.FormatString(p3.HP) != "1.000" {
		t.Fatalf("under 359301 lethal hit: Alive=%v HP=%s, want Alive=true HP=1.000", p3.Alive, pycompat.FormatString(p3.HP))
	}

	// At T+3000ms, same-tick blessing heals +1008 -> 1009.000 and 359301 expires.
	athenaAdvanceTo(ar, fc, tSpace+3000)
	if pycompat.FormatString(p3.HP) != "1009.000" || p3.HasBuff(359301, tSpace+3000) {
		t.Fatalf("after Space blessing @ %d: HP=%s has359301=%v, want 1009.000 false", tSpace+3000, pycompat.FormatString(p3.HP), p3.HasBuff(359301, tSpace+3000))
	}

	// Second Athena overriding 359302 cancels the earlier blessing heal (version check).
	sAth, _ := ar.Catalog.TankStats(10000085, 5, 0)
	p4 := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Athena2", TankID: 10000085, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sAth, Behavior: tanks.NewBehavior(10000085, ar.Catalog),
	})
	ar.AddActor(p4, tSpace+3000)
	p3.HP = pycompat.MustDecimal("200")
	ar.HandleInput(p4.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p3.ID), Slot: 2, DX: 500, DY: 612,
	}), tSpace+3020)
	// Cast from p1 once slot 2 CD is ready (or advance 25s? faster: test at T+3500 with fresh cooldown cleared via new arena? Actually p4 has fresh CD, let's clear p1's slot 2 CD? No, let's test p1 casting first then p4 overriding 500ms later!).
	athenaAdvanceTo(ar, fc, tSpace+3520)
	// p4's cast healed p3 by 439.500 -> 639.500. Now p1's slot 2 is still on CD; add a 3rd Athena p5 to override p4's 359302 at tSpace+3520.
	p5 := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, AcctID: 1005, Name: "Athena3", TankID: 10000085, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sAth, Behavior: tanks.NewBehavior(10000085, ar.Catalog),
	})
	ar.AddActor(p5, tSpace+3520)
	ar.HandleInput(p5.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p3.ID), Slot: 2, DX: 500, DY: 612,
	}), tSpace+3520)
	// Advance to p4's +3000ms (tSpace+6020): p4's blessing was superseded by p5, so HP must stay 1079.000!
	athenaAdvanceTo(ar, fc, tSpace+6020)
	if pycompat.FormatString(p3.HP) != "1079.000" {
		t.Fatalf("superseded Space blessing wrongly healed: p3.HP=%s, want 1079.000", pycompat.FormatString(p3.HP))
	}
	// Advance to p5's +3000ms (tSpace+6520): p5's blessing heals +1008 -> 2087.000!
	athenaAdvanceTo(ar, fc, tSpace+6520)
	if pycompat.FormatString(p3.HP) != "2087.000" {
		t.Fatalf("replacement Space blessing heal failed: p3.HP=%s, want 2087.000", pycompat.FormatString(p3.HP))
	}
}

func TestAthenaRAutoLockChargesCDRMarkDeathRespawnAndShiftAll(t *testing.T) {
	// Subtest 1: Team visibility through wall, summon priority, stealth AoE hit, bit-exact mark damage.
	ar, fc, p1, p2, p3 := setupAthenaArena(t, nil)
	now := fc.Now().UnixMilli()

	// Place Athena below central wall (504,432)-(936,504) and Enemy above it, Ally out of sight first.
	p1.Position = geometry.IntPoint{X: 720, Y: 612}
	p2.Position = geometry.IntPoint{X: 720, Y: 324}
	p3.Position = geometry.IntPoint{X: 720, Y: 680}
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 5000, HasDuration: true}, now)
	ar.FlushPackets()

	// Without LoS from any ally scout, R must reject and preserve stealth/MP/charges.
	if len(ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 720, DY: 324,
	}), now)) != 0 {
		t.Fatalf("expected R to reject when enemy is occluded behind wall with no ally vision")
	}
	if p1.MP != 150 || !p1.HasBuff(358902, now) {
		t.Fatalf("rejected R mutated MP=%d or broke stealth", p1.MP)
	}

	// Move Ally scout to (432, 324) where LoS to (720, 324) is clear -> TeamVisible is true, R locks p2!
	// Also spawn a CLOSER enemy summon at (720, 420)?? Wait: behind wall from p1, in LoS of ally at (432,324).
	// Place closer enemy summon at (600, 612) (dist 120 from p1, visible!) vs p2 at (720, 324) (dist 288):
	// Python (a.id >> 26 != 0, dist, a.id) must prioritize p2 (player, ID>>26==0) over summon!
	p3.Position = geometry.IntPoint{X: 432, Y: 324}
	sumBeh := arena.BaseBehavior{}
	enemySummon, err := ar.SpawnSummon(p2, arena.SummonConfig{
		TankID: 10000019, Camp: 2, Position: geometry.IntPoint{X: 600, Y: 612},
		DurationMS: 10000, Behavior: &sumBeh,
	}, now)
	if err != nil {
		t.Fatalf("SpawnSummon enemy: %v", err)
	}
	// Also add a second enemy tank pStealth right next to p2 (750, 324) with stealth 358902:
	// R cannot lock pStealth directly, but 359401 mark explosion (96px) MUST still hit pStealth!
	// (Note: Python tank_actions.py:1323 clears 358902 on hp_loss > 0, whereas Go arena/actor.go
	// intentionally preserves 358902 on damage per commit 5746057b / actor_parity_test.go:285.)
	sGun, _ := ar.Catalog.TankStats(10000019, 5, 0)
	pStealth := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "StealthEnemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 750, Y: 324},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, ar.Catalog),
	})
	ar.AddActor(pStealth, now)
	pStealth.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: pStealth.ID, DurationMS: 5000, HasDuration: true}, now)
	p2.HP = pycompat.MustDecimal("2000")
	ar.FlushPackets()

	tR := now + 100
	fc.Set(time.UnixMilli(tR))
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 600, DY: 612,
	}), tR)
	if !p2.HasBuff(359401, tR) || enemySummon.HasBuff(359401, tR) || pStealth.HasBuff(359401, tR) {
		t.Fatalf("expected R to prioritize p2 over closer summon and stealthed enemy; p2=%v sum=%v stealth=%v",
			p2.HasBuff(359401, tR), enemySummon.HasBuff(359401, tR), pStealth.HasBuff(359401, tR))
	}
	if p1.MP != 100 || p1.CooldownEnd(10) != tR+2000 {
		t.Fatalf("after R cast: MP=%d cd10=%d, want MP=100 cd10=%d", p1.MP, p1.CooldownEnd(10), tR+2000)
	}
	decCD, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 10, tR).Payload)
	if decCD.Count != 2 || decCD.NextChargeMS != uint64(tR+6000) {
		t.Fatalf("slot 10 CooldownPacket after R = %+v, want count=2 next=%d", decCD, tR+6000)
	}
	_ = pkts

	// Advance +1000ms -> mark detonates: p2 HP 2000 -> 1501.191, object 359701 spawned, stealthed enemy damaged (2816 -> 2439.591)!
	detPkts := athenaAdvanceTo(ar, fc, tR+1000)
	if pycompat.FormatString(p2.HP) != "1501.191" {
		t.Fatalf("after R mark detonate p2.HP = %s, want 1501.191", pycompat.FormatString(p2.HP))
	}
	if pycompat.FormatString(pStealth.HP) != "2439.591" {
		t.Fatalf("expected 96px R mark explosion to hit stealthed enemy; HP=%s/%s, want 2439.591",
			pycompat.FormatString(pStealth.HP), pycompat.FormatString(pStealth.MaxHP))
	}
	sawSpawnObj := false
	for _, pkt := range detPkts {
		if pkt.MsgID == protocol.MsgSBattleSpawnObj {
			sawSpawnObj = true
		}
	}
	if !sawSpawnObj {
		t.Fatalf("expected S1556 object 359701 spawn on R detonation")
	}
	// +500ms later object 359701 expires.
	expPkts := athenaAdvanceTo(ar, fc, tR+1500)
	sawExpireObj := false
	for _, pkt := range expPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err == nil && len(su.ExpiredBullets) > 0 {
				sawExpireObj = true
			}
		}
	}
	if !sawExpireObj {
		t.Fatalf("expected 359701 object_expire at T+1500ms")
	}

	// Subtest 2: CDR (-0.2), Respawn preservation of R charges/cooldowns, and ShiftAll (+5000ms).
	loadout := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	}
	ar2, fc2, c1, c2, c3 := setupAthenaArena(t, loadout)
	t0 := fc2.Now().UnixMilli()
	fc2.Set(time.UnixMilli(t0 + 20))
	ar2.HandleInput(c1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, TargetID: uint32(c3.ID), Slot: 1, DX: 500, DY: 612,
	}), t0+20)
	athenaAdvanceTo(ar2, fc2, t0+100)
	ar2.HandleInput(c1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, TargetID: uint32(c3.ID), Slot: 2, DX: 500, DY: 612,
	}), t0+100)
	ar2.HandleInput(c1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 10, DX: 564, DY: 612,
	}), t0+100)

	if c1.CooldownEnd(1)-(t0+20) != 6400 {
		t.Fatalf("CDR -0.2 slot 1 = %d, want 6400", c1.CooldownEnd(1)-(t0+20))
	}
	if c1.CooldownEnd(2)-(t0+100) != 20000 {
		t.Fatalf("CDR -0.2 slot 2 = %d, want 20000", c1.CooldownEnd(2)-(t0+100))
	}
	if c1.CooldownEnd(10)-(t0+100) != 2000 {
		t.Fatalf("CDR -0.2 slot 10 cast gap = %d, want 2000 (unchanged for charge slot)", c1.CooldownEnd(10)-(t0+100))
	}
	decCDR, _ := arena.DecodeCooldown(c1.CooldownPacket(ar2, 10, t0+100).Payload)
	if decCDR.Count != 2 || int64(decCDR.NextChargeMS)-(t0+100) != 4800 {
		t.Fatalf("CDR -0.2 R next_charge = %d (count=%d), want 4800 (count=2)", int64(decCDR.NextChargeMS)-(t0+100), decCDR.Count)
	}

	// Kill Athena at t0+200 and respawn at t0+2200 -> MP resets to 150, R count=2 & next_charge=t0+4900 & slot CDs PRESERVED!
	_, _ = c2.Damage(ar2, c1, pycompat.MustDecimal("10000"), arena.DamageOptions{School: "true"}, t0+200)
	if c1.Alive {
		t.Fatalf("expected c1 to die")
	}
	athenaAdvanceTo(ar2, fc2, t0+2200)
	if !c1.Alive || c1.MP != 150 {
		t.Fatalf("expected respawn with MP=150, got Alive=%v MP=%d", c1.Alive, c1.MP)
	}
	decRespawn, _ := arena.DecodeCooldown(c1.CooldownPacket(ar2, 10, t0+2200).Payload)
	if decRespawn.Count != 2 || decRespawn.NextChargeMS != uint64(t0+4900) || c1.CooldownEnd(1) != t0+6420 || c1.CooldownEnd(2) != t0+20100 {
		t.Fatalf("respawn wiped R charges or cooldowns: %+v cd1=%d cd2=%d", decRespawn, c1.CooldownEnd(1), c1.CooldownEnd(2))
	}

	// ShiftAll(+5000ms): active rNextCharge (t0+4900 -> t0+9900), active blessing, active mark, active permanent 359101!
	c2.HP = pycompat.MustDecimal("2000")
	ar2.HandleInput(c1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 10, DX: 564, DY: 612,
	}), t0+2200)
	if err := arena.ValidateNoUnregisteredTimeFields(c1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields failed: %v", err)
	}

	ar2.ShiftAll(5000)
	bPerm, okPerm := c1.BuffByTemplate(359101, t0+7200)
	if !okPerm || bPerm.End.AtMS != math.MaxInt64 {
		t.Fatalf("ShiftAll corrupted permanent buff 359101: %+v", bPerm)
	}
	// Advance to t0+8000 (before shifted R detonate t0+8200 and before shifted R recharge t0+9900): neither should have fired yet!
	athenaAdvanceTo(ar2, fc2, t0+8000)
	if pycompat.FormatString(c2.HP) != "2000" {
		t.Fatalf("R mark fired before ShiftAll timestamp: c2.HP=%s", pycompat.FormatString(c2.HP))
	}
	decBeforeRecharge, _ := arena.DecodeCooldown(c1.CooldownPacket(ar2, 10, t0+8000).Payload)
	if decBeforeRecharge.Count != 1 {
		t.Fatalf("R charge recovered before shifted deadline (t0+9900): count=%d", decBeforeRecharge.Count)
	}

	// Advance to t0+8200 -> shifted mark detonates.
	athenaAdvanceTo(ar2, fc2, t0+8200)
	if pycompat.FormatString(c2.HP) != "1501.191" {
		t.Fatalf("shifted R mark did not detonate at t0+8200: c2.HP=%s", pycompat.FormatString(c2.HP))
	}
	// Advance to t0+9900 -> first shifted R charge recovers (1 -> 2, next = t0+9900+4800 = t0+14700).
	athenaAdvanceTo(ar2, fc2, t0+9900)
	decRec1, _ := arena.DecodeCooldown(c1.CooldownPacket(ar2, 10, t0+9900).Payload)
	if decRec1.Count != 2 || decRec1.NextChargeMS != uint64(t0+14700) {
		t.Fatalf("shifted R first recharge mismatch: %+v, want count=2 next=%d", decRec1, t0+14700)
	}
	// Advance to t0+14700 -> second shifted R charge recovers (2 -> 3, next = 0).
	athenaAdvanceTo(ar2, fc2, t0+14700)
	decRec2, _ := arena.DecodeCooldown(c1.CooldownPacket(ar2, 10, t0+14700).Payload)
	if decRec2.Count != 3 || decRec2.NextChargeMS != 0 {
		t.Fatalf("shifted R full recharge mismatch: %+v, want count=3 next=0", decRec2)
	}
}

func TestAthenaNoelBoxFreezeStrangeStasisMPAndPostDeathMarkBlessing(t *testing.T) {
	// Subtest 1: NoelBox (329303) freezes Athena R NextCharge and suppresses MP ticks, then resumes on box break.
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(2_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "athena-noel-strange", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sAth, _ := cat.TankStats(10000085, 5, 0)
	sNoel, _ := cat.TankStats(10000054, 5, 0)
	sGun, _ := cat.TankStats(10000019, 5, 0)
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Athena", TankID: 10000085, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sAth, Behavior: tanks.NewBehavior(10000085, cat),
	})
	noel := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Noel", TankID: 10000054, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: sNoel, Behavior: tanks.NewBehavior(10000054, cat),
	})
	enemy := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 380, Y: 612},
		Stats: sGun, Behavior: tanks.NewBehavior(10000019, cat),
	})
	t0 := fc.Now().UnixMilli()
	ar.AddActor(p1, t0)
	ar.AddActor(enemy, t0)
	ar.AddActor(noel, t0)
	ar.AddActor(ally, t0)
	ar.FlushPackets()

	// Athena casts R at t0+20 -> MP=100, rCount=2, NextCharge = t0+6020.
	tR := t0 + 20
	fc.Set(time.UnixMilli(tR))
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 564, DY: 612,
	}), tR)
	decInit, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 10, tR).Payload)
	if decInit.Count != 2 || decInit.NextChargeMS != uint64(tR+6000) {
		t.Fatalf("before NoelBox R CD = %+v, want count=2 next=%d", decInit, tR+6000)
	}

	// Noel shoots Space (329301) onto Athena at t0+1000; 830ms after hit the box captures Athena.
	athenaAdvanceTo(ar, fc, t0+1000)
	ar.HandleInput(noel.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), t0+1000)
	athenaAdvanceTo(ar, fc, t0+2000)
	if p1.NoelBoxID == 0 {
		t.Fatalf("expected NoelBox to capture Athena")
	}
	// Advance past original NextCharge (t0+6020) and original MP ticks (t0+3000, t0+6000) while inside box!
	athenaAdvanceTo(ar, fc, t0+6500)
	if p1.MP != 100 {
		t.Fatalf("Athena MP changed inside NoelBox: got %d, want 100", p1.MP)
	}
	decHeld, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 10, t0+6500).Payload)
	if decHeld.Count != 2 {
		t.Fatalf("Athena R recharged inside NoelBox! got count=%d next=%d", decHeld.Count, decHeld.NextChargeMS)
	}
	// Destroy NoelBox at t0+6500 -> NextCharge was frozen ~4600ms (from ~t0+1890 to t0+6500).
	box, okBox := ar.Actor(p1.NoelBoxID)
	if !okBox {
		t.Fatalf("missing NoelBox actor %d", p1.NoelBoxID)
	}
	_, _ = ally.Damage(ar, box, pycompat.MustDecimal("10000"), arena.DamageOptions{School: "true"}, t0+6500)
	if p1.NoelBoxID != 0 {
		t.Fatalf("expected NoelBox to break on lethal damage")
	}
	decFreed, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 10, t0+6500).Payload)
	if decFreed.Count != 2 || decFreed.NextChargeMS <= uint64(t0+10000) {
		t.Fatalf("expected frozen R NextCharge > %d after NoelBox hold, got %+v", t0+10000, decFreed)
	}

	// Subtest 2: Dr. Strange 357402 exile stasis suppresses Athena _resource (intentional Group 1 bugfix over Python).
	p1.MP = 50
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 357402, SourceID: enemy.ID, DurationMS: 4000, HasDuration: true}, t0+6500)
	if !p1.InStasis(t0 + 6500) {
		t.Fatalf("expected 357402 to put Athena in InStasis")
	}
	athenaAdvanceTo(ar, fc, t0+9100) // passes t0+9000 stepMP tick
	if p1.MP != 50 {
		t.Fatalf("expected 357402 to block stepMP (stay 50), got MP=%d", p1.MP)
	}
	p1.RemoveBuffByTemplate(ar, 357402, t0+9100)

	// Subtest 3: Athena dies after casting Space (359301/359302) and R (359401) -> both still resolve post-death!
	ar3, fc3, d1, d2, d3 := setupAthenaArena(t, nil)
	d1.RespawnDelayMS = 10000
	ts := fc3.Now().UnixMilli()
	d2.HP = pycompat.MustDecimal("2000")
	d3.HP = pycompat.MustDecimal("500")
	ar3.HandleInput(d1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar3.SceneID, TargetID: uint32(d3.ID), Slot: 2, DX: 500, DY: 612,
	}), ts)
	ar3.HandleInput(d1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar3.SceneID, Slot: 10, DX: 564, DY: 612,
	}), ts)
	// Passive healed d3 twice (+439.500 each -> 1379.000). Now kill Athena at ts+200.
	_, _ = d2.Damage(ar3, d1, pycompat.MustDecimal("10000"), arena.DamageOptions{School: "true"}, ts+200)
	if d1.Alive {
		t.Fatalf("expected Athena d1 to die")
	}
	// At ts+1000, R mark still detonates on d2 -> 1501.191.
	athenaAdvanceTo(ar3, fc3, ts+1000)
	if pycompat.FormatString(d2.HP) != "1501.191" {
		t.Fatalf("post-death R mark p2.HP = %s, want 1501.191", pycompat.FormatString(d2.HP))
	}
	// At ts+3000, Space blessing still heals d3 (+1008 -> 2387.000) even while Athena is dead.
	athenaAdvanceTo(ar3, fc3, ts+3000)
	if pycompat.FormatString(d3.HP) != "2387.000" {
		t.Fatalf("post-death Space blessing d3.HP = %s, want 2387.000", pycompat.FormatString(d3.HP))
	}
}
