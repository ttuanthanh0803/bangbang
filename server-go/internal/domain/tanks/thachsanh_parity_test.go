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

func setupThachSanhArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "thachsanh-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1063, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sTS, err := cat.TankStats(10000063, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000063): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "ThachSanh", TankID: 10000063, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sTS, Loadout: loadout, Behavior: tanks.NewBehavior(10000063, cat),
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

func TestThachSanhParityCrystalCDRAndRejectedSlot0(t *testing.T) {
	ar, fc, ts, _ := setupThachSanhArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := ts.Behavior.(*tanks.ThachSanhBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Rejected slot 0 (start == dest) must preserve stealth 358902.
	ts.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: ts.ID, DurationMS: 5000, HasDuration: true}, now)
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: 444, DY: 612,
	}), now)
	if !ts.HasBuff(358902, now) {
		t.Fatalf("expected rejected slot 0 cast to preserve stealth")
	}

	// Cast slot 1 (E): 8000ms * 0.8 = 6400ms crystal CDR.
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	if ts.CooldownEnd(1)-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on E (6400), got %d", ts.CooldownEnd(1)-now)
	}
	if pkt := beh.CooldownPacket(ar, ts, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}

func TestThachSanhSpaceArrowsPierceWalls(t *testing.T) {
	ar, fc, ts, enemy := setupThachSanhArena(t, nil)
	var wall geometry.Rect
	found := false
	for _, w := range ar.Map.Walls {
		if w.Right-w.Left <= 200 && w.Left > 200 && w.Right < float64(ar.Map.Width-200) {
			p1 := geometry.Point{X: w.Left - 80, Y: (w.Top + w.Bottom) / 2}
			p2 := geometry.Point{X: w.Right + 80, Y: (w.Top + w.Bottom) / 2}
			if _, hit := ar.Map.WallContact(p1, p2, 0, nil, false); hit {
				wall = w
				found = true
				break
			}
		}
	}
	if !found {
		t.Fatalf("no suitable wall found on map 101")
	}
	cy := int((wall.Top + wall.Bottom) / 2)
	ts.Position = geometry.IntPoint{X: int(wall.Left) - 80, Y: cy}
	enemy.Position = geometry.IntPoint{X: int(wall.Right) + 80, Y: cy}

	now := fc.Now().UnixMilli()
	initialHP := enemy.HP.String()

	// Normal basic attack (338100) must stop at the wall.
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for step := 0; step < 50; step++ {
		now += 20
		fc.Advance(20 * time.Millisecond)
		ar.Step(now)
	}
	if enemy.HP.String() != initialHP {
		t.Fatalf("expected normal basic attack to be blocked by wall, HP changed %s -> %s", initialHP, enemy.HP.String())
	}

	// Activate Space (338301 - Xuyen Tam Tien), then fire empowered basic attack (338311).
	now = fc.Now().UnixMilli()
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(ts.Position.X), DY: int16(ts.Position.Y),
	}), now)
	if !ts.HasBuff(338302, now) {
		t.Fatalf("expected Space buff 338302 to be active")
	}
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for step := 0; step < 50; step++ {
		now += 20
		fc.Advance(20 * time.Millisecond)
		ar.Step(now)
	}
	if enemy.HP.Cmp(enemy.MaxHP) >= 0 {
		t.Fatalf("expected Space arrow (338311) to pierce wall and damage enemy, HP=%s maxHP=%s", enemy.HP.String(), enemy.MaxHP.String())
	}
}

func TestThachSanhRewardOnlyEnemyTankAndPvENPC(t *testing.T) {
	ar, fc, ts, enemy := setupThachSanhArena(t, nil)
	now := fc.Now().UnixMilli()

	// Activate Space (338301) and put slot 10 (R) on cooldown.
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(ts.Position.X), DY: int16(ts.Position.Y),
	}), now)
	ts.SetCooldown(10, 338101, now+8000)

	// Non-eligible targets: turret, map object, summon.
	sEnemy, _ := loadCatalogForTanks(t).TankStats(10000019, 5, 0)
	nonEligible := []arena.TankActorConfig{
		{ID: 10, Name: "Turret", TankID: 10000019, TankLevel: 5, Camp: 2, IsNPC: true, IsMapObject: true, IsMapTurret: true, Position: geometry.IntPoint{X: 500, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, loadCatalogForTanks(t))},
		{ID: 11, Name: "Base", TankID: 10000019, TankLevel: 5, Camp: 2, IsNPC: true, IsMapObject: true, IsBase: true, Position: geometry.IntPoint{X: 500, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, loadCatalogForTanks(t))},
		{ID: 12, Name: "Summon", TankID: 10000019, TankLevel: 5, Camp: 2, IsSummon: true, OwnerID: 2, Position: geometry.IntPoint{X: 500, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, loadCatalogForTanks(t))},
	}
	for _, cfg := range nonEligible {
		act := arena.NewTankActor(cfg)
		act.HP = pycompat.DecimalFromInt(1)
		ar.AddActor(act, now)
		ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: ar.SceneID, Slot: 0, DX: int16(act.Position.X), DY: int16(act.Position.Y),
		}), now)
		for step := 0; step < 50; step++ {
			now += 20
			fc.Advance(20 * time.Millisecond)
			ar.Step(now)
		}
		if act.Alive {
			t.Fatalf("expected non-eligible target %s to die", cfg.Name)
		}
		if ts.HasBuff(338421, now) || ts.HasBuff(338405, now) || ts.CooldownEnd(10) == 0 {
			t.Fatalf("expected killing %s NOT to trigger ThachSanh reward", cfg.Name)
		}
	}

	// Eligible target: PvE NPC (IsNPC=true, OwnerID=0, not map object/turret/base/summon).
	pveNPC := arena.NewTankActor(arena.TankActorConfig{
		ID: 13, Name: "PvEBoss", TankID: 10000019, TankLevel: 5, Camp: 2, IsNPC: true,
		Position: geometry.IntPoint{X: 500, Y: 612}, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, loadCatalogForTanks(t)),
	})
	pveNPC.HP = pycompat.DecimalFromInt(1)
	ar.AddActor(pveNPC, now)
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: int16(pveNPC.Position.X), DY: int16(pveNPC.Position.Y),
	}), now)
	for step := 0; step < 50; step++ {
		now += 20
		fc.Advance(20 * time.Millisecond)
		ar.Step(now)
	}
	if pveNPC.Alive {
		t.Fatalf("expected PvE NPC to die")
	}
	if !ts.HasBuff(338421, now) || !ts.HasBuff(338405, now) || !ts.HasBuff(338406, now) || ts.CooldownEnd(10) != 0 {
		t.Fatalf("expected killing PvE NPC to trigger ThachSanh reward")
	}

	// Eligible target: enemy tank.
	ts.SetCooldown(10, 338101, now+8000)
	enemy.HP = pycompat.DecimalFromInt(1)
	enemy.Position = geometry.IntPoint{X: 500, Y: 612}
	ar.HandleInput(ts.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 0, DX: int16(enemy.Position.X), DY: int16(enemy.Position.Y),
	}), now)
	for step := 0; step < 50; step++ {
		now += 20
		fc.Advance(20 * time.Millisecond)
		ar.Step(now)
	}
	if enemy.Alive {
		t.Fatalf("expected enemy tank to die")
	}
	if ts.CooldownEnd(10) != 0 {
		t.Fatalf("expected killing enemy tank to reset slot 10 cooldown")
	}
}
