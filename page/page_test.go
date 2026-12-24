package page_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/zeyrie/crowzex/pkg/page"
)

type key struct {
	At time.Time `json:"at"`
	ID int64     `json:"id"`
}

func TestCursorsComeBackAsTheirKey(t *testing.T) {
	want := key{At: time.Date(2026, 12, 24, 9, 0, 0, 123456000, time.UTC), ID: 42}
	cursor, err := page.Encode(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := page.Decode[key](cursor)
	if err != nil || !got.At.Equal(want.At) || got.ID != want.ID {
		t.Errorf("Decode = %+v, %v", got, err)
	}
}

func TestMadeUpCursorsAreInvalid(t *testing.T) {
	other, err := page.Encode(map[string]int{"unknown": 1})
	if err != nil {
		t.Fatal(err)
	}
	twice, err := page.Encode(key{ID: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, cursor := range []string{"", "not base64!", "bnVsbA", other, twice + twice, "eyJpZCI6InRleHQifQ"} {
		if _, err := page.Decode[key](cursor); !errors.Is(err, page.ErrInvalidCursor) {
			t.Errorf("%q: err = %v", cursor, err)
		}
	}
}

func TestSize(t *testing.T) {
	for _, tt := range []struct{ asked, want int }{{0, 50}, {-1, 50}, {1, 1}, {100, 100}, {101, 100}} {
		if got := page.Size(tt.asked, 50, 100); got != tt.want {
			t.Errorf("Size(%d) = %d, want %d", tt.asked, got, tt.want)
		}
	}
}

func TestWalkingThroughPagesShowsEveryItemOnce(t *testing.T) {
	all := []int{9, 8, 7, 6, 5, 4, 3, 2, 1} // newest first
	var seen []int
	after := 10
	for range len(all) {
		var rows []int
		for _, n := range all {
			if n < after && len(rows) < 3 {
				rows = append(rows, n)
			}
		}
		items, next, err := page.Cut(rows, 2, func(n int) int { return n })
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, items...)
		if next == "" {
			break
		}
		if after, err = page.Decode[int](next); err != nil {
			t.Fatal(err)
		}
		all = append([]int{after + 100}, all...) // a new item at the top changes nothing for the next page
	}
	if !slices.Equal(seen, []int{9, 8, 7, 6, 5, 4, 3, 2, 1}) {
		t.Errorf("seen = %v", seen)
	}
}

func TestCutRefusesEmptyPages(t *testing.T) {
	if _, _, err := page.Cut([]int{1}, 0, func(n int) int { return n }); err == nil {
		t.Error("a page of no items")
	}
}

func Example() {
	rows := []string{"c", "b", "a"} // a list asked for 2+1 items
	items, next, _ := page.Cut(rows, 2, func(s string) string { return s })
	after, _ := page.Decode[string](next)
	fmt.Println(items, after)
	// Output: [c b] b
}
