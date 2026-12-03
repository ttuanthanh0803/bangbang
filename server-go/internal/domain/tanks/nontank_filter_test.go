package tanks_test

import (
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func addNonTankTurret(t *testing.T, ar *arena.Arena, id int, pos geometry.IntPoint, now int64) *arena.TankActor {
	t.Helper()
	cat := loadCatalogForTanks(t)
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	turret := arena.NewTankActor(arena.TankActorConfig{
		ID: id, Name: "Turret", TankID: 10000019, TankLevel: 5, Camp: 2,
		IsNPC: true, IsMapObject: true, IsMapTurret: true,
		Position: pos, Stats: sEnemy, Behavior: tanks.NewBehavior(10000019, cat),
	})
	ar.AddActor(turret, now)
	return turret
}

func TestNonTankFilterPantherSpaceSkipsNonTanks(t *testing.T) {
	ar, fc, panther, enemy := setupPantherArena(t, nil)
	now := fc.Now().UnixMilli()
	enemy.Position = geometry.IntPoint{X: 520, Y: 612}
	enemy.HP = pycompat.DecimalFromInt(1)
	// Place turret at 800,612 (280px from enemy at 520,612: inside 408px chain radius, outside spaceFinal AoE).
	turret := addNonTankTurret(t, ar, 10, geometry.IntPoint{X: 800, Y: 612}, now)

	ar.HandleInput(panther.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, TargetID: uint32(enemy.ID), DX: 520, DY: 612,
	}), now)
	for i := 0; i < 40; i++ {
		fc.Advance(50 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if enemy.Alive {
		t.Fatalf("expected enemy tank to die on Panther Space hit")
	}
	if turret.HP.Cmp(turret.MaxHP) != 0 {
		t.Fatalf("expected Panther Space chain to ignore non-tank turret, hp=%s/%s", turret.HP.String(), turret.MaxHP.String())
	}
}

func TestNonTankFilterSupermanSpaceSkipsNonTanks(t *testing.T) {
	ar, fc, sup, enemy := setupSupermanArena(t, nil)
	now := fc.Now().UnixMilli()
	// Place turret closer (124px behind Superman) than enemy (156px ahead), both within 240px.
	turret := addNonTankTurret(t, ar, 10, geometry.IntPoint{X: 320, Y: 612}, now)
	enemy.Position = geometry.IntPoint{X: 600, Y: 612}
	hpBefore := new(apd.Decimal).Set(enemy.HP)

	ar.HandleInput(sup.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 480, DY: 612,
	}), now)
	for i := 0; i < 30; i++ {
		fc.Advance(50 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if turret.HP.Cmp(turret.MaxHP) != 0 {
		t.Fatalf("expected Superman Space to ignore closer non-tank turret, hp=%s/%s", turret.HP.String(), turret.MaxHP.String())
	}
	if enemy.HP.Cmp(hpBefore) >= 0 {
		t.Fatalf("expected Superman Space to target enemy tank instead of turret")
	}
}

func TestNonTankFilterDraculaBatsSkipNonTanks(t *testing.T) {
	ar, fc, drac, enemy := setupDraculaArena(t, nil)
	now := fc.Now().UnixMilli()
	// Place turret closer than enemy, both within 360px (and >120px from cast point so initial AoE doesn't hit turret).
	turret := addNonTankTurret(t, ar, 10, geometry.IntPoint{X: 590, Y: 612}, now)
	enemy.Position = geometry.IntPoint{X: 650, Y: 612}
	hpBefore := new(apd.Decimal).Set(enemy.HP)

	ar.HandleInput(drac.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 590, DY: 612,
	}), now)
	draculaAdvanceTo(ar, fc, now+1200)

	if turret.HP.Cmp(turret.MaxHP) != 0 {
		t.Fatalf("expected Dracula E bats to ignore closer non-tank turret, hp=%s/%s", turret.HP.String(), turret.MaxHP.String())
	}
	if enemy.HP.Cmp(hpBefore) >= 0 {
		t.Fatalf("expected Dracula E bats to hit enemy tank instead of turret")
	}
}

func TestNonTankFilterPumpkinVolleySkipsNonTanks(t *testing.T) {
	ar, fc, pump, enemy := setupPumpkinArena(t, nil)
	now := fc.Now().UnixMilli()
	// Place turret closer than enemy, both within 600px.
	turret := addNonTankTurret(t, ar, 10, geometry.IntPoint{X: 480, Y: 612}, now)
	enemy.Position = geometry.IntPoint{X: 620, Y: 612}
	hpBefore := new(apd.Decimal).Set(enemy.HP)

	ar.HandleInput(pump.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 10, DX: 480, DY: 612,
	}), now)
	for i := 0; i < 30; i++ {
		fc.Advance(50 * time.Millisecond)
		ar.Step(fc.Now().UnixMilli())
	}
	if turret.HP.Cmp(turret.MaxHP) != 0 {
		t.Fatalf("expected Pumpkin R volley to ignore closer non-tank turret, hp=%s/%s", turret.HP.String(), turret.MaxHP.String())
	}
	if enemy.HP.Cmp(hpBefore) >= 0 {
		t.Fatalf("expected Pumpkin R volley to hit enemy tank instead of turret")
	}
}
