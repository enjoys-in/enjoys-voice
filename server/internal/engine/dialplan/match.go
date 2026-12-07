package dialplan

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Anonymous is the caller pattern for callers who withhold their number.
const Anonymous = "anonymous"

var callerPattern = regexp.MustCompile(`^\+?\d{2,15}\*?$`)

// IsAnonymous reports a caller with no usable number.
func IsAnonymous(caller string) bool {
	switch strings.ToLower(strings.TrimSpace(caller)) {
	case "", Anonymous, "restricted", "unknown", "private", "unavailable", "withheld":
		return true
	}
	return digits(caller) == ""
}

// ValidCallerPattern accepts a number, a prefix ending in "*", or
// "anonymous".
func ValidCallerPattern(p string) bool {
	p = strings.TrimSpace(p)
	return strings.EqualFold(p, Anonymous) || callerPattern.MatchString(p)
}

// CallerPatterns splits a comma-separated pattern list.
func CallerPatterns(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// MatchCaller reports whether caller matches any pattern. Numbers compare by
// digits only, so "+91 98765" and "9198765" are the same.
func MatchCaller(patterns []string, caller string) bool {
	anon := IsAnonymous(caller)
	d := digits(caller)
	for _, p := range patterns {
		switch {
		case strings.EqualFold(p, Anonymous):
			if anon {
				return true
			}
		case anon:
		case strings.HasSuffix(p, "*"):
			if pre := digits(p); pre != "" && strings.HasPrefix(d, pre) {
				return true
			}
		case digits(p) == d:
			return true
		}
	}
	return false
}

// ParseDays reads "1,2,5" (0 = Sunday) into a weekday set; ok is false for
// anything else.
func ParseDays(raw string) (days [7]bool, ok bool) {
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 6 {
			return days, false
		}
		days[n] = true
	}
	return days, true
}

// InWindow reports whether t falls on one of days between start and end
// (minutes of the day). An end before the start runs past midnight and
// belongs to the day it started on; equal bounds mean the whole day.
func InWindow(days [7]bool, start, end int, t time.Time) bool {
	minute := t.Hour()*60 + t.Minute()
	day := int(t.Weekday())
	switch {
	case start == end:
		return days[day]
	case start < end:
		return days[day] && minute >= start && minute < end
	case minute >= start:
		return days[day]
	case minute < end:
		return days[(day+6)%7]
	}
	return false
}

func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
