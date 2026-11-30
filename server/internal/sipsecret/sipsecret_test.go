package sipsecret

import (
	"bytes"
	"strings"
	"testing"
)

func TestSealOpen(t *testing.T) {
	b, err := New(Key("", "jwt-secret"))
	if err != nil {
		t.Fatal(err)
	}
	pw := Generate()
	if len(pw) != 32 || strings.ContainsAny(pw, "+/=") {
		t.Fatalf("password %q", pw)
	}
	s1, _ := b.Seal(pw)
	s2, _ := b.Seal(pw)
	if s1 == s2 {
		t.Fatal("seal must use a fresh nonce")
	}
	if got, err := b.Open(s1); err != nil || got != pw {
		t.Fatalf("open: %q %v", got, err)
	}
	other, _ := New(Key("", "different"))
	if _, err := other.Open(s1); err == nil {
		t.Fatal("a different key must not decrypt")
	}
}

func TestKey(t *testing.T) {
	hexKey := strings.Repeat("ab", 32)
	if k := Key(hexKey, "x"); !bytes.Equal(k, bytes.Repeat([]byte{0xab}, 32)) {
		t.Fatal("hex key not used")
	}
	if !bytes.Equal(Key("", "a"), Key("", "a")) || bytes.Equal(Key("", "a"), Key("", "b")) {
		t.Fatal("derived key must be stable per fallback")
	}
}
