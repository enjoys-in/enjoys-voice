// Package queues runs call queues (ACD) on the state shared with the Node
// engine in Valkey: which agent takes the next caller, and the route that
// sends a call into a queue.
package queues

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
)

type Registrations interface {
	Get(ctx context.Context, ext string) (*store.Registration, error)
}

// Agents assigns queue callers to agents. Every state change is published so
// dashboards on every instance refresh.
type Agents struct {
	store  *acd.Store
	queues map[string]acd.Queue
	order  []string
	regs   Registrations
	names  Names
	log    *slog.Logger
}

// Names resolves an extension's display name for snapshots.
type Names interface {
	Name(ctx context.Context, ext string) (string, error)
}

func NewAgents(st *acd.Store, defs []acd.Queue, regs Registrations, log *slog.Logger) *Agents {
	queues := make(map[string]acd.Queue, len(defs))
	order := make([]string, 0, len(defs))
	for _, q := range defs {
		queues[q.ID] = q
		order = append(order, q.ID)
	}
	return &Agents{store: st, queues: queues, order: order, regs: regs, log: log.With("component", "queues")}
}

// WithNames shows agents' display names in snapshots.
func (a *Agents) WithNames(n Names) *Agents {
	a.names = n
	return a
}

func (a *Agents) Queue(id string) (acd.Queue, bool) {
	q, ok := a.queues[strings.ToLower(id)]
	return q, ok
}

// Availability counts registered agents and those free to take a call.
func (a *Agents) Availability(ctx context.Context, q acd.Queue) (online, available int, err error) {
	states, err := a.store.Agents(ctx, q.ID, q.Agents)
	if err != nil {
		return 0, 0, err
	}
	for _, ext := range q.Agents {
		if reg, _ := a.regs.Get(ctx, ext); reg == nil {
			continue
		}
		online++
		if s := states[ext]; s.Activity == acd.Idle && !s.Paused {
			available++
		}
	}
	return online, available, nil
}

func (a *Agents) Enqueue(ctx context.Context, q acd.Queue, callID, from, fromName string) error {
	if fromName == "" {
		fromName = from
	}
	err := a.store.PutCaller(ctx, q.ID, acd.Caller{ID: callID, From: from, FromName: fromName, EnqueuedAt: time.Now().UnixMilli(), State: "waiting"})
	a.changed(ctx, q.ID)
	return err
}

// Claim reserves the next agent for callID by the queue's strategy and
// returns their extension and contact URI, or "" when nobody is free. An
// agent without a usable registration is released and skipped.
func (a *Agents) Claim(ctx context.Context, q acd.Queue, callID string) (ext, contact string, err error) {
	tried := map[string]bool{}
	for range q.Agents {
		var eligible []string
		contacts := map[string]string{}
		for _, e := range q.Agents {
			if tried[e] {
				continue
			}
			if reg, _ := a.regs.Get(ctx, e); reg != nil {
				eligible = append(eligible, e)
				contacts[e] = reg.Contact
			}
		}
		ext, err = a.store.Claim(ctx, q, eligible, callID)
		if err != nil || ext == "" {
			return "", "", err
		}
		if c := contactURI(contacts[ext]); c != "" {
			a.changed(ctx, q.ID)
			return ext, c, a.setCaller(ctx, q.ID, callID, "ringing", ext)
		}
		_, _ = a.store.Release(ctx, q.ID, ext, callID)
		tried[ext] = true
	}
	return "", "", nil
}

// NoAnswer frees an agent who did not take the call and puts the caller
// back to waiting.
func (a *Agents) NoAnswer(ctx context.Context, q acd.Queue, callID, ext string) {
	if _, err := a.store.Release(ctx, q.ID, ext, callID); err != nil {
		a.log.Warn("queue agent release failed", "queue", q.ID, "agent", ext, "err", err)
	}
	if err := a.setCaller(ctx, q.ID, callID, "waiting", ""); err != nil {
		a.log.Warn("queue caller update failed", "queue", q.ID, "err", err)
	}
}

func (a *Agents) Connected(ctx context.Context, q acd.Queue, callID, ext string) {
	if _, err := a.store.Connect(ctx, q.ID, ext, callID); err != nil {
		a.log.Warn("queue agent connect failed", "queue", q.ID, "agent", ext, "err", err)
	}
	if err := a.setCaller(ctx, q.ID, callID, "connected", ext); err != nil {
		a.log.Warn("queue caller update failed", "queue", q.ID, "err", err)
	}
}

// Leave removes the caller and frees the agent that served them.
func (a *Agents) Leave(ctx context.Context, q acd.Queue, callID string) {
	c, err := a.store.GetCaller(ctx, q.ID, callID)
	if err != nil || c == nil {
		return
	}
	_ = a.store.RemoveCaller(ctx, q.ID, callID)
	if c.Agent != "" {
		_, _ = a.store.Release(ctx, q.ID, c.Agent, callID)
	}
	a.changed(ctx, q.ID)
}

// PresenceChanged refreshes the queues ext is an agent of, after the
// extension registered or unregistered.
func (a *Agents) PresenceChanged(ext string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, q := range a.queues {
		if slices.Contains(q.Agents, ext) {
			a.changed(ctx, q.ID)
		}
	}
}

func (a *Agents) setCaller(ctx context.Context, queue, callID, state, agent string) error {
	c, err := a.store.GetCaller(ctx, queue, callID)
	if err != nil || c == nil {
		return err
	}
	c.State, c.Agent = state, agent
	err = a.store.PutCaller(ctx, queue, *c)
	a.changed(ctx, queue)
	return err
}

func (a *Agents) changed(ctx context.Context, queue string) {
	if err := a.store.Publish(ctx, queue); err != nil {
		a.log.Warn("queue change not published", "queue", queue, "err", err)
	}
}

func contactURI(contact string) string {
	if i := strings.IndexByte(contact, '<'); i >= 0 {
		if j := strings.IndexByte(contact[i:], '>'); j > 0 {
			return contact[i+1 : i+j]
		}
	}
	uri, _, _ := strings.Cut(strings.TrimSpace(contact), ";")
	return uri
}
