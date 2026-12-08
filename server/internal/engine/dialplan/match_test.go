package dialplan

import (
	"testing"
	"time"
)

func TestMatchCaller(t *testing.T) {
	patterns := CallerPatterns(" +91 98*, 5551234 ,anonymous")
	cases := map[string]bool{
		"+919876543210": true,
		"9876543210":    false,
		"555-1234":      true,
		"5551235":       false,
		"anonymous":     true,
		"":              true,
	}
	for caller, want := range cases {
		if got := MatchCaller(patterns, caller); got != want {
			t.Errorf("%q: got %v", caller, got)
		}
	}
	if MatchCaller([]string{"98*"}, "Restricted") {
		t.Error("a prefix must not match an anonymous caller")
	}
	for p, want := range map[string]bool{"anonymous": true, "+9198*": true, "12": true, "1": false, "98**": false, "abc": false} {
		if ValidCallerPattern(p) != want {
			t.Errorf("pattern %q", p)
		}
	}
}

func TestInWindow(t *testing.T) {
	weekdays, ok := ParseDays("1,2,3,4,5")
	if !ok {
		t.Fatal("days")
	}
	at := func(day, hour int) time.Time { return time.Date(2026, 12, 6+day, hour, 0, 0, 0, time.UTC) } // 6 Dec 2026 is a Sunday
	if !InWindow(weekdays, 9*60, 17*60, at(1, 10)) || InWindow(weekdays, 9*60, 17*60, at(1, 17)) || InWindow(weekdays, 9*60, 17*60, at(0, 10)) {
		t.Fatal("day window")
	}
	if !InWindow(weekdays, 22*60, 6*60, at(2, 3)) || !InWindow(weekdays, 22*60, 6*60, at(5, 23)) || InWindow(weekdays, 22*60, 6*60, at(1, 3)) {
		t.Fatal("overnight window belongs to the day it starts")
	}
	if _, ok := ParseDays("1,7"); ok {
		t.Fatal("day 7")
	}
}
