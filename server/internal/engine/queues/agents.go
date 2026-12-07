// Package queues runs call queues (ACD) on the state shared in Valkey: which
// agent takes the next caller, and the route that sends a call into a queue.
package queues

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
)

// AllQueues is published when the queue set itself changed.
const AllQueues = "*"

// CallbackLease is how long one engine owns a callback it is placing.
const CallbackLease = 3 * time.Minute

type Registrations interface {
	Get(ctx context.Context, ext string) (*store.Registration, error)
}

// Names resolves an extension's display name for snapshots.
type Names interface {
	Name(ctx context.Context, ext string) (string, error)
}

// Agents assigns queue callers to agents. Every state change is published so
// dashboards on every instance refresh.
type Agents struct {
	store *acd.Store
	cat   *Catalog
	regs  Registrations
	names Names
	log   *slog.Logger
	now   func() time.Time
}

func NewAgents(st *acd.Store, cat *Catalog, regs Registrations, log *slog.Logger) *Agents {
	a := &Agents{store: st, cat: cat, regs: regs, log: log.With("component", "queues"), now: time.Now}
	cat.onReload = func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		a.changed(ctx, AllQueues)
	}
	return a
}

// WithNames shows agents' display names in snapshots.
func (a *Agents) WithNames(n Names) *Agents {
	a.names = n
	return a
}

func (a *Agents) Queue(id string) (acd.Queue, bool) { return a.cat.Queue(id) }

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

// Enqueue puts the caller in line.
func (a *Agents) Enqueue(ctx context.Context, q acd.Queue, c acd.Caller) error {
	if c.FromName == "" {
		c.FromName = c.From
	}
	c.EnqueuedAt, c.State = a.now().UnixMilli(), acd.CallerWaiting
	err := a.store.PutCaller(ctx, q.ID, c)
	a.changed(ctx, q.ID)
	return err
}

// Touch tells the queue the caller is still holding.
func (a *Agents) Touch(ctx context.Context, q acd.Queue, callID string) {
	if err := a.store.Touch(ctx, q.ID, callID); err != nil {
		a.log.Warn("queue caller touch failed", "queue", q.ID, "err", err)
	}
}

// Claim reserves agents for callID: one by the queue's strategy, or every
// free one with ring-all. Callers ahead in line who could take the same
// agents go first; agents must have the caller's skills and a usable
// registration. It returns nothing while the caller must keep waiting.
func (a *Agents) Claim(ctx context.Context, q acd.Queue, callID string) ([]acd.Target, error) {
	callers, err := a.store.Callers(ctx, q.ID)
	if err != nil {
		return nil, err
	}
	me, ahead := lineup(callers, callID, a.now().UnixMilli())
	var need []string
	if me != nil {
		need = me.Skills
	}
	states, err := a.store.Agents(ctx, q.ID, q.Agents)
	if err != nil {
		return nil, err
	}
	contacts := map[string]string{}
	var free []string
	for _, ext := range q.Agents {
		if !q.HasSkills(ext, need) {
			continue
		}
		reg, _ := a.regs.Get(ctx, ext)
		if reg == nil {
			continue
		}
		if c := contactURI(reg.Contact); c != "" {
			contacts[ext] = c
			if st := states[ext]; st.Activity == acd.Idle && !st.Paused {
				free = append(free, ext)
			}
		}
	}
	if len(free) == 0 {
		return nil, nil
	}
	blocking := 0
	for _, c := range ahead {
		if slices.ContainsFunc(free, func(ext string) bool { return q.HasSkills(ext, c.Skills) }) {
			blocking++
		}
	}
	if blocking >= len(free) || (q.Strategy == acd.RingAll && blocking > 0) {
		return nil, nil
	}
	exts, err := a.store.Claim(ctx, q, free, callID)
	if err != nil || len(exts) == 0 {
		return nil, err
	}
	out := make([]acd.Target, 0, len(exts))
	for _, ext := range exts {
		out = append(out, acd.Target{Ext: ext, Contact: contacts[ext]})
	}
	agent := ""
	if len(exts) == 1 {
		agent = exts[0]
	}
	return out, a.setCaller(ctx, q.ID, callID, func(c *acd.Caller) { c.State, c.Agent = acd.CallerRinging, agent })
}

// lineup finds callID among callers (in service order) and the callers still
// in line ahead of it. A caller missing from the list waits behind everyone.
func lineup(callers []acd.Caller, callID string, now int64) (*acd.Caller, []acd.Caller) {
	var ahead []acd.Caller
	for i := range callers {
		c := callers[i]
		if c.ID == callID {
			return &c, ahead
		}
		if c.InLine(now) {
			ahead = append(ahead, c)
		}
	}
	return nil, ahead
}

// Drop frees agents that were rung for callID but are not needed.
func (a *Agents) Drop(ctx context.Context, callID string, exts ...string) {
	for _, ext := range exts {
		if _, err := a.store.Release(ctx, ext, callID); err != nil {
			a.log.Warn("queue agent release failed", "agent", ext, "err", err)
		}
	}
}

