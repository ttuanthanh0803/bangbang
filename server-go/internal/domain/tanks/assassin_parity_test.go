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

type assassinRectObstacle struct {
	arena.BaseBehavior
	rect geometry.Rect
}

func (o *assassinRectObstacle) CollisionRect() (geometry.Rect, bool) {
	return o.rect, true
}

func setupAssassinArena(t *testing.T, seed int64, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "assassin-parity",
		SceneID: 1001,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(seed, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sAssa, err := cat.TankStats(10000048, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000048): %v", err)
	}
	sGundam, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 30000791, Name: "Assassin", TankID: 10000048, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sAssa, Loadout: loadout, Behavior: tanks.NewBehavior(10000048, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 88888888, Name: "Gundam", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: sGundam, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func assassinAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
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

func decodeAssassinCooldownChg(t *testing.T, body []byte) (skillID uint32, slot uint8, count int8, endMS, nextMS uint64) {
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

func TestAssassinSpawnIsolationAndSlot0StealthReject(t *testing.T) {
	ar, fc, p1, p2 := setupAssassinArena(t, 1048, nil)
	now := fc.Now().UnixMilli()

	// Permanent 322102 and 322103 passives on spawn.
	for _, tmpl := range []int{322102, 322103} {
		b, ok := p1.BuffByTemplate(tmpl, now)
		if !ok || b.End.AtMS != math.MaxInt64 {
			t.Fatalf("expected permanent buff %d on spawn, got %+v ok=%v", tmpl, b, ok)
		}
	}

	spawnPkts := ar.FlushPackets()
	var s1579Slots []uint8
	var s1579Skills []uint32
	var s1572Count int
	for _, pkt := range spawnPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldownChg {
			sk, sl, cnt, _, _ := decodeAssassinCooldownChg(t, pkt.Payload)
			s1579Slots = append(s1579Slots, sl)
			s1579Skills = append(s1579Skills, sk)
			if sl == 2 && cnt != 3 {
				t.Fatalf("spawn S1579 slot 2 count=%d, want 3", cnt)
			}
		} else if pkt.MsgID == protocol.MsgSBattleCooldown {
			s1572Count++
		}
	}
	if len(s1579Slots) != 2 || s1579Slots[0] != 0 || s1579Slots[1] != 2 ||
		s1579Skills[0] != 322100 || s1579Skills[1] != 322301 || s1572Count != 2 {
		t.Fatalf("spawn cooldown packets: s1579Slots=%v s1579Skills=%v s1572Count=%d", s1579Slots, s1579Skills, s1572Count)
	}

	// CooldownPacket(2) must reflect Space charges (count=3) for TeamSpaceCooldowns.
	cd2, err := arena.DecodeCooldown(p1.CooldownPacket(ar, 2, now).Payload)
	if err != nil || cd2.SkillID != 322301 || cd2.Count != 3 || cd2.NextChargeMS != 0 {
		t.Fatalf("CooldownPacket(2) = %+v (err=%v), want 322301 count=3 next=0", cd2, err)
	}
	cat := loadCatalogForTanks(t)
	sAlly, _ := cat.TankStats(10000019, 5, 0)
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 30000792, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 1200, Y: 612}, Stats: sAlly,
	})
	ar.AddActor(ally, now)
	teamPkts := arena.TeamSpaceCooldowns([]arena.Packet{
		{MsgID: protocol.MsgSBattleSelfData, Payload: make([]byte, 8)},
	}, ar, p1)
	if len(teamPkts) != 2 {
		t.Fatalf("TeamSpaceCooldowns len=%d, want 2", len(teamPkts))
	}
	if decSelfCD2, err := arena.DecodeCooldown(teamPkts[1].Payload); err != nil || decSelfCD2.SkillID != 322301 || decSelfCD2.Count != 3 {
		t.Fatalf("TeamSpaceCooldowns self slot 2 = %+v (err=%v)", decSelfCD2, err)
	}

	// MapObject within 300px must NOT break 322101 isolation; non-MapObject ally (including NPC ally) DOES break it.
	mapObj := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, Name: "Crate", TankID: 10000019, TankLevel: 1,
		Camp: 1, IsNPC: true, IsMapObject: true, Position: geometry.IntPoint{X: 500, Y: 612}, Stats: sAlly,
	})
	ar.AddActor(mapObj, now)
	assassinAdvanceTo(ar, fc, now+20)
	now = fc.Now().UnixMilli()
	if !p1.HasBuff(322101, now) {
		t.Fatal("expected 322101 isolation buff when only MapObject ally is within 300px")
	}
	if atk := p1.CombatStat(ar, "iAttack", now); atk.String() != "341.00" && atk.String() != "341" {
		t.Fatalf("322101 must not inflate iAttack via AttrBonus: got %s, want 341", atk.String())
	}

	// Move allied non-MapObject NPC within 300px -> breaks isolation.
	allyNPC := arena.NewTankActor(arena.TankActorConfig{
		ID: 5, Name: "AlliedRobo", TankID: 10000019, TankLevel: 1,
		Camp: 1, IsNPC: true, IsMapObject: false, Position: geometry.IntPoint{X: 500, Y: 612}, Stats: sAlly,
	})
	ar.AddActor(allyNPC, now)
	assassinAdvanceTo(ar, fc, now+20)
	now = fc.Now().UnixMilli()
	if p1.HasBuff(322101, now) {
		t.Fatal("allied non-MapObject NPC within 300px must remove 322101 isolation buff")
	}
	allyNPC.Position = geometry.IntPoint{X: 1200, Y: 612}
	assassinAdvanceTo(ar, fc, now+20)
	now = fc.Now().UnixMilli()
	if !p1.HasBuff(322101, now) {
		t.Fatal("expected 322101 isolation buff restored after ally left 300px")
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
		{"C510 out of bounds", protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{SceneID: ar.SceneID, SX: 444, SY: 612, DX: -500, DY: -500})},
		{"C503 slot0 start==dest", protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612})},
	}
	for _, tc := range rejCases {
		if pkts := ar.HandleInput(p1.ID, tc.msg, tc.body, now); len(pkts) != 0 {
			t.Fatalf("%s emitted %d packets, want 0", tc.name, len(pkts))
		}
		if !p1.HasBuff(358902, now) || p1.CooldownEnd(0) != 0 {
			t.Fatalf("%s mutated stealth/cooldown unexpectedly", tc.name)
		}
	}

	// Valid isolated slot 0 basic attack 322100 via C510: breaks 358902 and matches Python oracle (2816 -> 2478.599).
	castPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), now)
	if p1.HasBuff(358902, now) {
		t.Fatal("accepted slot 0 cast must break stealth 358902")
	}
	s1572Slot0 := 0
	for _, pkt := range castPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			s1572Slot0++
		}
	}
	if s1572Slot0 != 1 {
		t.Fatalf("accepted slot 0 emitted %d S1572 packets, want 1", s1572Slot0)
	}
	assassinAdvanceTo(ar, fc, now+400)
	if p2.HP.String() != "2478.599" {
		t.Fatalf("isolated basic 322100 p2.HP = %s, want 2478.599", p2.HP.String())
	}
}

