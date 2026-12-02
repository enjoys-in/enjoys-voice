// Package sipsecret generates per-user SIP passwords and encrypts them at
// rest. Digest authentication (RFC 3261 §22, RFC 7616) needs the plaintext
// secret, so it cannot be stored as a one-way hash like a login password.
package sipsecret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

type Box struct {
	aead cipher.AEAD
}

// Key returns the 32-byte AES key: SIP_SECRET_KEY (64 hex chars or base64)
// when set, otherwise one derived from fallback (the JWT secret).
func Key(configured, fallback string) []byte {
	configured = strings.TrimSpace(configured)
	if b, err := hex.DecodeString(configured); err == nil && len(b) == 32 {
		return b
	}
	if b, err := base64.StdEncoding.DecodeString(configured); err == nil && len(b) == 32 {
		return b
	}
	sum := sha256.Sum256([]byte("enjoys-voice/sip-credentials\x00" + fallback))
	return sum[:]
}

func New(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, errors.New("sipsecret: key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

func (b *Box) Seal(plain string) (string, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b.aead.Seal(nonce, nonce, []byte(plain), nil)), nil
}

func (b *Box) Open(sealed string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(raw) < b.aead.NonceSize() {
		return "", errors.New("sipsecret: malformed value")
	}
	n := b.aead.NonceSize()
	plain, err := b.aead.Open(nil, raw[:n], raw[n:], nil)
	if err != nil {
		return "", errors.New("sipsecret: cannot decrypt (wrong key?)")
	}
	return string(plain), nil
}

// Generate returns a new random password (192 bits, URL-safe).
func Generate() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
