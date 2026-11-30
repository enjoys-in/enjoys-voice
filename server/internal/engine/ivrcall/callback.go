package ivrcall

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	callmedia "github.com/enjoys-in/enjoys-voice/api/internal/engine/media"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

const (
	callbackHold        = "Please hold while we connect your call."
	callbackUnreachable = "The other party could not be reached. Goodbye."
)

var (
	ErrDestinationUnreachable = errors.New("destination unreachable")
	ErrCustomerUnreachable    = errors.New("customer unreachable")
)

// Callback dials two phone numbers through the trunk and bridges them on
// FreeSWITCH: the business line (destination) first, then, once it answers,
// the customer, so a customer is never rung for a line that is down. It
// returns when the call is over.
func (s *Service) Callback(ctx context.Context, call ivr.Call, destination, customer, callerID string) error {
	log := s.log.With("call_id", call.ID, "destination", destination, "customer", customer)
	ms := s.media()
	if s.trunk == nil || ms == nil || !ms.Connected() {
		return errNoMedia
	}

	business, err := s.dialOut(ctx, ms, destination, callerID)
	if err != nil {
		log.Info("callback destination not reached", "err", err)
		return ErrDestinationUnreachable
	}
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var legs []func(context.Context)
	defer func() {
		tctx, tcancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
		defer tcancel()
		for _, destroy := range legs {
			destroy(tctx)
		}
	}()
	legs = append(legs, business.destroy)

	hungUp := new(atomic.Bool)
	watch := func(l outLeg) {
		l.dialog.OnDestroy(func(*drachtio.Request, string) { hungUp.Store(true); cancel() })
		l.ep.OnDestroy(func(string) { hungUp.Store(true); cancel() })
	}
	watch(business)

	m := &media{svc: s, ep: business.ep, ms: ms, call: call, hungUp: hungUp, log: log}
	s.prepareVoice(callCtx, business.ep, log)
	m.Play(callCtx, ivr.SayPrefix+callbackHold)

	cust, err := s.dialOut(callCtx, ms, customer, callerID)
	if err != nil {
		log.Info("callback customer not reached", "err", err)
		m.Play(callCtx, ivr.SayPrefix+callbackUnreachable)
		return ErrCustomerUnreachable
	}
	legs = append(legs, cust.destroy)
	watch(cust)

	if err := business.ep.Bridge(callCtx, cust.ep); err != nil {
		return fmt.Errorf("bridge: %w", err)
	}
	if err := s.calls.SetStatus(callCtx, call.ID, "answered"); err != nil {
		log.Warn("call log failed", "err", err)
	}
	log.Info("callback connected")
	<-callCtx.Done()
	log.Info("callback ended")
	return nil
}

type outLeg struct {
	dialog *drachtio.Dialog
	ep     *mrf.Endpoint
}

func (l outLeg) destroy(ctx context.Context) {
	_ = l.dialog.Destroy(ctx, nil)
	_ = l.ep.Destroy(ctx)
}

// dialOut calls number through the trunk with a FreeSWITCH endpoint as the
// media, returning once it answers.
func (s *Service) dialOut(ctx context.Context, ms *mrf.MediaServer, number, callerID string) (outLeg, error) {
	ep, err := ms.CreateEndpoint(ctx, mrf.EndpointOptions{})
	if err != nil {
		return outLeg{}, err
	}
	d, err := s.trunk.Originate(ctx, number, ep.Local().SDP, callerID)
	if err != nil {
		_ = ep.Destroy(context.WithoutCancel(ctx))
		return outLeg{}, err
	}
	if _, err := ep.Modify(ctx, d.Remote().SDP); err != nil {
		tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
		defer cancel()
		_ = d.Destroy(tctx, nil)
		_ = ep.Destroy(tctx)
		return outLeg{}, err
	}
	callmedia.RelayReinvites(d, callmedia.EndpointOffer(ep), s.log)
	return outLeg{dialog: d, ep: ep}, nil
}
