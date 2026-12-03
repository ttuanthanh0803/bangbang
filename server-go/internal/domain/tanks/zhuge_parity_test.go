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

func zhugeAdvanceTo(ar *arena.Arena, fc *clock.FakeClock, targetMS int64) []arena.Packet {
	var out []arena.Packet
	for fc.Now().UnixMilli() < targetMS {
		step := min(int64(20), targetMS-fc.Now().UnixMilli())
		fc.Advance(time.Duration(step) * time.Millisecond)
		out = append(out, ar.Step(fc.Now().UnixMilli())...)
	}
	return out
}

func setupZhugeArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "zhuge-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1084, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sZG, err := cat.TankStats(10000084, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000084): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Zhuge", TankID: 10000084, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sZG, Loadout: loadout, Behavior: tanks.NewBehavior(10000084, cat),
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

func TestZhugeParityCapabilitiesAndCrystalCDR(t *testing.T) {
	ar, fc, zg, _ := setupZhugeArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := zg.Behavior.(*tanks.ZhugeBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}
	if zg.MP != 100 {
		t.Fatalf("expected MP=100 on spawn, got %d", zg.MP)
	}
	now := fc.Now().UnixMilli()
	ar.FlushPackets()

	// Put E on cooldown first so we verify R resets E & Space CDs and emits exact ordered packets without duplicate slot-10 S1572.
	ar.HandleInput(zg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if zg.CooldownEnd(2) <= now || zg.MP != 50 {
		t.Fatalf("expected Space on CD and MP=50, got cd=%d mp=%d", zg.CooldownEnd(2), zg.MP)
	}

	ar.FlushPackets()
	// Cast slot 10 (R): 1000ms * 0.8 = 800ms crystal CDR, cycles weather Wind -> Thunder.
	pkts := ar.HandleInput(zg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	if zg.CooldownEnd(10)-now != 800 {
		t.Fatalf("expected 20%% crystal CDR on R (800), got %d", zg.CooldownEnd(10)-now)
	}
	if zg.CooldownEnd(1) != 0 || zg.CooldownEnd(2) != 0 {
		t.Fatalf("expected R to reset E and Space cooldowns, got E=%d Space=%d", zg.CooldownEnd(1), zg.CooldownEnd(2))
	}
	if pkt := beh.CooldownPacket(ar, zg, 10, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 10")
	}

	// Verify exact cooldown packet order: [1(1579), 2(1579), 10(1579), 1(1572), 2(1572), 10(1572)] with NO duplicate slot-10 1572.
	type cdSeen struct {
		msg   uint16
		slot  uint8
		skill uint32
	}
	var cds []cdSeen
	for _, p := range pkts {
		switch p.MsgID {
		case protocol.MsgSBattleCooldownChg:
			pr, err := arena.DecodeCooldownChg(p.Payload)
			if err != nil {
				t.Fatalf("DecodeCooldownChg: %v", err)
			}
			cds = append(cds, cdSeen{msg: p.MsgID, slot: pr.Slot, skill: pr.SkillID})
		case protocol.MsgSBattleCooldown:
			ce, err := arena.DecodeCooldown(p.Payload)
			if err != nil {
				t.Fatalf("DecodeCooldown: %v", err)
			}
			cds = append(cds, cdSeen{msg: p.MsgID, slot: ce.Slot, skill: ce.SkillID})
		}
	}
	want := []cdSeen{
		{protocol.MsgSBattleCooldownChg, 1, 358201},
		{protocol.MsgSBattleCooldownChg, 2, 358301},
		{protocol.MsgSBattleCooldownChg, 10, 358101},
		{protocol.MsgSBattleCooldown, 1, 358201},
		{protocol.MsgSBattleCooldown, 2, 358301},
		{protocol.MsgSBattleCooldown, 10, 358101},
	}
	if len(cds) != len(want) {
		t.Fatalf("expected %d cooldown packets on R, got %d: %+v", len(want), len(cds), cds)
	}
	for i := range want {
		if cds[i] != want[i] {
			t.Fatalf("cd[%d] mismatch: got %+v, want %+v", i, cds[i], want[i])
		}
	}
}

func TestZhugeEnergyPassiveAndKillAssistMP(t *testing.T) {
	ar, fc, zg, enemy := setupZhugeArena(t, nil)
	cat := ar.Catalog
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	npc := arena.NewTankActor(arena.TankActorConfig{
		ID: 3, Name: "Minion", TankID: 10000019, TankLevel: 5,
		Camp: 2, IsNPC: false, NPCTemplateID: 20006,
		Position: geometry.IntPoint{X: 500, Y: 612},
		Stats:    sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(npc, now)

	// Spend 50 MP via Wind Space (away from actors so no dmg).
	ar.HandleInput(zg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 444, DY: 300,
	}), now)
	if zg.MP != 50 {
		t.Fatalf("expected MP=50, got %d", zg.MP)
	}

	// Passive +5 MP after 1000ms.
	zhugeAdvanceTo(ar, fc, now+1000)
	if zg.MP != 55 {
		t.Fatalf("expected MP=55 after 1s energy tick, got %d", zg.MP)
	}

	// Damaging and killing NPCTemplateID!=0 actor must NOT grant +30 MP.
	beh := zg.Behavior.(*tanks.ZhugeBehavior)
	_ = beh // behavior invoked via Damage/OnTargetDeath
	zg.Damage(ar, npc, pycompat.DecimalFromInt(50), arena.DamageOptions{School: combatmath.SchoolEnergy}, now+1000)
	npc.CommitHP(ar, pycompat.DecimalFromInt(0), zg, false, now+1000)
	if zg.MP != 55 {
		t.Fatalf("expected killing NPCTemplateID!=0 not to grant 30 MP, got %d", zg.MP)
	}

	// Wind E damages enemy; enemy dying within 5s via ally grants Zhuge +30 MP.
	ar.HandleInput(zg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now+1000)
	if zg.MP != 35 {
		t.Fatalf("expected MP=35 after Wind E (cost 20), got %d", zg.MP)
	}
	// Advance past Wind E landing (~1.2s total).
	zhugeAdvanceTo(ar, fc, now+2400)
	// +5 MP tick at +2000 -> MP=40.
	if zg.MP != 40 {
		t.Fatalf("expected MP=40 at +2400, got %d", zg.MP)
	}
	// Enemy killed by external source within 5s assist window -> +30 MP -> 70.
	enemy.CommitHP(ar, pycompat.DecimalFromInt(0), nil, false, now+2400)
	if zg.MP != 70 {
		t.Fatalf("expected +30 MP on assisted enemy death -> 70, got %d", zg.MP)
	}
}

func TestZhugeWindEBlocksLandingOnFogEAndShiftsCCImmuneLanding(t *testing.T) {
	ar, fc, zg, enemy := setupZhugeArena(t, nil)
	cat := ar.Catalog
	sZG, err := cat.TankStats(10000084, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	enemyZG := arena.NewTankActor(arena.TankActorConfig{
		ID: 4, AcctID: 1004, Name: "EnemyZG", TankID: 10000084, TankLevel: 5,
		Camp: 2, Human: true, Position: geometry.IntPoint{X: 560, Y: 612},
		Stats: sZG, Behavior: tanks.NewBehavior(10000084, cat),
	})
	now := fc.Now().UnixMilli()
	ar.AddActor(enemyZG, now)

	// Cycle EnemyZG to Fog weather (Wind -> Thunder -> Fog) and activate Fog E (358801 -> 358921).
	ar.HandleInput(enemyZG.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), now)
	zhugeAdvanceTo(ar, fc, now+1000)
	ar.HandleInput(enemyZG.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 444, DY: 612,
	}), now+1000)
	// Enemy (ID 2) gets CC-immunity (311313) to test un-lifted Wind E landing + ShiftAll.
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 311313, SourceID: enemy.ID, DurationMS: 5000, HasDuration: true}, now+1000)
	// EnemyZG activates Fog E (358801).
	ar.HandleInput(enemyZG.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 444, DY: 612,
	}), now+1000)
	if !enemyZG.HasBuff(358921, now+1000) {
		t.Fatalf("expected EnemyZG to have Fog E guard 358921")
	}

	enemyZGHPBefore := enemyZG.HP.String()
	zgHPBefore := zg.HP.String()
	enemyHPBefore := enemy.HP.String()

	// Zhuge casts Wind E piercing through Enemy (ID 2 at X=520) and EnemyZG (ID 4 at X=560).
	ar.HandleInput(zg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 600, DY: 612,
	}), now+1000)

	// Advance 200ms so Wind E hits both targets.
	zhugeAdvanceTo(ar, fc, now+1200)
	// EnemyZG's Fog E must have blocked 358501 lift, triggered counter on Zhuge, and NOT queued zhuge_landing!
	if enemyZG.HasBuff(358501, now+1200) {
		t.Fatalf("expected Fog E to block Wind E lift 358501")
	}
	if zg.HP.String() == zgHPBefore || !zg.HasBuff(358922, now+1200) {
		t.Fatalf("expected EnemyZG Fog E counter to damage and silence Zhuge; hpBefore=%s hpAfter=%s silence=%v", zgHPBefore, zg.HP.String(), zg.HasBuff(358922, now+1200))
	}

	// Pause/ShiftAll by +5000ms while CC-immune Enemy's zhuge_landing (lifted=false, 1000ms wait) is pending.
	fc.Advance(5000 * time.Millisecond)
	ar.ShiftAll(5000)
	tAfterShift := fc.Now().UnixMilli()

	// Advance 500ms after shift: CC-immune Enemy must NOT have landed yet (full 1000ms must remain shifted!).
	zhugeAdvanceTo(ar, fc, tAfterShift+500)
	if enemy.HP.String() != enemyHPBefore {
		t.Fatalf("expected ShiftAll to preserve 1000ms landing delay for CC-immune target, but HP changed from %s to %s", enemyHPBefore, enemy.HP.String())
	}

	// Advance past remaining landing duration: Enemy takes 1.73x landing damage, while EnemyZG takes ZERO Wind E landing damage.
	zhugeAdvanceTo(ar, fc, tAfterShift+1100)
	if enemy.HP.String() == enemyHPBefore {
		t.Fatalf("expected CC-immune Enemy to take Wind E landing damage after shifted 1000ms")
	}
	if enemyZG.HP.String() != enemyZGHPBefore {
		t.Fatalf("expected EnemyZG protected by Fog E not to take delayed zhuge_landing damage: before=%s after=%s", enemyZGHPBefore, enemyZG.HP.String())
	}
}

