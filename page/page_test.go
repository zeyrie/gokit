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
	changed[len(changed)/2] ^= 1
	otherList, _ := codec[key](t, "accounts").Encode(key{ID: 1})
	otherKey, _ := page.NewCodec[key](bytes.Repeat([]byte{8}, page.MinKeySize), "events")
	fromOtherKey, _ := otherKey.Encode(key{ID: 1})
	opaque, _ := c.Opaque(key{ID: 1})
	plain := base64.RawURLEncoding.EncodeToString([]byte(`{"at":"2026-12-24T09:00:00Z","id":1}`))
	for name, cursor := range map[string]string{
		"empty":        "",
		"not base64":   "not base64!",
		"plain JSON":   plain,
		"changed":      base64.RawURLEncoding.EncodeToString(changed),
		"other list":   otherList,
		"other key":    fromOtherKey,
		"an opaque ID": opaque,
		"twice":        cursor + cursor,
		"cut":          cursor[:len(cursor)-1],
	} {
		if _, err := c.Decode(cursor); !errors.Is(err, page.ErrInvalidCursor) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestCursorsRevealNothing(t *testing.T) {
	c := codec[key](t, "events")
	k := key{At: time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC), ID: 987654321}
	first, _ := c.Encode(k)
	second, _ := c.Encode(k)
	if first == second {
		t.Error("the same key gave the same cursor")
	}
	for _, cursor := range []string{first, second} {
		raw, _ := base64.RawURLEncoding.DecodeString(cursor)
		for _, secret := range []string{"987654321", "2026", `"id"`} {
			if strings.Contains(string(raw), secret) || strings.Contains(cursor, secret) {
				t.Errorf("a cursor shows %q", secret)
			}
		}
		if got, err := c.Decode(cursor); err != nil || got.ID != k.ID || !got.At.Equal(k.At) {
			t.Errorf("Decode = %+v, %v", got, err)
		}
	}
}

func TestSealer(t *testing.T) {
	s, err := page.NewSealer(bytes.Repeat([]byte{3}, page.SealKeySize))
	if err != nil {
		t.Fatal(err)
	}
	sealed := s.Seal([]byte("position 42"), []byte("live"))
	if got, err := s.Open(sealed, []byte("live")); err != nil || string(got) != "position 42" {
		t.Errorf("Open = %q, %v", got, err)
	}
	if _, err := s.Open(sealed, []byte("audit")); !errors.Is(err, page.ErrNotSealed) {
		t.Errorf("other additional data: %v", err)
	}
	for _, size := range []int{16, 31, 33, 64} {
		if _, err := page.NewSealer(make([]byte, size)); err == nil {
			t.Errorf("a key of %d bytes", size)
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
	after, _ := names.Decode(next) // next is sealed: only names can read it
	fmt.Println(items, after)
	// Output: [c b] b
}

func ExampleSealer() {
	sealer, _ := page.NewSealer(bytes.Repeat([]byte{2}, page.SealKeySize)) // a secret in real use
	token := sealer.Seal([]byte("anything"), []byte("one use"))
	opened, _ := sealer.Open(token, []byte("one use"))
	_, refused := sealer.Open(token, []byte("another use"))
	fmt.Println(string(opened), refused)
	// Output: anything page: not sealed by this key for this use
}

func TestAKeyringGivesEachListItsOwnCursors(t *testing.T) {
	ring, err := page.NewKeyring(secret)
	if err != nil {
		t.Fatal(err)
	}
	cursor, err := page.For[key](ring, "tokens").Encode(key{ID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := page.For[key](ring, "tokens").Decode(cursor); err != nil || got.ID != 1 {
		t.Errorf("the same list: %+v, %v", got, err)
	}
	if _, err := page.For[key](ring, "agents").Decode(cursor); !errors.Is(err, page.ErrInvalidCursor) {
		t.Errorf("another list: %v", err)
	}
	if _, err := page.NewKeyring(secret[:page.MinKeySize-1]); err == nil {
		t.Error("a short key")
	}
}

func TestACodecWithoutAKeyWorksForNothing(t *testing.T) {
	for name, c := range map[string]*page.Codec[key]{
		"no key":  page.For[key](page.Keyring{}, "tokens"),
		"no name": page.For[key](func() page.Keyring { r, _ := page.NewKeyring(secret); return r }(), ""),
	} {
		if _, err := c.Encode(key{ID: 1}); err == nil {
			t.Errorf("%s: a cursor", name)
		}
		if _, err := c.Opaque(key{ID: 1}); err == nil {
			t.Errorf("%s: an opaque ID", name)
		}
		if _, err := c.Decode("x"); !errors.Is(err, page.ErrInvalidCursor) {
			t.Errorf("%s: Decode = %v", name, err)
		}
	}
}
