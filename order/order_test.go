package order_test

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/zeyrie/gokit/order"
)

var (
	largestInteger  = "z" + strings.Repeat("z", 26)
	smallestInteger = "A" + strings.Repeat("0", 26) // sorts before every key, so it isn't one
)

func TestBetweenSortsBetween(t *testing.T) {
	tests := []struct{ before, after string }{
		{"", ""}, {"a0", ""}, {"", "a0"}, {"a0", "a1"}, {"a0", "a0V"}, {"a0V", "a1"}, {"az", ""}, {"b00", ""},
		{"", "Zz"}, {"Zz", "a0"}, {"Zz", "a0V"}, {"a0", "b00"}, {"az", "b00"}, {"azV", "b00"}, {"a0", "a01"},
		{"a0Az", "a0B"}, {"a0A", "a0B01"}, {"", "a01"}, {"Y00", ""}, {"", "Y00"},
		{largestInteger, ""}, {largestInteger + "zz", ""}, {"", smallestInteger + "V"}, {"", smallestInteger + "01"},
		{"", "b00V"}, {"Zz", "b00"},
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

func TestKeys(t *testing.T) {
	tests := []struct{ before, after, want string }{
		{"", "", "a0"},
		{"a0", "", "a1"},
		{"az", "", "b00"},
		{"", "a0", "Zz"},
		{"", "Z0", "Yzz"},
		{"a0", "a1", "a0V"},
		{"a0", "b00", "a1"},
		{"Zz", "a0", "ZzV"},
		{"", "a0V", "a0"},
		{"", smallestInteger[:26] + "1", smallestInteger + "V"}, // the smallest integer isn't a key, so it gets a fraction
	}
	for _, tt := range tests {
		if got, err := order.Between(tt.before, tt.after); err != nil || got != tt.want {
			t.Errorf("Between(%q, %q) = %q, %v; want %q", tt.before, tt.after, got, err, tt.want)
		}
	}
}

func TestRefusesWhatItDidntGiveOut(t *testing.T) {
	for _, tt := range []struct{ before, after string }{
		{"a1", "a0"}, {"a0", "a0"}, {"a00", ""}, {"a0V0", ""}, {"", "a-b"}, {"é", ""}, {"a", ""}, {"b0", ""},
		{"0", ""}, {"", "A0"}, {smallestInteger, ""}, {"", smallestInteger}, {"a0", "Zz"}, {"a0 ", ""},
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
	for range 5000 {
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
		if err := order.Validate(key); err != nil {
			t.Fatal(err)
		}
		list = slices.Insert(list, at, key)
	}
	if !slices.IsSorted(list) {
		t.Fatal("the keys don't sort like the list")
	}
	if longest := longest(list); longest > 20 {
		t.Errorf("a key has %d characters", longest)
	}
}

// TestGrowth checks how long keys get when a list grows at its ends or at one place.
func TestGrowth(t *testing.T) {
	tests := []struct {
		name  string
		count int
		max   int
		next  func(previous, fixed string) (before, after string)
	}{
		{"appending", 10_000, 4, func(previous, _ string) (string, string) { return previous, "" }},
		{"prepending", 10_000, 4, func(previous, _ string) (string, string) { return "", previous }},
		{"inserting at one place", 1_000, 170, func(previous, fixed string) (string, string) { return fixed, previous }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fixed, _ := order.Between("", "")
			previous, _ := order.Between(fixed, "")
			keys := []string{fixed, previous}
			for range tt.count {
				before, after := tt.next(previous, fixed)
				key, err := order.Between(before, after)
				if err != nil {
					t.Fatal(err)
				}
				keys = append(keys, key)
				previous = key
			}
			if got := longest(keys); got > tt.max {
				t.Errorf("after %d keys, a key has %d characters, want at most %d", tt.count, got, tt.max)
			}
		})
	}
}

// TestEndsOfTheIntegers checks that keys go on with fractions past the largest and before the smallest integer.
func TestEndsOfTheIntegers(t *testing.T) {
	key := largestInteger
	for range 100 {
		next, err := order.Between(key, "")
		if err != nil || next <= key {
			t.Fatalf("Between(%q, \"\") = %q, %v", key, next, err)
		}
		key = next
	}
	key = smallestInteger + "V"
	for range 100 {
		previous, err := order.Between("", key)
		if err != nil || previous >= key || previous <= smallestInteger {
			t.Fatalf("Between(\"\", %q) = %q, %v", key, previous, err)
		}
		key = previous
	}
}

// FuzzBetween checks that any input gives either ErrInvalid or a valid key strictly between the two, and never panics.
func FuzzBetween(f *testing.F) {
	for _, seed := range [][2]string{
		{"", ""}, {"a0", ""}, {"", "a0"}, {"a0", "a0V"}, {"", "a01"}, {"a0Az", "a0B"}, {"a00", ""}, {"a1", "a0"},
		{"az", "b00"}, {"Zz", "a0"}, {"Y00", "Zz"}, {largestInteger, ""}, {"", smallestInteger + "V"},
		{largestInteger[:26] + "y", largestInteger},
	} {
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
		// The new key has room on both sides.
		for _, pair := range [][2]string{{before, got}, {got, after}} {
			if _, err := order.Between(pair[0], pair[1]); err != nil {
				t.Fatalf("Between(%q, %q) after %q: %v", pair[0], pair[1], got, err)
			}
		}
	})
}

func longest(keys []string) int {
	return len(slices.MaxFunc(keys, func(a, b string) int { return len(a) - len(b) }))
}
