package schedule

import (
	"context"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

func minutes(v int16) *int16 { return &v }

func policy() *models.BusinessHoursPolicy {
	day := func(s string) models.DateOnly {
		t, _ := time.Parse(time.DateOnly, s)
		return models.DateOnly{Time: t}
	}
	return &models.BusinessHoursPolicy{
		Enabled:  true,
		Timezone: "Asia/Kolkata",
		Windows: []models.BusinessHoursWindow{
			{DayOfWeek: 1, StartMinute: 9 * 60, EndMinute: 18 * 60},
		},
		Exceptions: []models.BusinessHoursException{
			{Date: day("2026-12-25"), ClosedAllDay: true},
			{Date: day("2026-12-07"), ClosedAllDay: false, StartMinute: minutes(10 * 60), EndMinute: minutes(12 * 60)},
		},
	}
}

func at(t *testing.T, local string) time.Time {
	t.Helper()
	loc, _ := time.LoadLocation("Asia/Kolkata")
	v, err := time.ParseInLocation("2006-01-02 15:04", local, loc)
	if err != nil {
		t.Fatal(err)
	}
	return v.UTC()
}

func TestEvaluate(t *testing.T) {
	cases := map[string]ivr.BusinessHours{
		"2026-11-30 09:00": ivr.Open,
		"2026-11-30 17:59": ivr.Open,
		"2026-11-30 18:00": ivr.Closed,
		"2026-12-01 10:00": ivr.Closed,
		"2026-12-25 10:00": ivr.Holiday,
		"2026-12-07 11:00": ivr.Open,
		"2026-12-07 15:00": ivr.Closed,
	}
	for local, want := range cases {
		if got := Evaluate(policy(), at(t, local)); got != want {
			t.Errorf("%s: got %s, want %s", local, got, want)
		}
	}
	if Evaluate(&models.BusinessHoursPolicy{Enabled: false}, time.Now()) != ivr.Open {
		t.Error("disabled policy must be open")
	}
}

type countingSource struct{ calls int }

func (c *countingSource) GetBusinessHours(context.Context) (*models.BusinessHoursPolicy, error) {
	c.calls++
	return policy(), nil
}

func TestPolicyIsCached(t *testing.T) {
	src := &countingSource{}
	h := New(src, time.Minute)
	for range 3 {
		if _, err := h.Status(context.Background(), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if src.calls != 1 {
		t.Fatalf("policy loaded %d times", src.calls)
	}
}
