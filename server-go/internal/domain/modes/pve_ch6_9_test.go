package modes

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

func newTestCh69Arena(t *testing.T, mapID int) *arena.Arena {
	t.Helper()
	bm := geometry.NewBattleMap(&geometry.MapData{
		ID:     mapID,
		Width:  3200,
		Height: 3200,
		Bounds: geometry.Rect{Left: 0, Top: 0, Right: 3200, Bottom: 3200},
		Spawns: map[int][]geometry.IntPoint{
			1: {{X: 200, Y: 200}},
			2: {{X: 600, Y: 200}},
		},
	})
	a, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "test-ch69",
		SceneID: 1,
		Mode:    "pve",
		MapID:   mapID,
		Map:     bm,
		Clock:   clock.NewFake(time.UnixMilli(0)),
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	return a
}

func newTestCh69Actor(id, camp, tpl int, pos geometry.IntPoint, hp string) *arena.TankActor {
	stats := gamedata.Row{
		"iHp":         hp,
		"iAttack":     "200",
		"iEgAtk":      "300",
		"iSpeed":      "180",
		"iFireInterv": "1000",
		"nFireRange":  "500",
	}
	return arena.NewTankActor(arena.TankActorConfig{
		ID:            id,
		AcctID:        uint32(id),
		Name:          "actor",
		TankID:        1,
		Camp:          camp,
		Position:      pos,
		Stats:         stats,
		IsNPC:         tpl != 0,
		NPCTemplateID: tpl,
		BasicSkillID:  1000001,
	})
}

func TestLocalMechanicsContractAndDeadlines(t *testing.T) {
	prof := &PvELocalProfile{
		MapID:                 30103,
		LocalMechanicsVersion: LocalMechanicsVersion,
		PvETacticsVersion:     1,
		PvEMobTacticsVersion:  1,
		PvEBossTacticsVersion: 1,
		SourceSHA256:          LocalMechanicsSourceSHA256[30103],
		Frozen:                true,
	}
	if !IsLocalMechanicsEnabled(30103, prof) {
		t.Fatal("expected local mechanics enabled for exact 30103 SHA")
	}
	bad := *prof
	bad.SourceSHA256 = "0000"
	if IsLocalMechanicsEnabled(30103, &bad) {
		t.Fatal("expected local mechanics disabled for mismatched SHA")
	}
	if IsTacticsUpgraded(201, prof) {
		t.Fatal("expected Chapter 1 map 201 never upgraded")
	}
	profCh6 := *prof
	profCh6.MapID = 601
	if !IsTacticsUpgraded(601, &profCh6) {
		t.Fatal("expected Chapter 6 map 601 upgraded when profile matches")
	}

	// Validate zero unregistered raw time fields on all new state structs.
	a := newTestCh69Arena(t, 31202)
	ctrl := NewChapter6To9Controller(31202, &PvELocalProfile{
		MapID:                 31202,
		LocalMechanicsVersion: 1,
		SourceSHA256:          LocalMechanicsSourceSHA256[31202],
		Frozen:                true,
	}, nil, nil, nil, nil, Chapter6To9Callbacks{})
	ctrl.Initialize(a, nil)
	if err := arena.ValidateNoUnregisteredTimeFields(ctrl); err != nil {
		t.Fatalf("unregistered time field in Chapter6To9Controller: %v", err)
	}
	if err := arena.ValidateNoUnregisteredTimeFields(&DookuState{Cast: &DookuCast{}, Poisons: []*DookuPoisonDoT{{}}}); err != nil {
		t.Fatalf("unregistered time field in DookuState: %v", err)
	}
	if err := arena.ValidateNoUnregisteredTimeFields(&BossTacticsV1State{}); err != nil {
		t.Fatalf("unregistered time field in BossTacticsV1State: %v", err)
	}
	if err := arena.ValidateNoUnregisteredTimeFields(&BossTacticsV2State{}); err != nil {
		t.Fatalf("unregistered time field in BossTacticsV2State: %v", err)
	}
}

