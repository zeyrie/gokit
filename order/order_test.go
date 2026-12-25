package order_test

import (
	"errors"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/zeyrie/gokit/order"
)

func TestBetweenSortsBetween(t *testing.T) {
	tests := []struct{ before, after string }{
		{"", ""}, {"V", ""}, {"", "V"}, {"V", "W"}, {"V", "V1"}, {"z", ""}, {"zz", ""}, {"", "01"}, {"0001", "0002"},
		{"Az", "B"}, {"A", "B01"},
	}
	for _, tt := range tests {
		got, err := order.Between(tt.before, tt.after)
		if err != nil {
			t.Fatalf("Between(%q, %q): %v", tt.before, tt.after, err)
		}
		if order.Validate(got) != nil || got <= tt.before || (tt.after != "" && got >= tt.after) {
			t.Errorf("Between(%q, %q) = %q", tt.before, tt.after, got)
		}
	}
}

func TestRefusesWhatItDidntGiveOut(t *testing.T) {
	for _, tt := range []struct{ before, after string }{
		{"B", "A"}, {"A", "A"}, {"A0", ""}, {"", "a-b"}, {"é", ""},
	} {
		if _, err := order.Between(tt.before, tt.after); !errors.Is(err, order.ErrInvalid) {
			t.Errorf("Between(%q, %q): %v, want ErrInvalid", tt.before, tt.after, err)
		}
	}
}

// TestManyMovesKeepTheOrder puts items at random places, as people dragging them would, and checks that the keys always
// sort like the list and stay short.
func TestManyMovesKeepTheOrder(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a repeatable test, not a secret
	var list []string
	for range 2000 {
		at := random.IntN(len(list) + 1)
		before, after := "", ""
		if at > 0 {
			before = list[at-1]
		}
		if at < len(list) {
			after = list[at]
		}
		key, err := order.Between(before, after)
		if err != nil {
			t.Fatal(err)
		}
		list = slices.Insert(list, at, key)
	}
	if !slices.IsSorted(list) {
		t.Fatal("the keys don't sort like the list")
	}
	if longest := slices.MaxFunc(list, func(a, b string) int { return len(a) - len(b) }); len(longest) > 40 {
		t.Errorf("a key has %d characters", len(longest))
	}
}

func TestAppendingGrowsSlowly(t *testing.T) {
	key := ""
	for range 300 {
		next, err := order.Between(key, "")
		if err != nil {
			t.Fatal(err)
		}
		key = next
	}
	if len(key) > 60 {
		t.Errorf("after 300 appends a key has %d characters", len(key))
	}
}

// FuzzBetween checks that any input gives either ErrInvalid or a valid key strictly between the two, and never panics.
func FuzzBetween(f *testing.F) {
	for _, seed := range [][2]string{{"", ""}, {"V", ""}, {"", "V"}, {"V", "V1"}, {"", "01"}, {"Az", "B"}, {"A0", ""}, {"B", "A"}} {
		f.Add(seed[0], seed[1])
	}
	f.Fuzz(func(t *testing.T, before, after string) {
		got, err := order.Between(before, after)
		if err != nil {
			if !errors.Is(err, order.ErrInvalid) {
				t.Fatalf("Between(%q, %q): %v, want ErrInvalid", before, after, err)
			}
			return
		}
		if order.Validate(got) != nil || got <= before || (after != "" && got >= after) {
			t.Fatalf("Between(%q, %q) = %q", before, after, got)
		}
	})
}
