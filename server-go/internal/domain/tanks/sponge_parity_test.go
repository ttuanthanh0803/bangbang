package tanks_test

import (
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupSpongeArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "sponge-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1045, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSponge, err := cat.TankStats(10000045, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000045): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Sponge", TankID: 10000045, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSponge, Loadout: loadout, Behavior: tanks.NewBehavior(10000045, cat),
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

func spongeAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func spongeCountCooldowns(pkts []arena.Packet) (s1572, s1579 int) {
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

type spongeWaterWallStub struct {
	arena.BaseBehavior
	rects []geometry.Rect
}

func (w *spongeWaterWallStub) WaterWallRects(_ int64) []geometry.Rect {
	return w.rects
}

type spongeAbsorberStub struct {
	arena.BaseBehavior
	radius float64
	hits   int
}

func (ab *spongeAbsorberStub) AbsorbProjectile(_ *arena.Arena, self *arena.TankActor, _ *arena.FlightProjectile, start, end geometry.Point, prevMS, nowMS int64) bool {
	if _, ok := arena.ActorContact(start, end, self, prevMS, nowMS, ab.radius); ok {
		ab.hits++
		return true
	}
	return false
}

func TestSpongeParityCapabilitiesCrystalCDRAndStealthAoE(t *testing.T) {
	ar, fc, spg, enemy := setupSpongeArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := spg.Behavior.(*tanks.SpongeBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if _, ok := spg.Cooldowns.Get(10); ok {
		t.Fatalf("expected slot 10 deleted on spawn for Sponge")
	}

	now := fc.Now().UnixMilli()
	if !spg.HasBuff(319101, now) {
		t.Fatalf("expected passive buff 319101 on spawn")
	}
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now)
	hpBefore, _ := enemy.HP.Float64()

	// Cast slot 2 (Space): 20000ms * 0.8 = 16000ms crystal CDR, single S1572 packet, and AoE hits stealthed enemy.
	pkts := ar.HandleInput(spg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), now)
	if s1572, s1579 := spongeCountCooldowns(pkts); s1572 != 1 || s1579 != 0 {
		t.Fatalf("expected exactly 1 S1572 and 0 S1579 packets on Space cast, got s1572=%d s1579=%d", s1572, s1579)
	}
	if spg.CooldownEnd(2)-now != 16000 {
		t.Fatalf("expected 20%% crystal CDR on slot 2 (16000), got %d", spg.CooldownEnd(2)-now)
	}
	hpAfter, _ := enemy.HP.Float64()
	if hpAfter >= hpBefore {
		t.Fatalf("expected Sponge Space AoE to hit stealthed enemy, hpBefore=%.0f hpAfter=%.0f", hpBefore, hpAfter)
	}
	if !enemy.HasBuff(319311, now) {
		t.Fatalf("expected Space AoE to apply confusion buff 319311")
	}
	if pkt := beh.CooldownPacket(ar, spg, 2, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 2")
	}
}

func TestSpongeParityBasicELobPassiveSoapAndShiftAll(t *testing.T) {
	ar, fc, spg, enemy := setupSpongeArena(t, nil)
	now := fc.Now().UnixMilli()

	// Rejected C510 (start == dest) must emit zero cooldown packets and not go on cooldown.
	rejPkts := ar.HandleInput(spg.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 444, DY: 612,
	}), now)
	if s1572, s1579 := spongeCountCooldowns(rejPkts); s1572 != 0 || s1579 != 0 {
		t.Fatalf("rejected C510 emitted cooldowns s1572=%d s1579=%d", s1572, s1579)
	}

	// Accepted C510 (slot 0 basic energy shot 319100): single S1572, hits enemy.
	enemyHP0 := enemy.HP.Text('f')
	basicPkts := ar.HandleInput(spg.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 520, DY: 612,
	}), now)
	if s1572, s1579 := spongeCountCooldowns(basicPkts); s1572 != 1 || s1579 != 0 {
		t.Fatalf("C510 basic emitted s1572=%d s1579=%d, want 1 and 0", s1572, s1579)
	}
	spongeAdvanceTo(ar, fc, now+300)
	if enemy.HP.Cmp(pycompat.MustDecimal(enemyHP0)) >= 0 {
		t.Fatalf("expected basic 319100 to damage enemy: before=%s after=%s", enemyHP0, enemy.HP.Text('f'))
	}

	// Lower Sponge HP so passive 10% MaxHP heal is observable.
	spg.HP = pycompat.MustDecimal("1000")
	enemy.Position = geometry.IntPoint{X: 804, Y: 612} // 360px east of Sponge (444,612)

	// Cast E (slot 1) aimed beyond 360px (to 944,612): clamped to 360px (804,612).
	castAt := fc.Now().UnixMilli()
	ePkts := ar.HandleInput(spg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 944, DY: 612,
	}), castAt)
	if s1572, s1579 := spongeCountCooldowns(ePkts); s1572 != 1 || s1579 != 0 {
		t.Fatalf("E cast emitted s1572=%d s1579=%d, want 1 and 0", s1572, s1579)
	}
	var eDestX int16
	for _, p := range ePkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil && len(su.Fires) > 0 {
				eDestX = su.Fires[0].DX
			}
		}
	}
	if eDestX != 804 {
		t.Fatalf("expected E aim clamped to 360px (DX=804), got DX=%d", eDestX)
	}

	// Advance 400ms, then ShiftAll(+5000ms) while E is mid-flight to verify no double-shift.
	spongeAdvanceTo(ar, fc, castAt+400)
	const shiftDelta = int64(5000)
	ar.ShiftAll(shiftDelta)
	fc.Advance(time.Duration(shiftDelta) * time.Millisecond)

	// At castAt + 980 + shiftDelta: E must NOT have landed yet.
	enemyHPBeforeE := enemy.HP.Text('f')
	spongeAdvanceTo(ar, fc, castAt+980+shiftDelta)
	if enemy.HP.Text('f') != enemyHPBeforeE {
		t.Fatalf("E detonated early after ShiftAll: before=%s after=%s", enemyHPBeforeE, enemy.HP.Text('f'))
	}

	// At castAt + 1000 + shiftDelta: E lands, deals damage + stun 319211, heals Sponge 10% MaxHP, and throws soap (319102).
	landPkts := spongeAdvanceTo(ar, fc, castAt+1000+shiftDelta)
	if enemy.HP.Cmp(pycompat.MustDecimal(enemyHPBeforeE)) >= 0 {
		t.Fatalf("expected E to detonate at exact shifted finishMS, before=%s after=%s", enemyHPBeforeE, enemy.HP.Text('f'))
	}
	if !enemy.HasBuff(319211, fc.Now().UnixMilli()) {
		t.Fatalf("expected stun buff 319211 on enemy after E landing")
	}
	if spg.HP.Cmp(pycompat.MustDecimal("1000")) <= 0 {
		t.Fatalf("expected passive 10%% MaxHP heal on Sponge, HP=%s", spg.HP.Text('f'))
	}
	var sawSoapFire bool
	for _, p := range landPkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil {
				for _, f := range su.Fires {
					if f.SkillTemplate == 319102 {
						sawSoapFire = true
					}
				}
			}
		}
	}
	if !sawSoapFire {
		t.Fatalf("expected passive soap 319102 fire event on E HP loss")
	}

	// ShiftAll(+2000ms) while soap is mid-flight; soap lands at +1000ms after E landing (+2000ms shift).
	soapCastAt := fc.Now().UnixMilli()
	spongeAdvanceTo(ar, fc, soapCastAt+400)
	ar.ShiftAll(2000)
	fc.Advance(2000 * time.Millisecond)
	soapLandPkts := spongeAdvanceTo(ar, fc, soapCastAt+1000+2000)
	var sawSoapObj bool
	for _, p := range soapLandPkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			if ev, err := arena.DecodeSpawnObject(p.Payload); err == nil && ev.TemplateID == 319102 {
				sawSoapObj = true
			}
		}
	}
	if !sawSoapObj {
		t.Fatalf("expected S1556 spawn object 319102 when soap lands after ShiftAll")
	}
}

