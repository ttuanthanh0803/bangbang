package tanks_test

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupAquamanArena(t *testing.T, p1Pos, p2Pos geometry.IntPoint, p2TankID int) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "aquaman-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1008, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sAqua, err := cat.TankStats(10000110, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000110): %v", err)
	}
	sEnemy, err := cat.TankStats(p2TankID, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(%d): %v", p2TankID, err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Aquaman", TankID: 10000110, TankLevel: 5,
		Camp: 1, Human: true, Position: p1Pos,
		Stats: sAqua, Behavior: tanks.NewBehavior(10000110, cat),
	})
	p2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Enemy", TankID: p2TankID, TankLevel: 5,
		Camp: 2, Human: true, Position: p2Pos,
		Stats: sEnemy, Behavior: tanks.NewBehavior(p2TankID, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(p1, now)
	ar.AddActor(p2, now)
	return ar, fc, p1, p2
}

func aquamanAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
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

type aquaCDEntry struct {
	MsgID   uint16
	SkillID uint32
	Slot    uint8
	Count   int8
	EndMS   uint64
	OwnerID uint32
}

func collectAquaCooldowns(t *testing.T, pkts []arena.Packet) []aquaCDEntry {
	t.Helper()
	var out []aquaCDEntry
	for _, p := range pkts {
		switch p.MsgID {
		case protocol.MsgSBattleCooldownChg:
			if len(p.Payload) != 22 {
				t.Fatalf("S1579 len=%d, want 22", len(p.Payload))
			}
			out = append(out, aquaCDEntry{
				MsgID:   p.MsgID,
				SkillID: binary.LittleEndian.Uint32(p.Payload[0:4]),
				Slot:    p.Payload[4],
				Count:   int8(p.Payload[5]),
				EndMS:   binary.LittleEndian.Uint64(p.Payload[6:14]),
				OwnerID: 1,
			})
		case protocol.MsgSBattleCooldown:
			dec, err := arena.DecodeCooldown(p.Payload)
			if err != nil {
				t.Fatalf("DecodeCooldown: %v", err)
			}
			out = append(out, aquaCDEntry{
				MsgID:   p.MsgID,
				SkillID: dec.SkillID,
				Slot:    dec.Slot,
				Count:   dec.Count,
				EndMS:   dec.EndMS,
				OwnerID: dec.OwnerID,
			})
		}
	}
	return out
}

func collectAquaMoves(t *testing.T, pkts []arena.Packet) []arena.MoveEvent {
	t.Helper()
	var out []arena.MoveEvent
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleScene {
			su, err := arena.DecodeSceneUpdate(p.Payload)
			if err != nil {
				t.Fatalf("DecodeSceneUpdate: %v", err)
			}
			out = append(out, su.Moves...)
		}
	}
	return out
}