func TestDookuPhaseRotationInterruptAndResume(t *testing.T) {
	a := newTestCh69Arena(t, DookuMap)
	player := newTestCh69Actor(10, 1, 0, geometry.IntPoint{X: 400, Y: 200}, "5000")
	dooku := newTestCh69Actor(20, 2, DookuTemplate, geometry.IntPoint{X: 200, Y: 200}, "10000")
	a.AddActor(player, 0)
	a.AddActor(dooku, 0)

	prof := &PvELocalProfile{
		MapID:                 DookuMap,
		LocalMechanicsVersion: LocalMechanicsVersion,
		SourceSHA256:          LocalMechanicsSourceSHA256[DookuMap],
		Frozen:                true,
	}
	st := &DookuState{}
	// First tick transitions idle -> barrage.
	if owned := TickDooku(a, dooku, st, prof, nil, 100); owned {
		t.Fatalf("expected idle->barrage transition not to own tick")
	}
	if st.Phase != "barrage" {
		t.Fatalf("expected phase barrage, got %q", st.Phase)
	}

	// At PhaseGap (100 + 15000 - 1500 = 13600), debuff warning starts.
	if owned := TickDooku(a, dooku, st, prof, nil, 13600); !owned {
		t.Fatal("expected debuff warning to own tick")
	}
	if st.Phase != "debuff_warning" || st.Cast == nil || st.Cast.Skill != DookuDebuffs[0][0] {
		t.Fatalf("unexpected debuff cast state: %+v", st)
	}
	// Resume repaints without extending deadline.
	origFinish := st.Cast.Finish.AtMS
	if !ResumeDooku(a, dooku, st, prof, nil, 14000) {
		t.Fatal("expected ResumeDooku to succeed")
	}
	if st.Cast.Finish.AtMS != origFinish {
		t.Fatalf("ResumeDooku mutated Finish.AtMS: %d -> %d", origFinish, st.Cast.Finish.AtMS)
	}

	// Interrupt emits S1583 with <II(dooku.ID, skillID) and enters recovery.
	a.FlushPackets()
	if !InterruptDooku(a, dooku, st, 14100) {
		t.Fatal("expected InterruptDooku to return true")
	}
	pkts := a.FlushPackets()
	found1583 := false
	for _, p := range pkts {
		if p.MsgID == 1583 {
			found1583 = true
			if len(p.Payload) != 8 {
				t.Fatalf("expected 8-byte S1583 payload, got %d", len(p.Payload))
			}
			if gotID := binary.LittleEndian.Uint32(p.Payload[0:4]); gotID != uint32(dooku.ID) {
				t.Fatalf("S1583 actorID=%d, want %d", gotID, dooku.ID)
			}
			if gotSkill := binary.LittleEndian.Uint32(p.Payload[4:8]); gotSkill != uint32(DookuDebuffs[0][0]) {
				t.Fatalf("S1583 skill=%d, want %d", gotSkill, DookuDebuffs[0][0])
			}
		}
	}
	if !found1583 {
		t.Fatal("expected S1583 interrupt packet")
	}
	if st.Phase != "recovery" {
		t.Fatalf("expected recovery phase after interrupt, got %q", st.Phase)
	}
}

