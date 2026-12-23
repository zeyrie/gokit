package ratelimit_test

import (
	"fmt"
	"time"

	"github.com/zeyrie/crowzex/pkg/clock"
	"github.com/zeyrie/crowzex/pkg/ratelimit"
)

func Example() {
	c := clock.NewFake(time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)) // clock.System{} in production
	limiter, err := ratelimit.New(ratelimit.Limit{Events: 30, Per: time.Hour, Burst: 2}, c)
	if err != nil {
		fmt.Println(err)
		return
	}

	attempt := func() {
		allowed, retryAfter := limiter.Allow("203.0.113.7")
		fmt.Println(allowed, retryAfter.Round(time.Second))
	}
	attempt()
	attempt()
	attempt()
	c.Advance(2 * time.Minute)
	attempt()
	// Output:
	// true 0s
	// true 0s
	// false 2m0s
	// true 0s
}