func TestAquamanSpawnBasicCycleStealthRejectAndPiercing(t *testing.T) {
	ar, fc, p1, p2 := setupAquamanArena(t, geometry.IntPoint{X: 444, Y: 612}, geometry.IntPoint{X: 540, Y: 612}, 10000019)
	now := fc.Now().UnixMilli()

	// OnSpawn sets MP=100/100 and emits S1579 for slots [0, 1, 2, 10].
	if p1.MP != 100 || p1.MaxMP != 100 {
		t.Fatalf("spawn MP/MaxMP = %d/%d, want 100/100", p1.MP, p1.MaxMP)
	}
	spawnPkts := ar.FlushPackets()
	spawnCDs := collectAquaCooldowns(t, spawnPkts)
	wantSpawnSlots := []struct {
		slot  uint8
		skill uint32
	}{
		{0, 385100}, {1, 385201}, {2, 385301}, {10, 385401},
	}
	for _, w := range wantSpawnSlots {
		found := false
		for _, c := range spawnCDs {
			if c.MsgID == protocol.MsgSBattleCooldownChg && c.Slot == w.slot && c.SkillID == w.skill {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing spawn S1579 for slot=%d skill=%d in %+v", w.slot, w.skill, spawnCDs)
		}
	}

	// Passive +5 MP / 3000ms (clamped at 100; suppressed in NoelBox).
	p1.MP = 45
	aquamanAdvanceTo(ar, fc, now+3000)
	if p1.MP != 50 {
		t.Fatalf("aqua_energy at +3000ms MP=%d, want 50", p1.MP)
	}
	p1.NoelBoxID = 999
	aquamanAdvanceTo(ar, fc, now+6000)
	if p1.MP != 50 {
		t.Fatalf("aqua_energy during NoelBox should suppress MP gain, got %d", p1.MP)
	}
	p1.NoelBoxID = 0

	// ResourceProvider external grant/drain clamped to [0, 100].
	rp, ok := p1.Behavior.(arena.ResourceProvider)
	if !ok {
		t.Fatal("AquamanBehavior should implement arena.ResourceProvider")
	}
	rp.AddResource(ar, p1, 80, fc.Now().UnixMilli())
	if p1.MP != 100 {
		t.Fatalf("AddResource(+80) clamped MP=%d, want 100", p1.MP)
	}

	// Verify HandlesSlot0Cast() and stealth/PKSafeUntil preservation on rejected C510/C503.
	if sc, okSC := p1.Behavior.(interface{ HandlesSlot0Cast() bool }); !okSC || !sc.HandlesSlot0Cast() {
		t.Fatal("AquamanBehavior should implement HandlesSlot0Cast() == true")
	}
	tStealth := fc.Now().UnixMilli()
	p1.PKSafeUntil.Set(tStealth + 5000)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, tStealth)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 30105, SourceID: p1.ID, DurationMS: 3000, HasDuration: true}, tStealth)
	// Rejected C510 (start == dest) must preserve stealth and PKSafeUntil.
	rejPkts := ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 444, DY: 612,
	}), tStealth)
	if !p1.HasBuff(358902, tStealth) || !p1.HasBuff(30105, tStealth) || !p1.PKSafeUntil.Active {
		t.Fatal("rejected C510(start==dest) broke stealth or PKSafeUntil")
	}
	if cds := collectAquaCooldowns(t, rejPkts); len(cds) != 0 {
		t.Fatalf("rejected C510 emitted unexpected cooldowns: %+v", cds)
	}
	p1.RemoveBuffByTemplate(ar, 358902, tStealth)
	p1.RemoveBuffByTemplate(ar, 30105, tStealth)
	p1.PKSafeUntil.Clear()

	// 3-shot cycle: wound Aquaman (-500 HP), set MP=50, verify Python-oracle HP/MP/CDs.
	p1.HP = pycompat.MustDecimal("3734")
	p1.MP = 50
	for shotIdx := 1; shotIdx <= 3; shotIdx++ {
		tShot := fc.Now().UnixMilli() + 1000
		aquamanAdvanceTo(ar, fc, tShot)
		pk := ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID, SX: 444, SY: 612, DX: 540, DY: 612,
		}), tShot)
		cds := collectAquaCooldowns(t, pk)
		wantSkill := uint32(385100)
		if shotIdx == 2 {
			wantSkill = 385111
		}
		if len(cds) != 2 || cds[0].MsgID != protocol.MsgSBattleCooldownChg || cds[1].MsgID != protocol.MsgSBattleCooldown ||
			cds[0].SkillID != wantSkill || cds[1].SkillID != wantSkill {
			t.Fatalf("shot %d CDs = %+v, want [S1579(%d), S1572(%d)]", shotIdx, cds, wantSkill, wantSkill)
		}
		// Verify CooldownPacket(0) stays in sync with next shot's template.
		cd0, err := arena.DecodeCooldown(p1.CooldownPacket(ar, 0, tShot).Payload)
		if err != nil || cd0.SkillID != wantSkill {
			t.Fatalf("shot %d CooldownPacket(0) = %+v (err=%v), want SkillID=%d", shotIdx, cd0, err, wantSkill)
		}
		if shotIdx == 2 && !p1.HasBuff(385121, tShot) {
			t.Fatal("expected buff 385121 after 2nd shot")
		}
		aquamanAdvanceTo(ar, fc, tShot+900)
		if shotIdx == 1 && p2.HP.String() != "2590.430" {
			t.Fatalf("shot 1 p2.HP = %s, want 2590.430", p2.HP.String())
		}
		if shotIdx == 2 && p2.HP.String() != "2364.860" {
			t.Fatalf("shot 2 p2.HP = %s, want 2364.860", p2.HP.String())
		}
		if shotIdx == 3 {
			if p2.HP.String() != "2026.506" {
				t.Fatalf("shot 3 (385111) p2.HP = %s, want 2026.506", p2.HP.String())
			}
			if p1.HP.String() != "3861.020" {
				t.Fatalf("shot 3 3%% MaxHP heal p1.HP = %s, want 3861.020", p1.HP.String())
			}
			if p1.HasBuff(385121, fc.Now().UnixMilli()) {
				t.Fatal("expected buff 385121 cleared on 3rd shot")
			}
		}
	}

	// Verify 3rd shot (385111) pierces multiple enemies in a line and applies 250ms root (385112) to each.
	sEnemy, _ := loadCatalogForTanks(t).TankStats(10000019, 5, 0)
	p3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Enemy2", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 660, Y: 612},
		Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, loadCatalogForTanks(t)),
	})
	ar.AddActor(p3, fc.Now().UnixMilli())
	// Fire 2 normal shots at an offset angle so p2/p3 stay untouched, then fire 3rd piercing shot along +X.
	for k := 0; k < 2; k++ {
		tFire := fc.Now().UnixMilli() + 1000
		aquamanAdvanceTo(ar, fc, tFire)
		ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: ar.SceneID, SX: 444, SY: 612, DX: 444, DY: 500,
		}), tFire)
	}
	tPierce := fc.Now().UnixMilli() + 1000
	aquamanAdvanceTo(ar, fc, tPierce)
	p1.HP = pycompat.MustDecimal("3000")
	p2Before := p2.HP.String()
	p3Before := p3.HP.String()
	ar.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 444, SY: 612, DX: 700, DY: 612,
	}), tPierce)
	aquamanAdvanceTo(ar, fc, tPierce+160)
	if !p2.HasBuff(385112, tPierce+160) {
		t.Fatalf("expected 385112 250ms root on 1st pierced target p2 at +160ms")
	}
	aquamanAdvanceTo(ar, fc, tPierce+360)
	if p2.HP.String() == p2Before || p3.HP.String() == p3Before {
		t.Fatalf("expected piercing 385111 to hit both enemies: p2 %s->%s, p3 %s->%s", p2Before, p2.HP.String(), p3Before, p3.HP.String())
	}
	if !p3.HasBuff(385112, tPierce+360) {
		t.Fatalf("expected 385112 250ms root on 2nd pierced target p3 at +360ms")
	}
	// 2 targets hit -> 2 * 3% * 4234 = 254.040 healed.
	if p1.HP.String() != "3254.040" {
		t.Fatalf("piercing 2-target heal p1.HP = %s, want 3254.040", p1.HP.String())
	}
}

