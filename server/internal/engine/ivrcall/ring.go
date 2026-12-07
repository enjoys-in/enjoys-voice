package ivrcall

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	callmedia "github.com/enjoys-in/enjoys-voice/api/internal/engine/media"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/transfer"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

const (
	transferHold     = "Please hold while we transfer your call."
	transferNoAnswer = "Sorry, that person is not available right now."
	screenPrompt     = "You have a call from %s. Press 1 to accept."
	screenWait       = 8 * time.Second
)

// Registrations finds where an extension is registered.
type Registrations interface {
	Get(ctx context.Context, ext string) (*store.Registration, error)
}

// answered is an outbound call that picked up: the phone's dialog and the
// FreeSWITCH endpoint carrying its media, not yet bridged to the caller.
type answered struct {
	uac *drachtio.Dialog
	leg *mrf.Endpoint
	// user is the extension that answered, "" for a phone number.
	user string
	// release runs once the leg is hung up, e.g. to bill a trunk call.
	release func()
}

func (a *answered) hangup(ctx context.Context) {
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
	defer cancel()
	_ = a.uac.Destroy(tctx, nil)
	_ = a.leg.Destroy(tctx)
	if a.release != nil {
		a.release()
		a.release = nil
	}
}

// ring calls contact as the IVR caller for up to timeout.
func (m *media) ring(ctx context.Context, contact string, timeout time.Duration, headers drachtio.Headers, log *slog.Logger) *answered {
	srf := m.svc.sip()
	if srf == nil {
		return nil
	}
	leg, err := m.ms.CreateEndpoint(ctx, mrf.EndpointOptions{})
	if err != nil {
		log.Warn("ivr ring endpoint failed", "err", err)
		return nil
	}
	h := drachtio.Headers{"From": m.callerFrom()}
	for k, v := range headers {
		h[k] = v
	}
	ringCtx, stop := context.WithTimeout(ctx, timeout)
	uac, err := srf.CreateUAC(ringCtx, contact, drachtio.UACOptions{LocalSDP: leg.Local().SDP, Headers: h})
	stop()
	if err != nil {
		log.Info("ivr ring not answered", "err", err)
		tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
		defer cancel()
		_ = leg.Destroy(tctx)
		return nil
	}
	a := &answered{uac: uac, leg: leg}
	if ctx.Err() != nil {
		a.hangup(ctx)
		return nil
	}
	if _, err := leg.Modify(ctx, uac.Remote().SDP); err != nil {
		log.Warn("ivr ring media failed", "err", err)
		a.hangup(ctx)
		return nil
	}
	callmedia.RelayReinvites(uac, callmedia.EndpointOffer(leg), log)
	return a
}

// connectCaller bridges the caller to a and holds until either side hangs up.
func (m *media) connectCaller(ctx context.Context, a *answered, log *slog.Logger, connected func()) bool {
	m.stopMOH(ctx)
	if err := m.ep.Bridge(ctx, a.leg); err != nil {
		log.Warn("ivr bridge failed", "err", err)
		a.hangup(ctx)
		return false
	}
	if connected != nil {
		connected()
	}
	log.Info("ivr caller connected")
	if t := m.svc.transfers; t != nil && m.dlg != nil {
		caller := &transfer.Leg{Dialog: m.dlg, EP: m.ep, Number: m.call.Caller, Name: m.call.CallerName}
		callee := &transfer.Leg{Dialog: a.uac, EP: a.leg, User: a.user, Number: a.user, OnRelease: a.release}
		status := t.Bridge(m.call.ID, caller, callee).Run(ctx)
		log.Info("ivr connected call ended", "status", status)
		return true
	}
	select {
	case <-ctx.Done():
	case <-a.uac.Done():
	case <-a.leg.Done():
	}
	a.hangup(ctx)
	log.Info("ivr connected call ended")
	return true
}

// transferToExtension rings the extension's registered phone. An attended
// transfer connects only after the person answering presses 1.
func (m *media) transferToExtension(ctx context.Context, t ivr.TransferTarget) bool {
	log := m.log.With("transfer_to", t.Extension, "attended", t.Attended)
	contact := m.contactOf(ctx, t.Extension)
	if contact == "" {
		log.Info("ivr transfer target is not registered")
		m.Play(ctx, ivr.SayPrefix+transferNoAnswer)
		return false
	}
	m.Play(ctx, ivr.SayPrefix+transferHold)
	m.startMOH(ctx, "")
	ringFor := time.Duration(t.RingSeconds) * time.Second
	if ringFor <= 0 {
		ringFor = m.svc.cfg.Queue.RingTimeout
	}
	a := m.ring(ctx, contact, ringFor, nil, log)
	if a != nil {
		a.user = t.Extension
	}
	if a != nil && t.Attended && !m.accepted(ctx, a, log) {
		a.hangup(ctx)
		a = nil
	}
	if a == nil {
		if ctx.Err() == nil && !m.HungUp() {
			m.stopMOH(ctx)
			m.Play(ctx, ivr.SayPrefix+transferNoAnswer)
		}
		return false
	}
	return m.connectCaller(ctx, a, log, nil)
}

func (m *media) contactOf(ctx context.Context, ext string) string {
	if m.svc.registrations == nil || ext == "" {
		return ""
	}
	reg, err := m.svc.registrations.Get(ctx, ext)
	if err != nil {
		m.log.Warn("ivr registration lookup failed", "ext", ext, "err", err)
		return ""
	}
	if reg == nil {
		return ""
	}
	return reg.Contact
}

// accepted tells the person who answered who is calling; they take the call
// by pressing 1.
func (m *media) accepted(ctx context.Context, a *answered, log *slog.Logger) bool {
	who := m.call.CallerName
	if who == "" {
		who = spellDigits(m.call.Caller)
	}
	file := m.svc.prompts.Resolve(ctx, ivr.SayOncePrefix+fmt.Sprintf(screenPrompt, who))
	if _, err := a.leg.Execute(ctx, "set", "playback_terminators="+bargeInKeys); err != nil {
		return false
	}
	digit := m.readDigit(ctx, a.leg, file, screenWait)
	log.Info("ivr attended transfer answered", "accepted", digit == "1")
	return digit == "1"
}

func (m *media) callerFrom() string {
	name := strings.ReplaceAll(m.call.CallerName, `"`, "")
	if name == "" {
		name = m.call.Caller
	}
	return fmt.Sprintf(`"%s" <sip:%s@%s>`, name, m.call.Caller, m.svc.cfg.Queue.Domain)
}

// spellDigits spaces out a number so it is read digit by digit.
func spellDigits(s string) string {
	return strings.Join(strings.Split(s, ""), " ")
}
