package clock_test

import (
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
)

func TestRealClock(t *testing.T) {
	c := clock.NewReal()
	before := time.Now()
	now := c.Now()
	ms := c.NowMillis()
	if now.Before(before) {
		t.Fatalf("RealClock.Now() = %v before %v", now, before)
	}
	if ms < before.UnixMilli() {
		t.Fatalf("RealClock.NowMillis() = %d < %d", ms, before.UnixMilli())
	}
	if elapsed := c.Since(before); elapsed < 0 {
		t.Fatalf("RealClock.Since() = %v < 0", elapsed)
	}
}

func TestFakeClock(t *testing.T) {
	start := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	c := clock.NewFake(start)

	if !c.Now().Equal(start) {
		t.Fatalf("Now() = %v, want %v", c.Now(), start)
	}
	if got, want := c.NowMillis(), start.UnixMilli(); got != want {
		t.Fatalf("NowMillis() = %d, want %d", got, want)
	}

	c.Advance(1500 * time.Millisecond)
	if got, want := c.Since(start), 1500*time.Millisecond; got != want {
		t.Fatalf("Since() = %v, want %v", got, want)
	}

	c.AdvanceMillis(500)
	if got, want := c.NowMillis(), start.UnixMilli()+2000; got != want {
		t.Fatalf("NowMillis() after AdvanceMillis = %d, want %d", got, want)
	}

	next := start.Add(10 * time.Minute)
	c.Set(next)
	if !c.Now().Equal(next) {
		t.Fatalf("Now() after Set = %v, want %v", c.Now(), next)
	}
}

func TestFakeClockConcurrent(t *testing.T) {
	c := clock.NewFake(time.Unix(1700000000, 0).UTC())
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				c.AdvanceMillis(1)
				_ = c.Now()
				_ = c.NowMillis()
			}
		}()
	}
	wg.Wait()
	if got, want := c.NowMillis(), int64(1700000000*1000+800); got != want {
		t.Fatalf("NowMillis() = %d, want %d", got, want)
	}
}
