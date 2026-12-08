package main

import (
	"context"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/metrics"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/webhooks"
)

// trackedCalls feeds every call log write into the live metrics and the
// users' webhooks.
type trackedCalls struct {
	*store.Calls
	tracker *metrics.Tracker
	hooks   *webhooks.Dispatcher
}

func (c trackedCalls) Start(ctx context.Context, s store.CallStart, status string) error {
	err := c.Calls.Start(ctx, s, status)
	c.tracker.Started(ctx, s.ID, s.Direction)
	c.hooks.Fire(s.ID, webhooks.ForStatus(status))
	return err
}

func (c trackedCalls) SetStatus(ctx context.Context, callID, status string) error {
	err := c.Calls.SetStatus(ctx, callID, status)
	c.hooks.Fire(callID, webhooks.ForStatus(status))
	return err
}

func (c trackedCalls) End(ctx context.Context, callID, status string, endedAt time.Time) error {
	err := c.Calls.End(ctx, callID, status, endedAt)
	c.tracker.Ended(ctx, callID)
	c.hooks.Fire(callID, webhooks.ForStatus(status))
	return err
}

// hookedEvents reports forwarded calls to the webhooks as transfers.
type hookedEvents struct {
	*events.Publisher
	hooks *webhooks.Dispatcher
}

func (e hookedEvents) Notify(ext, event string, data events.Data) {
	e.Publisher.Notify(ext, event, data)
	if event == events.Forwarding {
		if id, ok := data["callId"].(string); ok {
			e.hooks.Fire(id, webhooks.Transferred)
		}
	}
}
