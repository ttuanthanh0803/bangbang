package bots_test

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func newTestActor(t *testing.T, cat *gamedata.Catalog, id, tid, camp int, pos geometry.IntPoint) *arena.TankActor {
	t.Helper()
	stats, err := cat.TankStats(tid, 5, 0)
	if err != nil {
		t.Fatalf("TankStats(%d): %v", tid, err)
	}
	return arena.NewTankActor(arena.TankActorConfig{
		ID:        id,
		AcctID:    uint32(1000 + id),
		Name:      "bot",
		TankID:    tid,
		TankLevel: 5,
		Camp:      camp,
		Human:     false,
		Position:  pos,
		Stats:     stats,
		Behavior:  tanks.NewBehavior(tid, cat),
	})
}

func TestIronManAimBotChannelViaControllerTick(t *testing.T) {
	cat := loadCatalogForBots(t)
	bm, err := geometry.LoadBattleMap(cat, 19)
	if err != nil {
		t.Fatalf("LoadBattleMap(19): %v", err)
	}
	fc := clock.NewFake(time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "ironman-channel-bot", SceneID: 99, Mode: "pk_robo", MapID: 19, Map: bm,
		Catalog: cat, Clock: fc, RNG: pycompat.NewPythonRandom(7, nil), KillTarget: 10,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}

	spawn1 := bm.Spawn(1, 0, false)
	enemyPos := bm.Spawn(2, 0, false)
	for _, off := range []geometry.IntPoint{{X: 220, Y: 0}, {X: 0, Y: 220}, {X: -220, Y: 0}, {X: 0, Y: -220}, {X: 160, Y: 160}} {
		cand := geometry.IntPoint{X: spawn1.X + off.X, Y: spawn1.Y + off.Y}
		if bm.CanWalkTo(geometry.Point{X: float64(cand.X), Y: float64(cand.Y)}) {
			enemyPos = cand
			break
		}
	}

	ironMan := newTestActor(t, cat, 1, 10000001, 1, spawn1)
	ally1 := newTestActor(t, cat, 2, 10000019, 1, bm.Spawn(1, 1, false))
	ally2 := newTestActor(t, cat, 3, 10000031, 1, bm.Spawn(1, 2, false))
	enemy := newTestActor(t, cat, 4, 10000056, 2, enemyPos)
	for _, ac := range []*arena.TankActor{ironMan, ally1, ally2, enemy} {
		ar.AddActor(ac, fc.NowMillis())
	}
	// Put IronMan's E and R on cooldown so Space (slot 2) is selected when allies >= 2.
	now := fc.NowMillis()
	ironMan.SetCooldown(1, 363201, now+20000)
	ironMan.SetCooldown(10, 363401, now+20000)

	ctrl := bots.NewController(ar, bots.PolicyLegacy, nil)
	ar.SetTickHook(ctrl.Tick)

	var beamAimPkts []arena.Packet
	for step := 0; step < 80; step++ {
		fc.Advance(20 * time.Millisecond)
		for _, pkt := range ar.Step(fc.NowMillis()) {
			if pkt.MsgID == protocol.MsgSBattleBeamAim {
				beamAimPkts = append(beamAimPkts, pkt)
			}
		}
		if len(beamAimPkts) >= 2 && ironMan.HasBuff(363301, fc.NowMillis()) {
			// Move enemy orthogonally so subsequent AimBotChannel emits updated beam aim.
			enemy.Position = geometry.IntPoint{X: enemyPos.X, Y: enemyPos.Y + 120}
		}
	}

	if len(beamAimPkts) < 2 {
		t.Fatalf("expected >= 2 MsgSBattleBeamAim (1603) packets from IronMan channel + AimBotChannel, got %d (ironPos=%v enemyPos=%v cd2=%d has363301=%v)",
			len(beamAimPkts), ironMan.PositionAt(fc.NowMillis()), enemy.PositionAt(fc.NowMillis()), ironMan.CooldownEnd(2), ironMan.HasBuff(363301, fc.NowMillis()))
	}
	last := beamAimPkts[len(beamAimPkts)-1]
	if len(last.Payload) != 8 {
		t.Fatalf("MsgSBattleBeamAim payload len = %d, want 8", len(last.Payload))
	}
	wantPrefix := make([]byte, 4)
	binary.LittleEndian.PutUint32(wantPrefix, uint32(ironMan.ID))
	if !bytes.Equal(last.Payload[:4], wantPrefix) {
		t.Fatalf("MsgSBattleBeamAim owner bytes = %x, want %x", last.Payload[:4], wantPrefix)
	}
}

