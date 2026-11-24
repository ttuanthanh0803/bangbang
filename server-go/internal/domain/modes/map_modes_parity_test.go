package modes_test

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
)

func TestDeathModeVentAndRadiationParity(t *testing.T) {
	ds := modes.InstallDeath(40, 0)
	ds.SpawnVent(1, geometry.IntPoint{X: 100, Y: 100}, 0)
	if len(ds.Vents) != 1 {
		t.Fatalf("expected 1 vent, got %d", len(ds.Vents))
	}
	v := ds.Vents[0]
	if v.BurstAt.AtMS != modes.DeathCityVentBurstMS {
		t.Fatalf("expected burst at %d, got %d", modes.DeathCityVentBurstMS, v.BurstAt.AtMS)
	}
	if v.TickAt.AtMS != modes.DeathCityVentBurstMS+500 {
		t.Fatalf("expected tick at %d, got %d", modes.DeathCityVentBurstMS+500, v.TickAt.AtMS)
	}

	actors := []modes.MapModeActor{
		{ID: 1, Camp: 1, Position: geometry.IntPoint{X: 100, Y: 100}, HP: 1000, MaxHP: 1000, Alive: true, Untargetable: true},
		{ID: 2, Camp: 2, Position: geometry.IntPoint{X: 100, Y: 100}, HP: 1000, MaxHP: 1000, Alive: true, Untargetable: false},
	}
	// At burst time: Untargetable actor 1 must NOT take vent burst damage
	evs := modes.TickDeathHazards(ds, actors, modes.DeathCityVentBurstMS)
	var actor1Burst, actor2Burst bool
	for _, ev := range evs {
		if ev.ActorID == 1 && ev.Source == "vent_burst" {
			actor1Burst = true
		}
		if ev.ActorID == 2 && ev.Source == "vent_burst" {
			actor2Burst = true
		}
	}
	if actor1Burst {
		t.Fatalf("untargetable actor 1 should NOT receive vent_burst damage")
	}
	if !actor2Burst {
		t.Fatalf("actor 2 should receive vent_burst damage")
	}

	// Radiation safe-zone reset even in stasis
	ds.RadiationSteps[1] = 4
	stasisInSafeZone := []modes.MapModeActor{
		{ID: 1, Camp: 1, Position: modes.DeathCenter(40), HP: 1000, MaxHP: 1000, Alive: true, InStasis: true},
	}
	modes.TickDeathHazards(ds, stasisInSafeZone, 70000)
	if ds.RadiationSteps[1] != 0 {
		t.Fatalf("expected radiation step 0 in safe zone even while in stasis, got %d", ds.RadiationSteps[1])
	}
}

func TestEscortCartDestructionAndRespawnParity(t *testing.T) {
	route := []geometry.IntPoint{{X: 0, Y: 0}, {X: 500, Y: 0}}
	cart := modes.NewBombCart(1, 1, route[0], route)
	escort := modes.InstallEscort([]*modes.BombCartState{cart})

	escort.DestroyCart(1, 1000)
	if cart.Alive {
		t.Fatal("cart should not be alive after DestroyCart")
	}
	if cart.Position != cart.Spawn {
		t.Fatalf("cart position should reset to spawn %v, got %v", cart.Spawn, cart.Position)
	}
	if !cart.RespawnAt.Active || cart.RespawnAt.AtMS != 11000 {
		t.Fatalf("cart should respawn at 11000ms, got %d", cart.RespawnAt.AtMS)
	}

	// Tick before 11000ms: should stay dead
	modes.TickEscort(escort, nil, 10000)
	if cart.Alive {
		t.Fatal("cart should not respawn before 11000ms")
	}

	// Tick at 11000ms: should respawn
	modes.TickEscort(escort, nil, 11000)
	if !cart.Alive {
		t.Fatal("cart should respawn at 11000ms")
	}
	if cart.HP != cart.MaxHP {
		t.Fatalf("cart HP should be %d, got %d", cart.MaxHP, cart.HP)
	}
}

