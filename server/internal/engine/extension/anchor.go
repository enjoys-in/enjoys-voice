package extension

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/media"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/transfer"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

// ErrAnchorUnavailable means anchoring couldn't start (no media server);
// the callee can still be rung directly.
var ErrAnchorUnavailable = errors.New("extension: media anchoring unavailable")

// AnchoredCall is a connected call whose audio runs caller ⇄ FreeSWITCH ⇄ callee.
type AnchoredCall interface {
	// Done closes when either side hangs up.
	Done() <-chan struct{}
	// Hangup ends both legs and frees both media endpoints.
	Hangup(ctx context.Context)
}

// Anchor rings a registered callee with the call's media on FreeSWITCH.
// Errors carry the callee's SIP status, as with a direct ring; timedOut
// reports the ring timeout. ErrAnchorUnavailable means ring directly.
type Anchor interface {
	Connect(ctx context.Context, call *dispatch.Call, req *drachtio.Request, uri string, timeout time.Duration) (ac AnchoredCall, timedOut bool, err error)
}

// MediaAnchor anchors calls on FreeSWITCH. The callee is invited without an
// offer, so their browser offers WebRTC in its 2xx (FreeSWITCH can't offer
// WebRTC itself); FreeSWITCH answers that offer in the callee's ACK. Only then
// is the caller answered onto FreeSWITCH and the two legs bridged, so until
// the callee answers the caller is untouched and busy / no-answer / offline
// handling still applies.
type MediaAnchor struct {
	SIP   func() *drachtio.Client
	Media func() *mrf.MediaServer
	// Log is optional; slog.Default() is used when nil.
	Log *slog.Logger
}

func (a *MediaAnchor) Connect(ctx context.Context, call *dispatch.Call, req *drachtio.Request, uri string, timeout time.Duration) (AnchoredCall, bool, error) {
	srf, ms := a.SIP(), a.Media()
	if srf == nil || ms == nil || !ms.Connected() {
		return nil, false, ErrAnchorUnavailable
	}

	pending, timedOut, err := inviteOfferless(ctx, srf, call, req, uri, timeout)
	if err != nil {
		return nil, timedOut, err
	}

	var callee *drachtio.Dialog
	calleeEP, err := ms.ConnectOffer(ctx, pending.SDP, mrf.EndpointOptions{}, func(answer string) error {
		d, err := pending.Ack(answer)
		callee = d
		return err
	})
	if err != nil {
		if callee == nil {
			pending.Discard()
		} else {
			release(callee)
		}
		return nil, false, anchorFailed("callee media", err)
	}

	callerEP, caller, err := ms.ConnectCaller(ctx, req, mrf.ConnectOptions{})
	if err != nil {
		release(callee)
		releaseEndpoint(calleeEP)
		return nil, false, anchorFailed("caller media", err)
	}

	ac := newAnchoredCall(caller, callee, callerEP, calleeEP)
	if err := callerEP.Bridge(ctx, calleeEP); err != nil {
		ac.Hangup(context.Background())
		return nil, false, anchorFailed("bridge", err)
	}
	log := a.Log
	if log == nil {
		log = slog.Default()
	}
	media.RelayReinvites(caller, media.EndpointOffer(callerEP), log)
	media.RelayReinvites(callee, media.EndpointOffer(calleeEP), log)
	return ac, false, nil
}

// inviteOfferless rings the callee with an offerless INVITE, relaying their
// ringing to the caller. A caller CANCEL or the ring timeout cancels it.
func inviteOfferless(ctx context.Context, srf *drachtio.Client, call *dispatch.Call, req *drachtio.Request, uri string, timeout time.Duration) (*drachtio.PendingUAC, bool, error) {
	ringCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var expired atomic.Bool
	if timeout > 0 {
		timer := time.AfterFunc(timeout, func() {
			expired.Store(true)
			cancel()
		})
		defer timer.Stop()
	}
	go func() {
		select {
		case <-req.Canceled():
			cancel()
		case <-ringCtx.Done():
		}
	}()

	pending, err := srf.CreateUACOffer(ringCtx, uri, drachtio.UACOptions{
		CallingNumber: call.Caller,
		CallingName:   call.CallerName,
		CalledNumber:  call.Route.Target,
		OnProvisional: func(r *drachtio.ReceivedResponse) {
			if (r.StatusCode == 180 || r.StatusCode == 183) && !req.Res.Finished() {
				_ = req.Res.Send(180, "", nil)
			}
		},
	})
	if err != nil {
		return nil, expired.Load(), err
	}
	return pending, false, nil
}

// anchorFailed reports a failure after the callee answered as 488, so the
// ring falls through to the generic failure handling (not busy / offline).
func anchorFailed(step string, err error) error {
	return errors.Join(&drachtio.SipError{Status: 488, Reason: "anchoring failed: " + step}, err)
}

type anchoredCall struct {
	caller, callee     *drachtio.Dialog
	callerEP, calleeEP *mrf.Endpoint
	done               chan struct{}
}

func newAnchoredCall(caller, callee *drachtio.Dialog, callerEP, calleeEP *mrf.Endpoint) *anchoredCall {
	ac := &anchoredCall{caller: caller, callee: callee, callerEP: callerEP, calleeEP: calleeEP, done: make(chan struct{})}
	go func() {
		select {
		case <-caller.Done():
		case <-callee.Done():
		case <-callerEP.Done():
		case <-calleeEP.Done():
		}
		close(ac.done)
	}()
	return ac
}

func (ac *anchoredCall) Done() <-chan struct{} { return ac.done }

// Legs returns the caller's and callee's legs, so the call can be
// transferred.
func (ac *anchoredCall) Legs() (caller, callee *transfer.Leg) {
	return &transfer.Leg{Dialog: ac.caller, EP: ac.callerEP}, &transfer.Leg{Dialog: ac.callee, EP: ac.calleeEP}
}

func (ac *anchoredCall) Hangup(ctx context.Context) {
	_ = ac.caller.Destroy(ctx, nil)
	_ = ac.callee.Destroy(ctx, nil)
	_ = ac.callerEP.Destroy(ctx)
	_ = ac.calleeEP.Destroy(ctx)
}

func release(d *drachtio.Dialog) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
		defer cancel()
		_ = d.Destroy(ctx, nil)
	}()
}

func releaseEndpoint(ep *mrf.Endpoint) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
		defer cancel()
		_ = ep.Destroy(ctx)
	}()
}
