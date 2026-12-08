package ivrcall

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/uid"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

const (
	callbackPoll     = 3 * time.Second
	callbackRetry    = 2 * time.Minute
	callbackAttempts = 3
	callbackDial     = 45 * time.Second
	callbackAgent    = "Queue callback for %s. Please hold while we call them."
	callbackMissed   = "The customer did not answer. We will try again later."
)

// RunCallbacks places queue callbacks until ctx ends: when a callback
// reaches the front of its queue and an agent is free, the agent is rung
// first, then the customer. start runs each callback as a live call.
func (s *Service) RunCallbacks(ctx context.Context, start func(func(context.Context)) bool) {
	if s.agents == nil {
		return
	}
	t := time.NewTicker(callbackPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.placeCallbacks(ctx, start)
		}
	}
}

func (s *Service) placeCallbacks(ctx context.Context, start func(func(context.Context)) bool) {
	ms := s.media()
	if ms == nil || !ms.Connected() {
		return
	}
	for _, id := range s.agents.IDs() {
		q, ok := s.agents.Queue(id)
		if !ok {
			continue
		}
		due, err := s.agents.DueCallbacks(ctx, q)
		if err != nil {
			s.log.Warn("queue callbacks unreadable", "queue", q.ID, "err", err)
			continue
		}
		for _, c := range due {
			if c.Attempts >= callbackAttempts {
				s.giveUpCallback(ctx, q, c)
				continue
			}
			if took, err := s.agents.TakeCallback(ctx, q, c.ID); err != nil || !took {
				continue
			}
			targets, err := s.agents.Claim(ctx, q, c.ID)
			if err != nil || len(targets) == 0 {
				s.agents.RetryCallback(ctx, q, c.ID, time.Now(), false)
				break
			}
			if !start(func(cctx context.Context) { s.placeCallback(cctx, q, c, targets) }) {
				s.agents.Drop(ctx, c.ID, extsOf(targets)...)
				s.agents.RetryCallback(ctx, q, c.ID, time.Now(), false)
				return
			}
		}
	}
}

func (s *Service) giveUpCallback(ctx context.Context, q acd.Queue, c acd.Caller) {
	if took, err := s.agents.TakeCallback(ctx, q, c.ID); err != nil || !took {
		return
	}
	s.log.Info("queue callback given up", "queue", q.ID, "call_id", c.ID, "attempts", c.Attempts)
	s.agents.Leave(ctx, q, c.ID)
	if s.history != nil && c.Row != 0 {
		_ = s.history.Ended(ctx, c.Row, "callback", time.Now())
	}
}

