package extension

import (
	"context"
	"log/slog"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

const reinviteTimeout = 10 * time.Second

// offerFunc offers SDP to the other side of a call and returns its answer.
type offerFunc func(ctx context.Context, offer string) (answer string, err error)

// relayReinvites answers re-INVITEs on d (hold, resume, ICE restarts) by
// offering them to the other side and returning that side's answer, so both
// ends stay in step. For a direct call the other side is the peer leg; for an
// anchored call it is the leg's own FreeSWITCH endpoint, which then plays hold
// music to the far party. Session refreshes keep the dialog's default answer.
func relayReinvites(d *drachtio.Dialog, offer offerFunc, log *slog.Logger) {
	d.OnRequest("INVITE", func(req *drachtio.Request, res *drachtio.Response) {
		ctx, cancel := context.WithTimeout(context.Background(), reinviteTimeout)
		defer cancel()
		local := d.Local()
		status, answer := relayOffer(ctx, req.BodyString(), local.SDP, offer)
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

// relayOffer decides the response to a re-INVITE: the other side's answer to
// its offer, our current SDP for an offerless re-INVITE, 491 when the other
// side is mid-renegotiation itself (so the sender retries), else 488.
func relayOffer(ctx context.Context, offer, current string, send offerFunc) (int, string) {
	if offer == "" {
		return 200, current
	}
	answer, err := send(ctx, offer)
	switch {
	case err == nil && answer != "":
		return 200, answer
	case sipStatus(err) == 491:
		return 491, ""
	default:
		return 488, ""
	}
}

// endpointOffer offers through a FreeSWITCH endpoint; a failed media refresh
// after a good answer still counts as answered.
func endpointOffer(modify func(context.Context, string) (string, error)) offerFunc {
	return func(ctx context.Context, offer string) (string, error) {
		answer, err := modify(ctx, offer)
		if answer != "" {
			return answer, nil
		}
		return "", err
	}
}
