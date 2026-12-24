// Package page splits long lists into pages, with keyset pagination and opaque cursors.
//
// A list is sorted by a key that is unique for each item, such as a time and an ID. A page holds the items after the
// key of the previous page's last item, so items added or removed meanwhile never shift the next page: nothing is shown
// twice or skipped. The cursor is that key, as text that clients pass back without looking into it.
//
// Cursors are sealed with AES-256-GCM (Sealer), with the list's name as additional data. Nobody can read the key in a
// cursor, so it may hold IDs that count everything on the server, or times; nobody can change it or make one up to probe
// what exists; and a cursor of one list is refused by every other. A Codec refuses every text that it didn't seal.
//
// A list asks for one item more than the page holds and lets Cut decide whether there is a next page:
//
//	after, err := codec.Decode(cursor) // only if the client sent a cursor
//	rows := query(after, size+1)
//	items, next, err := page.Cut(codec, rows, size, keyOf)
package page

import (
	"bytes"
	"crypto/hkdf"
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

// Purposes of the keys that a Codec derives from its own, so that sealing and Opaque never share one.
const (
	purposeSeal   = "pkg/page cursors"
	purposeOpaque = "pkg/page opaque IDs"
)

// Codec makes and reads the cursors of one list, whose items are sorted by keys of type K.
type Codec[K any] struct {
	err       error // why it can't work, for a Codec of a Keyring without a key
	sealer    *Sealer
	opaqueKey []byte
	list      []byte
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
	sealKey, err := hkdf.Key(sha256.New, key, nil, purposeSeal, SealKeySize)
	if err != nil {
		return nil, fmt.Errorf("page: %w", err)
	}
	opaqueKey, err := hkdf.Key(sha256.New, key, nil, purposeOpaque, sha256.Size)
	if err != nil {
		return nil, fmt.Errorf("page: %w", err)
	}
	sealer, err := NewSealer(sealKey)
	if err != nil {
		return nil, err
	}
	return &Codec[K]{sealer: sealer, opaqueKey: opaqueKey, list: []byte(list)}, nil
}

// Encode returns the cursor that stands for key. Encoding the same key twice gives different cursors.
func (c *Codec[K]) Encode(key K) (string, error) {
	if c.err != nil {
		return "", c.err
	}
	payload, err := json.Marshal(key)
	if err != nil {
		return "", fmt.Errorf("page: encode cursor: %w", err)
	}
	return c.sealer.Seal(payload, c.list), nil
}

// Decode returns the key of a cursor that this Codec made, or ErrInvalidCursor for any other text.
func (c *Codec[K]) Decode(cursor string) (K, error) {
	var key K
	if c.err != nil {
		return key, fmt.Errorf("%w: %w", ErrInvalidCursor, c.err)
	}
	payload, err := c.sealer.Open(cursor, c.list)
	if err != nil {
		return key, ErrInvalidCursor
	}
	d := json.NewDecoder(bytes.NewReader(payload))
	d.DisallowUnknownFields()
	if err := d.Decode(&key); err != nil || d.More() {
		return key, ErrInvalidCursor
	}
	return key, nil
}

// Opaque returns a short text that stands for key and reveals nothing about it, such as an ID for an item whose own
// ID the list may not show. Equal keys give equal texts, and different keys different ones, for all practical purposes.
func (c *Codec[K]) Opaque(key K) (string, error) {
	if c.err != nil {
		return "", c.err
	}
	payload, err := json.Marshal(key)
	if err != nil {
		return "", fmt.Errorf("page: encode opaque ID: %w", err)
	}
	h := hmac.New(sha256.New, c.opaqueKey)
	_, _ = fmt.Fprintf(h, "%d:%s", len(c.list), c.list) // length-prefixed, so no two lists sign the same bytes
	_, _ = h.Write(payload)
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:tagSize]), nil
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
