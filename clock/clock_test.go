package clock_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/zeyrie/crowzex/pkg/clock"
)

func TestSystemIsUTCMicroseconds(t *testing.T) {
	now := clock.System{}.Now()
	if now.Location() != time.UTC {
		t.Errorf("location = %v, want UTC", now.Location())
	}
	if now.Nanosecond()%1000 != 0 {
		t.Errorf("now has sub-microsecond precision: %v", now)
	}
}

func TestFake(t *testing.T) {
	start := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	c := clock.NewFake(start)

	c.Advance(90 * time.Minute)
	if want := start.Add(90 * time.Minute); !c.Now().Equal(want) {
		t.Errorf("after Advance: %v, want %v", c.Now(), want)
	}
	c.Set(start)
	if !c.Now().Equal(start) {
		t.Errorf("after Set: %v, want %v", c.Now(), start)
	}
}

func ExampleFake() {
	c := clock.NewFake(time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC))
	c.Advance(time.Hour)
	fmt.Println(c.Now().Format(time.Kitchen))
	// Output: 10:00AM
}
