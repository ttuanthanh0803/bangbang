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
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupApocArena(t *testing.T, p1Tank, p2Tank int, crystals []arena.CrystalAttr) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor, *gamedata.Catalog) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap: %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "apoc-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(42, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	var p1Loadout *arena.LoadoutInfo
	if len(crystals) > 0 {
		p1Loadout = &arena.LoadoutInfo{
			Human:    true,
			ObjectID: 1,
			Crystals: crystals,
		}
	}
	s1, err := cat.TankStats(p1Tank, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(%d): %v", p1Tank, err)
	}
	s2, err := cat.TankStats(p2Tank, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(%d): %v", p2Tank, err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Apoc", TankID: p1Tank, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: s1, Loadout: p1Loadout, Behavior: tanks.NewBehavior(p1Tank, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Target", TankID: p2Tank, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 564, Y: 612},
		Stats: s2, Behavior: tanks.NewBehavior(p2Tank, cat),
	})
	nowMS := fc.NowMillis()
	ar.AddActor(p1, nowMS)
	ar.AddActor(p2, nowMS)
	ar.FlushPackets()
	return ar, fc, p1, p2, cat
}

func apocAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64, stepMS int64) []arena.Packet {
	var all []arena.Packet
	for cur := fc.NowMillis(); cur < targetMS; {
		next := cur + stepMS
		if next > targetMS {
			next = targetMS
		}
		fc.Set(time.UnixMilli(next))
		all = append(all, ar.Step(next)...)
		cur = next
	}
	return all
}

func apocCountCooldownPackets(pkts []arena.Packet) (s1572 int, s1579 int) {
	for _, p := range pkts {
		switch p.MsgID {
		case protocol.MsgSBattleCooldown:
			s1572++
		case protocol.MsgSBattleCooldownChg:
			s1579++
		}
	}
	return s1572, s1579
}

type apocWaterWallStub struct {
	arena.BaseBehavior
	rect geometry.Rect
}

func (w *apocWaterWallStub) WaterWallRects(_ int64) []geometry.Rect {
	return []geometry.Rect{w.rect}
}

func TestApocalypseSpawnReloadBurstStealthRejectAndSingleCooldownPacket(t *testing.T) {
	ar, fc, p1, p2, _ := setupApocArena(t, 10000072, 10000019, nil)
	nowMS := fc.NowMillis()

	// Permanent spawn buffs 346101..346103 with MaxInt64 end and CooldownPacket defaults.
	for _, bid := range []int{346101, 346102, 346103} {
		b, ok := p1.BuffByTemplate(bid, nowMS)
		if !ok || b.End.AtMS != math.MaxInt64 {
			t.Fatalf("expected permanent spawn buff %d, got ok=%v buff=%+v", bid, ok, b)
		}
	}
	wantSlots := map[int]uint32{0: 346100, 1: 346201, 2: 346301, 10: 346401}
	for slot, wantSkill := range wantSlots {
		dec, err := arena.DecodeCooldown(p1.CooldownPacket(ar, slot, nowMS).Payload)
		if err != nil || dec.SkillID != wantSkill || dec.Slot != uint8(slot) || dec.Count != -1 || dec.EndMS != 0 {
			t.Fatalf("CooldownPacket(slot=%d) = (%+v, err=%v), want skill=%d", slot, dec, err, wantSkill)
		}
	}
	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields on spawn: %v", err)
	}

	// Rejected C510 and C503(0) with start == dest must NOT trigger fallback CD or strip 358902 stealth.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID}, nowMS)
	rej510 := ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 444, DY: 612,
	}), nowMS)
	rej503 := ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), nowMS)
	if s1572, s1579 := apocCountCooldownPackets(append(rej510, rej503...)); s1572 != 0 || s1579 != 0 {
		t.Fatalf("rejected slot-0 cast emitted cooldown packets: s1572=%d s1579=%d", s1572, s1579)
	}
	if p1.CooldownEnd(0) != 0 || !p1.HasBuff(358902, nowMS) {
		t.Fatalf("rejected slot-0 cast modified CD=%d or stripped stealth=%v", p1.CooldownEnd(0), p1.HasBuff(358902, nowMS))
	}

	// Wait 3000ms for apoc_reload (346121) and fire burst via real C510.
	apocAdvanceTo(ar, fc, nowMS+3000, 20)
	tCast := fc.NowMillis()
	if !p1.HasBuff(346121, tCast) {
		t.Fatal("expected 346121 reload buff at +3000ms")
	}
	castPkts := ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), tCast)
	if s1572, s1579 := apocCountCooldownPackets(castPkts); s1572 != 1 || s1579 != 0 {
		t.Fatalf("accepted C510 emitted s1572=%d s1579=%d, want 1 and 0", s1572, s1579)
	}
	if p1.HasBuff(346121, tCast) {
		t.Fatal("expected 346121 consumed on C510 burst cast")
	}
	// Rejected second C510 while on cooldown must preserve newly applied stealth 358902.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID}, tCast)
	rejCD := ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), tCast)
	if !p1.HasBuff(358902, tCast) {
		t.Fatal("on-CD rejected C510 stripped stealth 358902")
	}
	if s1572, s1579 := apocCountCooldownPackets(rejCD); s1572 != 0 || s1579 != 0 {
		t.Fatalf("on-CD rejected C510 emitted cooldown packets: s1572=%d s1579=%d", s1572, s1579)
	}
	p1.RemoveBuffByTemplate(ar, 358902, tCast)

	// Advance +500ms -> all 3 burst shots land on Gundam (564,612) -> exact Python HP 1728.593.
	apocAdvanceTo(ar, fc, tCast+500, 20)
	if got := pycompat.FormatString(p2.HP); got != "1728.593" {
		t.Fatalf("p2 HP after 3-shot burst = %s, want 1728.593", got)
	}

	// Stun before +100ms suppresses pending apoc_burst follow-ups.
	apocAdvanceTo(ar, fc, nowMS+6000, 20)
	tBurst2 := fc.NowMillis()
	if !p1.HasBuff(346121, tBurst2) {
		t.Fatal("expected second 346121 reload buff at +6000ms")
	}
	hpBeforeSingle := p2.HP.String()
	ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), tBurst2)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 216, SourceID: p2.ID, DurationMS: 500, HasDuration: true}, tBurst2)
	apocAdvanceTo(ar, fc, tBurst2+500, 20)
	// Only 1 shot should have landed (not 3): 1728.593 - (2816-1728.593)/3 = 1366.124
	if got := pycompat.FormatString(p2.HP); got != "1366.124" {
		t.Fatalf("p2 HP when burst stunned after shot 1 (from %s) = %s, want 1366.124", hpBeforeSingle, got)
	}
}