func TestAquamanQDashAbsorbLandWhirlpoolAndMoveEvents(t *testing.T) {
	ar, fc, p1, p2 := setupAquamanArena(t, geometry.IntPoint{X: 444, Y: 612}, geometry.IntPoint{X: 900, Y: 612}, 10000019)
	t0 := fc.Now().UnixMilli() + 20
	aquamanAdvanceTo(ar, fc, t0)
	ar.FlushPackets()

	// Cast Q (slot=1) toward (900, 612) -> 480px dash at 960px/s (500ms) to (924, 612).
	qPkts := ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: 2, Slot: 1, DX: 900, DY: 612,
	}), t0)
	if p1.MP != 80 || !p1.HasBuff(385202, t0) {
		t.Fatalf("after Q start MP=%d has385202=%v, want 80 and true", p1.MP, p1.HasBuff(385202, t0))
	}
	cds := collectAquaCooldowns(t, qPkts)
	if len(cds) != 1 || cds[0].MsgID != protocol.MsgSBattleCooldown || cds[0].SkillID != 385201 || cds[0].EndMS != uint64(t0+8000) {
		t.Fatalf("Q cast CDs = %+v, want single S1572(385201, end=%d)", cds, t0+8000)
	}
	moves := collectAquaMoves(t, qPkts)
	if len(moves) != 1 || moves[0].Kind != 3 || moves[0].Direction != 8 || moves[0].Speed != 960 || moves[0].X != 924 || moves[0].Y != 612 {
		t.Fatalf("Q dash MoveEvent = %+v, want single MoveEvent(924,612,speed=960,dir=8,kind=3)", moves)
	}

	// At +100ms, enemy shoots bullet directly along y=612; Aquaman Q dash absorbs it!
	aquamanAdvanceTo(ar, fc, t0+100)
	ar.HandleInput(2, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 900, SY: 612, DX: 444, DY: 612,
	}), t0+100)

	// Land at t0+500ms: 385211 deals 1.35x damage (2816 -> 2511.481), spawns object 385212, applies 385213.
	landPkts := aquamanAdvanceTo(ar, fc, t0+500)
	if p1.HP.Cmp(p1.MaxHP) != 0 {
		t.Fatalf("expected enemy bullet absorbed during Q dash, p1.HP = %s", p1.HP.String())
	}
	if p2.HP.String() != "2511.481" {
		t.Fatalf("Q land damage p2.HP = %s, want 2511.481", p2.HP.String())
	}
	if !p1.HasBuff(385213, t0+500) || p1.HasBuff(385202, t0+500) {
		t.Fatalf("at Q land: has385213=%v has385202=%v", p1.HasBuff(385213, t0+500), p1.HasBuff(385202, t0+500))
	}
	spawned385212 := false
	for _, p := range landPkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj {
			if so, err := arena.DecodeSpawnObject(p.Payload); err == nil && so.TemplateID == 385212 {
				spawned385212 = true
			}
		}
	}
	if !spawned385212 {
		t.Fatal("expected S1556 spawn for whirlpool object 385212 at Q land")
	}

	// Whirlpool at t0+1500ms: removes 385212, deals 1.87x (2511.481 -> 2089.666), pulls p2 to (924, 612), applies 385223 stun.
	whirlPkts := aquamanAdvanceTo(ar, fc, t0+1500)
	if p2.HP.String() != "2089.666" {
		t.Fatalf("Q whirlpool p2.HP = %s, want 2089.666", p2.HP.String())
	}
	if p2.Position.X != 924 || p2.Position.Y != 612 {
		t.Fatalf("Q whirlpool pull pos = %+v, want (924,612)", p2.Position)
	}
	if !p2.HasBuff(385223, t0+1500) {
		t.Fatal("expected 385223 1s stun on whirlpool target")
	}
	removedObj := false
	for _, p := range whirlPkts {
		if p.MsgID == protocol.MsgSBattleScene {
			if su, err := arena.DecodeSceneUpdate(p.Payload); err == nil && len(su.Removed) > 0 {
				removedObj = true
			}
		}
	}
	if !removedObj {
		t.Fatal("expected whirlpool object 385212 removed at t0+1500ms")
	}

	// Interrupt Q dash mid-flight via stun (buff type 30): clears dash and prevents aqua_land.
	ar2, fc2, a1, a2 := setupAquamanArena(t, geometry.IntPoint{X: 444, Y: 612}, geometry.IntPoint{X: 900, Y: 612}, 10000019)
	t1 := fc2.Now().UnixMilli() + 20
	aquamanAdvanceTo(ar2, fc2, t1)
	ar2.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 1, DX: 900, DY: 612,
	}), t1)
	aquamanAdvanceTo(ar2, fc2, t1+200)
	a1.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 385223, SourceID: a2.ID, EffectType: 30, DurationMS: 500, HasDuration: true}, t1+200)
	if a1.HasBuff(385202, t1+200) || a1.Motion != nil {
		t.Fatalf("expected stun to interrupt Q dash, has385202=%v motion=%+v", a1.HasBuff(385202, t1+200), a1.Motion)
	}
	aquamanAdvanceTo(ar2, fc2, t1+700)
	if a2.HP.Cmp(a2.MaxHP) != 0 {
		t.Fatalf("expected interrupted Q dash not to trigger aqua_land damage, a2.HP=%s", a2.HP.String())
	}
}

