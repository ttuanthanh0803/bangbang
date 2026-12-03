package tanks_test

import (
	"encoding/binary"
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

func setupAngelArena(t *testing.T, angelID int, seed int64) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "angel-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(seed, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sAngel, err := cat.TankStats(angelID, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(%d): %v", angelID, err)
	}
	sOther, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Angel", TankID: angelID, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sAngel, Behavior: tanks.NewBehavior(angelID, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sOther, Behavior: tanks.NewBehavior(10000019, cat),
	})
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: sOther, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	ar.AddActor(p3, now)
	return ar, fc, p1, p2, p3
}

func angelAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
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

func decodeAngelCooldownChg(t *testing.T, body []byte) (skillID uint32, slot uint8, count int8, endMS, nextMS uint64) {
	t.Helper()
	if len(body) != 22 {
		t.Fatalf("S1579 len=%d, want 22", len(body))
	}
	skillID = binary.LittleEndian.Uint32(body[0:4])
	slot = body[4]
	count = int8(body[5])
	endMS = binary.LittleEndian.Uint64(body[6:14])
	nextMS = binary.LittleEndian.Uint64(body[14:22])
	return
}

func TestAngelSpawnHolyBasicAndSlot0StealthReject(t *testing.T) {
	ar, fc, p1, p2, _ := setupAngelArena(t, 10000061, 1061)
	now := fc.Now().UnixMilli()

	// Permanent 336401 passive buff on spawn.
	b336401, ok := p1.BuffByTemplate(336401, now)
	if !ok || b336401.End.AtMS != math.MaxInt64 {
		t.Fatalf("expected permanent 336401 on spawn, got %+v ok=%v", b336401, ok)
	}

	spawnPkts := ar.FlushPackets()
	var s1579Slots []uint8
	var s1579Skills []uint32
	for _, pkt := range spawnPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldownChg {
			sk, sl, _, _, _ := decodeAngelCooldownChg(t, pkt.Payload)
			s1579Slots = append(s1579Slots, sl)
			s1579Skills = append(s1579Skills, sk)
		}
	}
	wantSlots := []uint8{0, 1, 2, 10}
	wantSkills := []uint32{336100, 336201, 336301, 336101}
	if len(s1579Slots) != 4 {
		t.Fatalf("spawn S1579 count=%d, want 4 (%v)", len(s1579Slots), s1579Slots)
	}
	for i := range wantSlots {
		if s1579Slots[i] != wantSlots[i] || s1579Skills[i] != wantSkills[i] {
			t.Fatalf("spawn S1579[%d]=(slot=%d skill=%d), want (slot=%d skill=%d)", i, s1579Slots[i], s1579Skills[i], wantSlots[i], wantSkills[i])
		}
	}

	// Stealth 358902 must remain intact on rejected C510 and C503(slot=0) casts (HandlesSlot0Cast).
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 5000, HasDuration: true}, now)
	ar.FlushPackets()

	rejCases := []struct {
		name string
		msg  uint16
		body []byte
	}{
		{"C510 start==dest", protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{SceneID: ar.SceneID, SX: 444, SY: 612, DX: 444, DY: 612})},
		{"C510 start out of bounds", protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{SceneID: ar.SceneID, SX: -500, SY: -500, DX: 564, DY: 612})},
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
		if p1.CooldownEnd(0) != 0 {
			t.Fatalf("%s mutated slot 0 cooldown to %d", tc.name, p1.CooldownEnd(0))
		}
	}

	// Valid Holy slot 0 (336100, energy) via C510: breaks stealth, emits single S1572, deals exact oracle damage.
	fc.Advance(40 * time.Millisecond)
	now = fc.Now().UnixMilli()
	castPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), now)
	if p1.HasBuff(358902, now) {
		t.Fatal("accepted slot 0 should break stealth 358902")
	}
	s1572Count := 0
	for _, pkt := range castPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			s1572Count++
			cd, err := arena.DecodeCooldown(pkt.Payload)
			if err != nil || cd.SkillID != 336100 || cd.Slot != 0 || cd.EndMS != uint64(now+900) {
				t.Fatalf("slot 0 S1572 = %+v (err=%v), want skill=336100 end=%d", cd, err, now+900)
			}
		}
	}
	if s1572Count != 1 {
		t.Fatalf("accepted slot 0 emitted %d S1572 packets, want 1", s1572Count)
	}
	angelAdvanceTo(ar, fc, now+460)
	if p2.HP.String() != "2607.304" {
		t.Fatalf("Holy basic p2.HP = %s, want 2607.304", p2.HP.String())
	}

	// Passive 336401 grants 25% damage reduction on ignore-armor energy hit.
	beforeHP := p1.HP
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(1000), arena.DamageOptions{
		School:      combatmath.SchoolEnergy,
		IgnoreArmor: true,
	}, fc.Now().UnixMilli())
	if got := p1.HP.String(); got != "3026.000" && got != "3026" {
		t.Fatalf("336401 25%% reduction: before=%s after=%s, want 3026", beforeHP.String(), got)
	}
}