func TestOccupyPacketsAndScoreDueAtParity(t *testing.T) {
	flags := []*modes.FlagState{
		{Index: 0, Position: geometry.IntPoint{X: 100, Y: 100}, CaptureMS: 2000, Score: 20},
		{Index: 1, Position: geometry.IntPoint{X: 200, Y: 200}, CaptureMS: 2000, Score: 30},
	}
	occ := modes.InstallOccupy(flags, 0)
	flags[0].Camp = 1
	flags[0].ScoreDueAt.Set(3000)

	evs, _ := modes.TickOccupy(occ, nil, 3000)
	if len(evs) != 1 || evs[0].Gain != 20 {
		t.Fatalf("expected 1 score event of gain 20, got %+v", evs)
	}
	if flags[0].ScoreDueAt.AtMS != 3000+modes.OccupyScoreIntervalMS {
		t.Fatalf("expected ScoreDueAt to advance to %d, got %d", 3000+modes.OccupyScoreIntervalMS, flags[0].ScoreDueAt.AtMS)
	}

	cmd, snap := modes.OccupySnapshotPacket(occ, 3000)
	if cmd != 1565 || len(snap) != 2+2*20 {
		t.Fatalf("unexpected snapshot packet: cmd=%d, len=%d", cmd, len(snap))
	}

	cmdScore, scoreBytes := modes.OccupyScorePacket(0, 1, 20)
	if cmdScore != 1732 || len(scoreBytes) != 12 {
		t.Fatalf("unexpected score packet: cmd=%d, len=%d", cmdScore, len(scoreBytes))
	}
}

func TestFastfoodMascotHealParity(t *testing.T) {
	mascots := []*modes.MascotState{
		{ID: 10, Camp: 1, Position: geometry.IntPoint{X: 100, Y: 100}, Alive: true, HealIntervalMS: 10000},
	}
	fs := modes.InstallFastfood(mascots, 0)
	actors := []modes.MapModeActor{
		{ID: 1, Camp: 1, Position: geometry.IntPoint{X: 150, Y: 100}, HP: 1000, MaxHP: 2000, Alive: true},                     // ally in 50px
		{ID: 2, Camp: 1, Position: geometry.IntPoint{X: 150, Y: 100}, HP: 2000, MaxHP: 2000, Alive: true},                     // ally full HP
		{ID: 3, Camp: 2, Position: geometry.IntPoint{X: 150, Y: 100}, HP: 500, MaxHP: 2000, Alive: true},                      // enemy
		{ID: 4, Camp: 1, Position: geometry.IntPoint{X: 500, Y: 500}, HP: 1000, MaxHP: 2000, Alive: true},                     // ally out of range
		{ID: 5, Camp: 1, Position: geometry.IntPoint{X: 150, Y: 100}, HP: 1000, MaxHP: 2000, Alive: true, Untargetable: true}, // untargetable
	}

	heals := modes.TickFastfood(fs, actors, 10000)
	if len(heals) != 1 {
		t.Fatalf("expected exactly 1 heal, got %d", len(heals))
	}
	// heal amount = 300 + 2000 * 5% = 300 + 100 = 400
	if heals[0].TargetID != 1 || heals[0].HealedHP != 400 {
		t.Fatalf("expected heal 400 on actor 1, got %+v", heals[0])
	}
}

