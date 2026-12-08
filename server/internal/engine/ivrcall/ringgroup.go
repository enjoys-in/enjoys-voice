package ivrcall

import (
	"context"
	"log/slog"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

const (
	ringGroupNoAnswer = "Sorry, nobody is available to take your call right now. Please try again later. Goodbye."
	// ringback is the North American ringing cadence, played while members ring.
	ringback = "tone_stream://%(2000,4000,440,480);loops=-1"
)

// RingGroup answers the caller and rings the group's members, all at once
// or one after another, connecting the first to answer. When nobody does,
// the group's no-answer destination takes the call. Phone numbers are not
// rung for calls that came in from the trunk. It returns the call's status
// for the log, or "" with the caller untouched when no member can be rung.
func (s *Service) RingGroup(ctx context.Context, call ivr.Call, g store.RingGroup, fromTrunk bool, req *drachtio.Request, res *drachtio.Response) string {
	members := s.dialable(g.Members, fromTrunk)
	if len(members) == 0 && g.NoAnswer.Type == "" {
		return ""
	}
	log := s.log.With("call_id", call.ID, "from", call.Caller, "ring_group", g.Extension)
	m, callCtx, hangup, err := s.connect(ctx, call, req, res, log)
	if err != nil {
		return "failed"
	}
	defer hangup()
	return m.ringGroup(callCtx, g, members, log)
}

// ringGroup rings members for a caller already answered.
func (m *media) ringGroup(callCtx context.Context, g store.RingGroup, members []string, log *slog.Logger) string {
	s := m.svc
	call := m.call
	ring := g.Ring
	if ring <= 0 {
		ring = s.cfg.Queue.RingTimeout
	}
	if len(members) > 0 {
		m.startMOH(callCtx, ringback)
		var a *answered
		if g.Sequential {
			for _, member := range members {
				if a = m.dialMember(callCtx, member, ring, log); a != nil || callCtx.Err() != nil {
					break
				}
			}
		} else {
			a = m.ringAll(callCtx, members, ring, log)
		}
		if a != nil {
			m.connectCaller(callCtx, a, log, func() {
				if err := s.calls.SetStatus(callCtx, call.ID, "answered"); err != nil {
					log.Warn("call log failed", "err", err)
				}
			})
			return "answered"
		}
		m.stopMOH(callCtx)
	}
	if m.HungUp() {
		return "missed"
	}
	log.Info("ring group not answered", "no_answer", g.NoAnswer.Type)
	return m.divert(callCtx, g.NoAnswer, log)
}

func (s *Service) dialable(members []string, fromTrunk bool) []string {
	out := make([]string, 0, len(members))
	for _, n := range members {
		if extensionNumber.MatchString(n) || (!fromTrunk && s.trunk != nil && phoneNumber.MatchString(n)) {
			out = append(out, n)
		}
	}
	return out
}

// dialMember rings an extension at its registration, or a phone number
// through the trunk.
func (m *media) dialMember(ctx context.Context, member string, ring time.Duration, log *slog.Logger) *answered {
	log = log.With("member", member)
	if extensionNumber.MatchString(member) {
		contact := m.contactOf(ctx, member)
		if contact == "" {
			log.Info("ring group member not registered")
			return nil
		}
		a := m.ring(ctx, contact, ring, nil, log)
		if a != nil {
			a.user = member
		}
		return a
	}
	dctx, cancel := context.WithTimeout(ctx, ring)
	defer cancel()
	leg, err := m.svc.dialOut(dctx, m.ms, member, "")
	if err != nil {
		log.Info("ring group member not answered", "err", err)
		return nil
	}
	return &answered{uac: leg.dialog, leg: leg.ep}
}

// ringAll rings every member at once and keeps the first to answer.
func (m *media) ringAll(ctx context.Context, members []string, ring time.Duration, log *slog.Logger) *answered {
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan *answered, len(members))
	for _, member := range members {
		go func() { results <- m.dialMember(rctx, member, ring, log) }()
	}
	var win *answered
	for range members {
		switch a := <-results; {
		case a == nil:
		case win == nil:
			win = a
			cancel()
		default:
			a.hangup(ctx)
		}
	}
	return win
}

// divert sends an answered caller to d, returning the call's status.
func (m *media) divert(ctx context.Context, d store.Destination, log *slog.Logger) string {
	switch d.Type {
	case acd.OverflowExtension:
		if m.transferToExtension(ctx, ivr.TransferTarget{Extension: d.Target}) {
			return "answered"
		}
		return "missed"
	case acd.OverflowVoicemail:
		if m.svc.cfg.Voicemail.Enabled && m.record(ctx, d.Target, ivr.VoicemailOptions{}) {
			return "voicemail"
		}
	case acd.OverflowQueue:
		if q, ok := m.queueFor(d.Target); ok {
			if out, _ := m.queue(ctx, q, ivr.QueueRequest{Queue: q.ID, OverflowTimeout: true, OverflowUnavailable: true}); out == QueueConnected || out == QueueOverflowed {
				return "answered"
			}
			return "missed"
		}
	case acd.OverflowIVR:
		if m.runFlow(ctx, d.Target, log) {
			return "answered"
		}
	}
	if !m.HungUp() {
		m.Play(ctx, ivr.SayPrefix+ringGroupNoAnswer)
	}
	return "missed"
}