func TestAngelHolyEBounceCapBlockAndRetarget(t *testing.T) {
	ar, fc, p1, p2, p3 := setupAngelArena(t, 10000061, 1061)
	ar.FlushPackets()
	now := fc.Now().UnixMilli()

	// Wound Angel and Ally by 1000 HP; with seed=1061, Python oracle heals p1 (+642.240),
	// bounces to p3 (+512.640), then bounces to p2 (-297.183).
	p1.HP = pycompat.MustDecimal("2776")
	p3.HP = pycompat.MustDecimal("1816")
	pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 500, DY: 612,
	}), now)

	// Verify dummy 336201 fire + blown bullet + first 336211 fire in scene packet.
	var fires []arena.FireEvent
	var blown []uint32
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate: %v", err)
			}
			fires = append(fires, su.Fires...)
			blown = append(blown, su.BlownBullets...)
		}
	}
	if len(fires) != 2 || fires[0].SkillTemplate != 336201 || fires[1].SkillTemplate != 336211 || len(blown) != 1 || blown[0] != fires[0].BulletID {
		t.Fatalf("Holy E scene fires=%+v blown=%v, want 336201(blown)+336211", fires, blown)
	}

	stepPkts := angelAdvanceTo(ar, fc, now+1500)
	_ = stepPkts
	if p1.HP.String() != "3418.240" {
		t.Fatalf("Holy E self-heal p1.HP = %s, want 3418.240 (+642.240)", p1.HP.String())
	}
	if p3.HP.String() != "2328.640" {
		t.Fatalf("Holy E bounce0 ally p3.HP = %s, want 2328.640 (+512.640)", p3.HP.String())
	}
	if p2.HP.String() != "2518.817" {
		t.Fatalf("Holy E bounce1 enemy p2.HP = %s, want 2518.817 (-297.183)", p2.HP.String())
	}

	// Verify S1562 retarget when target moves mid-flight and 4-bounce cap across 5 wounded allies.
	cat := loadCatalogForTanks(t)
	sAlly, _ := cat.TankStats(10000019, 5, 0)
	ar2, fc2, a1, e1, ally1 := setupAngelArena(t, 10000061, 1)
	// Remove enemy from range, add 4 more wounded allies within 336px -> 5 allies total, max 4 bounces!
	e1.Position = geometry.IntPoint{X: 1400, Y: 612}
	extraPositions := []geometry.IntPoint{{X: 520, Y: 612}, {X: 540, Y: 612}, {X: 560, Y: 612}, {X: 580, Y: 612}}
	var allies []*arena.TankActor
	allies = append(allies, ally1)
	for i, pos := range extraPositions {
		ax := arena.NewTankActor(arena.TankActorConfig{
			ID: 10 + i, AcctID: uint32(1010 + i), Name: "ExtraAlly", TankID: 10000019, TankLevel: 5,
			Camp: 1, Human: false, Position: pos, Stats: sAlly,
		})
		ar2.AddActor(ax, fc2.Now().UnixMilli())
		allies = append(allies, ax)
	}
	for _, al := range allies {
		al.HP = pycompat.MustDecimal("1000")
	}
	ar2.FlushPackets()
	t0 := fc2.Now().UnixMilli()
	ar2.HandleInput(a1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 500, DY: 612,
	}), t0)
	// Move ally1 mid-flight to trigger S1562 Retarget.
	ally1.Position = geometry.IntPoint{X: 600, Y: 612}
	bPkts := angelAdvanceTo(ar2, fc2, t0+2500)
	sawRetarget := false
	for _, pkt := range bPkts {
		if pkt.MsgID == protocol.MsgSBattleRetarget {
			sawRetarget = true
		}
	}
	if !sawRetarget {
		t.Fatal("expected S1562 retarget packet when bounced target moved mid-flight")
	}
	healedCount := 0
	for _, al := range allies {
		if al.HP.Cmp(pycompat.MustDecimal("1000")) > 0 {
			healedCount++
		}
	}
	if healedCount != 4 {
		t.Fatalf("Holy E healed %d allies out of 5, want max 4 bounces", healedCount)
	}

	// Verify ProjectileBlockedInArena (323401) blocks enemy Holy E bounce and expires bullet without damage.
	ar3, fc3, b1, b2, b3 := setupAngelArena(t, 10000061, 1)
	b3.Position = geometry.IntPoint{X: 1400, Y: 612} // isolate b2 as sole target
	t3 := fc3.Now().UnixMilli()
	b2.ApplyBuff(ar3, arena.BuffSpec{TemplateID: 323401, SourceID: b2.ID, DurationMS: 5000, HasDuration: true}, t3)
	ar3.FlushPackets()
	b2Before := b2.HP.String()
	ar3.HandleInput(b1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar3.SceneID, Slot: 1, DX: 564, DY: 612,
	}), t3)
	blkPkts := angelAdvanceTo(ar3, fc3, t3+1000)
	if b2.HP.String() != b2Before {
		t.Fatalf("323401 should block 336211 orb: HP %s -> %s", b2Before, b2.HP.String())
	}
	var expired336211 bool
	for _, pkt := range blkPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			if len(su.ExpiredBullets) > 0 {
				expired336211 = true
			}
		}
	}
	if !expired336211 {
		t.Fatal("expected ExpiredBullets when 336211 is blocked by 323401")
	}
}

