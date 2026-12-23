// Package secret makes random secrets (session cookies, API tokens, emailed links) and the hashes to store
// for them.
//
// A secret is handed out once and only its hash is stored, so a leaked database reveals no usable secret:
//
//	secrets := secret.NewGenerator(rand.Reader) // crypto/rand
//	value, err := secrets.New()                 // give value to the client
//	store(secret.Hash(value))                   // later: look up by secret.Hash(received)
//
// The plain SHA-256 is only safe because the secrets are far too random to guess. Don't use Hash for short
// codes or passwords.
package secret

import (
	"crypto/sha256"
	"encoding/base32"
	"fmt"
	"io"
)

// Size is how many random bytes a secret holds.
const Size = 32

// Generator makes secrets from a source of randomness.
type Generator struct {
	random io.Reader
}

// NewGenerator returns a Generator reading from random: crypto/rand.Reader in production, a fixed reader in
// tests.
func NewGenerator(random io.Reader) *Generator { return &Generator{random: random} }

// New returns a new secret: Size random bytes as 52 characters A–Z and 2–7, so it is safe in URLs and cookies
// and a double click selects all of it.
func (g *Generator) New() (string, error) {
	b := make([]byte, Size)
	if _, err := io.ReadFull(g.random, b); err != nil {
		return "", fmt.Errorf("secret: read randomness: %w", err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b), nil
}

// Hash returns the SHA-256 hash to store for a secret and to look it up by. Hash the whole value the client
// sends, including any prefix added to it.
func Hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}
