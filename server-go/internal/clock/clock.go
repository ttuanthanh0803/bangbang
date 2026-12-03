// Package clock provides deterministic and wall-clock time sources for domain and runtime code.
package clock

import (
	"sync"
	"time"
)

// Clock abstracts wall-clock reads so domain logic and tests never depend on global time.
type Clock interface {
	Now() time.Time
	NowMillis() int64
	Since(t time.Time) time.Duration
}

// RealClock delegates directly to the system clock.
type RealClock struct{}

// NewReal returns a Clock backed by the system wall clock.
func NewReal() *RealClock {
	return &RealClock{}
}

// Now returns the current system time.
func (c *RealClock) Now() time.Time {
	return time.Now()
}

// NowMillis returns the current Unix timestamp in milliseconds.
func (c *RealClock) NowMillis() int64 {
	return time.Now().UnixMilli()
}

// Since returns the elapsed duration since t.
func (c *RealClock) Since(t time.Time) time.Duration {
	return time.Since(t)
}

// FakeClock is a concurrency-safe controllable clock for deterministic tests.
type FakeClock struct {
	mu  sync.RWMutex
	now time.Time
}

// NewFake returns a FakeClock initialized to start.
func NewFake(start time.Time) *FakeClock {
	return &FakeClock{now: start}
}

// Now returns the fake clock's current time.
func (c *FakeClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}

// NowMillis returns the fake clock's current Unix timestamp in milliseconds.
func (c *FakeClock) NowMillis() int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now.UnixMilli()
}

// Since returns the fake elapsed duration since t.
func (c *FakeClock) Since(t time.Time) time.Duration {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now.Sub(t)
}

// Advance moves the fake clock forward by d.
func (c *FakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// AdvanceMillis moves the fake clock forward by ms milliseconds.
func (c *FakeClock) AdvanceMillis(ms int64) {
	c.Advance(time.Duration(ms) * time.Millisecond)
}

// Set replaces the fake clock's current time with t.
func (c *FakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}
