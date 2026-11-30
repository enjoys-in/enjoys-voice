// Package webhooks delivers users' call webhooks: signed JSON POSTs in the
// Node engine's format, queued in Valkey and retried with backoff so a slow
// receiver never holds up a call and a restart loses nothing queued.
package webhooks

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
)

// Event names, as stored in webhooks.events.
const (
	Ringing     = "call.ringing"
	Answered    = "call.answered"
	Completed   = "call.completed"
	Missed      = "call.missed"
	Failed      = "call.failed"
	Unreachable = "call.unreachable"
	Voicemail   = "call.voicemail"
	Transferred = "call.transferred"
	Routed      = "call.routed"
)

var statusEvents = map[string]string{
	"ringing":     Ringing,
	"answered":    Answered,
	"ended":       Completed,
	"missed":      Missed,
	"declined":    Missed,
	"failed":      Failed,
	"unreachable": Unreachable,
	"voicemail":   Voicemail,
}

// ForStatus is the event a call reaching status fires, if any.
func ForStatus(status string) string { return statusEvents[status] }

const (
	jobsKey    = "webhook:jobs"
	retryKey   = "webhook:retry"
	seenPrefix = "webhook:seen:"
	seenTTL    = 24 * time.Hour

	pending  = 1024
	workers  = 4
	popWait  = 5 * time.Second
	loadWait = 5 * time.Second
)

// Store reads calls, resolves their users and finds those users' webhooks.
type Store interface {
	Call(ctx context.Context, callID string) (*store.CallRecord, error)
	Extensions(ctx context.Context, parties ...string) ([]string, error)
	Enabled(ctx context.Context, owners []string) ([]store.Webhook, error)
}

// Call is the call as a delivery reports it.
type Call struct {
	ID        string  `json:"id"`
	From      string  `json:"from"`
	To        string  `json:"to"`
	FromName  string  `json:"fromName"`
	Direction string  `json:"direction"`
	Status    string  `json:"status"`
	StartTime string  `json:"startTime"`
	EndTime   string  `json:"endTime,omitempty"`
	Duration  int     `json:"duration,omitempty"`
	FromExt   string  `json:"fromExt,omitempty"`
	ToExt     string  `json:"toExt,omitempty"`
	Cost      float64 `json:"cost,omitempty"`
	Currency  string  `json:"currency,omitempty"`
}

type payload struct {
	Event          string `json:"event"`
	IdempotencyKey string `json:"idempotencyKey"`
	Timestamp      string `json:"timestamp"`
	WebhookID      uint   `json:"webhookId"`
	Owner          string `json:"owner"`
	Call           Call   `json:"call"`
}

type fired struct{ callID, event string }

type Dispatcher struct {
	store  Store
	rdb    redis.UniversalClient
	sender *sender
	log    *slog.Logger
	now    func() time.Time
	fired  chan fired
	// prefix namespaces the keys (tests).
	prefix string
}

func (d *Dispatcher) key(k string) string { return d.prefix + k }

// New starts dispatching and delivering; it runs for the life of the
// process. allowPrivate permits receivers on loopback and private networks.
func New(st Store, rdb redis.UniversalClient, allowPrivate bool, log *slog.Logger) *Dispatcher {
	d := newDispatcher(st, rdb, newSender(allowPrivate), log)
	go d.dispatchLoop()
	for range workers {
		go d.deliverLoop()
	}
	go d.retryLoop()
	return d
}

func newDispatcher(st Store, rdb redis.UniversalClient, s *sender, log *slog.Logger) *Dispatcher {
	return &Dispatcher{store: st, rdb: rdb, sender: s, log: log.With("component", "webhooks"), now: time.Now, fired: make(chan fired, pending)}
}

// Fire queues event for the call's users' webhooks without waiting.
func (d *Dispatcher) Fire(callID, event string) {
	if callID == "" || event == "" {
		return
	}
	select {
	case d.fired <- fired{callID, event}:
	default:
		d.log.Warn("webhook event dropped: backlog full", "call_id", callID, "event", event)
	}
}

func (d *Dispatcher) dispatchLoop() {
	for f := range d.fired {
		ctx, cancel := context.WithTimeout(context.Background(), loadWait)
		if err := d.dispatch(ctx, f.callID, f.event); err != nil {
			d.log.Warn("webhook event not queued", "call_id", f.callID, "event", f.event, "err", err)
		}
		cancel()
	}
}

// dispatch queues a delivery for each matching webhook of the call's users.
// Each call fires an event once, however often its status is written.
func (d *Dispatcher) dispatch(ctx context.Context, callID, event string) error {
	first, err := d.rdb.SetNX(ctx, d.key(seenPrefix)+callID+":"+event, 1, seenTTL).Result()
	if err != nil || !first {
		return err
	}
	rec, err := d.store.Call(ctx, callID)
	if err != nil || rec == nil {
		return err
	}
	owners, err := d.store.Extensions(ctx, nonEmpty(rec.FromExt, rec.ToExt, rec.From, rec.To)...)
	if err != nil || len(owners) == 0 {
		return err
	}
	hooks, err := d.store.Enabled(ctx, owners)
	if err != nil {
		return err
	}
	call := snapshot(rec)
	now := d.now().UTC().Format(time.RFC3339Nano)
	var jobs []any
	for _, h := range hooks {
		if len(h.Events) > 0 && !slices.Contains(h.Events, event) {
			continue
		}
		key := strconv.FormatUint(uint64(h.ID), 10) + ":" + callID + ":" + event
		body, err := json.Marshal(payload{Event: event, IdempotencyKey: key, Timestamp: now, WebhookID: h.ID, Owner: h.Owner, Call: call})
		if err != nil {
			return err
		}
		j, err := json.Marshal(job{WebhookID: h.ID, URL: h.URL, Secret: h.Secret, Event: event, IdempotencyKey: key, Timestamp: now, Body: body})
		if err != nil {
			return err
		}
		jobs = append(jobs, j)
	}
	if len(jobs) == 0 {
		return nil
	}
	return d.rdb.LPush(ctx, d.key(jobsKey), jobs...).Err()
}

func snapshot(r *store.CallRecord) Call {
	c := Call{
		ID: r.ID, From: r.From, To: r.To, FromName: r.FromName, Direction: r.Direction, Status: r.Status,
		StartTime: r.StartedAt.UTC().Format(time.RFC3339Nano), Duration: r.Duration,
		FromExt: r.FromExt, ToExt: r.ToExt, Cost: r.Cost, Currency: r.Currency,
	}
	if r.EndedAt != nil {
		c.EndTime = r.EndedAt.UTC().Format(time.RFC3339Nano)
	}
	return c
}

func nonEmpty(vs ...string) []string {
	out := vs[:0:0]
	for _, v := range vs {
		if v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}
