// Package page splits long lists into pages, with keyset pagination and opaque cursors.
//
// A list is sorted by a key that is unique for each item, such as a time and an ID. A page holds the items after the
// key of the previous page's last item, so items added or removed meanwhile never shift the next page: nothing is shown
// twice or skipped. The cursor is that key, encoded as text that clients pass back without looking into it.
//
// A list asks for one item more than the page holds and lets Cut decide whether there is a next page:
//
//	after, err := page.Decode[key](cursor) // only if the client sent a cursor
//	rows := query(after, size+1)
//	items, next, err := page.Cut(rows, size, keyOf)
//
// A cursor isn't signed: a made-up one only skips to another place in a list that its sender may read anyway.
package page

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
)

// ErrInvalidCursor is returned for a cursor that this package didn't make for the same kind of key.
var ErrInvalidCursor = errors.New("page: invalid cursor")

// Encode returns the cursor that stands for key.
func Encode[K any](key K) (string, error) {
	b, err := json.Marshal(key)
	if err != nil {
		return "", fmt.Errorf("page: encode cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Decode returns the key of a cursor made by Encode for the same type K. Any other text is ErrInvalidCursor.
func Decode[K any](cursor string) (K, error) {
	var key K
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return key, ErrInvalidCursor
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&key); err != nil || d.More() {
		return key, ErrInvalidCursor
	}
	return key, nil
}

// Size returns how many items a page holds: fallback if asked is zero or less, otherwise asked, but at most limit.
func Size(asked, fallback, limit int) int {
	if asked <= 0 {
		return min(fallback, limit)
	}
	return min(asked, limit)
}

// Cut returns the first size items, and the cursor of the next page if items has more. A list asks for size+1 items to
// know that. The cursor is empty on the last page. size must be at least 1.
func Cut[T, K any](items []T, size int, keyOf func(T) K) (page []T, next string, err error) {
	if size < 1 {
		return nil, "", fmt.Errorf("page: a page holds at least one item, not %d", size)
	}
	if len(items) <= size {
		return items, "", nil
	}
	page = items[:size]
	next, err = Encode(keyOf(page[size-1]))
	if err != nil {
		return nil, "", err
	}
	return page, next, nil
}