func TestAssassinStealthWarnFrenzyAndKillReset(t *testing.T) {
	ar, fc, p1, p2 := setupAssassinArena(t, 1048, nil)
	now := fc.Now().UnixMilli()
	assassinAdvanceTo(ar, fc, now+40)
	now = fc.Now().UnixMilli()
	ar.FlushPackets()

	// Cast E (slot 1): single S1572, +25% speed (212), visible during 750ms fade-in (322202), untargetable after 750ms, warn at T+1000ms.
	ePkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p1.ID), Slot: 1, DX: 444, DY: 612,
	}), now)
	s1572Count := 0
	for _, pkt := range ePkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			s1572Count++
		}
	}
	if s1572Count != 1 {
		t.Fatalf("slot 1 cast emitted %d S1572 packets, want 1", s1572Count)
	}
	if spd := pycompat.Round(p1.Speed(ar, now)); spd != 212 {
		t.Fatalf("E stealth speed = %d, want 212", spd)
	}
	if p1.IsUntargetable(ar, now) {
		t.Fatal("Assassin should remain targetable during 750ms 322202 fade-in")
	}
	// Re-casting E while 322201 active must be a no-op.
	if dupPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+100); len(dupPkts) != 0 {
		t.Fatalf("duplicate slot 1 while 322201 active emitted %d packets, want 0", len(dupPkts))
	}

	assassinAdvanceTo(ar, fc, now+760)
	if !p1.IsUntargetable(ar, fc.Now().UnixMilli()) {
		t.Fatal("Assassin must become untargetable after 750ms 322202 fade-in expires")
	}
	if p2.HasBuff(305221, fc.Now().UnixMilli()) {
		t.Fatal("warn buff 305221 must not apply before T+1000ms")
	}

	assassinAdvanceTo(ar, fc, now+1000)
	if !p2.HasBuff(305221, fc.Now().UnixMilli()) {
		t.Fatal("expected warn buff 305221 on enemy within 600px at T+1000ms")
	}

	// Break stealth via C510 basic attack: triggers Frenzy 322211..322214 (3000ms), 667ms interval, guaranteed crit 1.5x * isolated 1.25x.
	tBreak := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), tBreak)
	for _, tmpl := range []int{322201, 322202, 322203, 322204} {
		if p1.HasBuff(tmpl, tBreak) {
			t.Fatalf("stealth buff %d should be removed on attack", tmpl)
		}
	}
	for _, tmpl := range []int{322211, 322212, 322213, 322214} {
		b, ok := p1.BuffByTemplate(tmpl, tBreak)
		if !ok || b.End.AtMS != tBreak+3000 {
			t.Fatalf("expected Frenzy buff %d ending at %d, got %+v ok=%v", tmpl, tBreak+3000, b, ok)
		}
	}
	if p1.IsUntargetable(ar, tBreak) {
		t.Fatal("breaking 322201 stealth must clear untargetable")
	}
	if fi := p1.FireIntervalMS(ar, tBreak); fi != 667 {
		t.Fatalf("Frenzy fire interval = %d, want 667", fi)
	}
	assassinAdvanceTo(ar, fc, tBreak+400)
	// Oracle: 2816 -> 2309.898 (first Frenzy crit isolated basic on full HP Gundam: 2816 - (2816-2478.599)*1.5 = 2309.898)
	// Let's verify exact damage against 1972.497 when preceded by non-crit basic, or here verify 322214 25% dmg reduction + kill reset!
	// Incoming 1000 physical basic under 322214 (25% reduction): oracle loss = 507.901 (2784 -> 2276.099).
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(1000), arena.DamageOptions{
		School: combatmath.SchoolPhysical, Basic: true,
	}, fc.Now().UnixMilli())
	if p1.HP.String() != "2276.099" {
		t.Fatalf("incoming 1000 raw under 322214 p1.HP = %s, want 2276.099", p1.HP.String())
	}

	// Advance past 667ms Frenzy fire interval, put slot 10 on CD, set p2 HP low, and verify killing p2 resets slots 1 and 10 to 0 and applies 322113 (+200% speed).
	assassinAdvanceTo(ar, fc, tBreak+700)
	tKill := fc.Now().UnixMilli()
	p1.SetCooldown(10, 322401, tKill+7000)
	p2.HP = pycompat.MustDecimal("10")
	ar.FlushPackets()
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), tKill)
	killPkts := assassinAdvanceTo(ar, fc, tKill+400)
	if p2.Alive {
		t.Fatal("expected p2 to die from basic knife")
	}
	if p1.CooldownEnd(1) != 0 || p1.CooldownEnd(10) != 0 {
		t.Fatalf("expected kill reset of slots 1 and 10 to 0, got cd1=%d cd10=%d", p1.CooldownEnd(1), p1.CooldownEnd(10))
	}
	tAfterKill := fc.Now().UnixMilli()
	if !p1.HasBuff(322113, tAfterKill) {
		t.Fatal("expected kill speed buff 322113")
	}
	sawReset1, sawReset10 := false, false
	for _, pkt := range killPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			dec, err := arena.DecodeCooldown(pkt.Payload)
			if err == nil && dec.Slot == 1 && dec.EndMS == 0 {
				sawReset1 = true
			}
			if err == nil && dec.Slot == 10 && dec.EndMS == 0 {
				sawReset10 = true
			}
		}
	}
	if !sawReset1 || !sawReset10 {
		t.Fatalf("expected S1572 reset packets for slots 1 & 10: slot1=%v slot10=%v", sawReset1, sawReset10)
	}
	// Verify E (322203 +25%) does not stack with 322113 (+200%): Speed subtracts round(170*0.25)=42 -> 553-42 = 511? Wait:
	// round(170 * (1 + 2.0 + 0.25)) = round(552.5) = 552, 552 - 42 = 510 (= 170 * 3).
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), tAfterKill)
	if spd := pycompat.Round(p1.Speed(ar, tAfterKill)); spd != 510 {
		t.Fatalf("speed with 322113 + 322203 = %d, want 510 (no stacking over +200%%)", spd)
	}
}