func TestAquamanSpaceChargeShieldDecayDecimalRadiusAndSummonExclusion(t *testing.T) {
	// Place enemy at exact 200px distance to test 1000ms Decimal radius (120 + 240*(1000/3000) == 200).
	ar, fc, p1, p2 := setupAquamanArena(t, geometry.IntPoint{X: 444, Y: 612}, geometry.IntPoint{X: 644, Y: 612}, 10000019)
	// Add an NPC summon (20017 / 353201) inside radius to confirm aquaman_actions.py:103 exclusion.
	sEnemy, _ := loadCatalogForTanks(t).TankStats(10000019, 5, 0)
	summon := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "Gourd", TankID: 10000037, NPCTemplateID: 20017, TankLevel: 5,
		Camp: 2, IsSummon: true, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: sEnemy, Behavior: &arena.BaseBehavior{},
	})
	ar.AddActor(summon, fc.Now().UnixMilli())
	t0 := fc.Now().UnixMilli() + 20
	aquamanAdvanceTo(ar, fc, t0)

	// Cast Space (slot=2).
	startPkts := ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), t0)
	if p1.MP != 40 || p1.Speed(ar, t0) != 0 || !p1.Blocked(ar, "attack", t0) || !p1.Blocked(ar, "move", t0) {
		t.Fatalf("Space start state: MP=%d Speed=%.0f Blocked(attack)=%v Blocked(move)=%v",
			p1.MP, p1.Speed(ar, t0), p1.Blocked(ar, "attack", t0), p1.Blocked(ar, "move", t0))
	}
	if !p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatal("expected IsReady() == true during Space charge")
	}
	startCDs := collectAquaCooldowns(t, startPkts)
	if len(startCDs) != 2 || startCDs[0].SkillID != 385321 || startCDs[1].SkillID != 385321 {
		t.Fatalf("Space start CDs = %+v, want [S1579(385321), S1572(385321)]", startCDs)
	}
	// TeamSpaceCooldowns must also observe 385321 via CooldownPacket while charging.
	p2TS := arena.TeamSpaceCooldowns([]arena.Packet{{MsgID: protocol.MsgSBattleSelfData}}, ar, p1)
	if len(p2TS) < 2 {
		t.Fatalf("expected TeamSpaceCooldowns to append Space packet")
	}
	tsCD, err := arena.DecodeCooldown(p2TS[1].Payload)
	if err != nil || tsCD.SkillID != 385321 {
		t.Fatalf("TeamSpaceCooldowns Space packet = %+v (err=%v), want SkillID=385321", tsCD, err)
	}

	// Recast before 750ms must be rejected without releasing or breaking charge.
	aquamanAdvanceTo(ar, fc, t0+700)
	earlyReject := ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), t0+700)
	if len(collectAquaCooldowns(t, earlyReject)) != 0 || p2.HP.Cmp(p2.MaxHP) != 0 {
		t.Fatal("expected Space recast before 750ms to be rejected")
	}

	// At t0+250ms shield decayed 4234.000 -> 4022.300; at t0+1000ms -> 3387.200.
	aquamanAdvanceTo(ar, fc, t0+1000)
	if len(p1.Shields) != 1 || p1.Shields[0].Remaining.String() != "3387.200" {
		t.Fatalf("Space shield at +1000ms = %+v, want 3387.200", p1.Shields)
	}

	// Early release at exact t0+1000ms hits p2 at exact 200px, excludes NPCTemplateID 20017.
	relPkts := ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), t0+1000)
	if p2.HP.String() != "2471.630" || !p2.HasBuff(385302, t0+1000) || !p2.HasBuff(385303, t0+1000) {
		t.Fatalf("Space early release at +1000ms (200px): p2.HP=%s stun=%v", p2.HP.String(), p2.HasBuff(385302, t0+1000))
	}
	if summon.HP.Cmp(summon.MaxHP) != 0 {
		t.Fatalf("expected NPCTemplateID=20017 summon excluded from Space burst, got HP=%s", summon.HP.String())
	}
	if p1.Speed(ar, t0+1000) != 165 || p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected speed restored to 165 and ready=false after release, got %.0f", p1.Speed(ar, t0+1000))
	}
	relCDs := collectAquaCooldowns(t, relPkts)
	if len(relCDs) != 2 || relCDs[0].MsgID != protocol.MsgSBattleCooldownChg || relCDs[1].MsgID != protocol.MsgSBattleCooldown ||
		relCDs[0].SkillID != 385301 || relCDs[1].SkillID != 385301 {
		t.Fatalf("Space release CDs = %+v, want [S1579(385301), S1572(385301)]", relCDs)
	}

	// Shield expires cleanly at +5000ms.
	aquamanAdvanceTo(ar, fc, t0+5000)
	if len(p1.Shields) != 0 || p1.HasBuff(385315, t0+5000) {
		t.Fatalf("expected shield 385315 expired at +5000ms, shields=%+v", p1.Shields)
	}

	// Verify sub-0.0005 decay rounds to 0.000 and removes buff 385315 immediately, AND full 3000ms auto-release at 360px.
	ar2, fc2, s1, s2 := setupAquamanArena(t, geometry.IntPoint{X: 444, Y: 612}, geometry.IntPoint{X: 804, Y: 612}, 10000019)
	t2 := fc2.Now().UnixMilli() + 20
	aquamanAdvanceTo(ar2, fc2, t2)
	ar2.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, Slot: 2, DX: 444, DY: 612,
	}), t2)
	// Manually reduce remaining to 211.7004 so 1 decay of 211.700 yields 0.0004 -> quantize 0.000 -> removed!
	s1.Shields[0].Remaining = pycompat.MustDecimal("211.7004")
	aquamanAdvanceTo(ar2, fc2, t2+250)
	if len(s1.Shields) != 0 || s1.HasBuff(385315, t2+250) {
		t.Fatalf("expected sub-0.0005 quantized shield removed, shields=%+v has385315=%v", s1.Shields, s1.HasBuff(385315, t2+250))
	}
	// Auto-release at t2+3000ms hits 360px enemy for 2.29x (2816 -> 2299.446).
	aquamanAdvanceTo(ar2, fc2, t2+3000)
	if s2.HP.String() != "2299.446" || !s2.HasBuff(385302, t2+3000) {
		t.Fatalf("Space 3000ms auto-release @ 360px: s2.HP=%s stun=%v", s2.HP.String(), s2.HasBuff(385302, t2+3000))
	}
}