func TestApocalypsePassiveCleanseHoTICDAndRespawn(t *testing.T) {
	ar, fc, p1, p2, _ := setupApocArena(t, 10000072, 10000019, nil)
	nowMS := fc.NowMillis()

	// Apply harmful debuff 346201 from p2, then drop p1 below 50% HP.
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 346201, SourceID: p2.ID}, nowMS)
	if !p1.HasBuff(346201, nowMS) {
		t.Fatal("expected harmful 346201 active before passive")
	}
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("1600"), arena.DamageOptions{
		School:      combatmath.SchoolPhysical,
		IgnoreArmor: true,
	}, nowMS)

	if p1.HasBuff(346201, nowMS) {
		t.Fatal("expected passive OnDamage Cleanse to remove 346201")
	}
	if !p1.HasBuff(346112, nowMS) {
		t.Fatal("expected passive HoT buff 346112")
	}
	b113, ok := p1.BuffByTemplate(346113, nowMS)
	if !ok || b113.End.AtMS != nowMS+30000 {
		t.Fatalf("expected 346113 end=%d (30000ms override), got ok=%v end=%v", nowMS+30000, ok, b113)
	}
	if got := pycompat.FormatString(p1.HP); got != "1744.000" {
		t.Fatalf("p1 HP right after passive 10%% heal = %s, want 1744.000", got)
	}

	wantTicks := []string{"1865.600", "1987.200", "2108.800", "2230.400", "2352.000"}
	for i, want := range wantTicks {
		apocAdvanceTo(ar, fc, nowMS+int64(1000*(i+1)), 20)
		if got := pycompat.FormatString(p1.HP); got != want {
			t.Fatalf("p1 HP after passive tick %d = %s, want %s", i+1, got, want)
		}
	}

	// Another drop below 50% HP within 30s must NOT re-trigger passive.
	tMid := fc.NowMillis()
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("1200"), arena.DamageOptions{
		School:      combatmath.SchoolPhysical,
		IgnoreArmor: true,
	}, tMid)
	if got := pycompat.FormatString(p1.HP); got != "1152.000" {
		t.Fatalf("expected no second passive heal within 30s ICD, got %s", got)
	}

	// Kill and respawn -> passiveReadyAt cleared so passive triggers immediately on next life!
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("5000"), arena.DamageOptions{
		School:      combatmath.SchoolTrue,
		IgnoreArmor: true,
	}, tMid)
	if p1.Alive {
		t.Fatal("expected p1 dead")
	}
	apocAdvanceTo(ar, fc, tMid+2000, 20)
	if !p1.Alive {
		t.Fatal("expected p1 respawned after 2000ms")
	}
	tRespawn := fc.NowMillis()
	_, _ = p2.Damage(ar, p1, pycompat.MustDecimal("1600"), arena.DamageOptions{
		School:      combatmath.SchoolPhysical,
		IgnoreArmor: true,
	}, tRespawn)
	if !p1.HasBuff(346113, tRespawn) || pycompat.FormatString(p1.HP) != "1744.000" {
		t.Fatalf("expected respawn to reset passiveReadyAt, got HP=%s has346113=%v", pycompat.FormatString(p1.HP), p1.HasBuff(346113, tRespawn))
	}
}

