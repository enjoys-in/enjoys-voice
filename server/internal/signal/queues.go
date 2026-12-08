package signal

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/queues"
)

// Queues serves live call-queue state (Node's QueueService over the socket):
// supervisors and agents watch snapshots, and agents pause themselves.
type Queues interface {
	Snapshot(ctx context.Context, id string) (*queues.QueueSnapshot, error)
	SnapshotAll(ctx context.Context) ([]queues.QueueSnapshot, error)
	SetPaused(ctx context.Context, queueID, ext string, paused bool) (bool, error)
	SetPausedAll(ctx context.Context, ext string, paused bool) ([]string, error)
}

func (s *Server) queues(ctx context.Context, cl *client, m inbound) {
	if s.deps.Queues == nil {
		cl.send(queueError("Queues unavailable"))
		return
	}
	var body struct {
		QueueID string `json:"queueId"`
	}
	_ = json.Unmarshal(m.raw, &body)
	queueID := strings.TrimSpace(body.QueueID)

	if m.Type == "subscribe_queues" {
		cl.setFlag(&cl.queues, true)
		s.sendAllQueues(ctx, cl)
		return
	}
	switch m.Action {
	case "pause", "unpause":
		s.pauseAgent(ctx, cl, queueID, m.Action == "pause")
	case "snapshot":
		if queueID == "" {
			s.sendAllQueues(ctx, cl)
			return
		}
		snap, err := s.deps.Queues.Snapshot(ctx, queueID)
		switch {
		case err != nil:
			s.queuesUnavailable(cl, err)
		case snap == nil:
			cl.send(queueError("Unknown queue"))
		default:
			cl.send(msg{"type": "queue_event", "event": "queue", "queueId": queueID, "queue": snap})
		}
	default:
		cl.send(queueError("Unknown action: " + m.Action))
	}
}

// pauseAgent pauses or resumes the connected user only, in one queue or in
// every queue they belong to.
func (s *Server) pauseAgent(ctx context.Context, cl *client, queueID string, paused bool) {
	changed := []string{}
	if queueID != "" {
		ok, err := s.deps.Queues.SetPaused(ctx, queueID, cl.ext, paused)
		if err != nil {
			s.queuesUnavailable(cl, err)
			return
		}
		if ok {
			changed = append(changed, queueID)
		}
	} else {
		ids, err := s.deps.Queues.SetPausedAll(ctx, cl.ext, paused)
		if err != nil {
			s.queuesUnavailable(cl, err)
			return
		}
		if ids != nil {
			changed = ids
		}
	}
	cl.send(msg{"type": "queue_event", "event": "agent_state", "extension": cl.ext, "paused": paused, "queues": changed})
}

func (s *Server) sendAllQueues(ctx context.Context, cl *client) {
	all, err := s.deps.Queues.SnapshotAll(ctx)
	if err != nil {
		s.queuesUnavailable(cl, err)
		return
	}
	if all == nil {
		all = []queues.QueueSnapshot{}
	}
	cl.send(msg{"type": "queue_event", "event": "snapshot", "queues": all})
}

// relayQueue re-snapshots a changed queue for every subscriber.
func (s *Server) relayQueue(queueID string) {
	if s.deps.Queues == nil || queueID == "" {
		return
	}
	var subscribers []*client
	for _, c := range s.hub.all() {
		if c.flag(&c.queues) {
			subscribers = append(subscribers, c)
		}
	}
	if len(subscribers) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if queueID == queues.AllQueues {
		for _, c := range subscribers {
			s.sendAllQueues(ctx, c)
		}
		return
	}
	snap, err := s.deps.Queues.Snapshot(ctx, queueID)
	if err != nil || snap == nil {
		if err != nil {
			s.log.Warn("queue snapshot failed", "queue", queueID, "err", err)
		}
		return
	}
	b, err := marshal(msg{"type": "queue_event", "event": "queue", "queueId": queueID, "queue": snap})
	if err != nil {
		return
	}
	for _, c := range subscribers {
		c.sendRaw(b)
	}
}

func (s *Server) queuesUnavailable(cl *client, err error) {
	s.log.Warn("queue state unavailable", "err", err)
	cl.send(queueError("Queues unavailable"))
}

func queueError(message string) msg {
	return msg{"type": "queue_event", "event": "error", "message": message}
}
