// Package ratelimit counts failed attempts per key over a sliding window.
package ratelimit

import (
	"sync"
	"time"
)

// sweepEvery bounds how often a whole-map sweep runs; keys whose attempts have all expired are dropped
// so the map tracks only recently failing clients instead of growing for the life of the process.
const sweepEvery = time.Minute

// Limiter allows at most Max recorded failures per key within Window.
type Limiter struct {
	Max    int
	Window time.Duration

	mu        sync.Mutex
	attempts  map[string][]time.Time
	lastSweep time.Time
	now       func() time.Time
}

// New returns a Limiter allowing max failures per key per window.
func New(max int, window time.Duration) *Limiter {
	return &Limiter{Max: max, Window: window, attempts: map[string][]time.Time{}, now: time.Now}
}

func (l *Limiter) prune(key string, cutoff time.Time) []time.Time {
	kept := l.attempts[key][:0]
	for _, t := range l.attempts[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.attempts, key)
		return nil
	}
	l.attempts[key] = kept
	return kept
}

func (l *Limiter) sweepLocked(now time.Time) {
	if now.Sub(l.lastSweep) < sweepEvery {
		return
	}
	l.lastSweep = now
	cutoff := now.Add(-l.Window)
	for key := range l.attempts {
		l.prune(key, cutoff)
	}
}

// Allow reports whether key is still under the limit.
func (l *Limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweepLocked(now)
	return len(l.prune(key, now.Add(-l.Window))) < l.Max
}

// Record counts one failure for key.
func (l *Limiter) Record(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attempts[key] = append(l.attempts[key], l.now())
}

// Len returns the number of keys currently tracked (for tests).
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.attempts)
}