func TestDelayedObservationGenerationResetAndShiftAll(t *testing.T) {
	cat := loadCatalogForBots(t)
	bm, err := geometry.LoadBattleMap(cat, 19)
	if err != nil {
		t.Fatalf("LoadBattleMap(19): %v", err)
	}
	fc := clock.NewFake(time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "obs-reset-shift", SceneID: 55, Mode: "pk_robo", MapID: 19, Map: bm,
		Catalog: cat, Clock: fc, RNG: pycompat.NewPythonRandom(42, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}

	spawn1 := bm.Spawn(1, 0, false)
	bot := newTestActor(t, cat, 2, 10000001, 1, spawn1)      // IronMan (projectile basic)
	meleeBot := newTestActor(t, cat, 3, 10000056, 1, spawn1) // QuanVu (melee basic)
	enemy := newTestActor(t, cat, 4, 10000077, 2, geometry.IntPoint{X: spawn1.X + 200, Y: spawn1.Y})
	for _, ac := range []*arena.TankActor{bot, meleeBot, enemy} {
		ar.AddActor(ac, fc.NowMillis())
	}

	ctrl := bots.NewController(ar, bots.PolicyElite, nil)
	ar.SetTickHook(ctrl.Tick)

	// Step once to initialize brains and NoticeAt.
	fc.Advance(20 * time.Millisecond)
	_ = ar.Step(fc.NowMillis())
	br, ok := ctrl.BrainOf(2)
	if !ok {
		t.Fatal("expected brain initialized for actor 2")
	}
	// First tick hasn't reached NoticeAt yet: Observations must still be empty.
	if len(br.Observations) != 0 {
		t.Fatalf("expected 0 observations before initial NoticeAt, got %d", len(br.Observations))
	}

	// Advance to initial NoticeAt: decides on empty seen (does NOT fire on same tick), then samples Observations.
	noticeMS := br.NoticeAt.AtMS
	for fc.NowMillis() < noticeMS {
		fc.Advance(20 * time.Millisecond)
		pkts := ar.Step(fc.NowMillis())
		for _, p := range pkts {
			if p.MsgID == protocol.MsgSBattleSpawnObj || p.MsgID == protocol.MsgSBattleCooldown || p.MsgID == protocol.MsgSBattleBeamAim {
				t.Fatalf("unexpected combat packet %d before NoticeAt matured", p.MsgID)
			}
		}
	}
	if len(br.Observations) == 0 {
		t.Fatal("expected Observations populated right after NoticeAt tick")
	}

	// Verify ObserveElite physical-only immunity vs dual immunity + ProjectileGuardMS.
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 332205, SourceID: enemy.ID, DurationMS: 3000, HasDuration: true}, fc.NowMillis())
	enemy.ApplyBuff(ar, arena.BuffSpec{TemplateID: 351401, SourceID: enemy.ID, DurationMS: 2000, HasDuration: true}, fc.NowMillis())
	samples := ctrl.ObserveElite(ar, bot, br, fc.NowMillis())
	if len(samples) != 1 {
		t.Fatalf("ObserveElite returned %d samples, want 1", len(samples))
	}
	if samples[0].EliteGuarded {
		t.Fatal("physical-only immunity buff 332205 must NOT mark EliteGuarded=true (requires both physical+energy)")
	}
	if samples[0].ProjectileGuardMS <= 0 {
		t.Fatal("expected ProjectileGuardMS > 0 for Zoro reflect buff 351401")
	}

	// ShiftAll (+5000ms) must shift NoticeAt, Observations, Hazards, Bullets, and FirePlan deadlines.
	br.Observations = samples
	obsAtBefore := br.Observations[0].ObservedAt.AtMS
	noticeBefore := br.NoticeAt.AtMS
	ar.Deadlines.ShiftAll(5000)
	fc.Advance(5000 * time.Millisecond)
	_ = ar.Step(fc.NowMillis())
	if br.NoticeAt.AtMS != noticeBefore+5000 {
		t.Fatalf("NoticeAt after ShiftAll(5000) = %d, want %d", br.NoticeAt.AtMS, noticeBefore+5000)
	}
	if br.Observations[0].ObservedAt.AtMS != obsAtBefore+5000 {
		t.Fatalf("Observation.ObservedAt after ShiftAll(5000) = %d, want %d", br.Observations[0].ObservedAt.AtMS, obsAtBefore+5000)
	}

	// Generation increment (respawn) must reset Brain memory and schedule NoticeAt = now + 250.
	bot.Generation++
	fc.Advance(20 * time.Millisecond)
	_ = ar.Step(fc.NowMillis())
	if br.Generation != bot.Generation {
		t.Fatalf("Brain.Generation = %d, want %d", br.Generation, bot.Generation)
	}
	if br.NoticeAt.AtMS != fc.NowMillis()+250 {
		t.Fatalf("reset NoticeAt = %d, want %d", br.NoticeAt.AtMS, fc.NowMillis()+250)
	}
	if len(br.Observations) != 0 || br.FirePlan.Active {
		t.Fatalf("expected cleared Observations and inactive FirePlan on Generation change, got obs=%d active=%v", len(br.Observations), br.FirePlan.Active)
	}
}