func TestAssassinSpaceRollRecastStabStackingAndCDRExemption(t *testing.T) {
	ar, fc, p1, p2 := setupAssassinArena(t, 1048, nil)
	now := fc.Now().UnixMilli()
	assassinAdvanceTo(ar, fc, now+40)
	now = fc.Now().UnixMilli()
	ar.FlushPackets()

	// Cast Space (slot 2) initial roll toward (564, 612).
	rollPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), now)
	s1579Roll, s1572Roll := 0, 0
	var sawRollFireAndExpire bool
	for _, pkt := range rollPkts {
		switch pkt.MsgID {
		case protocol.MsgSBattleCooldownChg:
			sk, sl, cnt, endMS, nextMS := decodeAssassinCooldownChg(t, pkt.Payload)
			if sl != 2 || sk != 322311 || cnt != -1 || endMS != 0 || nextMS != 0 {
				t.Fatalf("roll S1579 = (sk=%d sl=%d cnt=%d end=%d next=%d), want 322311", sk, sl, cnt, endMS, nextMS)
			}
			s1579Roll++
		case protocol.MsgSBattleCooldown:
			dec, _ := arena.DecodeCooldown(pkt.Payload)
			if dec.Slot != 2 || dec.SkillID != 322311 || dec.Count != -1 || dec.EndMS != 0 {
				t.Fatalf("roll S1572 = %+v, want 322311 recast slot", dec)
			}
			s1572Roll++
		case protocol.MsgSBattleScene:
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			if len(su.Fires) == 1 && su.Fires[0].SkillTemplate == 322301 && len(su.ExpiredBullets) == 1 && su.ExpiredBullets[0] == su.Fires[0].BulletID {
				sawRollFireAndExpire = true
			}
		}
	}
	if s1579Roll != 1 || s1572Roll != 1 || !sawRollFireAndExpire {
		t.Fatalf("roll packet check failed: s1579=%d s1572=%d fireExpire=%v", s1579Roll, s1572Roll, sawRollFireAndExpire)
	}
	if b303, ok := p1.BuffByTemplate(322303, now); !ok || b303.End.AtMS != now+500 || !p1.IsUntargetable(ar, now) {
		t.Fatalf("expected 500ms 322303 stealth on roll, got %+v ok=%v untargetable=%v", b303, ok, p1.IsUntargetable(ar, now))
	}

	// 322305 reduces incoming 1000 physical basic raw by 50% (2784 -> 2445.400).
	_, _ = p2.Damage(ar, p1, pycompat.DecimalFromInt(1000), arena.DamageOptions{
		School: combatmath.SchoolPhysical, Basic: true,
	}, now)
	if p1.HP.String() != "2445.400" {
		t.Fatalf("322305 50%% reduction p1.HP = %s, want 2445.400", p1.HP.String())
	}
	ar.FlushPackets()

	// Recast during active roll dash must be blocked (0 packets).
	if blk := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), now+100); len(blk) != 0 {
		t.Fatalf("recast during active roll dash emitted %d packets, want 0", len(blk))
	}

	assassinAdvanceTo(ar, fc, now+380)
	if pos := p1.Position; pos.X != 684 || pos.Y != 612 {
		t.Fatalf("roll landed at %+v, want (684, 612)", pos)
	}

	// Place an enemy summon within 300px and move Gundam outside 300px: recast must ignore summon and emit 0 packets.
	cat := loadCatalogForTanks(t)
	sSum, _ := cat.TankStats(10000019, 1, 0)
	summon, err := ar.SpawnSummon(p2, arena.SummonConfig{
		TankID: 10000019, Level: 1, Camp: 2, Position: geometry.IntPoint{X: 740, Y: 612}, Name: "Wood",
	}, fc.Now().UnixMilli())
	if err != nil {
		t.Fatalf("SpawnSummon: %v", err)
	}
	_ = sSum
	p2.Position = geometry.IntPoint{X: 1200, Y: 612}
	if noTgt := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 740, DY: 612,
	}), fc.Now().UnixMilli()); len(noTgt) != 0 {
		t.Fatalf("recast targeting enemy summon should emit 0 packets, got %d", len(noTgt))
	}
	ar.RemoveActor(summon.ID)

	// Place Gundam at (750, 612) -> recast stab tracks & pierces +240px to (967, 612), deals 2816 -> 2208.678, stack 1 of 322322.
	p2.Position = geometry.IntPoint{X: 750, Y: 612}
	tRecast := fc.Now().UnixMilli()
	recastPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 750, DY: 612,
	}), tRecast)
	s1579Recast, s1572Recast := 0, 0
	for _, pkt := range recastPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldownChg {
			sk, sl, cnt, _, nextMS := decodeAssassinCooldownChg(t, pkt.Payload)
			if sk != 322301 || sl != 2 || cnt != 2 || nextMS != uint64(now+6000) {
				t.Fatalf("recast S1579 = (sk=%d sl=%d cnt=%d next=%d)", sk, sl, cnt, nextMS)
			}
			s1579Recast++
		} else if pkt.MsgID == protocol.MsgSBattleCooldown {
			dec, _ := arena.DecodeCooldown(pkt.Payload)
			if dec.SkillID != 322301 || dec.Count != 2 {
				t.Fatalf("recast S1572 = %+v", dec)
			}
			s1572Recast++
		}
	}
	if s1579Recast != 1 || s1572Recast != 1 {
		t.Fatalf("recast cooldown packet count: s1579=%d s1572=%d, want 1 & 1", s1579Recast, s1572Recast)
	}
	assassinAdvanceTo(ar, fc, tRecast+700)
	if p1.Position.X != 967 || p1.Position.Y != 612 {
		t.Fatalf("stab pierce landed at %+v, want (967, 612)", p1.Position)
	}
	if p2.HP.String() != "2208.678" {
		t.Fatalf("stab1 p2.HP = %s, want 2208.678", p2.HP.String())
	}
	if b322, ok := p2.BuffByTemplate(322322, fc.Now().UnixMilli()); !ok || b322.Stacks != 1 {
		t.Fatalf("expected 322322 stack=1, got %+v ok=%v", b322, ok)
	}

	// Verify charge refill up to 3 clears spaceNextCharge.
	assassinAdvanceTo(ar, fc, now+6020)
	cdFull, _ := arena.DecodeCooldown(p1.CooldownPacket(ar, 2, fc.Now().UnixMilli()).Payload)
	if cdFull.Count != 3 || cdFull.NextChargeMS != 0 {
		t.Fatalf("expected spaceCount=3 next=0 after recharge, got %+v", cdFull)
	}

	// Verify Crystal CDR exemption on slot 2's 1000ms use-interval (while 6000ms charge refill & slot 1 10000ms ARE scaled).
	loadoutCDR := &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "0.2"}},
	}
	arCDR, fcCDR, c1, _ := setupAssassinArena(t, 1048, loadoutCDR)
	tCDR := fcCDR.Now().UnixMilli()
	arCDR.HandleInput(c1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arCDR.SceneID, Slot: 2, DX: 564, DY: 612,
	}), tCDR)
	if lockDur := c1.CooldownEnd(2) - tCDR; lockDur != 1000 {
		t.Fatalf("slot 2 use lock with CDR = %d, want 1000 (exempt)", lockDur)
	}
	decCDR, _ := arena.DecodeCooldown(c1.CooldownPacket(arCDR, 2, tCDR).Payload)
	// During 322302 recast, remove 322302 first so CooldownPacket reports 322301 NextChargeMS.
	c1.RemoveBuffByTemplate(arCDR, 322302, tCDR)
	decCDR, _ = arena.DecodeCooldown(c1.CooldownPacket(arCDR, 2, tCDR).Payload)
	if chargeDur := int64(decCDR.NextChargeMS) - tCDR; chargeDur != 7200 {
		t.Fatalf("slot 2 recharge with +0.2 crystal CDR = %d, want 7200", chargeDur)
	}
	assassinAdvanceTo(arCDR, fcCDR, tCDR+400)
	tE := fcCDR.Now().UnixMilli()
	arCDR.HandleInput(c1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arCDR.SceneID, Slot: 1, DX: 684, DY: 612,
	}), tE)
	if eDur := c1.CooldownEnd(1) - tE; eDur != 12000 {
		t.Fatalf("slot 1 CD with +0.2 crystal CDR = %d, want 12000", eDur)
	}
}