func TestAngelHolySanctuaryMoveCleanseImmunityAndKnockback(t *testing.T) {
	ar, fc, p1, p2, p3 := setupAngelArena(t, 10000061, 1061)
	ar.FlushPackets()
	now := fc.Now().UnixMilli()

	p1.HP = pycompat.MustDecimal("2776")
	p3.HP = pycompat.MustDecimal("1816")
	// Apply enemy stun 336702 on ally p3 (iAspect=-1) to verify Cleanse at T+1000.
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 336702, SourceID: p2.ID, DurationMS: 3000, HasDuration: true}, now)

	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now)
	if !p1.HasBuff(336301, now) || !p1.HasBuff(336302, now) {
		t.Fatal("expected 336301 immunity and 336302 silence during Sanctuary windup")
	}
	if !p1.Blocked(ar, "attack", now) || p1.Blocked(ar, "move", now) {
		t.Fatalf("expected attack blocked and move allowed during Sanctuary: attack=%v move=%v",
			p1.Blocked(ar, "attack", now), p1.Blocked(ar, "move", now))
	}

	// Attacks (C510 and C503 slot 0/1/10) must be rejected while Sanctuary channels; C501 move must succeed.
	if pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 564, DY: 612,
	}), now+100); len(pkts) != 0 {
		t.Fatalf("C503 slot 0 during Sanctuary should emit 0 packets, got %d", len(pkts))
	}
	ar.HandleInput(p1.ID, protocol.MsgCBattleMove, arena.EncodeMoveInput(arena.MoveInput{
		X: 444, Y: 612, Direction: 3, SceneID: ar.SceneID, // move east +24
	}), now+100)
	if p1.Position.X != 468 {
		t.Fatalf("expected C501 move during Sanctuary to advance X to 468, got %+v", p1.Position)
	}
	// Restore position to 444 so oracle numbers match exact baseline.
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p1.Motion = nil

	// Check damage immunity during 336301 windup.
	hpBeforeHit := p1.HP.String()
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(500), arena.DamageOptions{School: combatmath.SchoolTrue}, now+200)
	if p1.HP.Cmp(pycompat.DecimalFromInt(2776)) != 0 {
		t.Fatalf("336301 should grant damage immunity during Sanctuary channel: %s -> %s", hpBeforeHit, p1.HP.String())
	}

	// Advance to T+1000ms for Sanctuary detonation.
	detPkts := angelAdvanceTo(ar, fc, now+1000)
	detNow := fc.Now().UnixMilli()

	if p1.HP.String() != "3628.480" {
		t.Fatalf("Sanctuary heal p1.HP = %s, want 3628.480 (+852.480)", p1.HP.String())
	}
	if p3.HP.String() != "2668.480" {
		t.Fatalf("Sanctuary heal p3.HP = %s, want 2668.480 (+852.480)", p3.HP.String())
	}
	if p3.HasBuff(336702, detNow) {
		t.Fatal("Sanctuary Cleanse failed to remove 336702 debuff on ally p3")
	}
	if !p1.HasBuff(336311, detNow) || !p3.HasBuff(336311, detNow) || !p1.HasBuff(336314, detNow) {
		t.Fatal("expected 336311 on allies and 336314 on Angel after Sanctuary")
	}
	if p2.Position != (geometry.IntPoint{X: 804, Y: 612}) {
		t.Fatalf("Sanctuary knockback p2.Position = %+v, want (804, 612)", p2.Position)
	}
	// Verify exactly ONE MoveEvent for enemy knockback with Direction=8, Speed=480, Kind=1.
	var pushMoves []arena.MoveEvent
	for _, pkt := range detPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			for _, m := range su.Moves {
				if m.Owner == uint32(p2.ID) && m.Kind == 1 {
					pushMoves = append(pushMoves, m)
				}
			}
		}
	}
	if len(pushMoves) != 1 || pushMoves[0].Direction != 8 || pushMoves[0].Speed != 480 || pushMoves[0].X != 804 {
		t.Fatalf("Sanctuary knockback MoveEvents = %+v, want single Direction=8 Speed=480 X=804 Kind=1", pushMoves)
	}
}

