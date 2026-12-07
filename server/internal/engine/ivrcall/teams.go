package ivrcall

import (
	"context"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	callmedia "github.com/enjoys-in/enjoys-voice/api/internal/engine/media"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

const (
	teamsConnecting  = "Connecting you to the meeting. Please hold."
	teamsUnavailable = "The meeting service is unavailable. Goodbye."
	teamsRejected    = "Sorry, we could not join the meeting. Please check the conference ID and try again. Goodbye."
)

type TeamsConfig struct {
	// DTMFDelay waits for the Teams greeting before keying the conference id.
	DTMFDelay time.Duration
	// JoinFail: Teams hanging up this soon after the bridge means it rejected
	// the conference id.
	JoinFail time.Duration
}

// Trunk dials out through the PSTN trunk (pstn.Service).
type Trunk interface {
	Originate(ctx context.Context, number, localSDP, callerID string) (*drachtio.Dialog, error)
	DialBilled(ctx context.Context, callID, payer, number, localSDP string) (*drachtio.Dialog, func(time.Duration), error)
}

// JoinTeams joins the caller to a Teams meeting as a phone participant: it
// dials the meeting's PSTN dial-in through the trunk, keys in the conference
// id and bridges the two legs, returning when the call is over. It reports
// whether the caller was bridged.
func (s *Service) JoinTeams(ctx context.Context, call ivr.Call, dialIn, confID string, req *drachtio.Request, res *drachtio.Response) bool {
	log := s.log.With("call_id", call.ID, "from", call.Caller, "teams_conf", confID)
	if s.trunk == nil {
		_ = res.Send(503, "", nil)
		return false
	}
	m, callCtx, hangup, err := s.connect(ctx, call, req, res, log)
	if err != nil {
		return false
	}
	defer hangup()
	m.Play(callCtx, ivr.SayPrefix+teamsConnecting)

	meeting, err := m.ms.CreateEndpoint(callCtx, mrf.EndpointOptions{})
	if err != nil {
		log.Warn("teams endpoint failed", "err", err)
		m.Play(callCtx, ivr.SayPrefix+teamsUnavailable)
		return false
	}
	uac, err := s.trunk.Originate(callCtx, dialIn, meeting.Local().SDP, "")
	if err != nil {
		log.Warn("teams dial-in failed", "dial_in", dialIn, "err", err)
		_ = meeting.Destroy(context.WithoutCancel(ctx))
		m.Play(callCtx, ivr.SayPrefix+teamsUnavailable)
		return false
	}
	teardown := func() {
		tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
		defer cancel()
		_ = uac.Destroy(tctx, nil)
		_ = meeting.Destroy(tctx)
	}
	defer teardown()

	if _, err := meeting.Modify(callCtx, uac.Remote().SDP); err != nil {
		log.Warn("teams media failed", "err", err)
		return false
	}
	callmedia.RelayReinvites(uac, callmedia.EndpointOffer(meeting), log)
	if !sleep(callCtx, s.cfg.Teams.DTMFDelay) {
		return false
	}
	if _, err := meeting.Execute(callCtx, "send_dtmf", confID+"#"); err != nil {
		log.Warn("teams conference id not sent", "err", err)
	}
	bridgedAt := time.Now()
	if err := m.ep.Bridge(callCtx, meeting); err != nil {
		log.Warn("teams bridge failed", "err", err)
		return false
	}
	log.Info("caller joined teams meeting", "dial_in", dialIn)
	if err := s.calls.SetStatus(callCtx, call.ID, "answered"); err != nil {
		log.Warn("call log failed", "err", err)
	}

	select {
	case <-callCtx.Done():
		return true
	case <-uac.Done():
	case <-meeting.Done():
	}
	if time.Since(bridgedAt) < s.cfg.Teams.JoinFail && !m.HungUp() {
		log.Info("teams rejected the conference id")
		m.Play(callCtx, ivr.SayPrefix+teamsRejected)
	}
	return true
}