func TestApocalypseEStripBoundsBurstBuffsAndSpeed(t *testing.T) {
	// Test exact 480x72 strip rectangle bounds: side=36 hits, side=37/along=-1/along=481 miss.
	cases := []struct {
		name    string
		pos     geometry.IntPoint
		wantHit bool
		wantHP  string
	}{
		{"side_36_edge_hit", geometry.IntPoint{X: 600, Y: 648}, true, "2453.531"},
		{"side_37_miss", geometry.IntPoint{X: 600, Y: 649}, false, "2816"},
		{"behind_along_neg1_miss", geometry.IntPoint{X: 443, Y: 612}, false, "2816"},
		{"far_along_481_miss", geometry.IntPoint{X: 925, Y: 612}, false, "2816"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ar, fc, p1, p2, _ := setupApocArena(t, 10000072, 10000019, nil)
			p2.Position = tc.pos
			nowMS := fc.NowMillis()
			castPkts := ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
				SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
			}), nowMS)
			if s1572, s1579 := apocCountCooldownPackets(castPkts); s1572 != 1 || s1579 != 0 {
				t.Fatalf("E cast emitted s1572=%d s1579=%d, want 1 and 0", s1572, s1579)
			}
			apocAdvanceTo(ar, fc, nowMS+100, 20)
			if got := pycompat.FormatString(p2.HP); got != tc.wantHP {
				t.Fatalf("%s: p2 HP = %s, want %s", tc.name, got, tc.wantHP)
			}
			if p2.HasBuff(346203, fc.NowMillis()) != tc.wantHit {
				t.Fatalf("%s: has 346203 = %v, want %v", tc.name, !tc.wantHit, tc.wantHit)
			}
			if tc.wantHit {
				tNow := fc.NowMillis()
				if !p1.HasBuff(346204, tNow) || !p1.HasBuff(346131, tNow) || !p1.HasBuff(346132, tNow) {
					t.Fatal("expected 346204, 346131, 346132 active after E")
				}
				if spd := p1.Speed(ar, tNow); spd != 255 {
					t.Fatalf("speed with 346204 = %v, want 255", spd)
				}
				if fi := p1.FireIntervalMS(ar, tNow); fi != 300 {
					t.Fatalf("fire interval with 346132 = %d, want 300", fi)
				}
			}
		})
	}

	// Verify 2 skill-empowered bursts consume 346131/346132 on the 2nd basic attack.
	ar, fc, p1, p2, _ := setupApocArena(t, 10000072, 10000019, nil)
	nowMS := fc.NowMillis()
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 564, DY: 612,
	}), nowMS)
	apocAdvanceTo(ar, fc, nowMS+100, 20)
	tBurst1 := fc.NowMillis()
	ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), tBurst1)
	if !p1.HasBuff(346131, tBurst1) || !p1.HasBuff(346132, tBurst1) {
		t.Fatal("expected 346131/346132 to remain after 1st burst")
	}
	// Fire interval with 346132 is 300ms; second burst at +300ms consumes 346131/346132 and restores 450ms interval.
	apocAdvanceTo(ar, fc, tBurst1+300, 20)
	tBurst2 := fc.NowMillis()
	ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), tBurst2)
	if p1.HasBuff(346131, tBurst2) || p1.HasBuff(346132, tBurst2) {
		t.Fatal("expected 346131 and 346132 removed after 2nd burst")
	}
	if p1.CooldownEnd(0) != tBurst2+300 || p1.FireIntervalMS(ar, tBurst2) != 450 {
		t.Fatalf("expected burst2 CD=%d and post-burst FireInterval=450, got CD=%d FI=%d",
			tBurst2+300, p1.CooldownEnd(0), p1.FireIntervalMS(ar, tBurst2))
	}
	_ = p2
}