func TestAquamanRThreeStageComboCDRAndExpiry(t *testing.T) {
	ar, fc, p1, p2 := setupAquamanArena(t, geometry.IntPoint{X: 444, Y: 612}, geometry.IntPoint{X: 540, Y: 612}, 10000019)
	tBase := fc.Now().UnixMilli() + 20
	aquamanAdvanceTo(ar, fc, tBase)

	p1.HP = pycompat.MustDecimal("3234")
	p1.MP = 100
	p1.SetCooldown(1, 385201, tBase+8000)
	p1.SetCooldown(2, 385301, tBase+15000)

	type rExpect struct {
		offset int64
		p1HP   string
		p1MP   int
		p2HP   string
		cd1Rem int64
		cd2Rem int64
		skill  uint32
		cdCnt  int
	}
	stages := []rExpect{
		{0, "3284.000", 80, "2588.175", 7200, 13500, 385411, 4},
		{600, "3331.500", 90, "2303.393", 5940, 11610, 385421, 4},
		{1200, "3421.750", 100, "1947.416", 4806, 9909, 385401, 5},
	}
	for i, st := range stages {
		tStage := tBase + st.offset
		aquamanAdvanceTo(ar, fc, tStage)
		pos2 := p2.PositionAt(tStage)
		pkts := ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: ar.SceneID, TargetID: 2, Slot: 10, DX: int16(pos2.X), DY: int16(pos2.Y),
		}), tStage)
		cds := collectAquaCooldowns(t, pkts)
		if len(cds) != st.cdCnt {
			t.Fatalf("R stage %d CD packet count = %d, want %d (%+v)", i+1, len(cds), st.cdCnt, cds)
		}
		// Every MoveEvent emitted during R must have Direction == 8.
		for _, mv := range collectAquaMoves(t, pkts) {
			if mv.Direction != 8 {
				t.Fatalf("R stage %d MoveEvent Direction = %d, want 8 (%+v)", i+1, mv.Direction, mv)
			}
		}
		if p1.HP.String() != st.p1HP || p1.MP != st.p1MP || p2.HP.String() != st.p2HP {
			t.Fatalf("R stage %d state: p1HP=%s (want %s) p1MP=%d (want %d) p2HP=%s (want %s)",
				i+1, p1.HP.String(), st.p1HP, p1.MP, st.p1MP, p2.HP.String(), st.p2HP)
		}
		if p1.CooldownEnd(1)-tStage != st.cd1Rem || p1.CooldownEnd(2)-tStage != st.cd2Rem {
			t.Fatalf("R stage %d CDR: cd1=%d (want %d) cd2=%d (want %d)",
				i+1, p1.CooldownEnd(1)-tStage, st.cd1Rem, p1.CooldownEnd(2)-tStage, st.cd2Rem)
		}
		cd10, err := arena.DecodeCooldown(p1.CooldownPacket(ar, 10, tStage).Payload)
		if err != nil || cd10.SkillID != st.skill {
			t.Fatalf("R stage %d CooldownPacket(10) = %+v (err=%v), want SkillID=%d", i+1, cd10, err, st.skill)
		}
		if i == 2 && !p2.HasBuff(385423, tStage) {
			t.Fatal("expected 385423 knockup stun on R stage 3")
		}
	}

	// Verify BattleLevel CDR applies in timer-driven aqua_r_end (when a.ActiveCaster == nil).
	ar2, fc2, a1, _ := setupAquamanArena(t, geometry.IntPoint{X: 444, Y: 612}, geometry.IntPoint{X: 540, Y: 612}, 10000019)
	ar2.MapID = 12 // BattleLevelsEnabled map (12, 14, 50, 169)
	a1.BattleLevel = &arena.BattleLevelState{Level: 4}
	t2 := fc2.Now().UnixMilli() + 20
	aquamanAdvanceTo(ar2, fc2, t2)
	ar2.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar2.SceneID, TargetID: 2, Slot: 10, DX: 540, DY: 612,
	}), t2)
	// Do not recast R -> aqua_r_end triggers at t2+3000ms with BattleLevel 4 CDR (5% -> 7600ms).
	aquamanAdvanceTo(ar2, fc2, t2+3000)
	if got := a1.CooldownEnd(10) - (t2 + 3000); got != 7600 {
		t.Fatalf("aqua_r_end BattleLevel 4 CDR = %d, want 7600", got)
	}
}

