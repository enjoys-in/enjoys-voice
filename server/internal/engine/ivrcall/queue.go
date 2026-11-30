package ivrcall

import (
	"context"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

const (
	queueGreeting = "Please hold while we connect you to an agent."
	queueTimedOut = "All of our agents are busy. Please try again later. Goodbye."
	queuePoll     = 1500 * time.Millisecond
)

type QueueConfig struct {
	MOH         string
	RingTimeout time.Duration
	MaxWait     time.Duration
	Domain      string
}

// QueueAgents assigns queue callers to agents (queues.Agents).
type QueueAgents interface {
	Queue(id string) (acd.Queue, bool)
	Enqueue(ctx context.Context, q acd.Queue, callID, from, fromName string) error
	Claim(ctx context.Context, q acd.Queue, callID string) (ext, contact string, err error)
	NoAnswer(ctx context.Context, q acd.Queue, callID, ext string)
	Connected(ctx context.Context, q acd.Queue, callID, ext string)
	Leave(ctx context.Context, q acd.Queue, callID string)
}

type QueueOutcome string

const (
	QueueConnected QueueOutcome = "connected"
	QueueAbandoned QueueOutcome = "abandoned"
	QueueTimeout   QueueOutcome = "timeout"
	QueueFailed    QueueOutcome = "failed"
)

// Queue answers the caller, holds them in q and connects the first agent
// who answers. It returns when the call is over, with the agent who took it.
func (s *Service) Queue(ctx context.Context, call ivr.Call, q acd.Queue, req *drachtio.Request, res *drachtio.Response) (QueueOutcome, string) {
	log := s.log.With("call_id", call.ID, "from", call.Caller)
	m, callCtx, hangup, err := s.connect(ctx, call, req, res, log)
	if err != nil {
		return QueueFailed, ""
	}
	defer hangup()
	return m.holdForAgent(callCtx, q)
}

// holdForAgent plays hold music and rings agents one at a time until one
// answers, the caller hangs up or the maximum wait passes.
func (m *media) holdForAgent(ctx context.Context, q acd.Queue) (QueueOutcome, string) {
	agents, cfg := m.svc.agents, m.svc.cfg.Queue
	if agents == nil {
		return QueueFailed, ""
	}
	log := m.log.With("queue", q.ID)
	if err := agents.Enqueue(ctx, q, m.call.ID, m.call.Caller, m.call.CallerName); err != nil {
		log.Warn("queue enqueue failed", "err", err)
	}
	defer func() {
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
		defer cancel()
		agents.Leave(lctx, q, m.call.ID)
	}()

	m.Play(ctx, ivr.SayPrefix+queueGreeting)
	m.startMOH(ctx)
	log.Info("caller waiting in queue")

	deadline := time.Now().Add(cfg.MaxWait)
	for ctx.Err() == nil && time.Now().Before(deadline) {
		ext, contact, err := agents.Claim(ctx, q, m.call.ID)
		if err != nil {
			log.Warn("queue agent claim failed", "err", err)
		}
		if ext == "" {
			if !sleep(ctx, queuePoll) {
				break
			}
			continue
		}
		if m.offer(ctx, q, ext, contact) {
			return QueueConnected, ext
		}
		if ctx.Err() == nil {
			agents.NoAnswer(ctx, q, m.call.ID, ext)
			m.startMOH(ctx)
		}
	}
	if ctx.Err() != nil || m.HungUp() {
		log.Info("caller left the queue")
		return QueueAbandoned, ""
	}
	log.Info("queue wait timed out")
	m.stopMOH(ctx)
	m.Play(ctx, ivr.SayPrefix+queueTimedOut)
	return QueueTimeout, ""
}

// offer rings one agent and, if they answer, bridges them to the caller and
// holds the call until either side hangs up.
func (m *media) offer(ctx context.Context, q acd.Queue, ext, contact string) bool {
	log := m.log.With("queue", q.ID, "agent", ext)
	log.Info("ringing queue agent", "contact", contact)
	a := m.ring(ctx, contact, m.svc.cfg.Queue.RingTimeout, drachtio.Headers{"X-Queue": q.Name}, log)
	if a == nil {
		return false
	}
	return m.connectCaller(ctx, a, log, func() { m.svc.agents.Connected(ctx, q, m.call.ID, ext) })
}

func (m *media) startMOH(ctx context.Context) {
	if err := m.ep.ExecuteAsync(ctx, "playback", m.svc.cfg.Queue.MOH); err != nil && !m.HungUp() {
		m.log.Warn("hold music failed", "err", err)
	}
}

func (m *media) stopMOH(ctx context.Context) {
	_, _ = m.ep.API(ctx, "uuid_break", m.ep.UUID, "all")
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
