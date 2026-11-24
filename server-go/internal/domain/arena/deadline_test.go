package arena_test

import (
	"math"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

func TestDeadlineShiftAll(t *testing.T) {
	reg := arena.NewDeadlineRegistry()
	var active, inactive arena.Deadline
	active.Set(5000)
	reg.Register(&active, &inactive)

	if active.Due(4999) || !active.Due(5000) {
		t.Fatal("Due check mismatch")
	}
	if active.Remaining(4250) != 750 {
		t.Fatalf("Remaining = %d, want 750", active.Remaining(4250))
	}

	reg.ShiftAll(2000)
	if !active.Active || active.AtMS != 7000 {
		t.Fatalf("shifted active = %+v, want AtMS=7000", active)
	}
	if inactive.Active || inactive.AtMS != 0 {
		t.Fatalf("inactive deadline must remain untouched: %+v", inactive)
	}

	active.Clear()
	if active.Active || active.Due(999999) {
		t.Fatal("cleared deadline must not be active/due")
	}
}

func TestValidateNoUnregisteredTimeFields(t *testing.T) {
	type nestedValid struct {
		WindowMS int64 `arena:"non_deadline"`
		ReadyAt  arena.Deadline
	}
	type validTankState struct {
		Cooldown arena.Deadline
		Duration int64 `arena:"non_deadline"`
		Nested   nestedValid
	}
	if err := arena.ValidateNoUnregisteredTimeFields(&validTankState{}); err != nil {
		t.Fatalf("expected valid struct to pass reflection check, got: %v", err)
	}

	type rawTimeField struct {
		StartedAt time.Time
	}
	if err := arena.ValidateNoUnregisteredTimeFields(&rawTimeField{}); err == nil {
		t.Fatal("expected error for raw time.Time field")
	}

	type rawTimerPtr struct {
		Timer *time.Timer
	}
	if err := arena.ValidateNoUnregisteredTimeFields(&rawTimerPtr{}); err == nil {
		t.Fatal("expected error for *time.Timer field")
	}

	type nestedRawIntMS struct {
		Items []struct {
			ExpiresAt int64
		}
	}
	bad := nestedRawIntMS{
		Items: []struct{ ExpiresAt int64 }{{ExpiresAt: 100}},
	}
	if err := arena.ValidateNoUnregisteredTimeFields(&bad); err == nil {
		t.Fatal("expected error for nested unregistered integer timestamp field")
	}
}

type customDeadlineShifterBehavior struct {
	arena.BaseBehavior
	dynamicDL arena.Deadline
}

func (b *customDeadlineShifterBehavior) ShiftDeadlines(deltaMS int64) {
	b.dynamicDL.Shift(deltaMS)
}

func TestShiftAllMaxInt64OverflowAndBehaviorDeadlineShifter(t *testing.T) {
	cat := loadTestCatalog(t)
	bm := loadMap101(t, cat)
	fc := clock.NewFake(time.UnixMilli(1000))
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID: "shift-overflow", SceneID: 1, MapID: 101, Map: bm, Catalog: cat, Clock: fc,
	})
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	stats, _ := cat.TankStats(10000001, 1, 0)
	beh := &customDeadlineShifterBehavior{}
	beh.dynamicDL.Set(2500)
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID: 1, TankID: 10000001, Camp: 1, Position: geometry.IntPoint{X: 444, Y: 612}, Stats: stats, Behavior: beh,
	})
	ar.AddActor(actor, 1000)

	// Permanent buff and permanent shield (math.MaxInt64).
	inst, ok := actor.ApplyBuff(ar, arena.BuffSpec{TemplateID: 358902, SourceID: 1, DurationMS: -1, HasDuration: true}, 1000)
	if !ok || inst.End.AtMS != math.MaxInt64 {
		t.Fatalf("expected permanent buff MaxInt64, got %+v", inst)
	}
	if err := actor.AddShield(ar, "perm", pycompat.DecimalFromInt(200), combatmath.ShieldAll, -1, 1000); err != nil {
		t.Fatalf("AddShield: %v", err)
	}

	ar.ShiftAll(5000)

	if !inst.End.Active || inst.End.AtMS != math.MaxInt64 {
		t.Fatalf("permanent buff overflowed on ShiftAll: %+v", inst.End)
	}
	if actor.Shields[0].ExpiresMS != math.MaxInt64 {
		t.Fatalf("permanent shield overflowed on ShiftAll: %d", actor.Shields[0].ExpiresMS)
	}
	if actor.ActiveShieldCeil(6000) != 200 || !actor.HasBuff(358902, 6000) {
		t.Fatalf("permanent buff/shield lost after ShiftAll")
	}
	if beh.dynamicDL.AtMS != 7500 {
		t.Fatalf("expected DeadlineShifter dynamicDL=7500, got %d", beh.dynamicDL.AtMS)
	}
}
