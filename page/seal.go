package page

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"fmt"
)

// SealKeySize is the length in bytes of a Sealer's key: AES-256.
const SealKeySize = 32

// ErrNotSealed is returned for a text that the Sealer didn't seal with the same additional data.
var ErrNotSealed = errors.New("page: not sealed by this key for this use")

// Sealer turns bytes into text that only it can read, with AES-256-GCM and a random nonce: nobody else can read or
// change what is inside, or make up a text that it accepts. Codec seals its cursors with one; it also works on its own,
// for other opaque tokens.
type Sealer struct {
	aead cipher.AEAD
}

// NewSealer returns a Sealer with a secret key of SealKeySize bytes.
func NewSealer(key []byte) (*Sealer, error) {
	if len(key) != SealKeySize {
		return nil, fmt.Errorf("page: a sealing key has %d bytes, not %d", SealKeySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("page: %w", err)
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, fmt.Errorf("page: %w", err)
	}
	return &Sealer{aead: aead}, nil
}

// Seal returns plaintext sealed as URL-safe text. additional isn't in the text, but Open needs the same: it binds the
// text to one use, such as one list. Sealing the same plaintext twice gives different texts.
func (s *Sealer) Seal(plaintext, additional []byte) string {
	sealed := s.aead.Seal(nil, nil, plaintext, additional) //nolint:gosec // G407: NewGCMWithRandomNonce makes a random nonce for each seal and wants none
	return base64.RawURLEncoding.EncodeToString(sealed)
}

// Open returns what Seal sealed with the same additional data, or ErrNotSealed for any other text.
func (s *Sealer) Open(text string, additional []byte) ([]byte, error) {
	sealed, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		return nil, ErrNotSealed
	}
	plaintext, err := s.aead.Open(nil, nil, sealed, additional)
	if err != nil {
		return nil, ErrNotSealed
	}
	return plaintext, nil
}