func TestLightningTowersParity(t *testing.T) {
	energyTower := &modes.EnergyTowerState{
		ID:       1,
		Camp:     1,
		Position: geometry.IntPoint{X: 100, Y: 100},
		Alive:    true,
	}
	energyTower.NextTickAt.Set(0)
	energyTower.EnergyReadyAt.Set(0)

	electricTower := &modes.ElectricTowerState{
		ID:       2,
		Camp:     1,
		Position: geometry.IntPoint{X: 1000, Y: 1000},
	}
	electricTower.NextTickAt.Set(0)
	electricTower.ElectricReadyAt.Set(0)

	ls := &modes.LightningState{
		EnergyTowers:   []*modes.EnergyTowerState{energyTower},
		ElectricTowers: []*modes.ElectricTowerState{electricTower},
	}

	actors := []modes.MapModeActor{
		{ID: 1, Camp: 1, Position: geometry.IntPoint{X: 150, Y: 100}, Alive: true},   // ally near energy tower
		{ID: 2, Camp: 2, Position: geometry.IntPoint{X: 1100, Y: 1000}, Alive: true}, // enemy 1 near electric tower (100px)
		{ID: 3, Camp: 2, Position: geometry.IntPoint{X: 1300, Y: 1000}, Alive: true}, // enemy 2 chained from enemy 1 (200px)
	}

	enEvents, dmgEvents := modes.TickLightning(ls, actors, 1000)
	if len(enEvents) != 1 || len(enEvents[0].Targets) != 1 || enEvents[0].Targets[0] != 1 {
		t.Fatalf("expected energy tower activation on actor 1, got %+v", enEvents)
	}
	if len(dmgEvents) != 2 {
		t.Fatalf("expected 2 chain lightning hits, got %d", len(dmgEvents))
	}
	if dmgEvents[0].ActorID != 2 || dmgEvents[0].Damage != 150 || dmgEvents[0].Chain != 1 {
		t.Fatalf("expected chain 1 on actor 2, got %+v", dmgEvents[0])
	}
	if dmgEvents[1].ActorID != 3 || dmgEvents[1].Damage != 150 || dmgEvents[1].Chain != 2 {
		t.Fatalf("expected chain 2 on actor 3, got %+v", dmgEvents[1])
	}
}

func TestCowEscortSpeedAndScoreParity(t *testing.T) {
	route := []geometry.IntPoint{{X: 0, Y: 0}, {X: 200, Y: 0}, {X: 400, Y: 0}}
	cow := &modes.CowObjective{
		ID:         1,
		Camp:       1,
		BarnCamp:   2,
		Position:   route[0],
		Spawn:      route[0],
		Route:      route,
		RouteIndex: 1,
		Alive:      true,
	}
	cs := &modes.CowState{
		Cows: []*modes.CowObjective{cow},
	}

	// 1 opposing herder (camp 2 vs cow camp 1)
	actors := []modes.MapModeActor{
		{ID: 10, Camp: 2, Position: geometry.IntPoint{X: 10, Y: 0}, Alive: true},
	}
	modes.TickCow(cs, actors, 1000)
	if cow.CowSpeed != 100 {
		t.Fatalf("expected cow speed 100 with 1 herder, got %d", cow.CowSpeed)
	}

	// 2 opposing herders: speed = 100 + 12*1 = 112
	actors = append(actors, modes.MapModeActor{ID: 11, Camp: 2, Position: geometry.IntPoint{X: 20, Y: 0}, Alive: true})
	modes.TickCow(cs, actors, 1100)
	if cow.CowSpeed != 112 {
		t.Fatalf("expected cow speed 112 with 2 herders, got %d", cow.CowSpeed)
	}

	// Reach barn: trigger score and respawn delay
	cow.Position = route[2]
	cow.RouteIndex = 2
	cow.Moving = true
	cow.MotionEndAt.Set(2000)

	evs, won, winner := modes.TickCow(cs, nil, 2000)
	if len(evs) != 1 || evs[0].BarnCamp != 2 || evs[0].Score != 1 {
		t.Fatalf("expected score for camp 2, got %+v", evs)
	}
	if cow.Alive {
		t.Fatal("cow should become inactive upon reaching barn")
	}
	if cow.RespawnAt.AtMS != 5000 {
		t.Fatalf("expected cow respawn at 5000ms (3s delay), got %d", cow.RespawnAt.AtMS)
	}
	if won || winner != 0 {
		t.Fatal("match should not finish at 1 score")
	}

	// Test 25 score win condition
	cs.Scores[2] = 24
	cow.RouteIndex = 2
	cow.Moving = true
	cow.Alive = true
	cow.MotionEndAt.Set(6000)
	_, won25, winner25 := modes.TickCow(cs, nil, 6000)
	if !won25 || winner25 != 2 {
		t.Fatalf("expected camp 2 win at 25 points, got won=%v winner=%d", won25, winner25)
	}
}

