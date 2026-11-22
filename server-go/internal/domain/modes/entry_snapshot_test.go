package modes_test

import (
	"context"
	"encoding/binary"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

func TestBuildEntrySnapshotIncludesBuffsCooldownsAndScores(t *testing.T) {
	a, actors := newTestArena(t, 19)
	alpha := actors[0]
	alpha.Stats = map[string]string{
		"nBullet":     "101001",
		"iFireInterv": "450",
		"iSpeed":      "220",
	}
	alpha.MP = 30
	alpha.MaxMP = 100
	alpha.SetCooldown(0, 101001, 2500)
	alpha.ApplyBuff(a, arena.BuffSpec{
		TemplateID: 50001,
		SourceID:   alpha.ID,
		DurationMS: 4000,
	}, 1000)

	pk := modes.NewPKState(a, 1000)
	pk.Scores[1] = 3
	pk.Scores[2] = 1

	pkts := modes.BuildEntrySnapshot(a, pk, alpha, 1500, "m-1", false, nil)
	if len(pkts) < 6 {
		t.Fatalf("expected >=6 entry packets, got %d", len(pkts))
	}
	wantOrder := []uint16{
		protocol.MsgSBattleEnter,
		protocol.MsgSBattleSelfData,
		protocol.MsgSBattleOtherList,
		protocol.MsgSBattleBuffAdd,
		protocol.MsgSBattleCooldown,
	}
	for i, wantID := range wantOrder {
		if pkts[i].MsgID != wantID {
			t.Errorf("pkt[%d].MsgID = %d, want %d", i, pkts[i].MsgID, wantID)
		}
	}
	// Verify S1551 count == 2 other actors (Bravo & Charlie).
	if count := binary.LittleEndian.Uint16(pkts[2].Payload[0:2]); count != 2 {
		t.Errorf("S1551 other count = %d, want 2", count)
	}
	// Verify S1561 scoreboard marker is appended at the end.
	if last := pkts[len(pkts)-1]; last.MsgID != protocol.MsgSBattleScoreboard {
		t.Errorf("last packet MsgID = %d, want S1561", last.MsgID)
	}

	// Once PK is finished, BuildEntrySnapshot returns S1708 settlement.
	pk.Finish(a, "m-1", true, nil, 5000)
	finPkts := modes.BuildEntrySnapshot(a, pk, alpha, 5000, "m-1", true, nil)
	if len(finPkts) != 1 || finPkts[0].MsgID != protocol.MsgSBattleSettlement {
		t.Fatalf("expected single S1708 when finished, got %+v", finPkts)
	}
}

func TestArenaPauseResumeShiftsDeadlinesWithZeroDrift(t *testing.T) {
	clk := clock.NewFake(time.UnixMilli(1000))
	bmap := geometry.NewBattleMap(&geometry.MapData{ID: 19, Width: 1600, Height: 1200})
	a, err := arena.NewArena(arena.ArenaConfig{
		MatchID:       "pause-drift",
		SceneID:       99,
		Mode:          "pk_robo",
		MapID:         19,
		Map:           bmap,
		Clock:         clk,
		TickInterval:  10 * time.Millisecond,
		MaxDurationMS: 60000,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, AcctID: 101, Name: "Alpha", TankID: 10000001, TankLevel: 1, Camp: 1, Human: true,
		Position: geometry.IntPoint{X: 200, Y: 200},
	})
	actor.MaxHP = pycompat.DecimalFromInt(1000)
	actor.HP = pycompat.DecimalFromInt(1000)
	actor.Alive = true
	a.AddActor(actor, 1000)
	actor.SetCooldown(0, 101001, 5000) // 4000ms remaining at t=1000ms

	ctx, cancel := context.WithCancel(context.Background())
	stop := a.Start(ctx)
	defer func() {
		cancel()
		stop()
		<-a.Done()
	}()

	if !a.SetPaused(true) || !a.IsPaused() {
		t.Fatal("failed to pause arena")
	}
	clk.Advance(30 * time.Second)
	if !a.SetPaused(false) || a.IsPaused() {
		t.Fatal("failed to resume arena")
	}

	var cdEnd, startMS int64
	if !a.Do(func(ar *arena.Arena) {
		cdEnd = actor.CooldownEnd(0)
		startMS = ar.StartMS()
	}) {
		t.Fatal("Arena.Do failed")
	}
	// Original cooldown end 5000ms shifted by +30000ms = 35000ms; startMS shifted 1000 -> 31000.
	if cdEnd != 35000 {
		t.Errorf("cooldown end after 30s pause = %d, want 35000", cdEnd)
	}
	if startMS != 31000 {
		t.Errorf("arena startMS after 30s pause = %d, want 31000", startMS)
	}
}