func TestEyeBossAndTacticsV1Phases(t *testing.T) {
	a := newTestCh69Arena(t, 31602)
	player := newTestCh69Actor(10, 1, 0, geometry.IntPoint{X: 400, Y: 200}, "5000")
	eye := newTestCh69Actor(20, 2, EyeBossTemplate, geometry.IntPoint{X: 200, Y: 200}, "10000")
	a.AddActor(player, 0)
	a.AddActor(eye, 0)

	prof := &PvELocalProfile{
		MapID:             31602,
		PvETacticsVersion: 1,
		SourceSHA256:      BossTacticsV1SourceSHA256[31602],
		Frozen:            true,
	}
	ConfigureEyeBoss(a, eye, prof)
	if eye.BasicSkillID != EyeBossSkill {
		t.Fatalf("expected BasicSkillID=%d, got %d", EyeBossSkill, eye.BasicSkillID)
	}

	tactics := &BossTacticsV1State{}
	// Drop HP to 30% -> Phase 3, then heal back to 90% -> Phase must stay 3.
	eye.HP = pycompat.MustDecimal("3000")
	tactics.ensureInit(a, eye, 1000)
	if tactics.Phase != 3 {
		t.Fatalf("expected phase 3 at 30%% HP, got %d", tactics.Phase)
	}
	eye.HP = pycompat.MustDecimal("9000")
	tactics.ensureInit(a, eye, 1100)
	if tactics.Phase != 3 {
		t.Fatalf("expected phase to remain 3 after heal, got %d", tactics.Phase)
	}

	var cast *EyeBossCast
	if !EyeTacticsShot(a, eye, player, &cast, tactics, prof, nil, 2500) {
		t.Fatal("expected EyeTacticsShot to start warned ray")
	}
	if cast == nil || cast.Finish.AtMS != 4500 || tactics.Remaining != 3 {
		t.Fatalf("unexpected EyeTacticsShot cast/remaining: cast=%+v rem=%d", cast, tactics.Remaining)
	}

	// ShiftAll moves cast.Finish and tactics deadlines by +1000ms.
	a.ShiftAll(1000)
	if cast.Finish.AtMS != 5500 {
		t.Fatalf("expected ShiftAll to advance cast.Finish to 5500, got %d", cast.Finish.AtMS)
	}

	// Advance simulation past 5500ms -> ray releases and deals 1000 + 300 = 1300 energy damage.
	a.Step(5500)
	if player.HP.Cmp(pycompat.MustDecimal("5000")) >= 0 {
		t.Fatalf("expected player HP to decrease after Eye ray release, got %s", player.HP.Text('f'))
	}
}

func TestBioPoisonAndPlagueTicks(t *testing.T) {
	a := newTestCh69Arena(t, 31303)
	player := newTestCh69Actor(10, 1, 0, geometry.IntPoint{X: 250, Y: 200}, "2000")
	mob := newTestCh69Actor(20, 2, 3130313, geometry.IntPoint{X: 200, Y: 200}, "5000")
	a.AddActor(player, 0)
	a.AddActor(mob, 0)

	// Plague aura 10001091 -> 0.5 * iAttack (200) = 100 physical periodic at 500ms.
	_, _ = mob.ApplyBuff(a, arena.BuffSpec{TemplateID: BioPlagueBuffID, SourceID: mob.ID, DurationMS: 60000, HasDuration: true}, 0)
	SchedulePlagueTick(a, mob, mob.Generation, 500)
	a.Step(500)
	if player.HP.Cmp(pycompat.MustDecimal("1900")) != 0 {
		t.Fatalf("expected player HP=1900 after 1 plague tick, got %s", player.HP.Text('f'))
	}

	// BioPoison -> 5% of 2000 = 100 true damage at +1000ms.
	BioPoison(a, mob, player, 10000882, 500)
	a.Step(1000)
	a.Step(1500)
	// At 1000ms and 1500ms plague also ticked twice (200) + 1 poison tick (100) => 1900 - 300 = 1600.
	if player.HP.Cmp(pycompat.MustDecimal("1600")) != 0 {
		t.Fatalf("expected player HP=1600 after plague+poison ticks, got %s", player.HP.Text('f'))
	}
}

func TestFinalAttacksChainAndSpiderExplode(t *testing.T) {
	a := newTestCh69Arena(t, 31503)
	caster := newTestCh69Actor(10, 1, 0, geometry.IntPoint{X: 200, Y: 200}, "5000")
	e1 := newTestCh69Actor(21, 2, 3150301, geometry.IntPoint{X: 300, Y: 200}, "1000")
	e2 := newTestCh69Actor(22, 2, 3150301, geometry.IntPoint{X: 400, Y: 200}, "1000")
	a.AddActor(caster, 0)
	a.AddActor(e1, 0)
	a.AddActor(e2, 0)

	proj := FinalChain(a, caster, caster.PositionAt(0), e1, nil, 0)
	if proj == nil || proj.SkillTemplate != 1000120 {
		t.Fatalf("expected initial chain projectile 1000120, got %+v", proj)
	}
	bounced := FinalBounce(a, caster, proj, e1, 100)
	if bounced == nil || bounced.SkillTemplate != 1001120 || bounced.TargetID != e2.ID {
		t.Fatalf("expected bounce projectile 1001120 -> e2, got %+v", bounced)
	}

	spider := newTestCh69Actor(30, 2, 3150302, geometry.IntPoint{X: 220, Y: 200}, "500")
	a.AddActor(spider, 0)
	exploded := false
	if !SpiderExplode(a, spider, &exploded, 200) {
		t.Fatal("expected SpiderExplode to detonate")
	}
	if spider.Alive {
		t.Fatal("expected spider to die after SpiderExplode")
	}
	if SpiderExplode(a, spider, &exploded, 220) {
		t.Fatal("expected SpiderExplode to be idempotent")
	}
	if caster.HP.Cmp(pycompat.MustDecimal("4700")) != 0 {
		t.Fatalf("expected caster HP=4700 after 100+200 true explosion, got %s", caster.HP.Text('f'))
	}
}