// NoAnswer frees agents who did not take the call and puts the caller back
// in line.
func (a *Agents) NoAnswer(ctx context.Context, q acd.Queue, callID string, exts ...string) {
	a.Drop(ctx, callID, exts...)
	if err := a.setCaller(ctx, q.ID, callID, func(c *acd.Caller) { c.State, c.Agent = acd.CallerWaiting, "" }); err != nil {
		a.log.Warn("queue caller update failed", "queue", q.ID, "err", err)
	}
}

func (a *Agents) Connected(ctx context.Context, q acd.Queue, callID, ext string) {
	if _, err := a.store.Connect(ctx, q.ID, ext, callID); err != nil {
		a.log.Warn("queue agent connect failed", "queue", q.ID, "agent", ext, "err", err)
	}
	err := a.setCaller(ctx, q.ID, callID, func(c *acd.Caller) {
		c.State, c.Agent, c.ConnectedAt = acd.CallerConnected, ext, a.now().UnixMilli()
	})
	if err != nil {
		a.log.Warn("queue caller update failed", "queue", q.ID, "err", err)
	}
}

// Leave removes the caller. The agent who served them goes into wrap-up; one
// still ringing is freed.
func (a *Agents) Leave(ctx context.Context, q acd.Queue, callID string) {
	c, err := a.store.GetCaller(ctx, q.ID, callID)
	if err != nil || c == nil {
		return
	}
	_ = a.store.RemoveCaller(ctx, q.ID, callID)
	if c.Agent != "" {
		if c.State == acd.CallerConnected {
			talk := time.Duration(a.now().UnixMilli()-c.ConnectedAt) * time.Millisecond
			_, _ = a.store.Finish(ctx, q.ID, c.Agent, callID, q.WrapUp, talk)
		} else {
			_, _ = a.store.Release(ctx, c.Agent, callID)
		}
	}
	a.changed(ctx, q.ID)
}

// AwaitCallback keeps the caller's place after they hang up, to be called
// back on their number.
func (a *Agents) AwaitCallback(ctx context.Context, q acd.Queue, callID string) error {
	return a.setCaller(ctx, q.ID, callID, func(c *acd.Caller) {
		c.State, c.Agent, c.NotBefore, c.Lease = acd.CallerCallback, "", 0, 0
	})
}

// DueCallbacks lists callbacks ready to place (or abandoned by their
// engine), in service order.
func (a *Agents) DueCallbacks(ctx context.Context, q acd.Queue) ([]acd.Caller, error) {
	callers, err := a.store.Callers(ctx, q.ID)
	if err != nil {
		return nil, err
	}
	now := a.now().UnixMilli()
	var out []acd.Caller
	for _, c := range callers {
		if (c.State == acd.CallerCallback && c.NotBefore <= now) || (c.State == acd.CallerCalling && c.Lease < now) {
			out = append(out, c)
		}
	}
	return out, nil
}

// TakeCallback makes this engine the one placing a callback.
func (a *Agents) TakeCallback(ctx context.Context, q acd.Queue, callID string) (bool, error) {
	return a.store.TakeCallback(ctx, q.ID, callID, CallbackLease)
}

// RetryCallback puts a callback back in line, not before at; tried counts
// a failed attempt to reach the customer.
func (a *Agents) RetryCallback(ctx context.Context, q acd.Queue, callID string, at time.Time, tried bool) {
	err := a.setCaller(ctx, q.ID, callID, func(c *acd.Caller) {
		c.State, c.Agent, c.Lease, c.NotBefore = acd.CallerCallback, "", 0, at.UnixMilli()
		if tried {
			c.Attempts++
		}
	})
	if err != nil {
		a.log.Warn("queue callback update failed", "queue", q.ID, "err", err)
	}
}

// Wait is the caller's place in line (1 = next) and the estimated wait, 0
// when the queue has no history yet.
func (a *Agents) Wait(ctx context.Context, q acd.Queue, callID string) (int, time.Duration, error) {
	callers, err := a.store.Callers(ctx, q.ID)
	if err != nil {
		return 0, 0, err
	}
	me, ahead := lineup(callers, callID, a.now().UnixMilli())
	if me == nil {
		return 0, 0, nil
	}
	pos := len(ahead) + 1
	online, _, err := a.Availability(ctx, q)
	if err != nil {
		return pos, 0, err
	}
	aht, err := a.store.AHT(ctx, q.ID)
	if err != nil || aht <= 0 {
		return pos, 0, err
	}
	rounds := math.Ceil(float64(pos) / float64(max(1, online)))
	return pos, time.Duration(rounds * float64(aht)), nil
}

// PresenceChanged refreshes the queues ext is an agent of, after the
// extension registered or unregistered.
func (a *Agents) PresenceChanged(ext string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, id := range a.cat.QueuesFor(ext) {
		a.changed(ctx, id)
	}
}

func (a *Agents) setCaller(ctx context.Context, queue, callID string, update func(*acd.Caller)) error {
	c, err := a.store.GetCaller(ctx, queue, callID)
	if err != nil || c == nil {
		return err
	}
	update(c)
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
