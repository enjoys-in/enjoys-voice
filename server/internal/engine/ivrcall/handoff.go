package ivrcall

import (
	"context"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	callmedia "github.com/enjoys-in/enjoys-voice/api/internal/engine/media"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/transfer"
	"github.com/enjoys-in/enjoys-voice/api/internal/uid"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

// HandOff takes a transferred party, already on an endpoint, through an
// IVR flow, queue, ring group or mailbox, and hangs them up when they
// leave it. ok is false, with the party untouched, for any other route.
func (s *Service) HandOff(ctx context.Context, callID string, l *transfer.Leg, route dialplan.Route) (string, bool) {
	switch route.Type {
	case dialplan.IVR, dialplan.Queue, dialplan.RingGroup, dialplan.Voicemail:
	default:
		return "", false
	}
	call := ivr.Call{ID: callID, Caller: l.Number, CallerName: l.Name, Dialed: route.Target}
	log := s.log.With("call_id", callID, "from", l.Number, "handoff", route.Type, "target", route.Target)
	m, callCtx, hangup := s.attach(ctx, call, l.Dialog, l.EP, s.media(), log)
	defer func() {
		hangup()
		l.Release()
	}()
	log.Info("transferred call handed off")
	switch route.Type {
	case dialplan.IVR:
		if m.runFlow(callCtx, route.Target, log) {
			return "answered", true
		}
	case dialplan.Queue:
		if q, ok := m.queueFor(route.Target); ok {
			out, _ := m.queue(callCtx, q, ivr.QueueRequest{Queue: q.ID, OverflowTimeout: true, OverflowUnavailable: true})
			if out == QueueConnected || out == QueueOverflowed {
				return "answered", true
			}
			return "missed", true
		}
	case dialplan.RingGroup:
		if s.groups != nil {
			if g, err := s.groups.Get(callCtx, route.Target); err == nil && g != nil {
				return m.ringGroup(callCtx, *g, s.dialable(g.Members, true), log), true
			}
		}
	case dialplan.Voicemail:
		if s.cfg.Voicemail.Enabled && m.record(callCtx, route.Target, ivr.VoicemailOptions{}) {
			return "voicemail", true
		}
		return "missed", true
	}
	if !m.HungUp() {
		m.Play(callCtx, ivr.SayPrefix+transferFailed)
	}
	return "missed", true
}

// transferToNumber connects the caller to a phone number through the
// trunk, billed to the flow's owner.
func (m *media) transferToNumber(ctx context.Context, t ivr.TransferTarget) bool {
	log := m.log.With("transfer_to", t.Number, "bill_to", t.BillTo)
	if m.svc.trunk == nil || t.BillTo == "" {
		log.Warn("ivr transfer to a phone number needs a trunk and a flow owner to bill")
		m.Play(ctx, ivr.SayPrefix+transferFailed)
		return false
	}
	m.Play(ctx, ivr.SayPrefix+transferHold)
	m.startMOH(ctx, "")
	failed := func() bool {
		if ctx.Err() == nil && !m.HungUp() {
			m.stopMOH(ctx)
			m.Play(ctx, ivr.SayPrefix+transferNoAnswer)
		}
		return false
	}
	ep, err := m.ms.CreateEndpoint(ctx, mrf.EndpointOptions{})
	if err != nil {
		log.Warn("ivr transfer endpoint failed", "err", err)
		return failed()
	}
	id := uid.New()
	m.svc.startCallLog(ctx, store.CallStart{ID: id, From: t.BillTo, FromExt: t.BillTo, To: t.Number, Direction: "outbound", StartedAt: time.Now()}, log)
	ring := time.Duration(t.RingSeconds) * time.Second
	if ring <= 0 {
		ring = 2 * m.svc.cfg.Queue.RingTimeout
	}
	rctx, cancel := context.WithTimeout(ctx, ring)
	d, bill, err := m.svc.trunk.DialBilled(rctx, id, t.BillTo, t.Number, ep.Local().SDP)
	cancel()
	if err == nil {
		if _, err = ep.Modify(ctx, d.Remote().SDP); err != nil {
			tctx, tcancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
			_ = d.Destroy(tctx, nil)
			tcancel()
		}
	}
	end := func(status string) {
		tctx, tcancel := context.WithTimeout(context.Background(), teardownTimeout)
		defer tcancel()
		_ = m.svc.calls.End(tctx, id, status, time.Now())
	}
	if err != nil {
		log.Info("ivr transfer to number not answered", "err", err)
		tctx, tcancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
		_ = ep.Destroy(tctx)
		tcancel()
		end("failed")
		return failed()
	}
	if err := m.svc.calls.SetStatus(ctx, id, "answered"); err != nil {
		log.Warn("call log failed", "err", err)
	}
	callmedia.RelayReinvites(d, callmedia.EndpointOffer(ep), log)
	at := time.Now()
	a := &answered{uac: d, leg: ep, release: func() {
		bill(time.Since(at))
		end("ended")
	}}
	return m.connectCaller(ctx, a, log, nil)
}