func TestForklift31202EndToEnd(t *testing.T) {
	a := newTestCh69Arena(t, ForkliftMap)
	player := newTestCh69Actor(10, 1, 0, geometry.IntPoint{X: 2600, Y: 939}, "5000")
	boss := newTestCh69Actor(20, 2, 3120209, geometry.IntPoint{X: 2600, Y: 939}, "1000")
	a.AddActor(player, 0)
	a.AddActor(boss, 0)

	won := false
	var ctrl *Chapter6To9Controller
	ctrl = NewChapter6To9Controller(
		ForkliftMap,
		&PvELocalProfile{
			MapID:                 ForkliftMap,
			LocalMechanicsVersion: LocalMechanicsVersion,
			SourceSHA256:          LocalMechanicsSourceSHA256[ForkliftMap],
			Frozen:                true,
		},
		[]PvESpawnRule{{Index: 0, MapID: ForkliftMap, Point: 1, Camp: 0, Templates: []int{3120209}}},
		nil, nil, nil,
		Chapter6To9Callbacks{
			SpawnSpecialNPC: func(ar *arena.Arena, point, tpl int, pos geometry.IntPoint, camp int, role string, _, _ int, nowMS int64) *arena.TankActor {
				v := newTestCh69Actor(99, camp, tpl, pos, "5000")
				ar.AddActor(v, nowMS)
				return v
			},
			MoveActorTo: func(ar *arena.Arena, actor *arena.TankActor, goal geometry.IntPoint, _ bool, nowMS int64) {
				actor.Position = goal
			},
			OnWin: func(ar *arena.Arena, _ *apd.Decimal, nowMS int64) {
				won = true
				ar.FinishWithWinner(1, nowMS)
			},
		},
	)
	ctrl.Initialize(a, func(int) *apd.Decimal { return pycompat.MustDecimal("1000") })
	if len(ctrl.Forklift.GateIDs) != 5 {
		t.Fatalf("expected 5 exit gates installed, got %d", len(ctrl.Forklift.GateIDs))
	}
	ctrl.ActorMeta[boss.ID] = &Ch69ActorMeta{Point: 1, RuleIndex: 0}
	if ctrl.OnNPCDeath(a, boss, 100) {
		t.Fatal("expected Map 31202 boss death not to finish immediately when local forklift is enabled")
	}
	if ctrl.Forklift.Phase != "capture" || ctrl.Forklift.VehicleID == 0 {
		t.Fatalf("expected capture phase with spawned vehicle, got %+v", ctrl.Forklift)
	}

	// Hold near vehicle for 1000ms -> driving.
	v, _ := a.Actor(ctrl.Forklift.VehicleID)
	player.Position = ch69RoundPt(v.PositionAt(100))
	ctrl.Tick(a, 200)
	ctrl.Tick(a, 1200)
	if ctrl.Forklift.Phase != "driving" {
		t.Fatalf("expected driving phase after 1000ms hold, got %q", ctrl.Forklift.Phase)
	}

	// Drive to goal (2700, 939) and hold for 1500ms -> exit.
	ctrl.Tick(a, 1300) // moves vehicle to ForkliftGoal
	player.Position = ForkliftGoal
	ctrl.Tick(a, 1400) // starts clearing
	if ctrl.Forklift.Phase != "clearing" {
		t.Fatalf("expected clearing phase at goal, got %q", ctrl.Forklift.Phase)
	}
	ctrl.Tick(a, 2900)
	if ctrl.Forklift.Phase != "exit" {
		t.Fatalf("expected exit phase after 1500ms clear, got %q", ctrl.Forklift.Phase)
	}

	// Player enters exit rect -> win!
	player.Position = geometry.IntPoint{X: 2900, Y: 900}
	ctrl.Tick(a, 3000)
	if !won || !a.Finished() {
		t.Fatal("expected match win when player enters forklift exit")
	}
}

