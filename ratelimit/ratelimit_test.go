package ratelimit_test

import (
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeyrie/crowzex/pkg/clock"
	"github.com/zeyrie/crowzex/pkg/ratelimit"
)

// perMinute refills one token a minute, up to three.
var perMinute = ratelimit.Limit{Events: 60, Per: time.Hour, Burst: 3}

func newLimiter(t *testing.T, limit ratelimit.Limit, opts ...ratelimit.Option) (*ratelimit.Limiter, *clock.Fake) {
	t.Helper()
	c := clock.NewFake(time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC))
	l, err := ratelimit.New(limit, c, opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return l, c
}

func expectAllowed(t *testing.T, l *ratelimit.Limiter, key string, times int) {
	t.Helper()
	for i := range times {
		if allowed, retryAfter := l.Allow(key); !allowed || retryAfter != 0 {
			t.Fatalf("event %d for %q: got (%v, %v), want (true, 0s)", i+1, key, allowed, retryAfter)
		}
	}
}

// expectRefused checks the wait to within a microsecond, the resolution of clock.System, and returns it.
func expectRefused(t *testing.T, l *ratelimit.Limiter, key string, want time.Duration) time.Duration {
	t.Helper()
	allowed, retryAfter := l.Allow(key)
	if allowed {
		t.Fatalf("event for %q was allowed, want it refused", key)
	}
	if diff := (retryAfter - want).Abs(); diff > time.Microsecond {
		t.Fatalf("retry after for %q = %v, want %v", key, retryAfter, want)
	}
	return retryAfter
}

func TestBurstThenRefuse(t *testing.T) {
	l, _ := newLimiter(t, perMinute)
	expectAllowed(t, l, "a", 3)
	expectRefused(t, l, "a", time.Minute)
}

func TestRefill(t *testing.T) {
	l, c := newLimiter(t, perMinute)
	expectAllowed(t, l, "a", 3)

	c.Advance(2 * time.Minute)
	expectAllowed(t, l, "a", 2)
	expectRefused(t, l, "a", time.Minute)

	c.Advance(24 * time.Hour)
	expectAllowed(t, l, "a", 3)
	expectRefused(t, l, "a", time.Minute)
}

func TestKeysAreIndependent(t *testing.T) {
	l, _ := newLimiter(t, perMinute)
	expectAllowed(t, l, "a", 3)
	expectRefused(t, l, "a", time.Minute)
	expectAllowed(t, l, "b", 3)
}

func TestRetryAfterIsExact(t *testing.T) {
	limits := []ratelimit.Limit{
		perMinute,
		{Events: 30, Per: time.Hour, Burst: 10},
		{Events: 7, Per: time.Hour, Burst: 1},
		{Events: 1000, Per: time.Second, Burst: 5},
		{Events: 1, Per: 30 * 24 * time.Hour, Burst: 2},
	}
	for _, limit := range limits {
		t.Run(fmt.Sprintf("%d per %v", limit.Events, limit.Per), func(t *testing.T) {
			l, c := newLimiter(t, limit)
			interval := limit.Per / time.Duration(limit.Events)
			expectAllowed(t, l, "a", limit.Burst)

			c.Advance(interval / 4)
			retryAfter := expectRefused(t, l, "a", interval-interval/4)

			c.Advance(retryAfter - time.Microsecond)
			expectRefused(t, l, "a", time.Microsecond)
			c.Advance(time.Microsecond)
			expectAllowed(t, l, "a", 1)
		})
	}
}

func TestRefusedEventsUseNoCapacity(t *testing.T) {
	l, c := newLimiter(t, perMinute)
	expectAllowed(t, l, "a", 3)
	for i := range 59 {
		expectRefused(t, l, "a", time.Minute-time.Duration(i)*time.Second)
		c.Advance(time.Second)
	}
	c.Advance(time.Second)
	expectAllowed(t, l, "a", 1)
	expectRefused(t, l, "a", time.Minute)
}

func TestClockSteppingBackKeepsRefilling(t *testing.T) {
	l, c := newLimiter(t, perMinute)
	expectAllowed(t, l, "a", 3)

	c.Advance(-time.Hour)
	expectRefused(t, l, "a", time.Minute)
	c.Advance(time.Minute)
	expectAllowed(t, l, "a", 1)
	expectRefused(t, l, "a", time.Minute)
}

func TestIdleKeysAreForgotten(t *testing.T) {
	l, c := newLimiter(t, perMinute)
	for i := range 100 {
		expectAllowed(t, l, fmt.Sprint(i), 1)
	}
	if got := l.TrackedKeys(); got != 100 {
		t.Fatalf("tracked keys = %d, want 100", got)
	}

	c.Advance(time.Minute)
	for range 100 {
		l.Allow("busy")
	}
	if got := l.TrackedKeys(); got != 1 {
		t.Errorf("tracked keys = %d, want only the busy one", got)
	}
}

