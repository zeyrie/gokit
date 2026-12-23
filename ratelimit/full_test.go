package ratelimit_test

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeyrie/crowzex/pkg/clock"
	"github.com/zeyrie/crowzex/pkg/ratelimit"
)

// slowRefill keeps a used key tracked for ten hours, so a limiter that is full stays full during a test.
var slowRefill = ratelimit.Limit{Events: 1, Per: 10 * time.Hour, Burst: 1}

// newFullLimiter returns a limiter whose only slot is taken by the key "known", which has used up its limit.
func newFullLimiter(t *testing.T, opts ...ratelimit.Option) (*ratelimit.Limiter, *clock.Fake) {
	t.Helper()
	l, c := newLimiter(t, slowRefill, append(opts, ratelimit.WithMaxKeys(1))...)
	expectAllowed(t, l, "known", 1)
	return l, c
}

func expectReports(t *testing.T, got []int, want ...int) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("reports = %v, want %v", got, want)
	}
}

func TestFullLimiterIsReported(t *testing.T) {
	var reports []int
	l, c := newFullLimiter(t, ratelimit.OnFull(func(refused int) { reports = append(reports, refused) }))
	refuseNewKeys := func(n int) {
		for i := range n {
			if allowed, _ := l.Allow(fmt.Sprint("new", i)); allowed {
				t.Fatal("unknown key was allowed, want the limiter full")
			}
		}
	}

	refuseNewKeys(1)
	expectReports(t, reports, 1) // at once

	refuseNewKeys(5)
	c.Advance(ratelimit.FullReportInterval - time.Microsecond)
	refuseNewKeys(5)
	expectReports(t, reports, 1) // throttled

	c.Advance(time.Microsecond)
	refuseNewKeys(3)
	expectReports(t, reports, 1, 11) // ten throttled and the one that triggered the report

	// The two left over are reported by the next call after the interval, even one for a known key.
	c.Advance(ratelimit.FullReportInterval)
	l.Allow("known")
	expectReports(t, reports, 1, 11, 2)

	// Nothing new to report.
	c.Advance(ratelimit.FullReportInterval)
	l.Allow("known")
	expectReports(t, reports, 1, 11, 2)

	// After a quiet period the next refusal is reported at once again.
	refuseNewKeys(1)
	expectReports(t, reports, 1, 11, 2, 1)
}

func TestFullReportsContinueAfterClockStepsBack(t *testing.T) {
	var reports []int
	l, c := newFullLimiter(t, ratelimit.OnFull(func(refused int) { reports = append(reports, refused) }))
	l.Allow("new")
	c.Advance(-time.Hour)
	l.Allow("new")
	l.Allow("new")
	expectReports(t, reports, 1, 1)
}

func TestOrdinaryRefusalsAreNotReported(t *testing.T) {
	var reports []int
	l, c := newFullLimiter(t, ratelimit.OnFull(func(refused int) { reports = append(reports, refused) }))
	for range 3 {
		if allowed, _ := l.Allow("known"); allowed {
			t.Fatal("known key was allowed, want its limit used up")
		}
		c.Advance(ratelimit.FullReportInterval)
	}
	expectReports(t, reports)
}

func TestFullReportCanUseTheLimiter(t *testing.T) {
	var l *ratelimit.Limiter
	var reports []int
	l, _ = newFullLimiter(t, ratelimit.OnFull(func(refused int) {
		reports = append(reports, refused)
		l.Allow("from the report")
	}))
	l.Allow("new")
	expectReports(t, reports, 1)
}

func TestSlowFullReportDoesNotBlockOthers(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	l, _ := newFullLimiter(t, ratelimit.OnFull(func(int) {
		close(started)
		<-release
	}))

	var wg sync.WaitGroup
	wg.Go(func() { l.Allow("new") })
	<-started
	l.Allow("known") // would deadlock if the report held the lock
	l.Allow("other")
	close(release)
	wg.Wait()
}

func TestFullLimiterWithoutReport(t *testing.T) {
	for name, opts := range map[string][]ratelimit.Option{
		"not set": nil,
		"nil":     {ratelimit.OnFull(nil)},
	} {
		t.Run(name, func(t *testing.T) {
			l, _ := newFullLimiter(t, opts...)
			expectRefused(t, l, "new", slowRefill.Per)
		})
	}
}

func TestConcurrentFullReportsCountEveryRefusal(t *testing.T) {
	const workers, attempts = 8, 500
	var reported, calls atomic.Int64
	l, c := newFullLimiter(t, ratelimit.OnFull(func(refused int) {
		reported.Add(int64(refused))
		calls.Add(1)
	}))

	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range attempts {
				l.Allow("new")
				c.Advance(time.Second)
			}
		})
	}
	wg.Wait()
	c.Advance(ratelimit.FullReportInterval)
	l.Allow("known") // reports what is left

	if got := reported.Load(); got != workers*attempts {
		t.Errorf("reported %d refusals, want %d", got, workers*attempts)
	}
	elapsed := workers * attempts * time.Second
	if got, limit := calls.Load(), int64(elapsed/ratelimit.FullReportInterval)+2; got > limit {
		t.Errorf("%d reports in %v, want at most %d", got, elapsed, limit)
	}
}