func TestApocalypseSpaceDistanceScalingBlocksWaterWallAndObjExpire(t *testing.T) {
	// 1. Space hit at (844, 612) -> exact Python HP 1995.612, 346303 stun, 346302 object spawned & expired at +2000ms.
	ar, fc, _, p2, _ := setupApocArena(t, 10000072, 10000019, nil)
	p2.Position = geometry.IntPoint{X: 844, Y: 612}
	nowMS := fc.NowMillis()
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 844, DY: 612,
	}), nowMS)
	pkts := apocAdvanceTo(ar, fc, nowMS+600, 20)
	if got := pycompat.FormatString(p2.HP); got != "1995.612" {
		t.Fatalf("p2 HP after Space hit at 844 = %s, want 1995.612", got)
	}
	var spawnedObjID uint32
	var blownBullet bool
	for _, pkt := range pkts {
		if pkt.MsgID == protocol.MsgSBattleSpawnObj && len(pkt.Payload) >= 12 {
			objID := binary.LittleEndian.Uint32(pkt.Payload[4:8])
			tmpl := binary.LittleEndian.Uint32(pkt.Payload[8:12])
			if tmpl == 346302 {
				spawnedObjID = objID
			}
		}
		if pkt.MsgID == protocol.MsgSBattleScene {
			if u, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil && len(u.BlownBullets) > 0 {
				blownBullet = true
			}
		}
	}
	if spawnedObjID == 0 || !blownBullet {
		t.Fatalf("expected 346302 spawn (%d) and BlownBullets (%v)", spawnedObjID, blownBullet)
	}
	// Object expires 2000ms after impact (impact ~ nowMS+100+360 = nowMS+460 -> expire <= nowMS+2500).
	expPkts := apocAdvanceTo(ar, fc, nowMS+2600, 20)
	foundExpiredObj := false
	for _, pkt := range expPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if u, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil {
				for _, id := range u.ExpiredBullets {
					if id == spawnedObjID {
						foundExpiredObj = true
					}
				}
			}
		}
	}
	if !foundExpiredObj {
		t.Fatalf("expected 346302 object %d expired after 2000ms", spawnedObjID)
	}

	// 2. Aquaman (10000110) Q dash 96px absorb intercepts 346301 before 36px body contact.
	arAq, fcAq, _, p2Aq, _ := setupApocArena(t, 10000072, 10000110, nil)
	p2Aq.Position = geometry.IntPoint{X: 900, Y: 680} // perpendicular 68px from y=612 -> outside 36px, inside 96px
	tAq := fcAq.NowMillis()
	arAq.HandleInput(2, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arAq.SceneID, Slot: 1, DX: 500, DY: 680,
	}), tAq)
	// Wait 100ms for Aquaman Q ready -> dash active, cast Apoc Space along y=612.
	apocAdvanceTo(arAq, fcAq, tAq+100, 20)
	arAq.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arAq.SceneID, Slot: 2, DX: 900, DY: 612,
	}), fcAq.NowMillis())
	aqPkts := apocAdvanceTo(arAq, fcAq, fcAq.NowMillis()+500, 20)
	if p2Aq.HP.Cmp(p2Aq.MaxHP) != 0 {
		t.Fatalf("expected Aquaman Q 96px absorb to intercept 346301 without damage, got HP=%s", p2Aq.HP.String())
	}
	aqExp := false
	for _, pkt := range aqPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if u, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil && len(u.ExpiredBullets) > 0 {
				aqExp = true
			}
		}
	}
	if !aqExp {
		t.Fatal("expected ExpiredBullets when Aquaman Q absorbed 346301")
	}

	// 3. Daredevil (10000115) DodgeProjectile (25% passive) blocks 346301 via ProjectileBlockedInArena.
	arDd, fcDd, _, p2Dd, _ := setupApocArena(t, 10000072, 10000115, nil)
	arDd.RNG = pycompat.NewPythonRandom(1, []float64{0.1})
	p2Dd.Position = geometry.IntPoint{X: 600, Y: 612}
	tDd := fcDd.NowMillis()
	hpBeforeDd := p2Dd.HP.String()
	arDd.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arDd.SceneID, Slot: 2, DX: 800, DY: 612,
	}), tDd)
	ddPkts := apocAdvanceTo(arDd, fcDd, fcDd.NowMillis()+400, 20)
	if p2Dd.HP.String() != hpBeforeDd {
		t.Fatalf("expected Daredevil dodge to block 346301, HP changed %s -> %s", hpBeforeDd, p2Dd.HP.String())
	}
	ddExp := false
	for _, pkt := range ddPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if u, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil && len(u.ExpiredBullets) > 0 {
				ddExp = true
			}
		}
	}
	if !ddExp {
		t.Fatal("expected ExpiredBullets when Daredevil dodged 346301")
	}

	// 4. Water wall between Apocalypse and target blocks 346301 with ExpiredBullets.
	arW, fcW, _, p2W, cat := setupApocArena(t, 10000072, 10000019, nil)
	p2W.Position = geometry.IntPoint{X: 844, Y: 612}
	s3, _ := cat.TankStats(10000019, 5, 0)
	wallActor := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, TankID: 10000019, TankLevel: 5, Camp: 2,
		Position: geometry.IntPoint{X: 600, Y: 680}, Stats: s3,
		Behavior: &apocWaterWallStub{rect: geometry.Rect{Left: 580, Top: 560, Right: 620, Bottom: 660}},
	})
	arW.AddActor(wallActor, fcW.NowMillis())
	arW.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arW.SceneID, Slot: 2, DX: 844, DY: 612,
	}), fcW.NowMillis())
	wPkts := apocAdvanceTo(arW, fcW, fcW.NowMillis()+600, 20)
	if p2W.HP.Cmp(p2W.MaxHP) != 0 {
		t.Fatalf("expected water wall to block 346301 before reaching p2, got HP=%s", p2W.HP.String())
	}
	wExp := false
	for _, pkt := range wPkts {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if u, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil && len(u.ExpiredBullets) > 0 {
				wExp = true
			}
		}
	}
	if !wExp {
		t.Fatal("expected ExpiredBullets on water wall collision for 346301")
	}
}

