// Package ids abstracts ID generation so code that creates records can be tested deterministically.
//
// Production code takes a Source and receives V7{} (time-ordered UUIDv7s, which keep database indexes
// compact); tests pass a *Sequence and get predictable IDs.
package ids

import (
	"encoding/binary"
	"sync"
	"uuid"
)

// Source creates new unique IDs.
type Source interface {
	New() uuid.UUID
}

// V7 generates random, time-ordered UUIDv7s.
type V7 struct{}

// New returns a new UUIDv7.
func (V7) New() uuid.UUID { return uuid.NewV7() }

// Sequence returns predictable IDs for tests: 00000000-0000-7000-8000-000000000001, …0002 and so on. The
// version and variant bits are set so the IDs are valid UUIDv7s. It is safe for concurrent use.
type Sequence struct {
	mu   sync.Mutex
	next uint64
}

// New returns the next ID in the sequence.
func (s *Sequence) New() uuid.UUID {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	var id uuid.UUID
	id[6] = 0x70                                                     // version 7
	binary.BigEndian.PutUint64(id[8:], s.next|0x8000_0000_0000_0000) // RFC 9562 variant in the top bits
	return id
}