func TestTotemRespawnParity(t *testing.T) {
	totem := &modes.TotemObjective{
		ID:       1,
		HP:       5000,
		MaxHP:    5000,
		Alive:    true,
		Position: geometry.IntPoint{X: 200, Y: 200},
	}
	ts := &modes.TotemState{Totems: []*modes.TotemObjective{totem}}

	ts.DestroyTotem(1, 1000)
	if totem.Alive {
		t.Fatal("totem should not be alive after DestroyTotem")
	}
	if totem.RespawnAt.AtMS != 31000 {
		t.Fatalf("expected respawn at 31000ms (30s delay), got %d", totem.RespawnAt.AtMS)
	}

	// Tick before 31000ms
	modes.TickTotems(ts, 30000)
	if totem.Alive {
		t.Fatal("totem should not respawn before 31000ms")
	}

	// Tick at 31000ms
	respawned := modes.TickTotems(ts, 31000)
	if len(respawned) != 1 || respawned[0] != 1 {
		t.Fatalf("expected totem 1 respawned, got %+v", respawned)
	}
	if !totem.Alive || totem.HP != totem.MaxHP {
		t.Fatalf("expected totem alive with full HP, got alive=%v hp=%d", totem.Alive, totem.HP)
	}
}

func TestPortalExitIDResetAndDeterminismParity(t *testing.T) {
	p1 := &modes.PortalState{
		Index:        1,
		Position:     geometry.IntPoint{X: 100, Y: 100},
		Radius:       60,
		State:        1,
		CooldownMS:   5000,
		Destinations: []int{2},
	}
	p2 := &modes.PortalState{
		Index:        2,
		Position:     geometry.IntPoint{X: 500, Y: 500},
		Radius:       60,
		State:        1,
		CooldownMS:   5000,
		Destinations: []int{1},
	}
	ps := modes.InstallPortals(40, []*modes.PortalState{p1, p2})

	actors := []modes.MapModeActor{
		{ID: 10, Position: geometry.IntPoint{X: 100, Y: 100}, Alive: true},
		{ID: 5, Position: geometry.IntPoint{X: 100, Y: 100}, Alive: true},
	}

	// Deterministic arbitration: Actor 5 (lower ID) must teleport first
	evs, changed := modes.TickPortals(ps, actors, 1000)
	if !changed || len(evs) != 1 {
		t.Fatalf("expected 1 teleport event, got %d", len(evs))
	}
	if evs[0].ActorID != 5 {
		t.Fatalf("expected actor 5 to teleport first due to lower ID, got %d", evs[0].ActorID)
	}

	// Actor 5 is now at exit portal 2; simulate stepping outside radius (> 60px)
	actors[1].Position = geometry.IntPoint{X: 500, Y: 500}
	actors[1].PortalExitID = 2

	// While still at portal 2 (< 60px): PortalExitID remains 2
	modes.TickPortals(ps, actors, 2000)
	if actors[1].PortalExitID != 2 {
		t.Fatalf("expected PortalExitID to remain 2 while inside radius, got %d", actors[1].PortalExitID)
	}

	// Move outside portal 2 (> 60px)
	actors[1].Position = geometry.IntPoint{X: 600, Y: 500}
	modes.TickPortals(ps, actors, 2500)
	if actors[1].PortalExitID != 0 {
		t.Fatalf("expected PortalExitID to be cleared to 0 when outside radius, got %d", actors[1].PortalExitID)
	}
}

