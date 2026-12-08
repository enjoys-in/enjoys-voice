package queues

import (
	"context"
	"slices"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
)

// Snapshots and agent controls for dashboards, in the shapes the Node
// QueueService sends over the signaling WebSocket.

type AgentSnapshot struct {
	Extension    string `json:"extension"`
	Name         string `json:"name"`
	State        string `json:"state"`
	Paused       bool   `json:"paused"`
	CallsHandled int64  `json:"callsHandled"`
}

type CallerSnapshot struct {
	ID          string `json:"id"`
	From        string `json:"from"`
	FromName    string `json:"fromName"`
	State       string `json:"state"`
	Agent       string `json:"agent,omitempty"`
	WaitingSecs int64  `json:"waitingSecs"`
	Priority    int    `json:"priority"`
	// Position is the 1-based place among callers still in line, 0 when not.
	Position int `json:"position"`
}

type QueueStats struct {
	Waiting         int   `json:"waiting"`
	Connected       int   `json:"connected"`
	AgentsAvailable int   `json:"agentsAvailable"`
	AgentsTotal     int   `json:"agentsTotal"`
	LongestWaitSecs int64 `json:"longestWaitSecs"`
	Callbacks       int   `json:"callbacks"`
}

type QueueSnapshot struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	Strategy acd.Strategy     `json:"strategy"`
	Agents   []AgentSnapshot  `json:"agents"`
	Callers  []CallerSnapshot `json:"callers"`
	Stats    QueueStats       `json:"stats"`
}

// IDs lists the configured queues in display order.
func (a *Agents) IDs() []string { return a.cat.IDs() }

// QueuesFor lists the queues ext is an agent of.
func (a *Agents) QueuesFor(ext string) []string { return a.cat.QueuesFor(ext) }

// Snapshot is the live view of one queue, or nil for an unknown id. An
// agent is offline when not registered, else ringing or busy while on a
// call, else paused or available.
func (a *Agents) Snapshot(ctx context.Context, id string) (*QueueSnapshot, error) {
	q, ok := a.Queue(id)
	if !ok {
		return nil, nil
	}
	states, err := a.store.Agents(ctx, q.ID, q.Agents)
	if err != nil {
		return nil, err
	}
	waiting, err := a.store.Callers(ctx, q.ID)
	if err != nil {
		return nil, err
	}

	snap := &QueueSnapshot{ID: q.ID, Name: q.Name, Strategy: q.Strategy, Agents: []AgentSnapshot{}, Callers: []CallerSnapshot{}}
	for _, ext := range q.Agents {
		st := states[ext]
		as := AgentSnapshot{Extension: ext, Name: a.name(ctx, ext), State: a.stateOf(ctx, ext, st), Paused: st.Paused, CallsHandled: st.Handled}
		if as.State == "available" {
			snap.Stats.AgentsAvailable++
		}
		snap.Agents = append(snap.Agents, as)
	}
	snap.Stats.AgentsTotal = len(snap.Agents)

	now := a.now().UnixMilli()
	position := 0
	for _, c := range waiting {
		cs := CallerSnapshot{ID: c.ID, From: c.From, FromName: c.FromName, State: c.State, Agent: c.Agent,
			WaitingSecs: max(0, (now-c.EnqueuedAt+500)/1000), Priority: c.Priority}
		if c.InLine(now) {
			position++
			cs.Position = position
		}
		switch cs.State {
		case acd.CallerConnected:
			snap.Stats.Connected++
		case acd.CallerCallback, acd.CallerCalling:
			snap.Stats.Callbacks++
		default:
			snap.Stats.Waiting++
			snap.Stats.LongestWaitSecs = max(snap.Stats.LongestWaitSecs, cs.WaitingSecs)
		}
		snap.Callers = append(snap.Callers, cs)
	}
	return snap, nil
}

// SnapshotAll returns every queue's snapshot in definition order.
func (a *Agents) SnapshotAll(ctx context.Context) ([]QueueSnapshot, error) {
	ids := a.cat.IDs()
	out := make([]QueueSnapshot, 0, len(ids))
	for _, id := range ids {
		s, err := a.Snapshot(ctx, id)
		if err != nil {
			return nil, err
		}
		if s != nil {
			out = append(out, *s)
		}
	}
	return out, nil
}

// SetPaused sets an agent's not-ready flag in one queue, reporting whether
// it changed. Agents not on the queue's roster are ignored.
func (a *Agents) SetPaused(ctx context.Context, queueID, ext string, paused bool) (bool, error) {
	q, ok := a.Queue(queueID)
	if !ok || !slices.Contains(q.Agents, ext) {
		return false, nil
	}
	changed, err := a.store.SetPaused(ctx, q.ID, ext, paused)
	if changed {
		a.changed(ctx, q.ID)
	}
	return changed, err
}

// SetPausedAll toggles pause in every queue ext belongs to, returning the
// queues that changed.
func (a *Agents) SetPausedAll(ctx context.Context, ext string, paused bool) ([]string, error) {
	var out []string
	for _, id := range a.QueuesFor(ext) {
		changed, err := a.SetPaused(ctx, id, ext, paused)
		if err != nil {
			return out, err
		}
		if changed {
			out = append(out, id)
		}
	}
	return out, nil
}

func (a *Agents) stateOf(ctx context.Context, ext string, st acd.Agent) string {
	if reg, _ := a.regs.Get(ctx, ext); reg == nil {
		return "offline"
	}
	if st.Activity != acd.Idle {
		return string(st.Activity)
	}
	if st.Paused {
		return "paused"
	}
	return "available"
}

func (a *Agents) name(ctx context.Context, ext string) string {
	if a.names != nil {
		if n, err := a.names.Name(ctx, ext); err == nil && n != "" {
			return n
		}
	}
	return ext
}
