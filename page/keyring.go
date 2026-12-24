package page

import (
	"errors"
	"fmt"
	"slices"
)

// Keyring makes the Codecs of several lists from one secret key. Each list has a name of its own, so the cursors of one
// are refused by all others.
//
// Its zero value has no key: its Codecs make no cursors and accept none, so a service that was built without one fails
// on its first page instead of sealing cursors with a key that everyone knows.
type Keyring struct {
	key []byte
}

// NewKeyring returns a Keyring with a secret key of at least MinKeySize bytes.
func NewKeyring(key []byte) (Keyring, error) {
	if len(key) < MinKeySize {
		return Keyring{}, fmt.Errorf("page: the key must be at least %d bytes, not %d", MinKeySize, len(key))
	}
	return Keyring{key: slices.Clone(key)}, nil
}

var errNoKey = errors.New("page: the keyring has no key")

// For returns the Codec of the list with this name, which tells it apart from the other lists of the keyring. It never
// fails: a Codec that can't work, because the keyring has no key or the name is empty, returns an error from each method.
func For[K any](r Keyring, list string) *Codec[K] {
	if r.key == nil {
		return &Codec[K]{err: errNoKey}
	}
	c, err := NewCodec[K](r.key, list)
	if err != nil {
		return &Codec[K]{err: err}
	}
	return c
}

// Request asks for one page of a list.
type Request struct {
	Cursor string // the Next of the page before; empty for the first page
	Size   int    // how many items at most; the list's default if zero
}

// Of is one page of a list.
type Of[T any] struct {
	Items []T
	Next  string // the cursor of the next page; empty on the last one
}