func TestAssassinCrossbowReadyInterruptMarkDetonationAndShiftAll(t *testing.T) {
	ar, fc, p1, p2 := setupAssassinArena(t, 1048, nil)
	now := fc.Now().UnixMilli()
	assassinAdvanceTo(ar, fc, now+40)
	now = fc.Now().UnixMilli()
	ar.FlushPackets()

	// Test R ready interrupt by stun (effectType 30).
	rPkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 10, DX: 564, DY: 612,
	}), now)
	sawReady := false
	for _, pkt := range rPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			if len(su.Skills) == 1 && su.Skills[0].SkillID == 322401 && su.Skills[0].Ready == 1 {
				sawReady = true
			}
		}
	}
	if !sawReady || !p1.Blocked(ar, "attack", now) {
		t.Fatalf("expected R 322401 ready windup: sawReady=%v blocked=%v", sawReady, p1.Blocked(ar, "attack", now))
	}
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 322431, SourceID: p2.ID, DurationMS: 200, HasDuration: true}, now+40)
	intPkts := ar.FlushPackets()
	sawS1583 := false
	for _, pkt := range intPkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt {
			ev, err := arena.DecodeInterrupt(pkt.Payload)
			if err == nil && ev.OwnerID == uint32(p1.ID) && ev.SkillID == 322401 {
				sawS1583 = true
			}
		}
	}
	if !sawS1583 {
		t.Fatal("expected S1583 interrupt packet for 322401 on stun")
	}

	// Reset R cooldown and cast valid R (slot 10) -> arrow hits Gundam (2816 -> 2394.249) + marks.
	assassinAdvanceTo(ar, fc, now+300)
	now = fc.Now().UnixMilli()
	p1.SetCooldown(10, 322401, 0)
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: uint32(p2.ID), Slot: 10, DX: 564, DY: 612,
	}), now)
	assassinAdvanceTo(ar, fc, now+560)
	if p2.HP.String() != "2394.249" || !p2.HasBuff(322404, fc.Now().UnixMilli()) {
		t.Fatalf("after R hit: p2.HP=%s (want 2394.249) has322404=%v", p2.HP.String(), p2.HasBuff(322404, fc.Now().UnixMilli()))
	}

	// Pause/resume via Arena.ShiftAll(+5000ms) while mark + Space recharge are active!
	shiftDelta := int64(5000)
	ar.ShiftAll(shiftDelta)
	fc.Advance(time.Duration(shiftDelta) * time.Millisecond)

	// Wound p1 by 1000 HP and shoot marked Gundam via C510:
	// First basic on mark must STILL apply (+25% amp -> 1972.498, heal p1 +511.500 -> 2295.500, stun 322431)!
	tHit := fc.Now().UnixMilli()
	p1.HP = pycompat.MustDecimal("1784")
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), tHit)
	assassinAdvanceTo(ar, fc, tHit+400)
	if p2.HP.String() != "1972.498" {
		t.Fatalf("first marked basic after ShiftAll p2.HP = %s, want 1972.498", p2.HP.String())
	}
	if p1.HP.String() != "2295.500" {
		t.Fatalf("first marked basic heal p1.HP = %s, want 2295.500", p1.HP.String())
	}
	if !p2.HasBuff(322431, fc.Now().UnixMilli()) {
		t.Fatal("expected 322431 stun on first marked basic hit")
	}

	// Advance past shifted mark detonation (now + 5000 + 3200) -> same-tick 322404 expiry + true damage (1972.498 -> 1761.622).
	assassinAdvanceTo(ar, fc, now+shiftDelta+3500)
	if p2.HP.String() != "1761.622" {
		t.Fatalf("mark detonation after ShiftAll p2.HP = %s, want 1761.622", p2.HP.String())
	}
	if !p2.HasBuff(322412, fc.Now().UnixMilli()) {
		t.Fatal("expected 322412 detonation visual buff")
	}

	// Verify active dash.previous also shifts cleanly across ShiftAll.
	tDash := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), tDash)
	assassinAdvanceTo(ar, fc, tDash+100)
	ar.ShiftAll(4000)
	fc.Advance(4000 * time.Millisecond)
	assassinAdvanceTo(ar, fc, tDash+4000+360)
	if p1.Position.X != 684 || p1.Position.Y != 612 {
		t.Fatalf("roll dash after ShiftAll landed at %+v, want (684, 612)", p1.Position)
	}

	// Verify death/respawn: mark planted before Assassin dies still detonates after respawn (without resetting new-life CDs).
	ar2, fc2, a1, a2 := setupAssassinArena(t, 1048, nil)
	t2 := fc2.Now().UnixMilli() + 1500
	assassinAdvanceTo(ar2, fc2, t2)
	ar2.HandleInput(a1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, TargetID: uint32(a2.ID), Slot: 10, DX: 564, DY: 612,
	}), t2)
	assassinAdvanceTo(ar2, fc2, t2+500)
	if a2.HP.String() != "2394.249" {
		t.Fatalf("pre-death R p2.HP = %s, want 2394.249", a2.HP.String())
	}
	cd10End := a1.CooldownEnd(10)
	a1.CommitHP(ar2, pycompat.DecimalFromInt(0), a2, false, fc2.Now().UnixMilli())
	if a1.Alive || a1.UntargetableFlag {
		t.Fatalf("expected dead Assassin untargetable=false alive=false")
	}
	assassinAdvanceTo(ar2, fc2, t2+3500)
	if !a1.Alive || a1.Generation != 1 || a1.CooldownEnd(10) != cd10End {
		t.Fatalf("respawn state mismatch: alive=%v gen=%d cd10=%d (want %d)", a1.Alive, a1.Generation, a1.CooldownEnd(10), cd10End)
	}
	if a2.HP.String() != "2288.811" {
		t.Fatalf("mark detonation after caster respawn a2.HP = %s, want 2288.811", a2.HP.String())
	}
}