func TestAngelSwitchFormCooldownPacketAndFallenCombo(t *testing.T) {
	ar, fc, p1, p2, p3 := setupAngelArena(t, 10000061, 1061)
	ar.FlushPackets()
	now := fc.Now().UnixMilli()

	// Put slot 1 on CD first to verify switchForm resets slot 1 CD to 0.
	p1.SetCooldown(1, 336201, now+5000)

	// R (slot=10) Holy -> Fallen toward (564, 612).
	rPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 564, DY: 612,
	}), now)

	// Verify exactly 1 MoveEvent (Direction=8, Kind=4, Speed=720, X=804), 4x S1579, 1x S1572.
	var switchMoves []arena.MoveEvent
	var s1579Skills []uint32
	var s1572List []arena.CooldownEvent
	for _, pkt := range rPkts {
		switch pkt.MsgID {
		case protocol.MsgSBattleScene:
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			switchMoves = append(switchMoves, su.Moves...)
		case protocol.MsgSBattleCooldownChg:
			sk, _, _, _, _ := decodeAngelCooldownChg(t, pkt.Payload)
			s1579Skills = append(s1579Skills, sk)
		case protocol.MsgSBattleCooldown:
			cd, err := arena.DecodeCooldown(pkt.Payload)
			if err != nil {
				t.Fatalf("DecodeCooldown: %v", err)
			}
			s1572List = append(s1572List, cd)
		}
	}
	if len(switchMoves) != 1 || switchMoves[0].Direction != 8 || switchMoves[0].Kind != 4 || switchMoves[0].Speed != 720 || switchMoves[0].X != 804 {
		t.Fatalf("switchForm MoveEvents = %+v, want single Direction=8 Kind=4 Speed=720 X=804", switchMoves)
	}
	if len(s1579Skills) != 4 || s1579Skills[0] != 336500 || s1579Skills[1] != 336601 || s1579Skills[2] != 336701 || s1579Skills[3] != 336501 {
		t.Fatalf("switchForm S1579 skills = %v, want [336500 336601 336701 336501]", s1579Skills)
	}
	if len(s1572List) != 1 || s1572List[0].Slot != 10 || s1572List[0].SkillID != 336501 || s1572List[0].EndMS != uint64(now+8000) {
		t.Fatalf("switchForm S1572 = %+v, want single slot=10 skill=336501 end=%d", s1572List, now+8000)
	}
	if p1.CooldownEnd(1) != 0 {
		t.Fatalf("switchForm should reset slot 1 CD to 0, got %d", p1.CooldownEnd(1))
	}
	// Buffs: 336401 removed, 336101..336108 + 336109 active, speed boosted by +50% (155 -> 233).
	if p1.HasBuff(336401, now) {
		t.Fatal("336401 should be removed in Fallen form")
	}
	for tmpl := 336101; tmpl <= 336109; tmpl++ {
		if !p1.HasBuff(tmpl, now) {
			t.Fatalf("expected buff %d in Fallen form", tmpl)
		}
	}
	if spd := p1.Speed(ar, now); spd != 232 && spd != 233 {
		t.Fatalf("Fallen form 336109 speed = %v, want 232 or 233", spd)
	}
	// CooldownPacket & TeamSpaceCooldowns must report Fallen skill IDs (336701 on slot 2).
	cd2 := p1.CooldownPacket(ar, 2, now)
	dec2, _ := arena.DecodeCooldown(cd2.Payload)
	if dec2.SkillID != 336701 {
		t.Fatalf("CooldownPacket(2) in Fallen form = %d, want 336701", dec2.SkillID)
	}
	// Simulate actor 1 join packet for teammate p3 -> TeamSpaceCooldowns must emit 336701 for Angel slot 2.
	p1Info := arena.Packet{MsgID: protocol.MsgSBattleOtherEnter, Payload: []byte{1, 0, 0, 0}}
	teamPkts := arena.TeamSpaceCooldowns([]arena.Packet{p1Info}, ar, p3)
	if len(teamPkts) < 2 {
		t.Fatalf("TeamSpaceCooldowns expected slot 2 packet after 1552, got %d packets", len(teamPkts))
	}
	tCD, _ := arena.DecodeCooldown(teamPkts[1].Payload)
	if tCD.SkillID != 336701 || tCD.Slot != 2 {
		t.Fatalf("TeamSpaceCooldowns SkillID=%d Slot=%d, want 336701/2", tCD.SkillID, tCD.Slot)
	}

	// 336108 dash damage immunity (1s).
	angelAdvanceTo(ar, fc, now+500)
	if !p1.DamageImmune(ar, p2, arena.DamageOptions{School: combatmath.SchoolPhysical}, fc.Now().UnixMilli()) {
		t.Fatal("expected 336108 dash damage immunity at T+500")
	}

	// Fallen Slot 0 (336500, physical, 1.25 * iAttack): oracle p2.HP 2816 -> 2546.673.
	p2.Position = geometry.IntPoint{X: 900, Y: 612}
	tFallen0 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 804, SY: 612, DX: 900, DY: 612,
	}), tFallen0)
	angelAdvanceTo(ar, fc, tFallen0+1000)
	if p2.HP.String() != "2546.673" {
		t.Fatalf("Fallen basic p2.HP = %s, want 2546.673", p2.HP.String())
	}

	// Fallen E (336601): 500ms ready (speed=0, blocked), cone pull at T+500ms -> p2.HP=2021.486, p2.Pos=(876,612).
	p2.Position = geometry.IntPoint{X: 950, Y: 612}
	tPull := fc.Now().UnixMilli()
	readyPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 950, DY: 612,
	}), tPull)
	if p1.Speed(ar, tPull) != 0 || !p1.Blocked(ar, "move", tPull) || !p1.Blocked(ar, "attack", tPull) {
		t.Fatalf("expected Fallen E ready to immobilize and block Angel: speed=%v moveBlk=%v atkBlk=%v",
			p1.Speed(ar, tPull), p1.Blocked(ar, "move", tPull), p1.Blocked(ar, "attack", tPull))
	}
	var sawReady bool
	for _, pkt := range readyPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			for _, sk := range su.Skills {
				if sk.SkillID == 336601 && sk.Ready == 1 {
					sawReady = true
				}
			}
		}
	}
	if !sawReady {
		t.Fatal("expected Ready=1 SkillEvent for 336601")
	}

	pullPkts := angelAdvanceTo(ar, fc, tPull+600)
	if p2.HP.String() != "2021.486" {
		t.Fatalf("Fallen E p2.HP = %s, want 2021.486", p2.HP.String())
	}
	if p2.Position != (geometry.IntPoint{X: 876, Y: 612}) {
		t.Fatalf("Fallen E pull p2.Position = %+v, want (876, 612)", p2.Position)
	}
	// ImmediatePositions must turn Fallen E's Kind=5 Direction=8 Speed=0 snap into S1554 NotifyStopMove.
	imm := arena.ImmediatePositions(pullPkts, ar.SceneID)
	var sawStop1554 bool
	for _, pkt := range imm {
		if pkt.MsgID == protocol.MsgSBattleStopMove && len(pkt.Payload) == 12 {
			owner := binary.LittleEndian.Uint32(pkt.Payload[4:8])
			sx := int16(binary.LittleEndian.Uint16(pkt.Payload[8:10]))
			if owner == uint32(p2.ID) && sx == 876 {
				sawStop1554 = true
			}
		}
	}
	if !sawStop1554 {
		t.Fatal("ImmediatePositions did not convert Fallen E pull into S1554 NotifyStopMove(876, 612)")
	}

	// Fallen Space (336701): 216px AoE -> p2.HP=796.050 and 2s stun 336702.
	tSpace := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 804, DY: 612,
	}), tSpace)
	if p2.HP.String() != "796.050" || !p2.HasBuff(336702, tSpace) {
		t.Fatalf("Fallen Space p2.HP=%s 336702=%v, want 796.050 and true", p2.HP.String(), p2.HasBuff(336702, tSpace))
	}

	// Fallen -> Holy switch after 8000ms R CD: applies 336503 (25% dmg reduction) + 336507 (1s immunity).
	tBack := now + 8100
	angelAdvanceTo(ar, fc, tBack)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 400, DY: 612,
	}), tBack)
	if !p1.HasBuff(336503, tBack) || !p1.HasBuff(336507, tBack) || p1.HasBuff(336106, tBack) {
		t.Fatal("Fallen -> Holy switch failed to swap form buffs cleanly")
	}
	angelAdvanceTo(ar, fc, tBack+1100)
	before336503 := p1.HP
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(1000), arena.DamageOptions{
		School:      combatmath.SchoolEnergy,
		IgnoreArmor: true,
	}, fc.Now().UnixMilli())
	diff := pycompat.DecimalFromInt(0)
	_ = ar.DecCtx.Sub(diff, before336503, p1.HP)
	if diff.String() != "750.000" {
		t.Fatalf("336503 25%% reduction damage = %s, want 750.000", diff.String())
	}
}