func TestKeyIsNotForgottenBeforeItsBucketIsFull(t *testing.T) {
	l, c := newLimiter(t, perMinute)
	expectAllowed(t, l, "a", 3)

	c.Advance(3*time.Minute - time.Second)
	expectAllowed(t, l, "b", 1)
	if got := l.TrackedKeys(); got != 2 {
		t.Fatalf("tracked keys = %d, want 2", got)
	}
	expectAllowed(t, l, "a", 2)
	expectRefused(t, l, "a", time.Second)
}

func TestMaxKeys(t *testing.T) {
	l, c := newLimiter(t, perMinute, ratelimit.WithMaxKeys(2))
	expectAllowed(t, l, "slow", 3)
	expectAllowed(t, l, "quick", 1)

	// Full: new keys wait for the first bucket to refill, known keys are unaffected.
	retryAfter := expectRefused(t, l, "new", time.Minute)
	expectRefused(t, l, "slow", time.Minute)
	if got := l.TrackedKeys(); got != 2 {
		t.Fatalf("tracked keys = %d, want 2", got)
	}

	// "quick" makes room; "slow" keeps its history.
	c.Advance(retryAfter)
	expectAllowed(t, l, "new", 1)
	expectAllowed(t, l, "slow", 1)
	expectRefused(t, l, "slow", time.Minute)

	// Using a known key again delays when it makes room.
	expectAllowed(t, l, "new", 2)
	expectRefused(t, l, "another", 3*time.Minute)
}

func TestManyDistinctKeysStayWithinTheCap(t *testing.T) {
	const maxKeys = 50
	l, c := newLimiter(t, perMinute, ratelimit.WithMaxKeys(maxKeys))
	for i := range 10_000 {
		l.Allow(fmt.Sprint(i))
		c.Advance(100 * time.Millisecond)
		if got := l.TrackedKeys(); got > maxKeys {
			t.Fatalf("tracked keys = %d after %d events, want at most %d", got, i+1, maxKeys)
		}
	}
}

func TestInvalidConfiguration(t *testing.T) {
	c := clock.NewFake(time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC))
	tests := []struct {
		name  string
		limit ratelimit.Limit
		clock clock.Clock
		opts  []ratelimit.Option
	}{
		{name: "zero limit", clock: c},
		{name: "no events", limit: ratelimit.Limit{Per: time.Hour, Burst: 1}, clock: c},
		{name: "negative events", limit: ratelimit.Limit{Events: -1, Per: time.Hour, Burst: 1}, clock: c},
		{name: "no period", limit: ratelimit.Limit{Events: 1, Burst: 1}, clock: c},
		{name: "negative period", limit: ratelimit.Limit{Events: 1, Per: -time.Hour, Burst: 1}, clock: c},
		{name: "no burst", limit: ratelimit.Limit{Events: 1, Per: time.Hour}, clock: c},
		{name: "refill too slow", limit: ratelimit.Limit{Events: 1, Per: time.Hour, Burst: math.MaxInt}, clock: c},
		{name: "no clock", limit: perMinute},
		{name: "no keys", limit: perMinute, clock: c, opts: []ratelimit.Option{ratelimit.WithMaxKeys(0)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if l, err := ratelimit.New(tt.limit, tt.clock, tt.opts...); err == nil || l != nil {
				t.Errorf("New = (%v, %v), want an error", l, err)
			}
		})
	}
}

func TestConcurrentUse(t *testing.T) {
	const keys, workers, attempts = 5, 20, 100
	l, _ := newLimiter(t, perMinute)

	var allowed [keys]atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for i := range attempts {
				if ok, _ := l.Allow(fmt.Sprint(i % keys)); ok {
					allowed[i%keys].Add(1)
				}
			}
		})
	}
	wg.Wait()

	for key := range allowed {
		if got := allowed[key].Load(); got != int64(perMinute.Burst) {
			t.Errorf("key %d: %d events allowed, want %d", key, got, perMinute.Burst)
		}
	}
}

func TestConcurrentUseWhileKeysAreForgotten(t *testing.T) {
	const maxKeys = 10
	l, c := newLimiter(t, perMinute, ratelimit.WithMaxKeys(maxKeys))

	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Go(func() {
			for i := range 500 {
				l.Allow(fmt.Sprint(worker, i))
				c.Advance(time.Second)
			}
		})
	}
	wg.Wait()

	if got := l.TrackedKeys(); got > maxKeys {
		t.Errorf("tracked keys = %d, want at most %d", got, maxKeys)
	}
}