func TestSpongeParitySpeedBuffExcludesSoapAndGenerationGuard(t *testing.T) {
	ar, fc, spg, enemy := setupSpongeArena(t, nil)
	now := fc.Now().UnixMilli()

	// Map speed buff 10400233 makes E (319201) finish in round(1000/1.15) = 870ms,
	// while soap (319102) remains 1000ms.
	spg.ApplyBuff(ar, arena.BuffSpec{TemplateID: 10400233, SourceID: spg.ID, DurationMS: 10000, HasDuration: true}, now)
	enemy.Position = geometry.IntPoint{X: 700, Y: 612}
	spg.HP = pycompat.MustDecimal("1000")

	ar.HandleInput(spg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now)

	// At +860ms: E not landed yet. At +870ms: E lands and throws soap (which finishes at +870+1000 = +1870ms).
	hpBefore := enemy.HP.Text('f')
	spongeAdvanceTo(ar, fc, now+860)
	if enemy.HP.Text('f') != hpBefore {
		t.Fatalf("E with 10400233 landed before 870ms")
	}
	spongeAdvanceTo(ar, fc, now+870)
	if enemy.HP.Text('f') == hpBefore {
		t.Fatalf("expected E with 10400233 to land at 870ms")
	}

	// Verify soap does NOT land early at +870+870 (+1740ms), and DOES land at +870+1000 (+1870ms).
	pktsEarly := spongeAdvanceTo(ar, fc, now+1740)
	for _, p := range pktsEarly {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			t.Fatalf("soap 319102 must ignore 10400233 speed buff and not spawn at 870ms")
		}
	}
	pktsSoap := spongeAdvanceTo(ar, fc, now+1870)
	var soapSpawned bool
	for _, p := range pktsSoap {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			if ev, err := arena.DecodeSpawnObject(p.Payload); err == nil && ev.TemplateID == 319102 {
				soapSpawned = true
			}
		}
	}
	if !soapSpawned {
		t.Fatalf("expected soap 319102 to spawn at 1000ms (+1870ms)")
	}

	// Generation guard: cast E, kill & respawn Sponge before E lands -> E deals damage+stun, but _passive is skipped!
	t2 := fc.Now().UnixMilli()
	spg.SetCooldown(1, 319201, 0)
	ar.HandleInput(spg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), t2)
	spg.Generation++ // Simulate death+respawn generation bump
	spg.HP = pycompat.MustDecimal("1000")
	hpBefore2 := enemy.HP.Text('f')
	afterRespawnPkts := spongeAdvanceTo(ar, fc, t2+1000)
	if enemy.HP.Text('f') == hpBefore2 {
		t.Fatalf("expected E to still damage enemy even after caster generation change")
	}
	if spg.HP.Text('f') != "1000" {
		t.Fatalf("expected _passive skipped on generation mismatch, got HP=%s", spg.HP.Text('f'))
	}
	for _, p := range afterRespawnPkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			t.Fatalf("expected no soap spawned when _passive generation mismatched")
		}
	}
}