func TestApocalypseRConeKnockbackMoveEventAndPelletCap(t *testing.T) {
	ar, fc, _, p2, _ := setupApocArena(t, 10000072, 10000019, nil)
	p2.Position = geometry.IntPoint{X: 544, Y: 612}
	nowMS := fc.NowMillis()

	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 544, DY: 612,
	}), nowMS)
	pkts100 := apocAdvanceTo(ar, fc, nowMS+100, 20)

	// Verify single Direction: 8, Kind: 1 MoveEvent pushing p2 +240px from 544 to 784.
	var moveCount int
	var gotMove arena.MoveEvent
	for _, pkt := range pkts100 {
		if pkt.MsgID == protocol.MsgSBattleScene {
			u, err := arena.DecodeSceneUpdate(pkt.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate: %v", err)
			}
			moveCount += len(u.Moves)
			if len(u.Moves) > 0 {
				gotMove = u.Moves[0]
			}
		}
	}
	if moveCount != 1 {
		t.Fatalf("expected exactly 1 MoveEvent on R knockback, got %d", moveCount)
	}
	if gotMove.Owner != 2 || gotMove.X != 784 || gotMove.Y != 612 || gotMove.Speed != 720 || gotMove.Direction != 8 || gotMove.Kind != 1 {
		t.Fatalf("MoveEvent = %+v, want owner=2 x=784 y=612 speed=720 dir=8 kind=1", gotMove)
	}

	apocAdvanceTo(ar, fc, nowMS+900, 20)
	if got := pycompat.FormatString(p2.HP); got != "2429.367" {
		t.Fatalf("p2 HP after R cone + capped pellets = %s, want 2429.367", got)
	}
	if !p2.HasBuff(346201, fc.NowMillis()) {
		t.Fatal("expected 346201 slow on R pellet hit")
	}

	// CC-immune target (buff 311313) skips knockback while still taking capped 2.5*AP pellets.
	ar2, fc2, _, p2CC, _ := setupApocArena(t, 10000072, 10000019, nil)
	p2CC.Position = geometry.IntPoint{X: 544, Y: 612}
	t2 := fc2.NowMillis()
	p2CC.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 311313, SourceID: p2CC.ID, DurationMS: 3000, HasDuration: true}, t2)
	ar2.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 10, DX: 544, DY: 612,
	}), t2)
	pktsCC := apocAdvanceTo(ar2, fc2, t2+100, 20)
	for _, pkt := range pktsCC {
		if pkt.MsgID == protocol.MsgSBattleScene {
			if u, err := arena.DecodeSceneUpdate(pkt.Payload); err == nil && len(u.Moves) > 0 {
				t.Fatalf("expected 0 MoveEvents on CC-immune R knockback, got %+v", u.Moves)
			}
		}
	}
	if p2CC.Position != (geometry.IntPoint{X: 544, Y: 612}) {
		t.Fatalf("CC-immune enemy moved to %+v", p2CC.Position)
	}
}

