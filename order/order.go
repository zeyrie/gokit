// Package order gives out keys that put things in an order chosen by people, such as items they sort by dragging, so that
// moving one thing writes one row.
//
// A key is a short text that sorts by its bytes (in PostgreSQL, a text column with COLLATE "C"). Between returns a key
// that sorts between two others, so a moved item gets a key between its new neighbours and nothing else changes. There
// is always room: keys get longer when they have to, by about one character for every five or six items added at the
// same place. Adding at the end of the list counts as the same place, so a list that only ever grows at its end gets
// keys of about n/5 characters for n items.
//
//	first, _ := order.Between("", "")      // the only item
//	last, _ := order.Between(first, "")    // after it
//	middle, _ := order.Between(first, last) // between the two
//
// Two items must never get the same key, or nothing fits between them any more. So whoever gives out keys for one
// list does it one at a time, for example under a lock, and stores them with a unique index.
//
// The algorithm is David Greenspan's midpoint of fractions written in base 62 (digits, upper-case and lower-case
// letters, in the order of their bytes). A key never ends in the smallest digit, so there is always a key before it.
package order

import (
	"errors"
	"fmt"
	"strings"
)

// digits are in the order of their bytes, so that keys sort as text.
const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// ErrInvalid is returned for a key that this package didn't give out, or for neighbours in the wrong order.
var ErrInvalid = errors.New("order: invalid key")

// Between returns a key that sorts after before and before after. An empty before means the start of the list, an
// empty after its end, so Between("", "") is a key for the first item.
func Between(before, after string) (string, error) {
	if err := Validate(before); before != "" && err != nil {
		return "", err
	}
	if err := Validate(after); after != "" && err != nil {
		return "", err
	}
	if after != "" && before >= after {
		return "", fmt.Errorf("%w: %q doesn't sort before %q", ErrInvalid, before, after)
	}
	return midpoint(before, after), nil
}

// Validate returns ErrInvalid unless key is one that Between can give out.
func Validate(key string) error {
	if key == "" || strings.HasSuffix(key, digits[:1]) {
		return fmt.Errorf("%w: %q", ErrInvalid, key)
	}
	for i := range len(key) {
		if strings.IndexByte(digits, key[i]) < 0 {
			return fmt.Errorf("%w: %q", ErrInvalid, key)
		}
	}
	return nil
}

// midpoint returns a key strictly between a and b, which are fractions in base 62 after the point. An empty b stands for
// one. Neither ends in the smallest digit, and a < b.
func midpoint(a, b string) string {
	if b != "" {
		// Keep the digits that both have; a is padded with the smallest digit.
		n := 0
		for n < len(b) && digitAt(a, n) == b[n] {
			n++
		}
		if n > 0 {
			return b[:n] + midpoint(rest(a, n), b[n:])
		}
	}
	low := 0
	if a != "" {
		low = strings.IndexByte(digits, a[0])
	}
	high := len(digits)
	if b != "" {
		high = strings.IndexByte(digits, b[0])
	}
	if high-low > 1 {
		return string(digits[(low+high+1)/2])
	}
	// The first digits are next to each other.
	if len(b) > 1 {
		return b[:1]
	}
	return string(digits[low]) + midpoint(rest(a, 1), "")
}

func digitAt(s string, i int) byte {
	if i < len(s) {
		return s[i]
	}
	return digits[0]
}

func rest(s string, n int) string {
	if n >= len(s) {
		return ""
	}
	return s[n:]
}