func TestZhugeWindSpacePullDirectionAndThunderSpaceFriendlyVisibility(t *testing.T) {
	ar, fc, zg, enemy := setupZhugeArena(t, nil)
	now := fc.Now().UnixMilli()

	// Wind Space at (560, 612) -> enemy at (520, 612) is within 196px.
	ar.HandleInput(zg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 560, DY: 612,
	}), now)

	pkts := zhugeAdvanceTo(ar, fc, now+3500)
	if enemy.Position.X != 560 || enemy.Position.Y != 612 {
		t.Fatalf("expected Wind Space tick 3 to pull enemy to (560,612), got %+v", enemy.Position)
	}
	var foundPullMove bool
	for _, p := range pkts {
		if p.MsgID != protocol.MsgSBattleScene {
			continue
		}
		su, err := arena.DecodeSceneUpdate(p.Payload)
		if err != nil {
			continue
		}
		for _, m := range su.Moves {
			if m.Owner == uint32(enemy.ID) && m.Kind == 5 && m.X == 560 && m.Y == 612 {
				if m.Direction != 8 {
					t.Fatalf("expected Wind Space pull MoveEvent Direction=8, got %d", m.Direction)
				}
				foundPullMove = true
			}
		}
	}
	if !foundPullMove {
		t.Fatalf("expected Wind Space pull MoveEvent in scene updates")
	}

	// Switch to Thunder weather (slot 10).
	tR := fc.Now().UnixMilli()
	ar.HandleInput(zg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 560, DY: 612,
	}), tR)
	zg.MP = 100
	ar.FlushPackets()

	// Cast Thunder Space (358301): object 358301 must be friendly-only (ViewerID=1), warning 358305 broadcast (ViewerID=0).
	tSpace := fc.Now().UnixMilli()
	spacePkts := ar.HandleInput(zg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 560, DY: 612,
	}), tSpace)
	sawFriendly358301 := false
	sawEnemy358301 := false
	sawGlobal358305 := false
	for _, p := range spacePkts {
		if p.MsgID != protocol.MsgSBattleSpawnObj {
			continue
		}
		obj, err := arena.DecodeSpawnObject(p.Payload)
		if err != nil {
			t.Fatalf("DecodeSpawnObject: %v", err)
		}
		if obj.TemplateID == 358301 {
			if p.ViewerID == zg.ID {
				sawFriendly358301 = true
			} else if p.ViewerID == 0 || p.ViewerID == enemy.ID {
				sawEnemy358301 = true
			}
		}
		if obj.TemplateID == 358305 && p.ViewerID == 0 {
			sawGlobal358305 = true
		}
	}
	if !sawFriendly358301 || sawEnemy358301 || !sawGlobal358305 {
		t.Fatalf("unexpected Thunder Space visibility: friendly358301=%v enemy358301=%v global358305=%v", sawFriendly358301, sawEnemy358301, sawGlobal358305)
	}

	// Verify 1.25s burst + two 1s ticks deal damage.
	hpBeforeThunder := enemy.HP.String()
	zhugeAdvanceTo(ar, fc, tSpace+1250)
	hpAfterBurst := enemy.HP.String()
	if hpAfterBurst == hpBeforeThunder {
		t.Fatalf("expected Thunder Space burst at +1250ms")
	}
	zhugeAdvanceTo(ar, fc, tSpace+3250)
	if enemy.HP.String() == hpAfterBurst {
		t.Fatalf("expected Thunder Space DoT ticks after burst")
	}
}

