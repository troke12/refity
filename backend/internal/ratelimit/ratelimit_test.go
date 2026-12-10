package ratelimit

import (
	"testing"
	"time"
)

func TestLimiterAllowsUpToMaxWithinWindow(t *testing.T) {
	now := time.Unix(1000, 0)
	l := New(3, time.Minute)
	l.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if !l.Allow("a") {
			t.Fatalf("attempt %d refused", i)
		}
		l.Record("a")
	}
	if l.Allow("a") {
		t.Fatal("4th attempt allowed")
	}
	if !l.Allow("b") {
		t.Fatal("another key is affected")
	}
	now = now.Add(time.Minute + time.Second)
	if !l.Allow("a") {
		t.Fatal("still refused after the window")
	}
}

// Keys whose failures have expired are dropped, so the map cannot grow for the life of the process.
func TestLimiterForgetsExpiredKeys(t *testing.T) {
	now := time.Unix(1000, 0)
	l := New(3, time.Minute)
	l.now = func() time.Time { return now }
	for i := 0; i < 1000; i++ {
		l.Record(string(rune('a' + i%26)) + time.Duration(i).String())
	}
	if l.Len() != 1000 {
		t.Fatalf("tracked %d keys, want 1000", l.Len())
	}
	now = now.Add(2 * time.Minute)
	l.Allow("someone-else")
	if l.Len() != 0 {
		t.Fatalf("%d expired keys survived the sweep", l.Len())
	}
}
