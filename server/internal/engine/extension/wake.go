package extension

import (
	"context"
	"log/slog"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/push"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

const (
	wakePoll    = 500 * time.Millisecond
	pushTimeout = 10 * time.Second
)

// Pusher wakes a user's mobile app for an incoming call, reporting how many
// devices it reached.
type Pusher interface {
	IncomingCall(ctx context.Context, ext string, c push.IncomingCall) (int, error)
}

// wake pushes the incoming call to the callee's phone. When they were
// offline it rings the caller and waits for the woken app to register,
// returning the registration to ring (nil when it never came) and whether
// the caller hung up meanwhile. A callee on Do Not Disturb is not woken.
func (s *Service) wake(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response, target string, reg *store.Registration, log *slog.Logger) (*store.Registration, bool) {
	if s.Push == nil || (reg != nil && !s.PushAlways) {
		return reg, false
	}
	if dnd, _ := s.Profiles.DND(ctx, target); dnd {
		return reg, false
	}
	incoming := push.IncomingCall{CallID: call.ID, From: call.Caller, FromName: call.CallerName, To: target}
	if reg != nil {
		go func() {
			pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pushTimeout)
			defer cancel()
			if _, err := s.Push.IncomingCall(pctx, target, incoming); err != nil {
				log.Warn("push failed", "err", err)
			}
		}()
		return reg, false
	}

	sent, err := s.Push.IncomingCall(ctx, target, incoming)
	if err != nil {
		log.Warn("push failed", "err", err)
	}
	if sent == 0 {
		return nil, false
	}
	log.Info("callee offline: woke their app", "devices", sent)
	_ = res.Send(180, "", nil)
	reg = s.awaitRegistration(ctx, req, target, log)
	return reg, reg == nil && req.IsCanceled()
}

// awaitRegistration waits up to WakeWait for target to register, giving up
// early when the caller hangs up.
func (s *Service) awaitRegistration(ctx context.Context, req *drachtio.Request, target string, log *slog.Logger) *store.Registration {
	deadline := time.NewTimer(s.WakeWait)
	defer deadline.Stop()
	tick := time.NewTicker(wakePoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-req.Canceled():
			return nil
		case <-deadline.C:
			log.Info("woken app did not register in time", "waited", s.WakeWait)
			return nil
		case <-tick.C:
			if reg, _ := s.Registrations.Get(ctx, target); reg != nil {
				log.Info("woken app registered")
				return reg
			}
		}
	}
}
