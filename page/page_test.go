package page_test

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zeyrie/crowzex/pkg/page"
)

type key struct {
	At time.Time `json:"at"`
	ID int64     `json:"id"`
}

var secret = bytes.Repeat([]byte{7}, page.MinKeySize)

func codec[K any](t *testing.T, list string) *page.Codec[K] {
	t.Helper()
	c, err := page.NewCodec[K](secret, list)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCursorsComeBackAsTheirKey(t *testing.T) {
	c := codec[key](t, "events")
	want := key{At: time.Date(2026, 12, 24, 9, 0, 0, 123456000, time.UTC), ID: 42}
	cursor, err := c.Encode(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Decode(cursor)
	if err != nil || !got.At.Equal(want.At) || got.ID != want.ID {
		t.Errorf("Decode = %+v, %v", got, err)
	}
}

func TestOnlyCursorsOfTheSameCodecAreValid(t *testing.T) {
	c := codec[key](t, "events")
	cursor, err := c.Encode(key{ID: 1})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(cursor)
	changed := bytes.Clone(raw)
	changed[len(changed)-2] ^= 1 // another ID, with the old MAC
	unsigned := base64.RawURLEncoding.EncodeToString(raw[32:])
	otherList, _ := codec[key](t, "accounts").Encode(key{ID: 1})
	otherKey, _ := page.NewCodec[key](bytes.Repeat([]byte{8}, page.MinKeySize), "events")
	fromOtherKey, _ := otherKey.Encode(key{ID: 1})
	opaque, _ := c.Opaque(key{ID: 1})
	for name, cursor := range map[string]string{
		"empty":        "",
		"not base64":   "not base64!",
		"unsigned":     unsigned,
		"changed":      base64.RawURLEncoding.EncodeToString(changed),
		"other list":   otherList,
		"other key":    fromOtherKey,
		"an opaque ID": opaque,
		"twice":        cursor + cursor,
		"cut":          cursor[:len(cursor)-1],
		"only the MAC": base64.RawURLEncoding.EncodeToString(raw[:32]),
	} {
		if _, err := c.Decode(cursor); !errors.Is(err, page.ErrInvalidCursor) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestOpaqueIDsRevealNothing(t *testing.T) {
	c := codec[int64](t, "events")
	a, _ := c.Opaque(12345)
	again, _ := c.Opaque(12345)
	b, _ := c.Opaque(12346)
	other, _ := codec[int64](t, "accounts").Opaque(12345)
	if a != again || a == b || a == other || len(a) != 22 || strings.Contains(a, "12345") {
		t.Errorf("opaque IDs %q %q %q %q", a, again, b, other)
	}
}

func TestNewCodecNeedsAKeyAndAName(t *testing.T) {
	if _, err := page.NewCodec[int](secret[:31], "events"); err == nil {
		t.Error("a short key")
	}
	if _, err := page.NewCodec[int](secret, ""); err == nil {
		t.Error("no name")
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
	c := codec[int](t, "numbers")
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
		items, next, err := page.Cut(c, rows, 2, func(n int) int { return n })
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, items...)
		if next == "" {
			break
		}
		if after, err = c.Decode(next); err != nil {
			t.Fatal(err)
		}
		all = append([]int{after + 100}, all...) // a new item at the top changes nothing for the next page
	}
	if !slices.Equal(seen, []int{9, 8, 7, 6, 5, 4, 3, 2, 1}) {
		t.Errorf("seen = %v", seen)
	}
}

func TestCutRefusesEmptyPages(t *testing.T) {
	if _, _, err := page.Cut(codec[int](t, "numbers"), []int{1}, 0, func(n int) int { return n }); err == nil {
		t.Error("a page of no items")
	}
}

func Example() {
	key := bytes.Repeat([]byte{1}, page.MinKeySize) // a secret in real use
	names, _ := page.NewCodec[string](key, "names")
	rows := []string{"c", "b", "a"} // a list asked for 2+1 items
	items, next, _ := page.Cut(names, rows, 2, func(s string) string { return s })
	after, _ := names.Decode(next)
	fmt.Println(items, after)
	// Output: [c b] b
}