func TestMapModesGoldenPacketsAndTieBreakParity(t *testing.T) {
	// 1. Golden bytes for S1736, S1565, S1732, S1589
	actors := []modes.MapModeActor{
		{ID: 1, Camp: 1, Alive: true},
		{ID: 2, Camp: 1, Alive: true},
		{ID: 3, Camp: 2, Alive: true},
		{ID: 99, Camp: 2, Alive: true, IsNPC: true}, // NPC must be ignored by DeathAlivePacket & CheckDeathRound
	}
	cmd1736, p1736 := modes.DeathAlivePacket(actors)
	want1736, _ := hex.DecodeString("0200000001000000")
	if cmd1736 != 1736 || !bytes.Equal(p1736, want1736) {
		t.Fatalf("S1736 mismatch: cmd=%d got=%x want=%x", cmd1736, p1736, want1736)
	}

	f0 := &modes.FlagState{Index: 0, Camp: 1, Locked: false, CaptureMS: 5000}
	f1 := &modes.FlagState{Index: 1, Camp: 0, Locked: true, CaptureCamp: 1, CaptureMS: 5000}
	f1.CaptureStartedAt.Set(10000)
	occSnap := modes.InstallOccupy([]*modes.FlagState{f0, f1}, 0)
	cmd1565, p1565 := modes.OccupySnapshotPacket(occSnap, 13000)
	want1565, _ := hex.DecodeString("02000000000001000000000000000000000000000000010000000000000001000000fdffffff00000000")
	if cmd1565 != 1565 || !bytes.Equal(p1565, want1565) {
		t.Fatalf("S1565 mismatch: cmd=%d got=%x want=%x", cmd1565, p1565, want1565)
	}

	cmd1732, p1732 := modes.OccupyScorePacket(0, 1, 20)
	want1732, _ := hex.DecodeString("000000000100000014000000")
	if cmd1732 != 1732 || !bytes.Equal(p1732, want1732) {
		t.Fatalf("S1732 mismatch: cmd=%d got=%x want=%x", cmd1732, p1732, want1732)
	}

	ps := modes.InstallPortals(35, []*modes.PortalState{
		{Index: 1, State: 2},
		{Index: 2, State: 1},
	})
	cmd1589, p1589 := modes.PortalsSnapshotPacket(ps)
	want1589, _ := hex.DecodeString("020001000000020000000200000001000000")
	if cmd1589 != 1589 || !bytes.Equal(p1589, want1589) {
		t.Fatalf("S1589 mismatch: cmd=%d got=%x want=%x", cmd1589, p1589, want1589)
	}

	// 2. CheckDeathRound ignores NPCs and uses exact rational HP ratio tie-break
	ds := modes.InstallDeath(30, 0)
	tieActors := []modes.MapModeActor{
		{ID: 1, Camp: 1, HP: 1, MaxHP: 3, Alive: true},
		{ID: 2, Camp: 2, HP: 1, MaxHP: 3, Alive: true},
		{ID: 99, Camp: 2, HP: 1000, MaxHP: 1000, Alive: true, IsNPC: true},
	}
	ended, _ := modes.CheckDeathRound(ds, tieActors, ds.End.AtMS)
	if !ended || ds.RoundWinner != 0 {
		t.Fatalf("expected draw (winner=0) ignoring NPC, got ended=%v winner=%d", ended, ds.RoundWinner)
	}

	// 3. Occupy simultaneous 1000-point tie must draw (Winner = 0), matching Python finish()
	tf0 := &modes.FlagState{Index: 0, Position: geometry.IntPoint{X: 100, Y: 100}, Camp: 1, Score: 10}
	tf1 := &modes.FlagState{Index: 1, Position: geometry.IntPoint{X: 300, Y: 100}, Camp: 2, Score: 10}
	tf0.ScoreDueAt.Set(3000)
	tf1.ScoreDueAt.Set(3000)
	occTie := modes.InstallOccupy([]*modes.FlagState{tf0, tf1}, 0)
	occTie.Scores[1] = 990
	occTie.Scores[2] = 990
	_, finished := modes.TickOccupy(occTie, nil, 3000)
	if !finished || occTie.Winner != 0 {
		t.Fatalf("expected simultaneous 1000-score draw (winner=0), got finished=%v winner=%d", finished, occTie.Winner)
	}

	// 4. pycompat.Round half-to-even parity on BombCart PositionAt (mid-point 0.5 -> 2, not 3; 2.5 -> 2)
	cart := modes.NewBombCart(1, 1, geometry.IntPoint{X: 0, Y: 0}, []geometry.IntPoint{{X: 0, Y: 0}, {X: 5, Y: 0}})
	cart.Moving = true
	cart.MotionStart = geometry.IntPoint{X: 0, Y: 0}
	cart.MotionDest = geometry.IntPoint{X: 5, Y: 0}
	cart.MotionStartAt.Set(0)
	cart.MotionEndAt.Set(2)
	pos := cart.PositionAt(1) // 0 + 5 * 0.5 = 2.5 -> banker's round to even = 2
	if pos.X != 2 {
		t.Fatalf("BombCart.PositionAt(0.5) X = %d, want 2 (Python round(2.5)==2)", pos.X)
	}
}