func TestSpongeParitySoapPickupAllyEnemyPersistenceAndExpire(t *testing.T) {
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "sponge-soap",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1045, []float64{0.0}),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sSponge, _ := cat.TankStats(10000045, 5, 0)
	sOther, _ := cat.TankStats(10000019, 5, 0)
	spg := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Sponge", TankID: 10000045, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sSponge, Behavior: tanks.NewBehavior(10000045, cat),
	})
	ally := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Ally", TankID: 10000019, TankLevel: 5,
		Camp: 1, Position: geometry.IntPoint{X: 900, Y: 612}, Stats: sOther,
	})
	enemy := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 700, Y: 612}, Stats: sOther,
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(spg, now)
	ar.AddActor(ally, now)
	ar.AddActor(enemy, now)

	// Override 0.0 picks candidate index 0 -> (444+72, 612) = (516, 612).
	ar.HandleInput(spg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now)
	spongeAdvanceTo(ar, fc, now+2000)

	// Move Sponge away and kill Sponge; persistent soap at (516,612) must remain and heal ally!
	spg.Position = geometry.IntPoint{X: 300, Y: 612}
	spg.Alive = false
	ally.HP = pycompat.MustDecimal("1000")
	ally.Position = geometry.IntPoint{X: 516, Y: 612}
	pktsAlly := spongeAdvanceTo(ar, fc, now+2100)
	if ally.HP.Cmp(pycompat.MustDecimal("1000")) <= 0 {
		t.Fatalf("expected persistent soap to heal ally after Sponge death, HP=%s", ally.HP.Text('f'))
	}
	var sawRemoved bool
	for _, p := range pktsAlly {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil && len(su.Removed) > 0 {
				sawRemoved = true
			}
		}
	}
	if !sawRemoved {
		t.Fatalf("expected Removed vector when ally picks up soap")
	}

	// Respawn Sponge, spawn another soap (RNG override empty -> re-seed via ShiftAll+enemy pickup test).
	spg.Respawn(ar, fc.Now().UnixMilli())
	spg.Position = geometry.IntPoint{X: 444, Y: 612}
	spg.SetCooldown(1, 319201, 0)
	t2 := fc.Now().UnixMilli()
	ally.Position = geometry.IntPoint{X: 900, Y: 612}
	enemy.Position = geometry.IntPoint{X: 700, Y: 612}
	ar.RNG = pycompat.NewPythonRandom(1045, []float64{0.0})
	ar.HandleInput(spg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), t2)
	spongeAdvanceTo(ar, fc, t2+2000)
	spg.Position = geometry.IntPoint{X: 300, Y: 612}

	// Stealthed enemy walks over (516,612) -> untargetable, must NOT pick up soap!
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: enemy.ID, DurationMS: 3000, HasDuration: true}, fc.Now().UnixMilli())
	enemy.Position = geometry.IntPoint{X: 516, Y: 612}
	spongeAdvanceTo(ar, fc, t2+2100)
	if enemy.HasBuff(319104, fc.Now().UnixMilli()) {
		t.Fatalf("stealthed/untargetable enemy must not pick up soap")
	}

	// Remove stealth -> enemy picks up soap and gets rooted (319104) for 1000ms!
	enemy.RemoveBuffByTemplate(ar, 358902, fc.Now().UnixMilli())
	spongeAdvanceTo(ar, fc, t2+2200)
	if !enemy.HasBuff(319104, fc.Now().UnixMilli()) {
		t.Fatalf("expected enemy to receive root buff 319104 on soap pickup")
	}

	// Spawn a third soap and let it expire after 8000ms (with ShiftAll(+3000ms) mid-lifetime).
	spg.Position = geometry.IntPoint{X: 444, Y: 612}
	spg.SetCooldown(1, 319201, 0)
	enemy.Position = geometry.IntPoint{X: 700, Y: 612}
	t3 := fc.Now().UnixMilli()
	ar.RNG = pycompat.NewPythonRandom(1045, []float64{0.0})
	ar.HandleInput(spg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), t3)
	spg.Position = geometry.IntPoint{X: 300, Y: 612}
	spongeAdvanceTo(ar, fc, t3+2000) // soap spawned at t3+2000, expires at t3+10000
	ar.ShiftAll(3000)
	fc.Advance(3000 * time.Millisecond)
	// Walk enemy over (516,612) AFTER shifted expiry (t3+10000+3000+100) -> soap must be gone!
	expPkts := spongeAdvanceTo(ar, fc, t3+13050)
	var sawExpired bool
	for _, p := range expPkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil && len(su.ExpiredBullets) > 0 {
				sawExpired = true
			}
		}
	}
	if !sawExpired {
		t.Fatalf("expected ExpiredBullets when soap expires after 8000ms + ShiftAll")
	}
	enemy.Position = geometry.IntPoint{X: 516, Y: 612}
	spongeAdvanceTo(ar, fc, t3+13150)
	if enemy.HasBuff(319104, fc.Now().UnixMilli()) {
		t.Fatalf("expired soap must not root enemy")
	}
}

