package auth

import (
	"sync"
	"time"

	"github.com/bangbang/server-go/internal/clock"
)

// RateLimiter enforces sliding-window limits keyed by IP or account identifier.
type RateLimiter struct {
	mu      sync.Mutex
	clk     clock.Clock
	window  time.Duration
	limit   int
	buckets map[string][]time.Time
	ops     int
}

// NewRateLimiter creates a sliding-window limiter allowing at most limit events per window.
func NewRateLimiter(clk clock.Clock, limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{
		clk:     clk,
		window:  window,
		limit:   limit,
		buckets: make(map[string][]time.Time),
	}
}

// Allow checks and records an attempt for key, returning false if limit is exceeded.
func (r *RateLimiter) Allow(key string) bool {
	if r == nil || r.limit <= 0 {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.clk.Now()
	cutoff := now.Add(-r.window)
	kept := pruneBefore(r.buckets[key], cutoff)
	if len(kept) >= r.limit {
		r.buckets[key] = kept
		r.maybeGC(cutoff)
		return false
	}
	r.buckets[key] = append(kept, now)
	r.maybeGC(cutoff)
	return true
}

// Peek returns true if key has not yet reached the limit, without recording an attempt.
func (r *RateLimiter) Peek(key string) bool {
	if r == nil || r.limit <= 0 {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	cutoff := r.clk.Now().Add(-r.window)
	kept := pruneBefore(r.buckets[key], cutoff)
	if len(kept) == 0 {
		delete(r.buckets, key)
		return true
	}
	r.buckets[key] = kept
	return len(kept) < r.limit
}

// Record records a failed attempt for key without returning whether it was blocked.
func (r *RateLimiter) Record(key string) {
	if r == nil || r.limit <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.clk.Now()
	cutoff := now.Add(-r.window)
	kept := pruneBefore(r.buckets[key], cutoff)
	r.buckets[key] = append(kept, now)
	r.maybeGC(cutoff)
}

// Clear resets the recorded attempts for key (e.g., on successful login).
func (r *RateLimiter) Clear(key string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.buckets, key)
	r.mu.Unlock()
}

func (r *RateLimiter) maybeGC(cutoff time.Time) {
	r.ops++
	if r.ops%256 != 0 {
		return
	}
	for k, stamps := range r.buckets {
		kept := pruneBefore(stamps, cutoff)
		if len(kept) == 0 {
			delete(r.buckets, k)
		} else {
			r.buckets[k] = kept
		}
	}
}

func pruneBefore(stamps []time.Time, cutoff time.Time) []time.Time {
	idx := 0
	for idx < len(stamps) && stamps[idx].Before(cutoff) {
		idx++
	}
	if idx == 0 {
		return stamps
	}
	if idx == len(stamps) {
		return nil
	}
	return append([]time.Time(nil), stamps[idx:]...)
}
