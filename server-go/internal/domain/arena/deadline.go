// Package arena manages authoritative deterministic match loops, registered deadlines,
// and replay/pause clock shifting.
package arena

import (
	"fmt"
	"math"
	"reflect"
	"strings"
	"time"
)

var (
	timeType      = reflect.TypeOf(time.Time{})
	timerType     = reflect.TypeOf(time.Timer{})
	tickerType    = reflect.TypeOf(time.Ticker{})
	deadlineType  = reflect.TypeOf(Deadline{})
	forbiddenSufx = []string{
		"ms",
		"at",
		"until",
		"expire",
		"expires",
		"expiry",
		"deadline",
		"timestamp",
	}
)

// Deadline tracks an absolute simulation timestamp in milliseconds registered with an Arena,
// allowing pause/resume ShiftAll(deltaMS) without missing per-tank timers (spec §5).
type Deadline struct {
	Active bool
	AtMS   int64
}

// Set activates the deadline at atMS.
func (d *Deadline) Set(atMS int64) {
	d.Active = true
	d.AtMS = atMS
}

// Clear deactivates the deadline.
func (d *Deadline) Clear() {
	d.Active = false
	d.AtMS = 0
}

// Due reports whether the deadline is active and nowMS has reached or passed AtMS.
func (d Deadline) Due(nowMS int64) bool {
	return d.Active && nowMS >= d.AtMS
}

// Remaining returns milliseconds left until AtMS (clamped >= 0), or 0 if inactive.
func (d Deadline) Remaining(nowMS int64) int64 {
	if !d.Active || nowMS >= d.AtMS {
		return 0
	}
	return d.AtMS - nowMS
}

// Shift advances or rewinds AtMS by deltaMS when active, clamping against int64 overflow
// so permanent math.MaxInt64 deadlines never wrap negative.
func (d *Deadline) Shift(deltaMS int64) {
	if d.Active {
		d.AtMS = shiftTimestamp(d.AtMS, deltaMS)
	}
}

func shiftTimestamp(ts, deltaMS int64) int64 {
	if ts == math.MaxInt64 || deltaMS == 0 {
		return ts
	}
	if deltaMS > 0 && ts > math.MaxInt64-deltaMS {
		return math.MaxInt64
	}
	if deltaMS < 0 && ts < math.MinInt64-deltaMS {
		return math.MinInt64
	}
	return ts + deltaMS
}

// DeadlineRegistry collects registered *Deadline handles across an Arena and its actors/modes.
type DeadlineRegistry struct {
	items []*Deadline
}

// NewDeadlineRegistry creates an empty DeadlineRegistry.
func NewDeadlineRegistry() *DeadlineRegistry {
	return &DeadlineRegistry{}
}

// Register registers one or more Deadline pointers so ShiftAll shifts them automatically.
func (r *DeadlineRegistry) Register(deadlines ...*Deadline) {
	for _, d := range deadlines {
		if d == nil {
			continue
		}
		found := false
		for _, existing := range r.items {
			if existing == d {
				found = true
				break
			}
		}
		if !found {
			r.items = append(r.items, d)
		}
	}
}

// ShiftAll shifts every registered active deadline by deltaMS.
func (r *DeadlineRegistry) ShiftAll(deltaMS int64) {
	for _, d := range r.items {
		d.Shift(deltaMS)
	}
}

// ValidateNoUnregisteredTimeFields recursively inspects target via reflection and fails
// if any struct contains raw time.Time/Timer/Ticker fields or raw integer timestamp fields
// instead of arena.Deadline (unless explicitly tagged `arena:"non_deadline"` for static durations).
func ValidateNoUnregisteredTimeFields(target any) error {
	if target == nil {
		return nil
	}
	visited := make(map[uintptr]struct{})
	return inspectValue(reflect.ValueOf(target), "", visited)
}

func inspectValue(v reflect.Value, path string, visited map[uintptr]struct{}) error {
	if !v.IsValid() {
		return nil
	}
	t := v.Type()
	if t == deadlineType {
		return nil
	}
	if t == timeType || t == timerType || t == tickerType {
		return fmt.Errorf("unregistered raw time field at %s (%s); use arena.Deadline", path, t)
	}

	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		if v.Kind() == reflect.Pointer {
			ptr := v.Pointer()
			if _, seen := visited[ptr]; seen {
				return nil
			}
			visited[ptr] = struct{}{}
		}
		return inspectValue(v.Elem(), path, visited)

	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			sf := t.Field(i)
			fv := v.Field(i)
			fieldPath := sf.Name
			if path != "" {
				fieldPath = path + "." + sf.Name
			}
			tag := sf.Tag.Get("arena")
			if tag == "non_deadline" {
				continue
			}
			ft := sf.Type
			if ft == deadlineType {
				continue
			}
			if ft == timeType || ft == timerType || ft == tickerType ||
				(ft.Kind() == reflect.Pointer && (ft.Elem() == timeType || ft.Elem() == timerType || ft.Elem() == tickerType)) {
				return fmt.Errorf("unregistered raw time field at %s (%s); use arena.Deadline", fieldPath, ft)
			}
			if isIntegerKind(ft.Kind()) && looksLikeTimestampName(sf.Name) {
				return fmt.Errorf("unregistered integer timestamp field at %s (%s); use arena.Deadline or tag `arena:\"non_deadline\"`", fieldPath, ft)
			}
			if err := inspectValue(fv, fieldPath, visited); err != nil {
				return err
			}
		}

	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			elemPath := fmt.Sprintf("%s[%d]", path, i)
			if err := inspectValue(v.Index(i), elemPath, visited); err != nil {
				return err
			}
		}

	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			k := iter.Key()
			var keyStr string
			if k.CanInterface() {
				keyStr = fmt.Sprintf("%v", k.Interface())
			} else {
				keyStr = k.String()
			}
			elemPath := fmt.Sprintf("%s[%s]", path, keyStr)
			if err := inspectValue(iter.Value(), elemPath, visited); err != nil {
				return err
			}
		}
	}
	return nil
}

func isIntegerKind(k reflect.Kind) bool {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return true
	default:
		return false
	}
}

func looksLikeTimestampName(name string) bool {
	lower := strings.ToLower(name)
	for _, suf := range forbiddenSufx {
		if strings.HasSuffix(lower, suf) {
			return true
		}
	}
	return false
}