func TestChapter8DualEscorts31402AndZoneExtensions30101(t *testing.T) {
	// 1. Zone extensions on 30101
	c30101 := NewChapter6To9Controller(30101, nil, nil, nil, nil, nil, Chapter6To9Callbacks{})
	z1 := c30101.ZoneFields(PvEZoneDef{Fields: [5]int{1, 539, 100, 80, 100}})
	if z1.Left != 515 || z1.Right != 515+104 {
		t.Fatalf("unexpected 30101 zone 1 extension: %+v", z1)
	}
	z6 := c30101.ZoneFields(PvEZoneDef{Fields: [5]int{6, 100, 100, 50, 80}})
	if z6.Right != 100+50+144 {
		t.Fatalf("unexpected 30101 zone 6 extension: %+v", z6)
	}

	// 2. Dual escorts on 31402 defer boss until both 901 and 902 arrive.
	a := newTestCh69Arena(t, 31402)
	player := newTestCh69Actor(10, 1, 0, geometry.IntPoint{X: 1898, Y: 1395}, "5000")
	a.AddActor(player, 0)

	var spawnedBoss int
	rules := []PvESpawnRule{
		{Index: 0, MapID: 31402, Point: 901, Camp: 1, Position: geometry.IntPoint{X: 1898, Y: 1395}, Templates: []int{3140212}},
		{Index: 1, MapID: 31402, Point: 902, Camp: 1, Position: geometry.IntPoint{X: 1088, Y: 505}, Templates: []int{3140212}},
		{Index: 2, MapID: 31402, Point: 999, Camp: 0, Position: geometry.IntPoint{X: 500, Y: 500}, Templates: []int{3140209}},
	}
	nextID := 100
	ctrl := NewChapter6To9Controller(31402, nil, rules, nil, nil, nil, Chapter6To9Callbacks{
		SpawnNPC: func(ar *arena.Arena, rec PvESpawnRule, tpl int, pos geometry.IntPoint, camp int, _ bool, _ int, _ bool, nowMS int64) *arena.TankActor {
			nextID++
			npc := newTestCh69Actor(nextID, camp, tpl, pos, "2000")
			ar.AddActor(npc, nowMS)
			if tpl == 3140209 {
				spawnedBoss = npc.ID
			}
			return npc
		},
	})
	ctrl.Tick(a, 0)
	if len(ctrl.DeferredBoss) != 1 || ctrl.DeferredBoss[0] != 2 {
		t.Fatalf("expected boss rule 2 deferred, got %+v", ctrl.DeferredBoss)
	}
	// Spawn escorts at 0ms -> arrived at 901 immediately, still need 902.
	ctrl.Tick(a, 100)
	if !ctrl.EscortDone[901] || spawnedBoss != 0 {
		t.Fatalf("expected 901 done and boss still deferred, escortDone=%+v boss=%d", ctrl.EscortDone, spawnedBoss)
	}
	// Move player near 902 so second escort completes.
	player.Position = geometry.IntPoint{X: 1088, Y: 505}
	ctrl.Tick(a, 200)
	if !ctrl.EscortDone[902] {
		t.Fatalf("expected 902 done, got %+v", ctrl.EscortDone)
	}
	// Boss rule was scheduled at 200ms with delay=0 -> spawns on next tick.
	ctrl.Tick(a, 300)
	if spawnedBoss == 0 {
		t.Fatal("expected boss 3140209 to spawn after both dual escorts completed")
	}
}

