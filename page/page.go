// Package page splits long lists into pages, with keyset pagination and opaque cursors.
//
// A list is sorted by a key that is unique for each item, such as a time and an ID. A page holds the items after the
// key of the previous page's last item, so items added or removed meanwhile never shift the next page: nothing is shown
// twice or skipped. The cursor is that key, encoded as text that clients pass back without looking into it.
//
// Cursors are signed with HMAC-SHA256, and a Codec refuses every cursor that it didn't make itself. Clients can't
// make up keys, such as IDs that they would otherwise use to probe what exists, and a cursor of one list never works
// for another. Signing doesn't hide the key: whoever decodes a cursor can read it, so keys that must stay secret don't
// belong in one.
//
// A list asks for one item more than the page holds and lets Cut decide whether there is a next page:
//
//	after, err := codec.Decode(cursor) // only if the client sent a cursor
//	rows := query(after, size+1)
//	items, next, err := page.Cut(codec, rows, size, keyOf)
package page

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
)

// ErrInvalidCursor is returned for a cursor that the Codec didn't make.
var ErrInvalidCursor = errors.New("page: invalid cursor")

// MinKeySize is the shortest secret key that NewCodec takes, in bytes.
const MinKeySize = 32

// tagSize is the length in bytes of an Opaque text, before it is encoded.
const tagSize = 16

// Uses of the MAC, so that a cursor can't be passed off as an opaque ID or the other way round.
const (
	useCursor = "cursor"
	useOpaque = "opaque"
)

// Codec makes and reads the cursors of one list, whose items are sorted by keys of type K.
type Codec[K any] struct {
	key  []byte
	list string
}

// NewCodec returns a Codec for the list with this name, which tells it apart from other lists that share the key.
// The key is a secret of at least MinKeySize bytes.
func NewCodec[K any](key []byte, list string) (*Codec[K], error) {
	if len(key) < MinKeySize {
		return nil, fmt.Errorf("page: the key must be at least %d bytes, not %d", MinKeySize, len(key))
	}
	if list == "" {
		return nil, errors.New("page: the list needs a name")
	}
	return &Codec[K]{key: bytes.Clone(key), list: list}, nil
}

// Encode returns the cursor that stands for key: the key and its MAC.
func (c *Codec[K]) Encode(key K) (string, error) {
	payload, err := json.Marshal(key)
	if err != nil {
		return "", fmt.Errorf("page: encode cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(append(c.mac(useCursor, payload), payload...)), nil
}

// Decode returns the key of a cursor that this Codec made, or ErrInvalidCursor for any other text.
func (c *Codec[K]) Decode(cursor string) (K, error) {
	var key K
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(b) <= sha256.Size {
		return key, ErrInvalidCursor
	}
	tag, payload := b[:sha256.Size], b[sha256.Size:]
	if !hmac.Equal(tag, c.mac(useCursor, payload)) {
		return key, ErrInvalidCursor
	}
	d := json.NewDecoder(bytes.NewReader(payload))
	d.DisallowUnknownFields()
	if err := d.Decode(&key); err != nil || d.More() {
		return key, ErrInvalidCursor
	}
	return key, nil
}

// Opaque returns a short text that stands for key and reveals nothing about it, such as an ID for an item that its
// list may not show. Equal keys give equal texts, and different keys different ones, for all practical purposes.
func (c *Codec[K]) Opaque(key K) (string, error) {
	payload, err := json.Marshal(key)
	if err != nil {
		return "", fmt.Errorf("page: encode opaque ID: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(c.mac(useOpaque, payload)[:tagSize]), nil
}

// mac authenticates payload for one use in this list. The list's name and the use are length-prefixed, so no two
// combinations sign the same bytes.
func (c *Codec[K]) mac(use string, payload []byte) []byte {
	h := hmac.New(sha256.New, c.key)
	for _, part := range []string{c.list, use} {
		_, _ = fmt.Fprintf(h, "%d:%s", len(part), part)
	}
	_, _ = h.Write(payload)
	return h.Sum(nil)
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
func Cut[T, K any](c *Codec[K], items []T, size int, keyOf func(T) K) (page []T, next string, err error) {
	if size < 1 {
		return nil, "", fmt.Errorf("page: a page holds at least one item, not %d", size)
	}
	if len(items) <= size {
		return items, "", nil
	}
	page = items[:size]
	next, err = c.Encode(keyOf(page[size-1]))
	if err != nil {
		return nil, "", err
	}
	return page, next, nil
}