func TestBasicAndDesiredRangeAndRecastParity(t *testing.T) {
	cat := loadCatalogForBots(t)
	now := int64(1000)
	magneto := newTestActor(t, cat, 1, 10000097, 1, geometry.IntPoint{X: 500, Y: 500})
	timeGod := newTestActor(t, cat, 2, 10000113, 1, geometry.IntPoint{X: 500, Y: 500})
	if got := bots.BasicRange(magneto, now); got != 480 {
		t.Fatalf("Magneto BasicRange = %d, want 480", int(got))
	}
	if got := bots.BasicRange(timeGod, now); got != 720 {
		t.Fatalf("TimeGoddess BasicRange = %d, want 720", int(got))
	}
	if got := bots.DesiredRange(nil, magneto, now); got != 400 {
		t.Fatalf("Magneto DesiredRange = %v, want 400", got)
	}
	if got := bots.DesiredRange(nil, timeGod, now); got != 500 {
		t.Fatalf("TimeGoddess DesiredRange = %v, want 500", got)
	}

	// Dynamic buff-driven BasicRange & IsRecastSlot checks.
	bm, err := geometry.LoadBattleMap(cat, 19)
	if err != nil {
		t.Fatalf("LoadBattleMap(19): %v", err)
	}
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "range-recast", SceneID: 1, Mode: "pk_robo", MapID: 19, Map: bm, Catalog: cat,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	pea := newTestActor(t, cat, 3, 10000033, 1, geometry.IntPoint{X: 500, Y: 500})
	lubu := newTestActor(t, cat, 4, 10000075, 1, geometry.IntPoint{X: 500, Y: 500})
	ar.AddActor(pea, now)
	ar.AddActor(lubu, now)

	pea.ApplyBuff(ar, arena.BuffSpec{TemplateID: 307301, SourceID: pea.ID, DurationMS: 3000, HasDuration: true}, now)
	if got := bots.BasicRange(pea, now); got != 720 {
		t.Fatalf("Pea gatling BasicRange = %v, want 720", got)
	}
	if !bots.IsRecastSlot(ar, pea, 2, now) {
		t.Fatal("expected Pea slot 2 recast=true during gatling buff 307301")
	}

	lubu.ApplyBuff(ar, arena.BuffSpec{TemplateID: 349204, SourceID: lubu.ID, DurationMS: 3000, HasDuration: true}, now)
	if !bots.IsRecastSlot(ar, lubu, 1, now) {
		t.Fatal("expected LuBu slot 1 recast=true during buff 349204")
	}
	if got := bots.DesiredRange(ar, lubu, now); got != 130 {
		t.Fatalf("LuBu DesiredRange with 349204 = %v, want 130", got)
	}
}

