// Package schedule evaluates the company business-hours policy.
package schedule

import (
	"context"
	"sync"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

type PolicySource interface {
	GetBusinessHours(ctx context.Context) (*models.BusinessHoursPolicy, error)
}

// Hours reports open / closed / holiday in the policy's timezone. The policy
// is cached briefly so a busy IVR does not query it on every call.
type Hours struct {
	src PolicySource
	ttl time.Duration

	mu      sync.Mutex
	policy  *models.BusinessHoursPolicy
	fetched time.Time
}

func New(src PolicySource, ttl time.Duration) *Hours {
	return &Hours{src: src, ttl: ttl}
}

func (h *Hours) Status(ctx context.Context, now time.Time) (ivr.BusinessHours, error) {
	p, err := h.load(ctx)
	if err != nil {
		return ivr.Open, err
	}
	return Evaluate(p, now), nil
}

// Location is the business timezone, UTC without a policy.
func (h *Hours) Location(ctx context.Context) *time.Location {
	p, err := h.load(ctx)
	if err != nil || p == nil {
		return time.UTC
	}
	return locationOf(p)
}

func locationOf(p *models.BusinessHoursPolicy) *time.Location {
	loc, err := time.LoadLocation(p.Timezone)
	if err != nil {
		return time.UTC
	}
	return loc
}

func (h *Hours) load(ctx context.Context) (*models.BusinessHoursPolicy, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.policy != nil && time.Since(h.fetched) < h.ttl {
		return h.policy, nil
	}
	p, err := h.src.GetBusinessHours(ctx)
	if err != nil {
		return nil, err
	}
	h.policy, h.fetched = p, time.Now()
	return p, nil
}

// Evaluate applies a policy: a date exception overrides the weekly windows;
// no policy or a disabled one means always open.
func Evaluate(p *models.BusinessHoursPolicy, now time.Time) ivr.BusinessHours {
	if p == nil || !p.Enabled {
		return ivr.Open
	}
	t := now.In(locationOf(p))
	minute := int16(t.Hour()*60 + t.Minute())
	date := t.Format(time.DateOnly)

	for _, e := range p.Exceptions {
		if e.Date.Format(time.DateOnly) != date {
			continue
		}
		if e.ClosedAllDay || e.StartMinute == nil || e.EndMinute == nil {
			return ivr.Holiday
		}
		if minute >= *e.StartMinute && minute < *e.EndMinute {
			return ivr.Open
		}
		return ivr.Closed
	}
	day := int16(t.Weekday())
	for _, w := range p.Windows {
		if w.DayOfWeek == day && minute >= w.StartMinute && minute < w.EndMinute {
			return ivr.Open
		}
	}
	return ivr.Closed
}