func TestBossTacticsV2BindingsAndTargetScoring(t *testing.T) {
	if len(BossTacticsV2Bindings) != 31 {
		t.Fatalf("expected 31 V2 boss bindings, got %d", len(BossTacticsV2Bindings))
	}
	if len(BossTacticsV2SourceSHA256) != 30 {
		t.Fatalf("expected 30 V2 SHA256 entries, got %d", len(BossTacticsV2SourceSHA256))
	}
	a := newTestCh69Arena(t, 603)
	boss := newTestCh69Actor(20, 2, 715, geometry.IntPoint{X: 200, Y: 200}, "10000")
	player := newTestCh69Actor(10, 1, 0, geometry.IntPoint{X: 400, Y: 200}, "5000")
	a.AddActor(boss, 0)
	a.AddActor(player, 0)

	prof := &PvELocalProfile{
		MapID:                 603,
		PvEBossTacticsVersion: 1,
		SourceSHA256:          BossTacticsV2SourceSHA256[603],
		Frozen:                true,
	}
	if !HandlesBossTacticsV2(a, boss, prof, false) {
		t.Fatal("expected HandlesBossTacticsV2 true for (603, 715)")
	}
	if HandlesBossTacticsV2(a, boss, prof, true) {
		t.Fatal("expected HandlesBossTacticsV2 false for specialRole=true")
	}
	st := &BossTacticsV2State{}
	st.ensureInit(a, boss, 0)
	tgt := ch69V2SelectTarget(a, boss, st, nil, 0)
	if tgt == nil || tgt.ID != player.ID {
		t.Fatalf("expected player target, got %+v", tgt)
	}
}

func TestFortifications31403AndChapter6Stages(t *testing.T) {
	// 1. Fortifications 31403: hold left of row 0 (y=1665, x in 480..550) for 1000ms -> spawns 3140311.
	a := newTestCh69Arena(t, 31403)
	player := newTestCh69Actor(10, 1, 0, geometry.IntPoint{X: 500, Y: 1665}, "5000")
	a.AddActor(player, 0)
	ctrl := NewChapter6To9Controller(31403, &PvELocalProfile{
		MapID:                 31403,
		LocalMechanicsVersion: LocalMechanicsVersion,
		SourceSHA256:          LocalMechanicsSourceSHA256[31403],
		Frozen:                true,
	}, nil, nil, nil, nil, Chapter6To9Callbacks{
		SpawnSpecialNPC: func(ar *arena.Arena, point, tpl int, pos geometry.IntPoint, camp int, role string, _, _ int, nowMS int64) *arena.TankActor {
			sup := newTestCh69Actor(88, camp, tpl, pos, "3000")
			ar.AddActor(sup, nowMS)
			return sup
		},
	})
	ctrl.Initialize(a, nil)
	ctrl.Tick(a, 100)
	ctrl.Tick(a, 1100)
	ch, ok := ctrl.Fortifications.Choices[0]
	if !ok || ch.Template != 3140311 || ch.Side != 0 {
		t.Fatalf("expected fortification row 0 left choice 3140311, got %+v (ok=%v)", ch, ok)
	}

	// 2. Chapter 6 map 602 boss death enters stage 3 and wins.
	a602 := newTestCh69Arena(t, 602)
	boss602 := newTestCh69Actor(30, 2, 710, geometry.IntPoint{X: 300, Y: 300}, "5000")
	a602.AddActor(boss602, 0)
	won602 := false
	c602 := NewChapter6To9Controller(602, nil, []PvESpawnRule{
		{Index: 0, MapID: 602, Point: 1, Wave: 1, Camp: 0, Templates: []int{710}},
	}, nil, nil, nil, Chapter6To9Callbacks{
		OnWin: func(ar *arena.Arena, _ *apd.Decimal, nowMS int64) {
			won602 = true
			ar.FinishWithWinner(1, nowMS)
		},
	})
	c602.ActorMeta[boss602.ID] = &Ch69ActorMeta{Point: 1, RuleIndex: 0}
	if !c602.OnNPCDeath(a602, boss602, 500) {
		t.Fatal("expected 602 boss death to trigger win")
	}
	if c602.Stage != 3 || !won602 {
		t.Fatalf("expected stage 3 and win on 602 boss death, stage=%d won=%v", c602.Stage, won602)
	}
}
