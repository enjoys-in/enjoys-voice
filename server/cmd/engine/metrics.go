package main

import (
	"context"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/metrics"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
)

// trackedCalls feeds every call start and end into the live metrics.
type trackedCalls struct {
	*store.Calls
	tracker *metrics.Tracker
}

func (c trackedCalls) Start(ctx context.Context, s store.CallStart, status string) error {
	err := c.Calls.Start(ctx, s, status)
	c.tracker.Started(ctx, s.ID, s.Direction)
	return err
}

func (c trackedCalls) End(ctx context.Context, callID, status string, endedAt time.Time) error {
	err := c.Calls.End(ctx, callID, status, endedAt)
	c.tracker.Ended(ctx, callID)
	return err
}