func TestSpongeParityWaterWallBlockAbsorbAndBorrowedE(t *testing.T) {
	// 1. Water wall blocks Sponge E (319201) and soap (319102); Aquaman absorber blocks soap (319102).
	ar, fc, spg, enemy := setupSpongeArena(t, nil)
	cat := ar.Catalog
	sEnemy, _ := cat.TankStats(10000019, 5, 0)
	waterHost := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Water", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 800, Y: 800}, Stats: sEnemy,
		Behavior: &spongeWaterWallStub{rects: []geometry.Rect{{Left: 560, Top: 560, Right: 600, Bottom: 660}}},
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(waterHost, now)
	enemy.Position = geometry.IntPoint{X: 700, Y: 612}
	hpBefore := enemy.HP.Text('f')

	// Cast E across water wall [560..600] toward (700, 612).
	ar.HandleInput(spg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now)
	pkts := spongeAdvanceTo(ar, fc, now+1050)
	if enemy.HP.Text('f') != hpBefore {
		t.Fatalf("expected water wall to block Sponge E 319201, hpBefore=%s hpAfter=%s", hpBefore, enemy.HP.Text('f'))
	}
	var sawExpired bool
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil && len(su.ExpiredBullets) > 0 {
				sawExpired = true
			}
		}
	}
	if !sawExpired {
		t.Fatalf("expected ExpiredBullets when Sponge E hits water wall")
	}

	// Test soap 319102 blocked by Aquaman absorber stub on camp 2.
	absorber := &spongeAbsorberStub{radius: 96}
	waterHost.Behavior = absorber
	waterHost.Position = geometry.IntPoint{X: 516, Y: 612}
	spg.SetCooldown(1, 319201, 0)
	ar.RNG = pycompat.NewPythonRandom(1045, []float64{0.0})
	// Cast E at (468,612) short of absorber? Absorber is at (516,612) with r=96 so it covers (444..612).
	// Cast Space at enemy nearby (500,612) to trigger passive soap toward (516,612) where absorber sits.
	enemy.Position = geometry.IntPoint{X: 480, Y: 612}
	t2 := fc.Now().UnixMilli()
	ar.HandleInput(spg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), t2)
	soapPkts := spongeAdvanceTo(ar, fc, t2+1050)
	if absorber.hits == 0 {
		t.Fatalf("expected CheckAbsorbed to intercept Sponge soap 319102")
	}
	for _, p := range soapPkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			t.Fatalf("absorbed soap 319102 must not spawn pickup object")
		}
	}

	// 2. Non-Sponge actor (e.g. Kakashi 10000055) executing SpongeBehavior E (319201) must NOT trigger disabled _passive!
	ar2, fc2, _, enemy2 := setupSpongeArena(t, nil)
	sKakashi, _ := cat.TankStats(10000055, 5, 0)
	donorHost := arena.NewTankActor(arena.TankActorConfig{
		ID: 10, AcctID: 1010, Name: "KakashiDonorHost", TankID: 10000055, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sKakashi, Behavior: tanks.NewBehavior(10000045, cat),
	})
	now2 := fc2.Now().UnixMilli()
	ar2.AddActor(donorHost, now2)
	donorHost.HP = pycompat.MustDecimal("1000")
	enemy2.Position = geometry.IntPoint{X: 700, Y: 612}

	ar2.HandleInput(donorHost.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 700, DY: 612,
	}), now2)
	borrowPkts := spongeAdvanceTo(ar2, fc2, now2+2100)
	if !enemy2.HasBuff(319211, fc2.Now().UnixMilli()) {
		t.Fatalf("expected SpongeBehavior E on TankID=10000055 to apply 319211 to enemy2")
	}
	if donorHost.HP.Cmp(pycompat.MustDecimal("1000")) != 0 {
		t.Fatalf("expected SpongeBehavior E on TankID=10000055 NOT to heal via disabled _passive, got HP=%s", donorHost.HP.Text('f'))
	}
	for _, p := range borrowPkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			t.Fatalf("expected SpongeBehavior E on TankID=10000055 NOT to spawn soap via disabled _passive")
		}
	}
}