func TestAssassinFlightGuardsAndKakashiBorrow(t *testing.T) {
	cat := loadCatalogForTanks(t)

	// 1. CheckAbsorbed (Zoro 351401), ProjectileBlockedInArena (Daredevil 10000115), WaterWallRects (ThuyTinh), MapActorRect.
	ar, fc, p1, p2 := setupAssassinArena(t, 1048, nil)
	now := fc.Now().UnixMilli()

	// Replace enemy with Zoro (351401 absorb) -> blocks 322100 and 322401.
	sZoro, _ := cat.TankStats(10000077, 5, 0)
	zoro := arena.NewTankActor(arena.TankActorConfig{
		ID: 10, Name: "Zoro", TankID: 10000077, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 540, Y: 612}, Stats: sZoro, Behavior: tanks.NewBehavior(10000077, cat),
	})
	ar.AddActor(zoro, now)
	p2.Position = geometry.IntPoint{X: 1200, Y: 612}
	zoro.ApplyBuff(ar, arena.BuffSpec{TemplateID: 351401, SourceID: zoro.ID, DurationMS: 3000, HasDuration: true}, now)
	zoroHPBefore := zoro.HP.String()
	ar.HandleInput(p1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 540, DY: 612,
	}), now)
	pktsZ := assassinAdvanceTo(ar, fc, now+400)
	if zoro.HP.String() != zoroHPBefore {
		t.Fatalf("Zoro 351401 should absorb 322100: %s -> %s", zoroHPBefore, zoro.HP.String())
	}
	sawExpired := false
	for _, pkt := range pktsZ {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			if len(su.ExpiredBullets) > 0 {
				sawExpired = true
			}
		}
	}
	if !sawExpired {
		t.Fatal("expected ExpiredBullets when 322100 absorbed by Zoro 351401")
	}

	// Daredevil DodgeProjectile (ProjectileBlockedInArena) blocks 322401 without damage or mark.
	arDD, fcDD, d1, d2 := setupAssassinArena(t, 1048, nil)
	tDD := fcDD.Now().UnixMilli()
	sDD, _ := cat.TankStats(10000115, 5, 0)
	dd := arena.NewTankActor(arena.TankActorConfig{
		ID: 11, Name: "Daredevil", TankID: 10000115, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 540, Y: 612}, Stats: sDD, Behavior: tanks.NewBehavior(10000115, cat),
	})
	arDD.AddActor(dd, tDD)
	d2.Position = geometry.IntPoint{X: 1200, Y: 612}
	// Grant Daredevil Space (391301) or trigger dodge via slot 2 (10000115 Space grants projectile dodge).
	arDD.HandleInput(dd.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arDD.SceneID, Slot: 2, DX: 540, DY: 612,
	}), tDD)
	ddBefore := dd.HP.String()
	arDD.HandleInput(d1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arDD.SceneID, Slot: 10, DX: 540, DY: 612,
	}), tDD+20)
	assassinAdvanceTo(arDD, fcDD, tDD+500)
	if dd.HP.String() != ddBefore || dd.HasBuff(322404, fcDD.Now().UnixMilli()) {
		t.Fatalf("Daredevil dodge should block 322401: HP %s->%s mark=%v", ddBefore, dd.HP.String(), dd.HasBuff(322404, fcDD.Now().UnixMilli()))
	}

	// WaterWallRects blocks piercing R (322401) and emits ExpiredBullets before hitting Gundam behind the wall.
	arW, fcW, w1, w2 := setupAssassinArena(t, 1048, nil)
	tW := fcW.Now().UnixMilli()
	sThuy, _ := cat.TankStats(10000079, 5, 0)
	thuy := arena.NewTankActor(arena.TankActorConfig{
		ID: 12, Name: "ThuyTinh", TankID: 10000079, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 600, Y: 750}, Stats: sThuy, Behavior: tanks.NewBehavior(10000079, cat),
	})
	arW.AddActor(thuy, tW)
	// Place water wall at X=[490..515] between Assassin (444,612) and Gundam (564,612).
	arW.HandleInput(thuy.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arW.SceneID, Slot: 1, DX: 502, DY: 612,
	}), tW)
	w2Before := w2.HP.String()
	arW.HandleInput(w1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arW.SceneID, Slot: 10, DX: 564, DY: 612,
	}), tW+20)
	wPkts := assassinAdvanceTo(arW, fcW, tW+600)
	if w2.HP.String() != w2Before || w2.HasBuff(322404, fcW.Now().UnixMilli()) {
		t.Fatalf("WaterWall should block 322401: HP %s->%s mark=%v", w2Before, w2.HP.String(), w2.HasBuff(322404, fcW.Now().UnixMilli()))
	}
	sawWaterExp := false
	for _, pkt := range wPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			if len(su.ExpiredBullets) > 0 {
				sawWaterExp = true
			}
		}
	}
	if !sawWaterExp {
		t.Fatal("expected ExpiredBullets when 322401 stopped by water wall")
	}

	// MapActorRect hitbox is hit by ActorContact in HandleFlight.
	arR, fcR, r1, r2 := setupAssassinArena(t, 1048, nil)
	tR := fcR.Now().UnixMilli()
	r2.Position = geometry.IntPoint{X: 1200, Y: 612}
	sObj, _ := cat.TankStats(10000019, 1, 0)
	rectObs := arena.NewTankActor(arena.TankActorConfig{
		ID: 13, Name: "RectObs", TankID: 10000019, TankLevel: 1, Camp: 2, IsNPC: true, IsMapObject: true,
		Position: geometry.IntPoint{X: 540, Y: 612}, Stats: sObj,
		Behavior: &assassinRectObstacle{rect: geometry.Rect{Left: 510, Top: 560, Right: 570, Bottom: 660}},
	})
	arR.AddActor(rectObs, tR)
	obsBefore := rectObs.HP.String()
	arR.HandleInput(r1.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: arR.SceneID, SX: 444, SY: 612, DX: 540, DY: 562,
	}), tR)
	assassinAdvanceTo(arR, fcR, tR+400)
	if rectObs.HP.String() == obsBefore {
		t.Fatalf("expected ActorContact to hit MapActorRect edge, HP remained %s", obsBefore)
	}

	// 2. Borrowed mode (SetBorrowedMode(true)) isolates 322101 passive and UntargetableFlag (borrowed_e_rules.py).
	arB, fcB, _, enemyB := setupAssassinArena(t, 1048, nil)
	tB := fcB.Now().UnixMilli()
	enemyB.Position = geometry.IntPoint{X: 1200, Y: 612}
	borrowedBeh := tanks.NewBehavior(10000048, cat)
	if bb, ok := borrowedBeh.(arena.BorrowableBehavior); ok {
		bb.SetBorrowedMode(true)
	} else {
		t.Fatal("expected AssassinBehavior to implement arena.BorrowableBehavior")
	}
	sKak, _ := cat.TankStats(10000055, 5, 0)
	host := arena.NewTankActor(arena.TankActorConfig{
		ID: 14, AcctID: 30000799, Name: "KakashiHost", TankID: 10000055, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 400, Y: 612},
		Stats: sKak, Behavior: borrowedBeh,
	})
	arB.AddActor(host, tB)
	if host.HasBuff(322102, tB) || host.HasBuff(322103, tB) {
		t.Fatal("borrowed OnSpawn must not apply Assassin passives 322102/322103")
	}
	arB.HandleInput(host.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arB.SceneID, TargetID: uint32(host.ID), Slot: 1, DX: 400, DY: 612,
	}), tB+20)
	assassinAdvanceTo(arB, fcB, tB+900)
	tAfterBorrow := fcB.Now().UnixMilli()
	if !host.HasBuff(322201, tAfterBorrow) {
		t.Fatal("expected borrowed slot 1 cast to apply 322201")
	}
	if host.HasBuff(322101, tAfterBorrow) {
		t.Fatal("borrowed Assassin Update must NOT install 322101 isolation passive")
	}
	if host.UntargetableFlag || borrowedBeh.IsUntargetable(arB, host, tAfterBorrow) {
		t.Fatal("borrowed Assassin E must NOT set UntargetableFlag (borrowed_e_rules.assassin_visibility)")
	}
}