func TestAquamanDeathRespawnShiftAllAndBorrowedE(t *testing.T) {
	// 1. Death during Space charge & R window + Respawn reset + Arena.ShiftAll.
	ar, fc, p1, p2 := setupAquamanArena(t, geometry.IntPoint{X: 444, Y: 612}, geometry.IntPoint{X: 540, Y: 612}, 10000019)
	t0 := fc.Now().UnixMilli() + 20
	aquamanAdvanceTo(ar, fc, t0)

	// Start R phase 1 (hit), then start Space charge, then shift clock by +10000ms.
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, TargetID: 2, Slot: 10, DX: 540, DY: 612,
	}), t0)
	if !p1.HasBuff(385402, t0) {
		t.Fatal("expected 385402 after R stage 1 hit")
	}
	aquamanAdvanceTo(ar, fc, t0+100)
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), t0+100)
	if err := arena.ValidateNoUnregisteredTimeFields(p1); err != nil {
		t.Fatalf("ValidateNoUnregisteredTimeFields during active Space+R: %v", err)
	}

	// ShiftAll(+10000ms): advances fc + all deadlines/timers cleanly.
	const pauseDelta = int64(10_000)
	ar.ShiftAll(pauseDelta)
	fc.Advance(time.Duration(pauseDelta) * time.Millisecond)
	shiftedNow := fc.Now().UnixMilli() // t0 + 100 + 10000

	// Advance +750ms after Space start -> early release works at shiftedNow+750 (exact 750ms elapsed -> ratio=0.25 -> p2.HP=2265.328).
	aquamanAdvanceTo(ar, fc, shiftedNow+750)
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), shiftedNow+750)
	if p1.Behavior.(interface{ IsReady() bool }).IsReady() || p2.HP.String() != "2265.328" {
		t.Fatalf("expected early Space release at shiftedNow+750ms (ratio=0.25): ready=%v p2HP=%s (want 2265.328)", p1.Behavior.(interface{ IsReady() bool }).IsReady(), p2.HP.String())
	}

	// Start Space charge again and kill Aquaman to test Interrupt on death + Respawn.
	tDeath := shiftedNow + 20_000
	aquamanAdvanceTo(ar, fc, tDeath)
	p1.MP = 100
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 612,
	}), tDeath)
	// Lethal hit kills Aquaman (breaks Space shield + HP -> 0).
	p2.Damage(ar, p1, pycompat.MustDecimal("99999"), arena.DamageOptions{School: "true"}, tDeath)
	if p1.Alive || p1.Behavior.(interface{ IsReady() bool }).IsReady() {
		t.Fatalf("expected Aquaman dead and ready cleared, alive=%v ready=%v", p1.Alive, p1.Behavior.(interface{ IsReady() bool }).IsReady())
	}
	aquamanAdvanceTo(ar, fc, tDeath+2100)
	if !p1.Alive || p1.MP != 100 {
		t.Fatalf("expected respawn with MP=100, alive=%v MP=%d", p1.Alive, p1.MP)
	}

	// 2. Borrowed E mode (SetBorrowedMode(true)) suppresses Aquaman's own CD emission while executing Q dash/absorb.
	cat := loadCatalogForTanks(t)
	bm, _ := geometry.LoadBattleMap(cat, 101)
	fcB := clock.NewFake(time.UnixMilli(1_000_000))
	arB, _ := arena.NewArena(arena.ArenaConfig{
		MatchID: "aquaman-borrow", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fcB,
	})
	sKak, _ := cat.TankStats(10000055, 5, 0)
	sAq, _ := cat.TankStats(10000110, 5, 0)
	k1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Kakashi", TankID: 10000055, TankLevel: 5, Camp: 1, Human: true,
		Position: geometry.IntPoint{X: 444, Y: 612}, Stats: sKak, Behavior: tanks.NewBehavior(10000055, cat),
	})
	a2 := arena.NewTankActor(arena.TankActorConfig{
		ID: 2, AcctID: 1002, Name: "Aquaman", TankID: 10000110, TankLevel: 5, Camp: 2, Human: true,
		Position: geometry.IntPoint{X: 600, Y: 612}, Stats: sAq, Behavior: tanks.NewBehavior(10000110, cat),
	})
	arB.AddActor(k1, 1_000_000)
	arB.AddActor(a2, 1_000_000)
	tB := fcB.Now().UnixMilli() + 20
	aquamanAdvanceTo(arB, fcB, tB)
	// Kakashi copies Aquaman E, then casts borrowed Aquaman E.
	arB.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arB.SceneID, TargetID: 2, Slot: 1, DX: 600, DY: 612,
	}), tB)
	aquamanAdvanceTo(arB, fcB, tB+20)
	borrowPkts := arB.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arB.SceneID, TargetID: 2, Slot: 1, DX: 800, DY: 612,
	}), tB+20)
	for _, cd := range collectAquaCooldowns(t, borrowPkts) {
		if cd.SkillID == 385201 {
			t.Fatalf("borrowed Aquaman E must not emit 385201 cooldown packet on Kakashi: %+v", cd)
		}
	}
	if !k1.HasBuff(385202, tB+20) {
		t.Fatal("expected Kakashi borrowed Aquaman E to apply 385202 dash absorb buff")
	}
}

