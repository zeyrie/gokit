package secret_test

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/zeyrie/crowzex/pkg/secret"
)

func TestNewEncodesTheRandomBytes(t *testing.T) {
	got, err := secret.NewGenerator(bytes.NewReader(make([]byte, secret.Size))).New()
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Repeat("A", 52); got != want {
		t.Errorf("New() = %q, want %q", got, want)
	}
}

func TestNewIsUniqueAndURLSafe(t *testing.T) {
	secrets := secret.NewGenerator(rand.Reader)
	format := regexp.MustCompile(`^[A-Z2-7]{52}$`)
	seen := map[string]bool{}
	for range 1000 {
		s, err := secrets.New()
		if err != nil {
			t.Fatal(err)
		}
		if !format.MatchString(s) {
			t.Fatalf("%q doesn't match %s", s, format)
		}
		if seen[s] {
			t.Fatal("the same secret came twice")
		}
		seen[s] = true
	}
}

func TestNewFailsWithoutEnoughRandomness(t *testing.T) {
	got, err := secret.NewGenerator(bytes.NewReader(make([]byte, secret.Size-1))).New()
	if !errors.Is(err, io.ErrUnexpectedEOF) || got != "" {
		t.Errorf("New() = %q, %v; want no secret and io.ErrUnexpectedEOF", got, err)
	}
}

func TestHashIsSHA256(t *testing.T) {
	const want = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" // FIPS 180-2 example
	if got := hex.EncodeToString(secret.Hash("abc")); got != want {
		t.Errorf("Hash(abc) = %s, want %s", got, want)
	}
}
