package store

import (
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

func TestWithinWindows(t *testing.T) {
	// Monday 2026-11-30 10:00 in Kolkata is 04:30 UTC.
	now := time.Date(2026, 11, 30, 4, 30, 0, 0, time.UTC)
	ist := []models.UserAvailabilityWindow{{DayOfWeek: 1, StartMinute: 9 * 60, EndMinute: 17 * 60, Timezone: "Asia/Kolkata", Enabled: true}}
	if !withinWindows(ist, now) {
		t.Fatal("10:00 IST Monday should be within 09:00-17:00")
	}
	if withinWindows(ist, now.Add(8*time.Hour)) {
		t.Fatal("18:00 IST should be outside")
	}
	ist[0].Enabled = false
	if withinWindows(ist, now) {
		t.Fatal("disabled window must not count")
	}
	if !withinWindows(nil, now) {
		t.Fatal("no windows means always available")
	}
}