func TestNavigationObstaclesHazardsAndEngagementParity(t *testing.T) {
	cat := loadCatalogForBots(t)
	bm, err := geometry.LoadBattleMap(cat, 19)
	if err != nil {
		t.Fatalf("LoadBattleMap(19): %v", err)
	}
	fc := clock.NewFake(time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "nav-obs-haz", SceneID: 33, Mode: "pk_robo", MapID: 19, Map: bm,
		Catalog: cat, Clock: fc, RNG: pycompat.NewPythonRandom(11, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}

	spawn1 := bm.Spawn(1, 0, false)
	bot := newTestActor(t, cat, 1, 10000019, 1, spawn1)
	ally := newTestActor(t, cat, 2, 10000003, 1, bm.Spawn(1, 1, false))
	ar.AddActor(bot, fc.NowMillis())
	ar.AddActor(ally, fc.NowMillis())

	// Add an ordinary destructible obstacle directly 48px east of bot.
	obsPos := geometry.IntPoint{X: spawn1.X + 48, Y: spawn1.Y}
	obsRect := geometry.Rect{
		Left: float64(obsPos.X - 24), Top: float64(obsPos.Y - 24),
		Right: float64(obsPos.X + 24), Bottom: float64(obsPos.Y + 24),
	}
	obs := arena.NewTankActor(arena.TankActorConfig{
		ID: 50, Name: "crate", Camp: 0, IsNPC: true, Position: obsPos,
		Stats:    gamedata.Row{"nHp": "400"},
		Behavior: arena.NewMapObjectBehavior(9001, obsRect, true),
	})
	obs.HP = pycompat.DecimalFromInt(400)
	obs.MaxHP = pycompat.DecimalFromInt(400)
	ar.AddActor(obs, fc.NowMillis())
	bm.MovementWalls = append(bm.MovementWalls, obsRect)

	ctrl := bots.NewController(ar, bots.PolicyElite, nil)
	br := &bots.Brain{Generation: bot.Generation, LastPos: make(map[int]geometry.Point)}
	br.Observations = ctrl.Observe(ar, bot, br, fc.NowMillis())
	hasBarrier := false
	for _, s := range br.Observations {
		if s.ID == obs.ID && s.Barrier && s.TurretRect == obsRect {
			hasBarrier = true
		}
	}
	if !hasBarrier {
		t.Fatalf("expected Observe to record Barrier=true and TurretRect for ordinary obstacle, got %+v", br.Observations)
	}
	goal := geometry.Point{X: float64(obsPos.X + 120), Y: float64(obsPos.Y)}
	bots.NoteBlockage(ar, bot, br, goal, goal, fc.NowMillis())
	if br.RouteBlocker == nil || br.RouteBlocker.ID != obs.ID {
		t.Fatalf("expected NoteBlockage to queue RouteBlocker=%d, got %+v", obs.ID, br.RouteBlocker)
	}
	if sel := bots.SelectedBlocker(br, br.Observations, &goal, bot.PositionAt(fc.NowMillis())); sel == nil || sel.ID != obs.ID {
		t.Fatalf("expected SelectedBlocker to return %d, got %+v", obs.ID, sel)
	}

	// Hazard memory persistence: ObserveHazardsWithPrior reuses initial ObservedAt until >1000ms.
	ar.RegisterHazard(arena.HazardObject{ID: 8801, TemplateID: 388311, Pos: spawn1, Camp: 2, Radius: 120})
	t0 := fc.NowMillis()
	hz := bots.ObserveHazardsWithPrior(ar, bot, nil, t0)
	if len(hz) != 1 || hz[0].ObservedAt.AtMS != t0 {
		t.Fatalf("initial hazard observation mismatch: %+v", hz)
	}
	fc.Advance(200 * time.Millisecond)
	hz2 := bots.ObserveHazardsWithPrior(ar, bot, hz, fc.NowMillis())
	if len(hz2) != 1 || hz2[0].ObservedAt.AtMS != t0 {
		t.Fatalf("stationary hazard must retain original ObservedAt=%d, got %+v", t0, hz2)
	}

	// SpacingRange & PrepareEngagement: isolated melee bot vs 2 threats retreats toward healthy ally.
	now := fc.NowMillis()
	e1 := arena.Deadline{}
	e1.Set(now - 200)
	threats := []bots.ContactSample{
		{ID: 101, Generation: 1, Pos: geometry.Point{X: float64(spawn1.X + 150), Y: float64(spawn1.Y)}, HP: 0.9, ObservedAt: e1},
		{ID: 102, Generation: 1, Pos: geometry.Point{X: float64(spawn1.X + 180), Y: float64(spawn1.Y + 40)}, HP: 0.9, ObservedAt: e1},
	}
	// Put ally > 500px away and healthy so bot feels isolated.
	ally.Position = geometry.IntPoint{X: spawn1.X + 600, Y: spawn1.Y + 600}
	ally.HP = pycompat.DecimalFromInt(1000)
	ally.MaxHP = pycompat.DecimalFromInt(1000)
	ally.RespawnAt.Clear()
	target := threats[0]
	retreat := bots.PrepareEngagement(ar, bot, br, threats, &target, false, false, now, bots.PolicyElite)
	if !retreat || !br.IsolatedContact {
		t.Fatalf("expected PrepareEngagement to flag isolated retreat, got retreat=%v isolated=%v", retreat, br.IsolatedContact)
	}

	// Confirm SpacingRange expands when all skills are on cooldown >350ms.
	for _, slot := range []int{1, 2, 10} {
		bot.SetCooldown(slot, 302000+slot, now+5000)
	}
	order := &bots.TeamOrder{Task: "skirmish"}
	spaced := bots.SpacingRange(ar, bot, target, order, 180, now, bots.PolicyElite)
	if spaced <= 180 {
		t.Fatalf("expected SpacingRange > 180 when skills cooling, got %v", spaced)
	}

	// Sanity check unused import guard.
	_ = apd.Decimal{}
}

func TestEliteTargetSelectionAndLegacyContactParity(t *testing.T) {
	cat := loadCatalogForBots(t)
	bm, err := geometry.LoadBattleMap(cat, 19)
	if err != nil {
		t.Fatalf("LoadBattleMap(19): %v", err)
	}
	fc := clock.NewFake(time.Date(2026, 11, 24, 14, 0, 0, 0, time.UTC))
	nowMS := fc.NowMillis()
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "parity-target-test", SceneID: 42, Mode: "pk", MapID: 19, Map: bm,
		Catalog: cat, Clock: fc, RNG: pycompat.NewPythonRandom(99, nil),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}

	spawn1 := bm.Spawn(1, 0, false)
	bot := newTestActor(t, cat, 1, 10000001, 1, spawn1) // IronMan
	ar.AddActor(bot, nowMS)

	ctrl := bots.NewController(ar, bots.PolicyElite, nil)
	brain := ctrl.BrainOfOrDefault(bot.ID)

	var obsDL arena.Deadline
	obsDL.Set(nowMS - 200)

	// Create 3 candidate targets:
	// Target 1: normal tank at (spawn1.X + 200, spawn1.Y), HP 0.8
	// Target 2: low HP tank (HP 0.2) at (spawn1.X + 220, spawn1.Y)
	// Target 3: guarded tank with EliteGuarded at (spawn1.X + 150, spawn1.Y), HP 0.5
	cands := []bots.ContactSample{
		{
			ID: 10, Generation: 1,
			Pos: geometry.Point{X: float64(spawn1.X + 200), Y: float64(spawn1.Y)},
			HP:  0.8, ObservedAt: obsDL,
		},
		{
			ID: 20, Generation: 1,
			Pos: geometry.Point{X: float64(spawn1.X + 220), Y: float64(spawn1.Y)},
			HP:  0.2, ObservedAt: obsDL,
		},
		{
			ID: 30, Generation: 1,
			Pos:          geometry.Point{X: float64(spawn1.X + 150), Y: float64(spawn1.Y)},
			HP:           0.5,
			EliteGuarded: true,
			ObservedAt:   obsDL,
		},
	}

	// Target 2 should be selected because of the low HP bonus (-140) despite being slightly further away.
	best := bots.SelectEliteTargetForTest(ar, bot, brain, cands, nil, nil, nowMS)
	if best.ID != 20 {
		t.Fatalf("expected low-HP target 20 selected, got %d", best.ID)
	}
	if !brain.HasTarget || brain.TargetID != 20 {
		t.Fatalf("expected brain.TargetID = 20, got %d", brain.TargetID)
	}
	if brain.EliteTargetUntil.AtMS != nowMS+650 {
		t.Fatalf("expected EliteTargetUntil = %d, got %d", nowMS+650, brain.EliteTargetUntil.AtMS)
	}

	// Verify localLegacyMap triggers "legacy_contact" micro policy on Map 19.
	enemyActor := newTestActor(t, cat, 20, 10000019, 2, geometry.IntPoint{X: spawn1.X + 220, Y: spawn1.Y})
	ar.AddActor(enemyActor, nowMS)
	brain.Observations = cands
	ctrl.Tick(ar, nowMS)

	br, ok := ctrl.BrainOf(bot.ID)
	if !ok {
		t.Fatal("expected brain initialized for bot")
	}
	if br.EliteMicroPolicy != "legacy_contact" {
		t.Fatalf("expected EliteMicroPolicy = 'legacy_contact' on Map 19 with mature contacts, got %q", br.EliteMicroPolicy)
	}

	// Verify Pea Shooter photosynthesis cancels synchronously on walk step.
	peaBot := newTestActor(t, cat, 5, 10000033, 1, geometry.IntPoint{X: spawn1.X, Y: spawn1.Y + 200})
	ar.AddActor(peaBot, nowMS)
	peaBrain := ctrl.BrainOfOrDefault(peaBot.ID)
	peaBrain.SetGoal(geometry.Point{X: float64(spawn1.X + 100), Y: float64(spawn1.Y + 200)})

	// Advance time and check walk step
	ctrl.WalkForTest(ar, peaBot, peaBrain, peaBrain.Goal, nowMS)
	if peaBot.Motion == nil {
		t.Fatal("expected Pea bot to begin motion")
	}
}