func TestAngelInterruptDeathRespawnAndShiftAll(t *testing.T) {
	ar, fc, p1, p2, _ := setupAngelArena(t, 10000061, 1061)
	now := fc.Now().UnixMilli()
	ar.FlushPackets()

	// Switch to Fallen form and test 3 interrupt vectors for Fallen E ready: stun(30), silence(66), seal(Update).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 564, DY: 612,
	}), now)
	angelAdvanceTo(ar, fc, now+600)

	// 1) Interrupt by enemy stun 336702 (nEffectType=30).
	t1 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 900, DY: 612,
	}), t1)
	ar.FlushPackets()
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 336702, SourceID: p2.ID, DurationMS: 300, HasDuration: true}, t1+100)
	intPkts := ar.FlushPackets()
	var saw1583 bool
	for _, pkt := range intPkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt && len(pkt.Payload) == 8 && binary.LittleEndian.Uint32(pkt.Payload[4:8]) == 336601 {
			saw1583 = true
		}
	}
	if !saw1583 || (p1.Speed(ar, t1+100) != 232 && p1.Speed(ar, t1+100) != 233) {
		t.Fatalf("stun did not interrupt Fallen E cleanly: saw1583=%v speed=%v", saw1583, p1.Speed(ar, t1+100))
	}
	angelAdvanceTo(ar, fc, t1+6500)

	// 2) Interrupt by enemy silence 336302 (nEffectType=66) via OnControl.
	t2 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 900, DY: 612,
	}), t2)
	ar.FlushPackets()
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 336302, SourceID: p2.ID, DurationMS: 300, HasDuration: true}, t2+100)
	intPkts2 := ar.FlushPackets()
	saw1583 = false
	for _, pkt := range intPkts2 {
		if pkt.MsgID == protocol.MsgSBattleInterrupt && len(pkt.Payload) == 8 && binary.LittleEndian.Uint32(pkt.Payload[4:8]) == 336601 {
			saw1583 = true
		}
	}
	if !saw1583 {
		t.Fatal("enemy silence (66) OnControl did not emit S1583 interrupt for Fallen E")
	}
	angelAdvanceTo(ar, fc, t2+6500)

	// 2b) Interrupt by allied seal (nEffectType=35) via Update() + ShiftAll(+5000ms) during Fallen E ready.
	t2b := fc.Now().UnixMilli()
	p2.Position = geometry.IntPoint{X: 950, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 950, DY: 612,
	}), t2b)
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	if p1.Speed(ar, t2b+5000) != 0 {
		t.Fatalf("Fallen E ready lost after ShiftAll: speed=%v", p1.Speed(ar, t2b+5000))
	}
	ar.FlushPackets()
	// Seal slot 1 with self-applied nEffectType=35 (bypasses harmful OnControl) so Update() catches it on next tick.
	p1.ApplyBuff(ar, arena.BuffSpec{
		TemplateID: 999351, SourceID: p1.ID, DurationMS: 300, HasDuration: true, EffectType: 35,
	}, t2b+5020)
	updPkts := angelAdvanceTo(ar, fc, t2b+5040)
	sawSeal1583 := false
	for _, pkt := range updPkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt && len(pkt.Payload) == 8 && binary.LittleEndian.Uint32(pkt.Payload[4:8]) == 336601 {
			sawSeal1583 = true
		}
	}
	if !sawSeal1583 {
		t.Fatal("Update() did not emit S1583 interrupt when slot 1 sealed during Fallen E ready")
	}

	// 3) Death while Fallen -> Respawn resets to Holy form + emits S1579 with 336100/336201/336301/336101.
	angelAdvanceTo(ar, fc, t2+500)
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(99999), arena.DamageOptions{School: combatmath.SchoolTrue}, fc.Now().UnixMilli())
	if p1.Alive {
		t.Fatal("expected p1 dead")
	}
	ar.FlushPackets()
	respawnPkts := angelAdvanceTo(ar, fc, fc.Now().UnixMilli()+2100)
	if !p1.Alive || !p1.HasBuff(336401, fc.Now().UnixMilli()) {
		t.Fatalf("expected p1 respawned with 336401: alive=%v", p1.Alive)
	}
	cd2 := p1.CooldownPacket(ar, 2, fc.Now().UnixMilli())
	dec2, _ := arena.DecodeCooldown(cd2.Payload)
	if dec2.SkillID != 336301 {
		t.Fatalf("respawn CooldownPacket(2) = %d, want Holy 336301", dec2.SkillID)
	}
	var sawHolyRespawn1579 bool
	for _, pkt := range respawnPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldownChg {
			sk, sl, _, _, _ := decodeAngelCooldownChg(t, pkt.Payload)
			if sl == 2 && sk == 336301 {
				sawHolyRespawn1579 = true
			}
		}
	}
	if !sawHolyRespawn1579 {
		t.Fatal("expected S1579 for slot 2 = 336301 on respawn")
	}

	// 4) ShiftAll(+5000ms) during Holy Sanctuary channel and Holy E bounce + death cancellation of Sanctuary.
	t4 := fc.Now().UnixMilli()
	p1.HP = pycompat.MustDecimal("2000")
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), t4)
	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields failed during active Sanctuary: %v", err)
	}
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	// Permanent 336401 must remain math.MaxInt64 without overflow.
	bPerm, ok := p1.BuffByTemplate(336401, fc.Now().UnixMilli())
	if !ok || bPerm.End.AtMS != math.MaxInt64 {
		t.Fatalf("ShiftAll corrupted permanent 336401 End.AtMS: %+v", bPerm)
	}
	// Advance 500ms (halfway through shifted 1000ms Sanctuary): must NOT have detonated yet.
	angelAdvanceTo(ar, fc, t4+5500)
	if p1.HP.String() != "2000" {
		t.Fatalf("Sanctuary detonated early after ShiftAll: p1.HP=%s", p1.HP.String())
	}
	// Advance remaining 500ms -> Sanctuary detonates at shifted t4+6000ms!
	angelAdvanceTo(ar, fc, t4+6000)
	if p1.HP.String() != "2852.480" {
		t.Fatalf("Sanctuary did not detonate after ShiftAll: p1.HP=%s, want 2852.480", p1.HP.String())
	}

	// ShiftAll(+5000ms) during active 336211 orb flight.
	angelAdvanceTo(ar, fc, fc.Now().UnixMilli()+6000)
	t4b := fc.Now().UnixMilli()
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p1.Motion = nil
	p2.Position = geometry.IntPoint{X: 600, Y: 612}
	p2BeforeOrb := p2.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), t4b)
	angelAdvanceTo(ar, fc, t4b+40)
	ar.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	angelAdvanceTo(ar, fc, t4b+6000)
	if p2.HP.String() == p2BeforeOrb {
		t.Fatalf("Holy E 336211 orb failed to hit after ShiftAll: p2.HP=%s", p2.HP.String())
	}

	// Sanctuary cancelled by death does NOT fire after death.
	angelAdvanceTo(ar, fc, fc.Now().UnixMilli()+26000)
	t5 := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), t5)
	p1.CommitHP(ar, pycompat.DecimalFromInt(0), p2, false, t5+100)
	if p1.Alive {
		t.Fatal("expected p1 dead during Sanctuary")
	}
	angelAdvanceTo(ar, fc, t5+1100)
	if p1.HasBuff(336314, t5+1100) {
		t.Fatal("dead Angel should not trigger Sanctuary detonation")
	}
}

