package arena_test

import (
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/domain/arena"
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