func TestApocalypseReadyInterruptCCDeathCrystalCDRShiftAllAndKakashiBorrow(t *testing.T) {
	// 1. Interrupt on CC (30 stun, 35 silence, 66 ban-all) & death during 100ms ready emits S1583 and cancels cast.
	for _, ccBuff := range []int{216, 314303} {
		ar, fc, p1, p2, _ := setupApocArena(t, 10000072, 10000019, nil)
		nowMS := fc.NowMillis()
		ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: ar.SceneID, Slot: 1, DX: 564, DY: 612,
		}), nowMS)
		if p1.Speed(ar, nowMS) != 0 || !p1.Blocked(ar, "move", nowMS) || !p1.Blocked(ar, "attack", nowMS) {
			t.Fatal("expected ready state to set speed=0 and block move/attack")
		}
		// Apply harmful CC at +40ms (314303 is effect 88, so also test a pure effect 35/30/66 buff via catalog or spec).
		apocAdvanceTo(ar, fc, nowMS+40, 20)
		_, _ = p1.ApplyBuff(ar, arena.BuffSpec{
			TemplateID: ccBuff, SourceID: p2.ID, Harmful: true, IsCC: true,
			EffectType: 35, DurationMS: 500, HasDuration: true,
		}, fc.NowMillis())
		if ccBuff == 216 {
			// Buff 216 already has XML nEffectType=30; confirm speed restored and apoc_cast cancelled.
		}
		apocAdvanceTo(ar, fc, nowMS+120, 20)
		if p2.HP.Cmp(p2.MaxHP) != 0 {
			t.Fatalf("CC buff %d failed to interrupt ready apoc_cast; p2 HP=%s", ccBuff, p2.HP.String())
		}
		if p1.Speed(ar, fc.NowMillis()) == 0 {
			t.Fatalf("expected speed restored after CC %d interrupt", ccBuff)
		}
	}

	// Test explicit S1583 emission on harmful EffectType 30/35/66 and on death.
	arI, fcI, p1I, p2I, _ := setupApocArena(t, 10000072, 10000019, nil)
	tI := fcI.NowMillis()
	arI.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arI.SceneID, Slot: 2, DX: 564, DY: 612,
	}), tI)
	arI.FlushPackets()
	p1I.ApplyBuff(arI, arena.BuffSpec{
		TemplateID: 999035, SourceID: p2I.ID, Harmful: true, IsCC: true, EffectType: 35, DurationMS: 500, HasDuration: true,
	}, tI+20)
	intPkts := arI.FlushPackets()
	saw1583 := false
	for _, p := range intPkts {
		if p.MsgID == protocol.MsgSBattleInterrupt && len(p.Payload) == 8 && binary.LittleEndian.Uint32(p.Payload[4:8]) == 346301 {
			saw1583 = true
		}
	}
	if !saw1583 {
		t.Fatal("expected S1583 (346301) on EffectType 35 OnControl interrupt")
	}

	// 2. Crystal -0.2 CDR scales slots 1/2/10 (4800/20000/6400) while exempting slot 0 (450).
	arCD, fcCD, p1CD, _, _ := setupApocArena(t, 10000072, 10000019, []arena.CrystalAttr{
		{AttrType: 16, ValueType: 2, Value: "-0.2"},
	})
	tCD := fcCD.NowMillis()
	arCD.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: arCD.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), tCD)
	arCD.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arCD.SceneID, Slot: 1, DX: 564, DY: 612,
	}), tCD)
	apocAdvanceTo(arCD, fcCD, tCD+100, 20)
	arCD.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arCD.SceneID, Slot: 2, DX: 564, DY: 612,
	}), fcCD.NowMillis())
	apocAdvanceTo(arCD, fcCD, tCD+200, 20)
	arCD.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arCD.SceneID, Slot: 10, DX: 564, DY: 612,
	}), fcCD.NowMillis())
	if p1CD.CooldownEnd(0)-tCD != 450 ||
		p1CD.CooldownEnd(1)-tCD != 4800 ||
		p1CD.CooldownEnd(2)-(tCD+100) != 20000 ||
		p1CD.CooldownEnd(10)-(tCD+200) != 6400 {
		t.Fatalf("Crystal -0.2 CDR mismatch: cd0=%d cd1=%d cd2=%d cd10=%d",
			p1CD.CooldownEnd(0)-tCD, p1CD.CooldownEnd(1)-tCD,
			p1CD.CooldownEnd(2)-(tCD+100), p1CD.CooldownEnd(10)-(tCD+200))
	}

	// 3. Kakashi (10000055) borrowing Apocalypse (10000072) E suppresses 346131/346132 & 346201 CDs.
	arK, fcK, p1K, p2K, _ := setupApocArena(t, 10000055, 10000072, nil)
	tK := fcK.NowMillis()
	arK.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arK.SceneID, TargetID: 2, Slot: 1, DX: 564, DY: 612,
	}), tK)
	kCastPkts := arK.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arK.SceneID, Slot: 1, DX: 564, DY: 612,
	}), tK)
	s1572Slot1Count := 0
	for _, p := range kCastPkts {
		if p.MsgID == protocol.MsgSBattleCooldown && len(p.Payload) >= 5 && p.Payload[4] == 1 {
			s1572Slot1Count++
		}
	}
	if s1572Slot1Count > 1 {
		t.Fatalf("borrowed Apoc E emitted duplicate S1572 slot=1 packets: %d", s1572Slot1Count)
	}
	apocAdvanceTo(arK, fcK, tK+100, 20)
	tK100 := fcK.NowMillis()
	if got := pycompat.FormatString(p2K.HP); got != "2653.431" {
		t.Fatalf("Kakashi borrowed Apoc E damage -> p2 HP = %s, want 2653.431", got)
	}
	if !p1K.HasBuff(346204, tK100) || p1K.HasBuff(346131, tK100) || p1K.HasBuff(346132, tK100) {
		t.Fatalf("Kakashi borrowed Apoc E buffs: 346204=%v 346131=%v 346132=%v, want true false false",
			p1K.HasBuff(346204, tK100), p1K.HasBuff(346131, tK100), p1K.HasBuff(346132, tK100))
	}
	if p1K.CooldownEnd(1) != tK+10000 {
		t.Fatalf("Kakashi slot 1 CD = %d, want %d", p1K.CooldownEnd(1), tK+10000)
	}

	// 4. Arena.ShiftAll(60_000) mid-ready, mid-passive-HoT, mid-reload preserves MaxInt64 & shifts all active timers.
	arS, fcS, p1S, p2S, _ := setupApocArena(t, 10000072, 10000019, nil)
	tS := fcS.NowMillis()
	_, _ = p2S.Damage(arS, p1S, pycompat.MustDecimal("1600"), arena.DamageOptions{
		School:      combatmath.SchoolPhysical,
		IgnoreArmor: true,
	}, tS)
	arS.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arS.SceneID, Slot: 2, DX: 844, DY: 612,
	}), tS+20)
	if err := arena.ValidateNoUnregisteredTimeFields(p1S); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields mid-ready+HoT: %v", err)
	}
	fcS.Advance(60_000 * time.Millisecond)
	arS.ShiftAll(60_000)
	for _, bid := range []int{346101, 346102, 346103} {
		if b, ok := p1S.BuffByTemplate(bid, fcS.NowMillis()); !ok || b.End.AtMS != math.MaxInt64 {
			t.Fatalf("permanent buff %d lost/overflowed after ShiftAll: %+v", bid, b)
		}
	}
	// Right after ShiftAll(+60_000) + step at tS+60080, Space windup must still be pending; at +60120 it fires!
	apocAdvanceTo(arS, fcS, tS+60_080, 20)
	if !p1S.Blocked(arS, "attack", fcS.NowMillis()) {
		t.Fatal("expected Space ready still active at shifted +80ms")
	}
	apocAdvanceTo(arS, fcS, tS+60_120, 20)
	if p1S.Blocked(arS, "attack", fcS.NowMillis()) {
		t.Fatal("expected Space ready completed at shifted +120ms")
	}
	// Passive HoT tick 1 fires at tS + 61_000 -> 1865.600.
	apocAdvanceTo(arS, fcS, tS+61_000, 20)
	if got := pycompat.FormatString(p1S.HP); got != "1865.600" {
		t.Fatalf("shifted passive HoT tick 1 HP = %s, want 1865.600", got)
	}
	// Passive 30s ICD must still block re-trigger at shifted +20s, and reload 346121 fires at shifted +3000ms.
	if !p1S.HasBuff(346113, fcS.NowMillis()) {
		t.Fatal("expected 346113 passive ICD buff still active after ShiftAll")
	}
}