func TestAngelOutOfBoundsDestSameTickAndPostDeathOrb(t *testing.T) {
	// 1) Out-of-bounds dest (DX, DY) must succeed for C510 basic and C503 skills, matching AngelActions.cast.
	ar, fc, p1, _, p3 := setupAngelArena(t, 10000061, 1061)
	p3.Position = geometry.IntPoint{X: 1400, Y: 612}
	ar.FlushPackets()
	now := fc.Now().UnixMilli()

	// C510 with valid start (444, 612) and out-of-bounds dest (-500, -500) fires 336100.
	pkts0 := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: -500, DY: -500,
	}), now)
	if len(pkts0) == 0 || p1.CooldownEnd(0) != now+900 {
		t.Fatalf("C510 with out-of-bounds dest should succeed: pkts=%d cd0=%d", len(pkts0), p1.CooldownEnd(0))
	}

	// C503 slot 2 (Holy Sanctuary) with out-of-bounds dest (-500, -500) succeeds; at exact T+1000 same-tick:
	// angel_sanctuary detonates AND 336301/336302 expire, leaving 336311/336314 active and attack unblocked.
	pkts2 := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: -500, DY: -500,
	}), now)
	if len(pkts2) == 0 || p1.CooldownEnd(2) != now+25000 {
		t.Fatalf("C503 slot 2 with out-of-bounds dest should succeed: pkts=%d cd2=%d", len(pkts2), p1.CooldownEnd(2))
	}
	angelAdvanceTo(ar, fc, now+1000)
	tDet := fc.Now().UnixMilli()
	if p1.HasBuff(336301, tDet) || p1.HasBuff(336302, tDet) {
		t.Fatalf("expected 336301 and 336302 expired at exact T+1000: 336301=%v 336302=%v",
			p1.HasBuff(336301, tDet), p1.HasBuff(336302, tDet))
	}
	if !p1.HasBuff(336311, tDet) || !p1.HasBuff(336314, tDet) || p1.Blocked(ar, "attack", tDet) {
		t.Fatalf("expected 336311/336314 active and attack unblocked at T+1000: 336311=%v 336314=%v blk=%v",
			p1.HasBuff(336311, tDet), p1.HasBuff(336314, tDet), p1.Blocked(ar, "attack", tDet))
	}

	// 2) Holy E (336211) orb already in flight continues to hit enemy after Angel dies mid-flight (p2.HP 2816 -> 2444.522).
	ar2, fc2, a1, e1, ally1 := setupAngelArena(t, 10000061, 1061)
	ally1.Position = geometry.IntPoint{X: 1400, Y: 612}
	e1.Position = geometry.IntPoint{X: 620, Y: 612}
	ar2.FlushPackets()
	tE := fc2.Now().UnixMilli()
	ar2.HandleInput(a1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 620, DY: 612,
	}), tE)
	angelAdvanceTo(ar2, fc2, tE+40)
	_, _ = e1.Damage(ar2, a1, pycompat.DecimalFromInt(99999), arena.DamageOptions{School: combatmath.SchoolTrue}, fc2.Now().UnixMilli())
	if a1.Alive {
		t.Fatal("expected Angel dead mid-flight")
	}
	angelAdvanceTo(ar2, fc2, tE+640)
	if e1.HP.String() != "2444.522" {
		t.Fatalf("post-death Holy E 336211 orb e1.HP = %s, want 2444.522", e1.HP.String())
	}

	// 3) Fallen E (336601) aiming outside map bounds (DX=2500, DY=612) still fires cone pull.
	ar3, fc3, b1, b2, _ := setupAngelArena(t, 10000061, 1061)
	tR := fc3.Now().UnixMilli()
	ar3.HandleInput(b1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar3.SceneID, Slot: 10, DX: 564, DY: 612,
	}), tR)
	angelAdvanceTo(ar3, fc3, tR+600)
	b2.Position = geometry.IntPoint{X: 950, Y: 612}
	tPull := fc3.Now().UnixMilli()
	ar3.HandleInput(b1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar3.SceneID, Slot: 1, DX: 2500, DY: 612,
	}), tPull)
	angelAdvanceTo(ar3, fc3, tPull+500)
	if b2.Position != (geometry.IntPoint{X: 876, Y: 612}) {
		t.Fatalf("Fallen E with out-of-bounds dest failed to pull b2: pos=%+v", b2.Position)
	}
}
