package modes_test

import (
	"bytes"
	"encoding/hex"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("decode hex: %v", err)
	}
	return b
}

var loadModeTestCatalog = sync.OnceValues(func() (*gamedata.Catalog, error) {
	return gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
})

func newModeTestArena(t *testing.T, mapID int) (*arena.Arena, *clock.FakeClock) {
	t.Helper()
	clk := clock.NewFake(time.UnixMilli(10000))
	bmap := &geometry.BattleMap{
		ID:     mapID,
		Width:  2000,
		Height: 2000,
		Bounds: geometry.Rect{Left: 0, Top: 0, Right: 2000, Bottom: 2000},
		Data: &geometry.MapData{
			ID:     mapID,
			Width:  2000,
			Height: 2000,
			Bounds: geometry.Rect{Left: 0, Top: 0, Right: 2000, Bottom: 2000},
		},
	}
	cat, err := loadModeTestCatalog()
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	a, err := arena.NewArena(arena.ArenaConfig{
		MatchID:       "mode-test",
		SceneID:       10,
		Mode:          "pk_robo",
		MapID:         mapID,
		IsPK:          true,
		Map:           bmap,
		Catalog:       cat,
		Clock:         clk,
		MaxDurationMS: 600000,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	return a, clk
}

func addTestTank(a *arena.Arena, id, camp int, pos geometry.IntPoint, hp string, nowMS int64) *arena.TankActor {
	act := arena.NewTankActor(arena.TankActorConfig{
		ID:       id,
		AcctID:   uint32(1000 + id),
		Name:     "Tank",
		TankID:   10000001,
		Camp:     camp,
		Human:    true,
		Position: pos,
		Stats: gamedata.Row{
			"iHp":         hp,
			"iAttack":     "100",
			"iEgAtk":      "100",
			"iArmor":      "0",
			"iEgArmor":    "0",
			"iCentesis":   "0",
			"iEgCtsis":    "0",
			"iSpeed":      "120",
			"iFireInterv": "1000",
			"nFireRange":  "500",
		},
	})
	a.AddActor(act, nowMS)
	return act
}

func TestModeActorsGoldenS1556AndBombCartEscortTieBreak(t *testing.T) {
	a, clk := newModeTestArena(t, 70)
	now := clk.NowMillis()

	cart1 := modes.NewBombCart(335544321, 1, geometry.IntPoint{X: 100, Y: 200}, []geometry.IntPoint{{X: 100, Y: 200}, {X: 500, Y: 200}})
	beh1 := modes.NewBombCartBehavior(cart1)
	act1 := arena.NewTankActor(arena.TankActorConfig{
		ID:       335544321,
		Camp:     1,
		IsNPC:    true,
		Position: geometry.IntPoint{X: 100, Y: 200},
		Stats:    gamedata.Row{"iHp": "7500", "iSpeed": "20", "iMp": "0"},
		Behavior: beh1,
	})
	a.AddActor(act1, now)

	// Verify exact Python struct.pack('<IIIhhiBiIiH', ...) 35-byte S1556 for BombCart.
	pkt1, ok := beh1.SnapshotPacket(a, act1, now)
	if !ok {
		t.Fatal("expected BombCart SnapshotPacket")
	}
	wantCart := mustHex(t, "0a00000001000014410600006400c8004c1d0000014c1d000000000000000000000000")
	if pkt1.MsgID != protocol.MsgSBattleSpawnObj || !bytes.Equal(pkt1.Payload, wantCart) {
		t.Fatalf("BombCart S1556 mismatch:\ngot:  %x\nwant: %x", pkt1.Payload, wantCart)
	}

	// Verify CowObject S1556 with -1 HP sentinel matches Python struct.pack.
	cowSt := &modes.CowObjective{ID: 335544322, Camp: 2, Position: geometry.IntPoint{X: 300, Y: 400}, Alive: true}
	cowBeh := modes.NewCowObjectBehavior(cowSt, 5030)
	cowAct := arena.NewTankActor(arena.TankActorConfig{
		ID:       335544322,
		Camp:     2,
		IsNPC:    true,
		Position: geometry.IntPoint{X: 300, Y: 400},
		Stats:    gamedata.Row{"iHp": "1", "iSpeed": "0", "iMp": "0"},
		Behavior: cowBeh,
	})
	cowPkt, ok := cowBeh.SnapshotPacket(a, cowAct, now)
	if !ok {
		t.Fatal("expected CowObject SnapshotPacket")
	}
	wantCow := mustHex(t, "0a00000002000014a61300002c019001ffffffff02ffffffff00000000000000000000")
	if cowPkt.MsgID != protocol.MsgSBattleSpawnObj || !bytes.Equal(cowPkt.Payload, wantCow) {
		t.Fatalf("CowObject S1556 mismatch:\ngot:  %x\nwant: %x", cowPkt.Payload, wantCow)
	}

	// Setup camp 2 BombCart and herder to test progress tie-break in PKState.FinishWithEscort.
	cart2 := modes.NewBombCart(335544323, 2, geometry.IntPoint{X: 100, Y: 500}, []geometry.IntPoint{{X: 100, Y: 500}, {X: 500, Y: 500}})
	beh2 := modes.NewBombCartBehavior(cart2)
	act2 := arena.NewTankActor(arena.TankActorConfig{
		ID:       335544323,
		Camp:     2,
		IsNPC:    true,
		Position: geometry.IntPoint{X: 100, Y: 500},
		Stats:    gamedata.Row{"iHp": "7500", "iSpeed": "20", "iMp": "0"},
		Behavior: beh2,
	})
	a.AddActor(act2, now)

	herder1 := addTestTank(a, 1, 1, geometry.IntPoint{X: 120, Y: 200}, "2000", now)
	_ = herder1

	escort := modes.InstallEscort([]*modes.BombCartState{cart1, cart2})
	escort.RegisterDeadlines(a.Deadlines)
	pk := modes.NewPKState(a, now)
	pk.Escort = escort
	// Give camp 2 higher kill score, but camp 1 has cart progress -> camp 1 MUST win.
	pk.Scores[2] = 10

	beh1.Advance(a, act1, now)
	beh2.Advance(a, act2, now)
	if !cart1.Moving || cart1.CartSpeed != 50 {
		t.Fatalf("expected cart1 moving at speed 50, got moving=%v speed=%d", cart1.CartSpeed == 50, cart1.CartSpeed)
	}
	if !herder1.HasBuff(7000011, now) || !act1.HasBuff(7000012, now) {
		t.Fatalf("expected escort herder/cart buffs applied")
	}

	// Test ShiftAll on moving BombCart.
	a.ShiftAll(5000)
	clk.Advance(5000 * time.Millisecond)
	// Advance 2000ms after shift so cart1 progresses.
	clk.Advance(2000 * time.Millisecond)
	tNow := clk.NowMillis()
	if cart1.Progress(tNow) <= cart2.Progress(tNow) {
		t.Fatalf("expected cart1 progress > cart2 progress, got %v vs %v", cart1.Progress(tNow), cart2.Progress(tNow))
	}
	if w := pk.ResolveWinner(a, escort, tNow); w != 1 {
		t.Fatalf("ResolveWinner = %d, want 1 (cart progress beats kill score)", w)
	}
	pk.FinishWithEscort(a, escort, "match-70", false, nil, tNow)
	if pk.Winner != 1 {
		t.Fatalf("PKState.Winner = %d, want 1", pk.Winner)
	}

	// Test StaticModePackets includes BombCart S1556 on reconnect.
	pkts := modes.StaticModePackets(a, nil, tNow)
	foundCart1 := false
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj && len(p.Payload) >= 8 {
			if p.Payload[4] == 0x01 && p.Payload[7] == 0x14 {
				foundCart1 = true
			}
		}
	}
	if !foundCart1 {
		t.Fatal("StaticModePackets did not emit S1556 for BombCart")
	}
}

func TestBaseRobotAndTowerAndMascotAndSpiderAndTornadoBehaviors(t *testing.T) {
	// 1. BaseRobotBehavior: single shot speed 217, 90px AoE, 1.5x vs Base/Turret.
	a, clk := newModeTestArena(t, 50)
	now := clk.NowMillis()
	robot := arena.NewTankActor(arena.TankActorConfig{
		ID:       100,
		Camp:     1,
		IsNPC:    true,
		IsRobo:   true,
		Position: geometry.IntPoint{X: 100, Y: 100},
		Stats:    gamedata.Row{"iHp": "2598", "iAttack": "730.8", "iEgAtk": "730.8", "iArmor": "191", "iEgArmor": "191", "iSpeed": "90"},
		Behavior: modes.NewBaseRobotBehavior(101, 1),
	})
	a.AddActor(robot, now)
	base2 := arena.NewTankActor(arena.TankActorConfig{
		ID:       200,
		Camp:     2,
		IsNPC:    true,
		IsBase:   true,
		Position: geometry.IntPoint{X: 250, Y: 100},
		Stats:    gamedata.Row{"iHp": "10000", "iArmor": "0", "iEgArmor": "0", "base": "1"},
	})
	a.AddActor(base2, now)
	tank2 := addTestTank(a, 2, 2, geometry.IntPoint{X: 280, Y: 100}, "5000", now)

	ok := robot.Behavior.Cast(a, robot, arena.CastRequest{
		Slot: 0,
		Dest: geometry.IntPoint{X: 250, Y: 100},
	}, now)
	if !ok {
		t.Fatal("BaseRobot Cast failed")
	}
	// Advance 800ms so bullet reaches (250,100) at speed 217 (~691ms) and explodes in 90px AoE.
	for i := 0; i < 40; i++ {
		clk.Advance(20 * time.Millisecond)
		a.Step(clk.NowMillis())
	}
	if base2.HP.Cmp(pycompat.DecimalFromInt(10000)) >= 0 {
		t.Fatalf("expected BaseRobot AoE to damage base2, HP=%s", base2.HP.String())
	}
	if tank2.HP.Cmp(pycompat.DecimalFromInt(5000)) >= 0 {
		t.Fatalf("expected BaseRobot 90px AoE to also damage nearby tank2, HP=%s", tank2.HP.String())
	}
	// Verify base2 took ~1.5x (1096.2) vs tank2 (~730.8).
	baseLoss := new(apd.Decimal)
	tankLoss := new(apd.Decimal)
	_ = a.DecCtx.Sub(baseLoss, pycompat.DecimalFromInt(10000), base2.HP)
	_ = a.DecCtx.Sub(tankLoss, pycompat.DecimalFromInt(5000), tank2.HP)
	if baseLoss.Cmp(tankLoss) <= 0 {
		t.Fatalf("expected base loss (%s) > tank loss (%s) due to 1.5x structure multiplier", baseLoss, tankLoss)
	}

	// 2. MascotBehavior: 249/250 buff, Cast false, 10s heal (300 + 5% MaxHP).
	a17, clk17 := newModeTestArena(t, 17)
	now17 := clk17.NowMillis()
	mascotBeh := modes.NewMascotBehavior(201, 1)
	mascot := arena.NewTankActor(arena.TankActorConfig{
		ID:       301,
		Camp:     1,
		IsNPC:    true,
		Position: geometry.IntPoint{X: 500, Y: 500},
		Stats:    gamedata.Row{"iHp": "5000", "iSpeed": "60"},
		Behavior: mascotBeh,
	})
	a17.AddActor(mascot, now17)
	if !mascot.HasBuff(249, now17) {
		t.Fatal("expected Mascot to have camp 1 buff 249")
	}
	if mascotBeh.Cast(a17, mascot, arena.CastRequest{Slot: 0}, now17) {
		t.Fatal("expected Mascot.Cast to return false")
	}
	ally := addTestTank(a17, 1, 1, geometry.IntPoint{X: 600, Y: 500}, "2000", now17)
	ally.HP = pycompat.DecimalFromInt(1000)
	a17.ShiftAll(2000)
	clk17.Advance(12000 * time.Millisecond)
	mascotBeh.Update(a17, mascot, clk17.NowMillis())
	// Expected heal = 300 + 0.05 * 2000 = 400 -> HP = 1400.
	if ally.HP.Cmp(pycompat.DecimalFromInt(1400)) != 0 {
		t.Fatalf("expected Mascot heal to restore ally HP to 1400, got %s", ally.HP.String())
	}

	// 3. MineSpiderBehavior: dormant until Activate, then 144px 500-dmg AoE + self-destruct.
	a1, clk1 := newModeTestArena(t, 1)
	now1 := clk1.NowMillis()
	spBeh := modes.NewMineSpiderBehavior(301, geometry.IntPoint{X: 400, Y: 400})
	spider := arena.NewTankActor(arena.TankActorConfig{
		ID:       401,
		Camp:     0,
		IsNPC:    true,
		Position: geometry.IntPoint{X: 400, Y: 400},
		Stats:    gamedata.Row{"iHp": "138.4", "iAttack": "306"},
		Behavior: spBeh,
	})
	spider.Alive = false
	spider.MaxHP = pycompat.MustDecimal("138.4")
	a1.AddActor(spider, now1)
	if _, ok := spBeh.SnapshotPacket(a1, spider, now1); ok {
		t.Fatal("dormant MineSpider should not emit S1556")
	}
	spBeh.Activate(a1, spider, geometry.IntPoint{X: 424, Y: 400}, now1)
	if !spider.Alive || !spBeh.Activated {
		t.Fatal("expected MineSpider to activate")
	}
	victim := addTestTank(a1, 10, 1, geometry.IntPoint{X: 460, Y: 400}, "2000", now1)
	if !spBeh.Cast(a1, spider, arena.CastRequest{Slot: 0, TargetID: victim.ID}, now1) {
		t.Fatal("expected MineSpider Cast to detonate")
	}
	if spider.Alive {
		t.Fatal("expected MineSpider to self-destruct after Cast")
	}
	if victim.HP.Cmp(pycompat.DecimalFromInt(1500)) != 0 {
		t.Fatalf("expected victim HP 1500 after 500 spider dmg, got %s", victim.HP.String())
	}

	// 4. TornadoBehavior: 3s warning, spawn + 10400192, 200ms hit applies 10400191/93/96, ShiftAll.
	a170, clk170 := newModeTestArena(t, 170)
	now170 := clk170.NowMillis()
	tState := &modes.TornadoState{
		ID:         501,
		Position:   geometry.IntPoint{X: 700, Y: 700},
		Route:      []geometry.IntPoint{{X: 700, Y: 700}, {X: 900, Y: 700}},
		RouteIndex: 1,
	}
	tState.SpawnDueAt.Set(now170 + 5000)
	tBeh := modes.NewTornadoBehavior(tState, 5000)
	tAct := arena.NewTankActor(arena.TankActorConfig{
		ID:       501,
		Camp:     0,
		IsNPC:    true,
		Position: geometry.IntPoint{X: 700, Y: 700},
		Stats:    gamedata.Row{"iHp": "1", "iSpeed": "100"},
		Behavior: tBeh,
	})
	tAct.Alive = false
	a170.AddActor(tAct, now170)
	runner := addTestTank(a170, 20, 1, geometry.IntPoint{X: 720, Y: 700}, "2000", now170)
	a170.ShiftAll(1000)
	clk170.Advance(3500 * time.Millisecond)
	tBeh.Advance(a170, tAct, clk170.NowMillis())
	if !tState.Warned || tState.Alive {
		t.Fatalf("expected Tornado warned=true alive=false before shifted SpawnDueAt, got warned=%v alive=%v", tState.Warned, tState.Alive)
	}
	clk170.Advance(3000 * time.Millisecond)
	tBeh.Advance(a170, tAct, clk170.NowMillis())
	if !tState.Alive || !tAct.HasBuff(10400192, clk170.NowMillis()) {
		t.Fatal("expected Tornado alive with buff 10400192")
	}
	if !runner.HasBuff(10400191, clk170.NowMillis()) || !runner.HasBuff(10400196, clk170.NowMillis()) {
		t.Fatal("expected Tornado to apply 10400191 and 10400196 to nearby tank")
	}

	// 5. EnergyTower, ElectricTower, TotemObject, DeathState.Vents ShiftAll, and PortalLanding.
	a21, clk21 := newModeTestArena(t, 21)
	now21 := clk21.NowMillis()
	etState := &modes.EnergyTowerState{ID: 601, Camp: 1, Position: geometry.IntPoint{X: 300, Y: 300}, Alive: true}
	etBeh := modes.NewEnergyTowerBehavior(etState, 2001, 100)
	etAct := arena.NewTankActor(arena.TankActorConfig{
		ID: 601, Camp: 1, IsNPC: true, Position: etState.Position,
		Stats: gamedata.Row{"iHp": "1000"}, Behavior: etBeh,
	})
	a21.AddActor(etAct, now21)
	ally21 := addTestTank(a21, 30, 1, geometry.IntPoint{X: 350, Y: 300}, "2000", now21)
	etBeh.Update(a21, etAct, now21)
	if !ally21.HasBuff(10001321, now21) || !ally21.HasBuff(10001322, now21) {
		t.Fatal("expected EnergyTower to grant 10001321 and 10001322")
	}

	elState := &modes.ElectricTowerState{ID: 602, Camp: 1, Position: geometry.IntPoint{X: 300, Y: 300}}
	elBeh := modes.NewElectricTowerBehavior(elState, 2002, 100)
	elAct := arena.NewTankActor(arena.TankActorConfig{
		ID: 602, Camp: 1, IsNPC: true, Position: elState.Position,
		Stats: gamedata.Row{"iHp": "1"}, Behavior: elBeh,
	})
	a21.AddActor(elAct, now21)
	enemy21 := addTestTank(a21, 31, 2, geometry.IntPoint{X: 400, Y: 300}, "2000", now21)
	elBeh.Update(a21, elAct, now21)
	for i := 0; i < 60; i++ {
		clk21.Advance(25 * time.Millisecond)
		a21.Step(clk21.NowMillis())
	}
	if enemy21.HP.Cmp(pycompat.DecimalFromInt(1850)) != 0 {
		t.Fatalf("expected ElectricTower delayed 150 true dmg (HP=1850), got %s", enemy21.HP.String())
	}

	// TotemObjectBehavior
	totState := &modes.TotemObjective{ID: 701, Camp: 1, Position: geometry.IntPoint{X: 100, Y: 100}, Alive: true}
	totBeh := modes.NewTotemObjectBehavior(totState, 2003, 100)
	totAct := arena.NewTankActor(arena.TankActorConfig{
		ID: 701, Camp: 1, IsNPC: true, Position: totState.Position,
		Stats: gamedata.Row{"iHp": "1000"}, Behavior: totBeh,
	})
	a21.AddActor(totAct, now21)
	if !totAct.HasBuff(100, now21) {
		t.Fatal("expected TotemObject to apply ColorBuff on spawn")
	}
	totAct.CommitHP(a21, pycompat.DecimalFromInt(0), enemy21, false, now21)
	if totState.Alive {
		t.Fatal("expected TotemState.Alive=false after death")
	}

	// DeathState dynamic Vents ShiftAll
	ds := modes.InstallDeath(40, 10000)
	reg := arena.NewDeadlineRegistry()
	ds.RegisterDeadlines(reg)
	ds.SpawnVent(1, geometry.IntPoint{X: 500, Y: 500}, 15000)
	reg.ShiftAll(5000)
	ds.SyncShiftedVents()
	if ds.Vents[0].BurstAt.AtMS != 22000 || ds.Vents[0].EndAt.AtMS != 27000 {
		t.Fatalf("expected shifted vent BurstAt=22000 EndAt=27000, got %d / %d", ds.Vents[0].BurstAt.AtMS, ds.Vents[0].EndAt.AtMS)
	}

	// PortalLanding
	pt, ok := modes.PortalLanding(a21, ally21, geometry.IntPoint{X: 800, Y: 800}, clk21.NowMillis())
	if !ok || pt.X == 0 {
		t.Fatalf("expected PortalLanding to find clear cell near (800,800), got %v ok=%v", pt, ok)
	}
}
