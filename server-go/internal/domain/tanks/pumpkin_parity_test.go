package tanks_test

import (
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func setupPumpkinArena(t *testing.T, loadout *arena.LoadoutInfo) (*arena.Arena, *clock.FakeClock, *arena.TankActor, *arena.TankActor) {
	t.Helper()
	cat := loadCatalogForTanks(t)
	bm, err := geometry.LoadBattleMap(cat, 101)
	if err != nil {
		t.Fatalf("LoadBattleMap(101): %v", err)
	}
	fc := clock.NewFake(time.UnixMilli(1_000_000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "pumpkin-parity",
		SceneID: 1,
		MapID:   101,
		Map:     bm,
		Catalog: cat,
		Clock:   fc,
		RNG:     pycompat.NewPythonRandom(1052, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	sPump, err := cat.TankStats(10000052, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000052): %v", err)
	}
	sEnemy, err := cat.TankStats(10000019, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(10000019): %v", err)
	}
	p1 := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 1001, Name: "Pumpkin", TankID: 10000052, TankLevel: 5,
		Camp: 1, Human: true, Position: geometry.IntPoint{X: 444, Y: 612},
		Stats: sPump, Loadout: loadout, Behavior: tanks.NewBehavior(10000052, cat),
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

func TestPumpkinParityChargesAndCrystalCDR(t *testing.T) {
	ar, fc, pump, _ := setupPumpkinArena(t, &arena.LoadoutInfo{
		Human:    true,
		ObjectID: 1,
		Crystals: []arena.CrystalAttr{{AttrType: 16, ValueType: 2, Value: "-0.2"}},
	})
	beh := pump.Behavior.(*tanks.PumpkinBehavior)
	if !beh.HandlesSlot0Cast() {
		t.Fatalf("expected HandlesSlot0Cast() == true")
	}

	now := fc.Now().UnixMilli()
	// Rejected Space cast (start == dest) must not trigger cooldown
	ar.HandleInput(pump.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: int16(pump.Position.X), DY: int16(pump.Position.Y),
	}), now)
	if pump.CooldownEnd(2) != 0 {
		t.Fatalf("expected rejected Space cast not to set cooldown, got %d", pump.CooldownEnd(2))
	}

	// Cast E (slot 1): consumes 1 charge, 8000ms regen with 20% crystal CDR -> 6400ms
	ar.HandleInput(pump.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 1, DX: 520, DY: 612,
	}), now)
	cs1, ok := pump.Cooldowns.Get(1)
	if !ok || cs1.Charges == nil || cs1.Charges.Available != 1 {
		t.Fatalf("expected slot 1 Charges.Available == 1, got %+v", cs1)
	}
	if cs1.NextCharge.AtMS-now != 6400 {
		t.Fatalf("expected 20%% crystal CDR on E charge regen (6400), got %d", cs1.NextCharge.AtMS-now)
	}

	// Cast Space (slot 2): IsReady() during 500ms windup, 30000ms with 20% CDR -> 24000ms
	ar.HandleInput(pump.ID, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
		SceneID: ar.SceneID, Slot: 2, DX: 520, DY: 612,
	}), now)
	if !beh.IsReady() {
		t.Fatalf("expected IsReady() == true during Space windup")
	}
	if pump.CooldownEnd(2)-now != 24000 {
		t.Fatalf("expected 20%% crystal CDR on Space cooldown (24000), got %d", pump.CooldownEnd(2)-now)
	}
	if pkt := beh.CooldownPacket(ar, pump, 1, now); pkt == nil {
		t.Fatalf("expected non-nil CooldownPacket for slot 1")
	}
}

func TestPumpkinPassiveTargetRules(t *testing.T) {
	ar, fc, pump, enemy := setupPumpkinArena(t, nil)
	now := fc.Now().UnixMilli()
	zero := pycompat.DecimalFromInt(0)

	// Summon (IsSummon = true) must NOT trigger passive.
	summon, err := ar.SpawnSummon(enemy, arena.SummonConfig{
		TankID: 10000019, Level: 1, Camp: 2, Position: geometry.IntPoint{X: 515, Y: 612},
		Behavior: &arena.BaseBehavior{}, Name: "Summon",
	}, now)
	if err != nil {
		t.Fatalf("SpawnSummon: %v", err)
	}
	summon.CommitHP(ar, zero, pump, false, now)
	ar.Step(now)

	countGhosts := func() int {
		n := 0
		for _, act := range ar.ActorsInOrder() {
			if _, isGhost := act.Behavior.(*tanks.PumpkinGhostBehavior); isGhost {
				n++
			}
		}
		return n
	}
	if got := countGhosts(); got != 0 {
		t.Fatalf("expected 0 PumpkinGhosts when IsSummon dies, got %d", got)
	}

	// Destructible map object (crate/sandbag: IsMapObject = true, IsMapTurret = false) must NOT trigger passive.
	crate := arena.NewTankActor(arena.TankActorConfig{
		ID: 9001, Name: "Crate", TankID: 10000019, TankLevel: 1, Camp: 0,
		IsNPC: true, IsMapObject: true, Position: geometry.IntPoint{X: 490, Y: 612},
		Stats: gamedata.Row{"iHp": "100"}, Behavior: arena.NewMapObjectBehavior(402, geometry.Rect{}, true),
	})
	ar.AddActor(crate, now+5)
	crate.CommitHP(ar, zero, pump, false, now+5)
	ar.Step(now + 5)
	if got := countGhosts(); got != 0 {
		t.Fatalf("expected 0 PumpkinGhosts when crate/sandbag IsMapObject dies, got %d", got)
	}

	// Enemy Turret (IsNPC = true, IsMapObject = true, IsMapTurret = true) MUST trigger passive.
	turret := arena.NewTankActor(arena.TankActorConfig{
		ID: 9002, Name: "EnemyTurret", TankID: 10000019, TankLevel: 1, Camp: 2,
		IsNPC: true, IsMapObject: true, IsMapTurret: true, Position: geometry.IntPoint{X: 500, Y: 612},
		Stats: gamedata.Row{"iHp": "100"}, Behavior: &arena.BaseBehavior{},
	})
	ar.AddActor(turret, now+10)
	turret.CommitHP(ar, zero, pump, false, now+10)
	ar.Step(now + 10)
	if got := countGhosts(); got != 1 {
		t.Fatalf("expected 1 PumpkinGhost when enemy turret dies, got %d", got)
	}

	// Enemy Tank MUST trigger passive.
	enemy.CommitHP(ar, zero, pump, false, now+20)
	ar.Step(now + 20)
	if got := countGhosts(); got != 2 {
		t.Fatalf("expected 2 PumpkinGhosts total after enemy tank death, got %d", got)
	}
}