func TestAquamanEdgeCasesAndOracleParity(t *testing.T) {
	// 1. Q dash is NOT interrupted by root (nEffectType=36): Motion stops, but 385202 dash state stays active and aqua_land still fires.
	ar, fc, p1, p2 := setupAquamanArena(t, geometry.IntPoint{X: 444, Y: 612}, geometry.IntPoint{X: 550, Y: 612}, 10000019)
	t0 := fc.Now().UnixMilli() + 20
	aquamanAdvanceTo(ar, fc, t0)
	ar.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 900, DY: 612,
	}), t0)
	aquamanAdvanceTo(ar, fc, t0+100)
	p1.ApplyBuff(ar, arena.BuffSpec{TemplateID: 385112, SourceID: p2.ID}, t0+100)
	if !p1.HasBuff(385202, t0+100) {
		t.Fatal("root (EffectType=36) must not interrupt Aquaman Q dash state (385202)")
	}
	aquamanAdvanceTo(ar, fc, t0+500)
	if p2.HP.Cmp(p2.MaxHP) == 0 {
		t.Fatalf("rooted Q dash must still execute aqua_land at +500ms, p2.HP=%s", p2.HP.String())
	}

	// Silence (50349, EffectType=35, harmful) MUST interrupt Q dash and cancel aqua_land.
	arSil, fcSil, s1, s2 := setupAquamanArena(t, geometry.IntPoint{X: 444, Y: 612}, geometry.IntPoint{X: 900, Y: 612}, 10000019)
	tSil := fcSil.Now().UnixMilli() + 20
	aquamanAdvanceTo(arSil, fcSil, tSil)
	arSil.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arSil.SceneID, Slot: 1, DX: 900, DY: 612,
	}), tSil)
	aquamanAdvanceTo(arSil, fcSil, tSil+120)
	s1.ApplyBuff(arSil, arena.BuffSpec{TemplateID: 50349, SourceID: s2.ID}, tSil+120)
	if s1.HasBuff(385202, tSil+120) || s1.Motion != nil {
		t.Fatalf("silence (EffectType=35) must interrupt Aquaman Q dash: has385202=%v motion=%+v", s1.HasBuff(385202, tSil+120), s1.Motion)
	}
	aquamanAdvanceTo(arSil, fcSil, tSil+600)
	if s2.HP.Cmp(s2.MaxHP) != 0 {
		t.Fatalf("silenced Q dash must not trigger aqua_land damage, s2.HP=%s", s2.HP.String())
	}

	// 2. Q dash absorbs only bullets that reach Aquaman before hitting an earlier enemy.
	arAbs, fcAbs, _, shooter := setupAquamanArena(t, geometry.IntPoint{X: 700, Y: 612}, geometry.IntPoint{X: 444, Y: 612}, 10000019)
	sAlly, _ := loadCatalogForTanks(t).TankStats(10000019, 5, 0)
	frontTarget := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "AllyTank", TankID: 10000019, TankLevel: 5,
		Camp: 1, Position: geometry.IntPoint{X: 540, Y: 612},
		Stats: sAlly, Behavior: tanks.NewBehavior(10000019, loadCatalogForTanks(t)),
	})
	arAbs.AddActor(frontTarget, fcAbs.Now().UnixMilli())
	tAbs := fcAbs.Now().UnixMilli() + 20
	aquamanAdvanceTo(arAbs, fcAbs, tAbs)
	// Start Aquaman Q dash near x=700..1180 so dash is active, then enemy shoots from x=444 -> x=700 across AllyTank at x=540.
	arAbs.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arAbs.SceneID, Slot: 1, DX: 1180, DY: 612,
	}), tAbs)
	arAbs.HandleInput(2, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: arAbs.SceneID, SX: 444, SY: 612, DX: 700, DY: 612,
	}), tAbs)
	aquamanAdvanceTo(arAbs, fcAbs, tAbs+500)
	if frontTarget.HP.Cmp(frontTarget.MaxHP) == 0 {
		t.Fatalf("expected bullet to hit closer AllyTank (x=540) instead of being absorbed by Aquaman behind (x=700+); frontTarget.HP=%s", frontTarget.HP.String())
	}
	_ = shooter

	// 3. R miss starts immediate 8000ms cooldown with no rWindow; R multi-target hit heals twice & applies 0.9*0.9 CDR.
	arR, fcR, r1, r2 := setupAquamanArena(t, geometry.IntPoint{X: 444, Y: 612}, geometry.IntPoint{X: 540, Y: 612}, 10000019)
	sR3, _ := loadCatalogForTanks(t).TankStats(10000019, 5, 0)
	r3 := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, AcctID: 1003, Name: "EnemyCCImmune", TankID: 10000019, TankLevel: 5,
		Camp: 2, Position: geometry.IntPoint{X: 540, Y: 620},
		Stats: sR3, Behavior: tanks.NewBehavior(10000019, loadCatalogForTanks(t)),
	})
	arR.AddActor(r3, fcR.Now().UnixMilli())
	tR := fcR.Now().UnixMilli() + 20
	aquamanAdvanceTo(arR, fcR, tR)
	// Miss R (aim opposite direction -X).
	arR.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arR.SceneID, Slot: 10, DX: 300, DY: 612,
	}), tR)
	if gotCD := r1.CooldownEnd(10) - tR; gotCD != 8000 {
		t.Fatalf("missed R cooldown = %d, want 8000", gotCD)
	}
	if r1.HasBuff(385402, tR) || r1.HasBuff(385408, tR) {
		t.Fatal("missed R must not open rWindow buffs 385402/385408")
	}
	// Reset for 2-target R stage 1 oracle check.
	tR2 := tR + 9000
	aquamanAdvanceTo(arR, fcR, tR2)
	r1.Position = geometry.IntPoint{X: 444, Y: 612}
	r1.Motion = nil
	r1.HP = pycompat.MustDecimal("3000")
	r1.MP = 50
	r1.SetCooldown(1, 385201, tR2+8000)
	r1.SetCooldown(2, 385301, tR2+15000)
	// Give r3 CC immunity (311313) so r2 is pushed 36px while r3 stays unpushed.
	r3.ApplyBuff(arR, arena.BuffSpec{TemplateID: 311313, SourceID: r3.ID, DurationMS: 2000, HasDuration: true}, tR2)
	arR.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: arR.SceneID, TargetID: 2, Slot: 10, DX: 540, DY: 612,
	}), tR2)
	if r1.HP.String() != "3120.315" || r1.MP != 40 {
		t.Fatalf("2-target R stage 1: p1.HP=%s (want 3120.315) p1.MP=%d (want 40)", r1.HP.String(), r1.MP)
	}
	if r1.CooldownEnd(1)-tR2 != 6480 || r1.CooldownEnd(2)-tR2 != 12150 {
		t.Fatalf("2-target R stage 1 CDR: cd1=%d (want 6480) cd2=%d (want 12150)", r1.CooldownEnd(1)-tR2, r1.CooldownEnd(2)-tR2)
	}
	if r2.Position.X != 576 || r2.Position.Y != 612 {
		t.Fatalf("R stage 1 push on non-immune target: pos=%+v, want (576,612)", r2.Position)
	}
	if r3.Position.X != 540 || r3.Position.Y != 620 {
		t.Fatalf("R stage 1 must not push CC-immune target: pos=%+v, want (540,620)", r3.Position)
	}

	// 4. In-flight 385111 bullet when Aquaman dies before impact: applies 385112 root to target, suppresses heal & MP gain.
	arF, fcF, f1, f2 := setupAquamanArena(t, geometry.IntPoint{X: 444, Y: 612}, geometry.IntPoint{X: 780, Y: 612}, 10000019)
	tF := fcF.Now().UnixMilli() + 20
	aquamanAdvanceTo(arF, fcF, tF)
	for i := 0; i < 2; i++ {
		tShot := fcF.Now().UnixMilli() + 1000
		aquamanAdvanceTo(arF, fcF, tShot)
		arF.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
			SceneID: arF.SceneID, SX: 444, SY: 612, DX: 444, DY: 500,
		}), tShot)
	}
	tThird := fcF.Now().UnixMilli() + 1000
	aquamanAdvanceTo(arF, fcF, tThird)
	f1.MP = 30
	arF.HandleInput(1, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: arF.SceneID, SX: 444, SY: 612, DX: 780, DY: 612,
	}), tThird)
	// Kill f1 immediately after firing 385111 (bullet reaches f2 around +490ms).
	f2.Damage(arF, f1, pycompat.MustDecimal("99999"), arena.DamageOptions{School: "true"}, tThird+20)
	aquamanAdvanceTo(arF, fcF, tThird+560)
	if !f2.HasBuff(385112, tThird+560) {
		t.Fatal("expected in-flight 385111 to apply 385112 root even after Aquaman died")
	}
	if f1.MP != 30 {
		t.Fatalf("dead Aquaman must not gain +5 MP from in-flight bullet, got MP=%d", f1.MP)
	}
}