func TestZhugeFogBasicVsSkillGuardAndDeathRespawn(t *testing.T) {
	ar, fc, zg, enemy := setupZhugeArena(t, nil)
	now := fc.Now().UnixMilli()

	// Wind -> Thunder -> Fog.
	ar.HandleInput(zg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now)
	zhugeAdvanceTo(ar, fc, now+1000)
	ar.HandleInput(zg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 520, DY: 612,
	}), now+1000)

	// Activate Fog E (358801 -> 358921).
	tFog := now + 1000
	ar.HandleInput(zg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), tFog)
	if !zg.HasBuff(358921, tFog) {
		t.Fatalf("expected Fog E buff 358921")
	}

	// Enemy fires basic attack (C510): must NOT consume or trigger Fog E guard!
	hpBeforeBasic := zg.HP.String()
	ar.HandleInput(enemy.ID, protocol.MsgCBattleAttack, arena.EncodeAttackInput(arena.AttackInput{
		SceneID: ar.SceneID, SX: 520, SY: 612, DX: 444, DY: 612,
	}), tFog)
	zhugeAdvanceTo(ar, fc, tFog+200)
	if !zg.HasBuff(358921, tFog+200) {
		t.Fatalf("expected basic attack NOT to consume Fog E 358921")
	}
	if zg.HP.String() == hpBeforeBasic {
		t.Fatalf("expected basic attack to deal damage through Fog E")
	}

	// Give enemy EffectType 54 CC-immunity (311313) and fire enemy skill projectile via Shoot(Basic: false).
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 311313, SourceID: enemy.ID, DurationMS: 4000, HasDuration: true}, tFog+200)
	tHit := tFog + 200
	zgHPAfterBasic := zg.HP.String()
	enemyHPBeforeCounter := enemy.HP.String()
	enemy.Shoot(ar, geometry.Point{X: 444, Y: 612}, arena.ShootOptions{
		SkillTemplate: 358501,
		School:        combatmath.SchoolEnergy,
		Basic:         false,
		Raw:           pycompat.DecimalFromInt(500),
		Power:         pycompat.DecimalFromInt(500),
	}, tHit)
	zhugeAdvanceTo(ar, fc, tHit+200)

	if zg.HasBuff(358921, tHit+200) {
		t.Fatalf("expected enemy skill projectile to consume Fog E 358921")
	}
	if zg.HP.String() != zgHPAfterBasic {
		t.Fatalf("expected enemy skill projectile damage to be blocked by Fog E; got %s != %s", zg.HP.String(), zgHPAfterBasic)
	}
	if enemy.HasBuff(311313, tHit+200) {
		t.Fatalf("expected Fog E counter to remove EffectType 54 buff 311313 from attacker")
	}
	if enemy.HP.String() == enemyHPBeforeCounter || !enemy.HasBuff(358922, tHit+200) || !enemy.HasBuff(358923, tHit+200) {
		t.Fatalf("expected Fog E counter damage + 358922 + 358923 on attacker")
	}
	if !zg.HasBuff(358924, tHit+200) || !zg.HasBuff(358925, tHit+200) {
		t.Fatalf("expected Fog E counter shield 358924 and regen 358925 on Zhuge")
	}

	// Verify Fog Space (358901) grants stealth 358902 after 1s and breaks on accepted cast, not rejected cast.
	zg.MP = 100
	tSpace := tHit + 200
	ar.HandleInput(zg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 700, DY: 700,
	}), tSpace)
	zhugeAdvanceTo(ar, fc, tSpace+1000)
	if !zg.HasBuff(358902, tSpace+1000) || !zg.HasBuff(358903, tSpace+1000) {
		t.Fatalf("expected Fog Space stealth 358902 and speed 358903")
	}
	// Rejected slot 0 (start == dest) must preserve stealth.
	ar.HandleInput(zg.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), tSpace+1000)
	if !zg.HasBuff(358902, tSpace+1000) {
		t.Fatalf("expected rejected cast to preserve 358902 stealth")
	}

	// Death & Respawn resets weather to 0 (Wind), MP to 100, and re-applies spawn passives.
	zg.CommitHP(ar, pycompat.DecimalFromInt(0), enemy, false, tSpace+1000)
	if zg.Alive {
		t.Fatalf("expected Zhuge dead")
	}
	zg.Respawn(ar, tSpace+5000)
	if !zg.Alive || zg.MP != 100 || !zg.HasBuff(358911, tSpace+5000) || zg.HasBuff(358915, tSpace+5000) {
		t.Fatalf("expected Respawn to reset Zhuge to Wind weather (358911) and MP=100; alive=%v mp=%d", zg.Alive, zg.MP)
	}
	if pkt := zg.Behavior.CooldownPacket(ar, zg, 1, tSpace+5000); pkt != nil {
		ce, err := arena.DecodeCooldown(pkt.Payload)
		if err == nil && ce.SkillID != 358501 {
			t.Fatalf("expected Wind E 358501 after respawn, got %d", ce.SkillID)
		}
	}
}