// placeCallback rings the claimed agents; once one answers it dials the
// customer and bridges them.
func (s *Service) placeCallback(ctx context.Context, q acd.Queue, c acd.Caller, targets []acd.Target) {
	log := s.log.With("component", "queue-callback", "queue", q.ID, "call_id", c.ID, "customer", c.From)
	ms := s.media()
	if ms == nil || !ms.Connected() {
		s.agents.Drop(ctx, c.ID, extsOf(targets)...)
		s.agents.RetryCallback(ctx, q, c.ID, time.Now().Add(callbackRetry), false)
		return
	}
	name := c.FromName
	if name == "" || name == c.From {
		name = c.From
	}
	call := ivr.Call{ID: uid.New(), Caller: c.From, CallerName: "Callback " + name, Dialed: c.From}
	m := &media{svc: s, ms: ms, call: call, hungUp: new(atomic.Bool), log: log}
	ring := q.RingTimeout
	if ring <= 0 {
		ring = s.cfg.Queue.RingTimeout
	}
	win, a := m.ringFirst(ctx, targets, ring, drachtio.Headers{"X-Queue": q.Name, "X-Queue-Callback": "1"}, log)
	if a == nil {
		s.agents.Drop(ctx, c.ID, extsOf(targets)...)
		s.agents.RetryCallback(ctx, q, c.ID, time.Now(), false)
		return
	}
	var losers []string
	for _, t := range targets {
		if t.Ext != win.Ext {
			losers = append(losers, t.Ext)
		}
	}
	s.agents.Drop(ctx, c.ID, losers...)
	defer a.hangup(ctx)
	log = log.With("agent", win.Ext)

	s.startCallLog(ctx, store.CallStart{ID: call.ID, From: "queue:" + q.ID, To: c.From, FromName: "Queue callback",
		FromExt: win.Ext, Direction: "outbound", StartedAt: time.Now()}, log)
	status := "unreachable"
	defer func() { s.finish(call.ID, status) }()

	_, _ = a.leg.PlayFile(ctx, s.prompts.Resolve(ctx, ivr.SayOncePrefix+fmt.Sprintf(callbackAgent, spellDigits(c.From))))
	dctx, stop := context.WithTimeout(ctx, callbackDial)
	cust, err := s.dialCustomer(dctx, m, c.From)
	stop()
	if err != nil {
		log.Info("queue callback customer not reached", "err", err)
		_, _ = a.leg.PlayFile(ctx, s.prompts.Resolve(ctx, ivr.SayPrefix+callbackMissed))
		s.agents.Drop(ctx, c.ID, win.Ext)
		s.agents.RetryCallback(ctx, q, c.ID, time.Now().Add(callbackRetry), true)
		return
	}
	defer cust.destroy(context.WithoutCancel(ctx))

	if err := a.leg.Bridge(ctx, cust.ep); err != nil {
		log.Warn("queue callback bridge failed", "err", err)
		s.agents.Drop(ctx, c.ID, win.Ext)
		s.agents.RetryCallback(ctx, q, c.ID, time.Now().Add(callbackRetry), true)
		status = "failed"
		return
	}
	s.agents.Connected(ctx, q, c.ID, win.Ext)
	if s.history != nil && c.Row != 0 {
		_ = s.history.Answered(ctx, c.Row, win.Ext, time.Now())
	}
	if err := s.calls.SetStatus(ctx, call.ID, "answered"); err != nil {
		log.Warn("call log failed", "err", err)
	}
	log.Info("queue callback connected")
	select {
	case <-ctx.Done():
	case <-a.uac.Done():
	case <-a.leg.Done():
	case <-cust.dialog.Done():
	case <-cust.ep.Done():
	}
	status = "ended"
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
	defer cancel()
	s.agents.Leave(lctx, q, c.ID)
	if s.history != nil && c.Row != 0 {
		_ = s.history.Ended(lctx, c.Row, "callback", time.Now())
	}
	log.Info("queue callback ended")
}

// dialCustomer calls the customer back: an extension at its registration,
// anything else through the trunk.
func (s *Service) dialCustomer(ctx context.Context, m *media, number string) (outLeg, error) {
	if extensionNumber.MatchString(number) {
		contact := m.contactOf(ctx, number)
		if contact == "" {
			return outLeg{}, fmt.Errorf("extension %s is not registered", number)
		}
		a := m.ring(ctx, contact, callbackDial, nil, m.log)
		if a == nil {
			return outLeg{}, fmt.Errorf("extension %s did not answer", number)
		}
		return outLeg{dialog: a.uac, ep: a.leg}, nil
	}
	if s.trunk == nil {
		return outLeg{}, errNoMedia
	}
	return s.dialOut(ctx, m.ms, number, "")
}

func (s *Service) startCallLog(ctx context.Context, c store.CallStart, log interface{ Warn(string, ...any) }) {
	if starter, ok := s.calls.(interface {
		Start(context.Context, store.CallStart, string) error
	}); ok {
		if err := starter.Start(ctx, c, "ringing"); err != nil {
			log.Warn("call log failed", "err", err)
		}
	}
}

func extsOf(targets []acd.Target) []string {
	out := make([]string, 0, len(targets))
	for _, t := range targets {
		out = append(out, t.Ext)
	}
	return out
}
