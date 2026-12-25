// Package order gives out keys that put things in an order chosen by people, such as items they sort by dragging, so that
// moving one thing writes one row.
//
// A key is a short ASCII text that sorts by its bytes (in PostgreSQL, a text column with COLLATE "C"). Between returns a
// key that sorts between two others, so a moved item gets a key between its new neighbours and nothing else changes.
//
//	first, _ := order.Between("", "")       // "a0", the only item
//	last, _ := order.Between(first, "")     // "a1", after it
//	middle, _ := order.Between(first, last) // "a0V", between the two
//
// Two items must never get the same key, or nothing fits between them any more. So whoever gives out keys for one
// list does it one at a time, for example under a lock, and stores them with a unique index.
//
// # Keys
//
// The algorithm is David Greenspan's, in the form of the fractional-indexing library: a key is an integer followed by a
// fraction, both written in base 62 (digits, upper-case and lower-case letters, in the order of their bytes).
//
//   - The first character of the integer says how long it is: "a" is followed by one digit, "b" by two, up to "z" by 26;
//     "Z" is followed by one digit, "Y" by two, down to "A" by 26 for negative integers, which sort before the
//     positive ones.
//   - Adding at the start or the end of a list steps the integer down or up, so a list that grows at one end gets keys
//     of 2 characters for its first 62 items, 3 for the next 3,844, and so on.
//   - Between two keys with the same integer, the key gets a fraction: about one more character for every five or six
//     items added at the same place. A fraction never ends in the smallest digit, so there is always a key before it.
//
// There is always room. Past the largest integer ("z" and 26 "z"s) and before the smallest ("A" and 26 "0"s, which is
// never a key itself), keys go on with fractions, which never happens in practice.
package order

import (
	"errors"
	"fmt"
	"strings"
)

// digits are in the order of their bytes, so that keys sort as text.
const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

const (
	zero     = '0' // the first of digits
	largest  = 'z' // the last of digits
	maxWidth = 26  // digits in the longest integer
)

// first is the key of the only item in a list: the integer zero.
const first = "a0"

// smallestInteger sorts before every key. It isn't a key itself, so that there is always a key before any key.
var smallestInteger = "A" + strings.Repeat("0", maxWidth)

// ErrInvalid is returned for a key that this package didn't give out, or for neighbours in the wrong order.
var ErrInvalid = errors.New("order: invalid key")

// Between returns a key that sorts after before and before after. An empty before means the start of the list, an
// empty after its end, so Between("", "") is a key for the first item.
func Between(before, after string) (string, error) {
	if before != "" {
		if err := Validate(before); err != nil {
			return "", err
		}
	}
	if after != "" {
		if err := Validate(after); err != nil {
			return "", err
		}
		if before >= after {
			return "", fmt.Errorf("%w: %q doesn't sort before %q", ErrInvalid, before, after)
		}
	}
	switch {
	case before == "" && after == "":
		return first, nil
	case before == "":
		return keyBefore(after), nil
	case after == "":
		return keyAfter(before), nil
	}
	return keyBetween(before, after)
}

// Validate returns ErrInvalid unless key is one that Between can give out.
func Validate(key string) error {
	for i := range len(key) {
		if strings.IndexByte(digits, key[i]) < 0 {
			return fmt.Errorf("%w: %q", ErrInvalid, key)
		}
	}
	width, ok := integerLength(key)
	if !ok || len(key) < width || key == smallestInteger || strings.HasSuffix(key[width:], string(zero)) {
		return fmt.Errorf("%w: %q", ErrInvalid, key)
	}
	return nil
}

// keyBefore returns a key before key, which is valid.
func keyBefore(key string) string {
	integer, fraction := split(key)
	if integer == smallestInteger {
		return integer + midpoint("", fraction)
	}
	if integer < key {
		// key has a fraction, so its integer alone sorts before it.
		return integer
	}
	// Only the smallest integer can't be decremented, and it was handled above.
	previous, _ := decrement(integer)
	if previous == smallestInteger {
		// It isn't a key, but with a fraction it is.
		return previous + midpoint("", "")
	}
	return previous
}

// keyAfter returns a key after key, which is valid.
func keyAfter(key string) string {
	integer, fraction := split(key)
	if next, ok := increment(integer); ok {
		return next
	}
	return integer + midpoint(fraction, "")
}

// keyBetween returns a key between before and after, which are valid and in order.
func keyBetween(before, after string) (string, error) {
	integerBefore, fractionBefore := split(before)
	integerAfter, fractionAfter := split(after)
	if integerBefore == integerAfter {
		return integerBefore + midpoint(fractionBefore, fractionAfter), nil
	}
	next, ok := increment(integerBefore)
	if !ok {
		// Only the largest integer can't be incremented, and no key with another integer sorts after it.
		return "", fmt.Errorf("%w: %q doesn't sort before %q", ErrInvalid, before, after)
	}
	if next < after {
		return next, nil
	}
	return integerBefore + midpoint(fractionBefore, ""), nil
}

// integerLength returns how many characters the integer at the start of key has, its first character included.
func integerLength(key string) (int, bool) {
	if key == "" {
		return 0, false
	}
	switch head := key[0]; {
	case head >= 'a' && head <= 'z':
		return int(head-'a') + 2, true
	case head >= 'A' && head <= 'Z':
		return int('Z'-head) + 2, true
	}
	return 0, false
}

// split returns the integer and the fraction of a valid key.
func split(key string) (integer, fraction string) {
	width, _ := integerLength(key)
	return key[:width], key[width:]
}

// increment returns the next integer, or false after the largest.
func increment(integer string) (string, bool) {
	head, number := integer[0], []byte(integer[1:])
	for i := len(number) - 1; i >= 0; i-- {
		if number[i] != largest {
			number[i] = digits[strings.IndexByte(digits, number[i])+1]
			return string(head) + string(number), true
		}
		number[i] = zero
	}
	// Every digit carried over: the integer needs another head.
	switch head {
	case 'Z':
		return first, true
	case 'z':
		return "", false
	}
	head++
	if head > 'a' {
		number = append(number, zero)
	} else {
		number = number[1:]
	}
	return string(head) + string(number), true
}

// decrement returns the previous integer, or false before the smallest.
func decrement(integer string) (string, bool) {
	head, number := integer[0], []byte(integer[1:])
	for i := len(number) - 1; i >= 0; i-- {
		if number[i] != zero {
			number[i] = digits[strings.IndexByte(digits, number[i])-1]
			return string(head) + string(number), true
		}
		number[i] = largest
	}
	// Every digit borrowed: the integer needs another head.
	switch head {
	case 'a':
		return "Z" + string(largest), true
	case 'A':
		return "", false
	}
	head--
	if head < 'Z' {
		number = append(number, largest)
	} else {
		number = number[1:]
	}
	return string(head) + string(number), true
}

// midpoint returns a fraction strictly between a and b, which are fractions in base 62 after the point. An empty b
// stands for one. Neither ends in the smallest digit, and a < b.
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
	return zero
}

func rest(s string, n int) string {
	if n >= len(s) {
		return ""
	}
	return s[n:]
}
