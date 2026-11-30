package store

import "testing"

func TestWithCountryCode(t *testing.T) {
	cases := []struct{ number, code, want string }{
		{"9876543210", "+91", "+919876543210"},
		{"09876543210", "91", "+919876543210"},
		{"98765 43210", "+91", "+919876543210"},
		{"+14155550100", "+91", "+14155550100"},
		{"9876543210", "", "9876543210"},
	}
	for _, c := range cases {
		if got := withCountryCode(c.number, c.code); got != c.want {
			t.Errorf("withCountryCode(%q, %q) = %q, want %q", c.number, c.code, got, c.want)
		}
	}
}