func TestAssassinMultiStabStackingExpiryCleanseAndNonP1Packets(t *testing.T) {
	ar, fc, p1, p2 := setupAssassinArena(t, 1048, nil)
	now := fc.Now().UnixMilli()
	assassinAdvanceTo(ar, fc, now+40)
	now = fc.Now().UnixMilli()
	ar.FlushPackets()

	// 1. Multi-stab stacking: stab 1 -> 2208.678 (stack 1), stab 2 -> 1449.526 (stack 2), stab 3 -> 538.543 (capped at stack 2).
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p2.Position = geometry.IntPoint{X: 564, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 400, DY: 612,
	}), now)
	assassinAdvanceTo(ar, fc, now+400)
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), fc.Now().UnixMilli())
	assassinAdvanceTo(ar, fc, fc.Now().UnixMilli()+700)
	if p2.HP.String() != "2208.678" {
		t.Fatalf("stab1 p2.HP = %s, want 2208.678", p2.HP.String())
	}

	// Second roll + stab within 3000ms of 322322 -> +25% amp (2208.678 -> 1449.526) and stack 2.
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p2.Position = geometry.IntPoint{X: 564, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 400, DY: 612,
	}), fc.Now().UnixMilli())
	assassinAdvanceTo(ar, fc, fc.Now().UnixMilli()+400)
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), fc.Now().UnixMilli())
	assassinAdvanceTo(ar, fc, fc.Now().UnixMilli()+700)
	if p2.HP.String() != "1449.526" {
		t.Fatalf("stab2 p2.HP = %s, want 1449.526", p2.HP.String())
	}
	if b322, ok := p2.BuffByTemplate(322322, fc.Now().UnixMilli()); !ok || b322.Stacks != 2 {
		t.Fatalf("expected 322322 stack=2 after stab2, got %+v ok=%v", b322, ok)
	}

	// Third roll + stab within 3000ms -> +50% amp (1449.526 -> 538.543), stacks remain capped at 2.
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p2.Position = geometry.IntPoint{X: 564, Y: 612}
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 400, DY: 612,
	}), fc.Now().UnixMilli())
	assassinAdvanceTo(ar, fc, fc.Now().UnixMilli()+400)
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	// Verify stabTarget rejects exact overlap (dist == 0), invisible target (26 without 32), and accepts dest == start recast!
	p1.Position = p2.Position
	if pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), fc.Now().UnixMilli()); len(pkts) != 0 {
		t.Fatalf("stabTarget with dist==0 should emit 0 packets, got %d", len(pkts))
	}
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p2.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p2.ID, DurationMS: 200, HasDuration: true}, fc.Now().UnixMilli())
	ar.FlushPackets()
	if pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), fc.Now().UnixMilli()); len(pkts) != 0 {
		t.Fatalf("stabTarget against stealth target should emit 0 packets, got %d", len(pkts))
	}
	p2.RemoveBuffByTemplate(ar, 358902, fc.Now().UnixMilli())
	ar.FlushPackets()
	// Recast with dest == start still succeeds when target is in 300px!
	stab3Pkts := ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(p1.Position.X), DY: int16(p1.Position.Y),
	}), fc.Now().UnixMilli())
	if len(stab3Pkts) == 0 {
		t.Fatal("expected Space recast with dest == start to succeed when target in range")
	}
	stab3RunPkts := assassinAdvanceTo(ar, fc, fc.Now().UnixMilli()+700)
	if p2.HP.String() != "538.543" {
		t.Fatalf("stab3 p2.HP = %s, want 538.543", p2.HP.String())
	}
	if b322, ok := p2.BuffByTemplate(322322, fc.Now().UnixMilli()); !ok || b322.Stacks != 2 {
		t.Fatalf("expected 322322 capped at stack=2 after stab3, got %+v ok=%v", b322, ok)
	}
	saw322321 := false
	for _, pkt := range stab3RunPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			su, _ := arena.DecodeSceneUpdate(pkt.Payload)
			for _, sk := range su.Skills {
				if sk.SkillID == 322321 && sk.Target == uint32(p2.ID) {
					saw322321 = true
				}
			}
		}
	}
	if !saw322321 {
		t.Fatal("expected 322321 SkillEvent on stab hit")
	}

	// 2. Natural 322302 expiry at T+3000ms emits both S1579 and S1572 reverting slot 2 to 322301.
	assassinAdvanceTo(ar, fc, fc.Now().UnixMilli()+6500)
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p2.Position = geometry.IntPoint{X: 1200, Y: 612}
	tRollExp := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 564, DY: 612,
	}), tRollExp)
	ar.FlushPackets()
	expPkts := assassinAdvanceTo(ar, fc, tRollExp+3020)
	var expS1579, expS1572 int
	for _, pkt := range expPkts {
		if pkt.MsgID == protocol.MsgSBattleCooldownChg {
			sk, sl, _, _, _ := decodeAssassinCooldownChg(t, pkt.Payload)
			if sl == 2 && sk == 322301 {
				expS1579++
			}
		} else if pkt.MsgID == protocol.MsgSBattleCooldown {
			if dec, err := arena.DecodeCooldown(pkt.Payload); err == nil && dec.Slot == 2 && dec.SkillID == 322301 {
				expS1572++
			}
		}
	}
	if expS1579 != 1 || expS1572 != 1 {
		t.Fatalf("natural 322302 expiry packets: s1579=%d s1572=%d, want 1 & 1", expS1579, expS1572)
	}

	// 3. E stealth natural expiry at T+12000ms grants Frenzy 322211..322214 and stops 305221 warn ticks.
	tE := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), tE)
	assassinAdvanceTo(ar, fc, tE+12000)
	if p1.HasBuff(322201, fc.Now().UnixMilli()) || p1.IsUntargetable(ar, fc.Now().UnixMilli()) {
		t.Fatal("expected E stealth 322201 to expire at T+12000ms")
	}
	for _, tmpl := range []int{322211, 322212, 322213, 322214} {
		if !p1.HasBuff(tmpl, fc.Now().UnixMilli()) {
			t.Fatalf("expected Frenzy buff %d after E natural expiry", tmpl)
		}
	}
	assassinAdvanceTo(ar, fc, tE+13100)
	if p2.HasBuff(305221, fc.Now().UnixMilli()) {
		t.Fatal("warn buff 305221 should not refresh after E expired")
	}

	// 4. R mark decaying slow (322402: 85 -> 94 -> 102) and cleansed 322404 cancels detonation.
	p1.Position = geometry.IntPoint{X: 444, Y: 612}
	p2.Position = geometry.IntPoint{X: 564, Y: 612}
	p2.HP = pycompat.MustDecimal("2816")
	tR := fc.Now().UnixMilli()
	ar.HandleInput(p1.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 564, DY: 612,
	}), tR)
	assassinAdvanceTo(ar, fc, tR+300)
	tMarked := fc.Now().UnixMilli()
	if spd := pycompat.Round(p2.Speed(ar, tMarked)); spd != 85 {
		t.Fatalf("322402 initial slow speed = %d, want 85", spd)
	}
	assassinAdvanceTo(ar, fc, tMarked+1000)
	if spd := pycompat.Round(p2.Speed(ar, fc.Now().UnixMilli())); spd != 94 {
		t.Fatalf("322402 t+1s speed = %d, want 94", spd)
	}
	assassinAdvanceTo(ar, fc, tMarked+2000)
	if spd := pycompat.Round(p2.Speed(ar, fc.Now().UnixMilli())); spd != 102 {
		t.Fatalf("322402 t+2s speed = %d, want 102", spd)
	}
	// Cleanse 322404 -> mark detonation at T+3000ms must NOT fire.
	p2.RemoveBuffByTemplate(ar, 322404, fc.Now().UnixMilli())
	hpBeforeDet := p2.HP.String()
	assassinAdvanceTo(ar, fc, tMarked+3200)
	if p2.HP.String() != hpBeforeDet || p2.HasBuff(322412, fc.Now().UnixMilli()) {
		t.Fatalf("cleansed 322404 should cancel detonation: HP %s->%s", hpBeforeDet, p2.HP.String())
	}

	// 5. Non-player-1 (ID != 1) Assassin emits S1572 (never S1579) on OnSpawn and Space roll.
	cat := loadCatalogForTanks(t)
	bm, _ := geometry.LoadBattleMap(cat, 101)
	fc2 := clock.NewFake(time.UnixMilli(1_000_000))
	arNP1, _ := arena.NewArena(arena.ArenaConfig{
		MatchID: "assassin-non-p1", SceneID: 1002, MapID: 101, Map: bm, Catalog: cat, Clock: fc2,
		RNG: pycompat.NewPythonRandom(1048, nil),
	})
	sAssa, _ := cat.TankStats(10000048, 5, 0)
	aNonP1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 30000795, Name: "AssassinP2", TankID: 10000048, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 600, Y: 612},
		Stats: sAssa, Behavior: tanks.NewBehavior(10000048, cat),
	})
	arNP1.AddActor(aNonP1, fc2.Now().UnixMilli())
	np1Spawn := arNP1.FlushPackets()
	s1572Cnt := 0
	for _, pkt := range np1Spawn {
		if pkt.MsgID == protocol.MsgSBattleCooldownChg {
			t.Fatal("non-ID-1 Assassin must not emit S1579")
		}
		if pkt.MsgID == protocol.MsgSBattleCooldown {
			s1572Cnt++
		}
	}
	if s1572Cnt != 4 {
		t.Fatalf("non-ID-1 OnSpawn emitted %d S1572 packets, want 4", s1572Cnt)
	}
}
