// Package media holds call-media helpers shared by the engine's call paths.
package media

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

const reinviteTimeout = 10 * time.Second

// OfferFunc offers SDP to the other side of a call and returns its answer.
type OfferFunc func(ctx context.Context, offer string) (answer string, err error)

// DialogOffer offers through the other leg of a back-to-back call.
func DialogOffer(peer *drachtio.Dialog) OfferFunc { return peer.Modify }

// EndpointOffer offers through a leg's own FreeSWITCH endpoint, which then
// handles hold itself (hold music to the far party). A failed media refresh
// after a good answer still counts as answered.
func EndpointOffer(ep *mrf.Endpoint) OfferFunc {
	return func(ctx context.Context, offer string) (string, error) {
		answer, err := ep.Modify(ctx, offer)
		if answer != "" {
			return answer, nil
		}
		return "", err
	}
}

// RelayReinvites answers re-INVITEs on d (hold, resume, ICE restarts) by
// offering them to the other side and returning that side's answer, so both
// ends stay in step. Session refreshes keep the dialog's default answer.
func RelayReinvites(d *drachtio.Dialog, offer OfferFunc, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	d.OnRequest("INVITE", func(req *drachtio.Request, res *drachtio.Response) {
		ctx, cancel := context.WithTimeout(context.Background(), reinviteTimeout)
		defer cancel()
		local := d.Local()
		status, answer := RelayOffer(ctx, req.BodyString(), local.SDP, offer)
		if status != 200 {
			log.Warn("re-INVITE relay failed", "status", status)
			_ = res.Send(status, "", nil)
			return
		}
		_ = res.Send(200, "", &drachtio.SendOptions{
			Body:    answer,
			Headers: drachtio.Headers{"Contact": local.Contact, "Content-Type": "application/sdp"},
		})
	})
}

// RelayOffer decides the response to a re-INVITE: the other side's answer to
// its offer, our current SDP for an offerless re-INVITE, 491 when the other
// side is mid-renegotiation itself (so the sender retries), else 488.
func RelayOffer(ctx context.Context, offer, current string, send OfferFunc) (int, string) {
	if offer == "" {
		return 200, current
	}
	answer, err := send(ctx, offer)
	var se *drachtio.SipError
	switch {
	case err == nil && answer != "":
		return 200, answer
	case errors.As(err, &se) && se.Status == 491:
		return 491, ""
	default:
		return 488, ""
	}
}