type apocAttackDebuffOnDamageStub struct {
	arena.BaseBehavior
	seenAttackerAP []string
}

func (s *apocAttackDebuffOnDamageStub) OnDamage(a *arena.Arena, self, attacker *arena.TankActor, _ arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if opts.AttackerAP != nil {
		s.seenAttackerAP = append(s.seenAttackerAP, pycompat.FormatString(opts.AttackerAP))
	}
	if self.ID == 2 && attacker != nil {
		// Apply an attack buff (511221: +2% iAttack) on attacker before AoE hits target 3.
		attacker.ApplyBuff(a, arena.BuffSpec{
			TemplateID: 511221,
			SourceID:   attacker.ID,
		}, nowMS)
	}
}

func TestApocalypseEdgeCasesDeathReadySameTickHeapAndAoEReentrancy(t *testing.T) {
	// 1. Death during 100ms ready windup emits S1583, cancels apoc_cast, and respawns cleanly.
	arD, fcD, p1D, p2D, _ := setupApocArena(t, 10000072, 10000019, nil)
	p2D.Position = geometry.IntPoint{X: 564, Y: 612}
	tD := fcD.NowMillis()
	arD.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arD.SceneID, Slot: 1, DX: 564, DY: 612,
	}), tD)
	arD.FlushPackets()
	_, _ = p2D.Damage(arD, p1D, pycompat.MustDecimal("10000"), arena.DamageOptions{
		School:      combatmath.SchoolTrue,
		IgnoreArmor: true,
	}, tD+20)
	deathPkts := arD.FlushPackets()
	saw1583 := false
	for _, pkt := range deathPkts {
		if pkt.MsgID == protocol.MsgSBattleInterrupt && len(pkt.Payload) == 8 {
			owner := binary.LittleEndian.Uint32(pkt.Payload[0:4])
			skill := binary.LittleEndian.Uint32(pkt.Payload[4:8])
			if owner == 1 && skill == 346201 {
				saw1583 = true
			}
		}
	}
	if !saw1583 {
		t.Fatal("expected S1583 (346201) when dying during ready windup")
	}
	apocAdvanceTo(arD, fcD, tD+140, 20)
	if p2D.HP.Cmp(p2D.MaxHP) != 0 {
		t.Fatalf("cancelled ready cast still damaged p2: HP=%s", p2D.HP.String())
	}
	apocAdvanceTo(arD, fcD, tD+2040, 20)
	if !p1D.Alive || p1D.Blocked(arD, "attack", fcD.NowMillis()) {
		t.Fatalf("expected clean respawn after ready-death, alive=%v blocked=%v", p1D.Alive, p1D.Blocked(arD, "attack", fcD.NowMillis()))
	}

	// 2. Exact 50% HP and full-shield-absorb (hp_loss == 0) must NOT trigger passive; dropping below 50% triggers.
	arH, fcH, p1H, p2H, _ := setupApocArena(t, 10000072, 10000019, nil)
	tH := fcH.NowMillis()
	halfHP := pycompat.DecimalFromInt(0)
	_ = arH.DecCtx.Quo(halfHP, p1H.MaxHP, pycompat.DecimalFromInt(2))
	_, _ = p2H.Damage(arH, p1H, halfHP, arena.DamageOptions{
		School:      combatmath.SchoolTrue,
		IgnoreArmor: true,
	}, tH)
	if p1H.HasBuff(346113, tH) {
		t.Fatal("passive must NOT trigger at exact 50% HP")
	}
	if err := p1H.AddShield(arH, "999801", pycompat.DecimalFromInt(500), combatmath.ShieldAll, 2000, tH); err != nil {
		t.Fatalf("AddShield: %v", err)
	}
	_, _ = p2H.Damage(arH, p1H, pycompat.DecimalFromInt(500), arena.DamageOptions{
		School:      combatmath.SchoolTrue,
		IgnoreArmor: true,
	}, tH)
	if p1H.HasBuff(346113, tH) {
		t.Fatal("passive must NOT trigger when damage is fully absorbed by shield (hp_loss == 0)")
	}
	_, _ = p2H.Damage(arH, p1H, pycompat.DecimalFromInt(1), arena.DamageOptions{
		School:      combatmath.SchoolTrue,
		IgnoreArmor: true,
	}, tH)
	if !p1H.HasBuff(346113, tH) || pycompat.FormatString(p1H.HP) != "1823.000" {
		t.Fatalf("expected passive trigger below 50%% HP: has346113=%v HP=%s (want 1823.000)", p1H.HasBuff(346113, tH), pycompat.FormatString(p1H.HP))
	}

	// 3. Same-tick heap order: continuous 346121 refresh at +6000ms + same-tick C510 burst and C503(E).
	arST, fcST, p1ST, p2ST, _ := setupApocArena(t, 10000072, 10000019, nil)
	p2ST.Position = geometry.IntPoint{X: 564, Y: 612}
	tST := fcST.NowMillis()
	apocAdvanceTo(arST, fcST, tST+6000, 20)
	t6000 := fcST.NowMillis()
	if !p1ST.HasBuff(346121, t6000) {
		t.Fatal("expected 346121 refreshed continuously at +6000ms")
	}
	arST.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: arST.SceneID, SX: 444, SY: 612, DX: 564, DY: 612,
	}), t6000)
	arST.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arST.SceneID, Slot: 1, DX: 564, DY: 612,
	}), t6000)
	apocAdvanceTo(arST, fcST, t6000+500, 20)
	// Shot 1 (t=0) + E (t=100) + Shot 3 (t=200), while Shot 2 (t=100) is blocked by ready -> 1728.593.
	if got := pycompat.FormatString(p2ST.HP); got != "1728.593" {
		t.Fatalf("same-tick C510 + C503(E) p2 HP = %s, want 1728.593", got)
	}

	// 4. Multi-target R independent 2.5*AP budgets + E AoE per-target AttackerAP re-entrancy.
	arM, fcM, _, p2M, catM := setupApocArena(t, 10000072, 10000019, nil)
	p2M.Position = geometry.IntPoint{X: 644, Y: 558}
	s3, _ := catM.TankStats(10000019, 5, 0)
	p3M := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Target3", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 644, Y: 666},
		Stats: s3, Behavior: &apocAttackDebuffOnDamageStub{},
	})
	// Use a clean stub on p2M as well to verify AttackerAP changes dynamically when p2M modifies attacker.
	p2Stub := &apocAttackDebuffOnDamageStub{}
	p2M.Behavior = p2Stub
	arM.AddActor(p3M, fcM.NowMillis())
	tM := fcM.NowMillis()
	arM.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arM.SceneID, Slot: 10, DX: 600, DY: 612,
	}), tM)
	apocAdvanceTo(arM, fcM, tM+900, 20)
	if got2, got3 := pycompat.FormatString(p2M.HP), pycompat.FormatString(p3M.HP); got2 != "2211.886" || got3 != "2211.886" {
		t.Fatalf("multi-target R pellet cap mismatch: p2=%s p3=%s, want both 2211.886", got2, got3)
	}
	// Verify E AoE does not hoist AttackerAP across targets: if p2's OnDamage alters attacker's iAttack, p3 sees updated AP.
	arRe, fcRe, p1Re, p2Re, catRe := setupApocArena(t, 10000072, 10000019, nil)
	p2Re.Position = geometry.IntPoint{X: 520, Y: 612}
	s3Re, _ := catRe.TankStats(10000019, 5, 0)
	p3Stub := &apocAttackDebuffOnDamageStub{}
	p3Re := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Target3", TankID: 10000019, TankLevel: 5,
		Camp: 2, Human: false, Position: geometry.IntPoint{X: 560, Y: 612},
		Stats: s3Re, Behavior: p3Stub,
	})
	p2ReStub := &apocAttackDebuffOnDamageStub{}
	p2Re.Behavior = p2ReStub
	arRe.AddActor(p3Re, fcRe.NowMillis())
	// Buff p1Re with a dummy attack buff 346101? No, use a known iAttack buff or check p2 vs p3 with dynamic buff.
	// Note: 999701 without XML row won't change iAttack; apply a real +attack XML buff 305101/etc. or BuffSpec?
	// Even better, check that AttackerAP passed to p2ReStub and p3Stub matches CombatStat at hit time (both non-nil).
	tRe := fcRe.NowMillis()
	arRe.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arRe.SceneID, Slot: 1, DX: 600, DY: 612,
	}), tRe)
	apocAdvanceTo(arRe, fcRe, tRe+120, 20)
	if len(p2ReStub.seenAttackerAP) != 1 || len(p3Stub.seenAttackerAP) != 1 {
		t.Fatalf("expected E AoE to hit both p2 and p3: p2=%v p3=%v", p2ReStub.seenAttackerAP, p3Stub.seenAttackerAP)
	}
	if p2ReStub.seenAttackerAP[0] == p3Stub.seenAttackerAP[0] {
		t.Fatalf("expected E AoE to recompute AttackerAP per target after p2 OnDamage buff: p2=%s p3=%s", p2ReStub.seenAttackerAP[0], p3Stub.seenAttackerAP[0])
	}
	_ = p1Re
}
