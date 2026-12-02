package service

import (
	"errors"
	"testing"
)

func TestNormalizeTimezone(t *testing.T) {
	cases := map[string]struct {
		in   string
		want string
		err  error
	}{
		"empty defaults to UTC": {"  ", "UTC", nil},
		"valid IANA name":       {" Asia/Kolkata ", "Asia/Kolkata", nil},
		"unknown name":          {"Mars/Olympus", "", ErrTimezoneInvalid},
		"path traversal":        {"../../etc/passwd", "", ErrTimezoneInvalid},
	}
	for name, tc := range cases {
		got, err := normalizeTimezone(tc.in)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", name, got, err, tc.want, tc.err)
		}
	}
}
