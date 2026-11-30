package drachtio

import (
	"context"
	"errors"

	"github.com/emiago/sipgo/sip"
)

// UASOptions configures CreateUAS.
type UASOptions struct {
	// LocalSDP is the answer (or offer, for an offerless INVITE) to send in the 200.
	LocalSDP string
	// LocalSDPFunc, if set, produces the SDP instead of LocalSDP.
	LocalSDPFunc func(ctx context.Context) (string, error)
	// Headers to add to the 200 OK.
	Headers Headers
	// Auth answers digest challenges to requests we later send in the dialog.
	Auth *Auth
	// Setup runs before the dialog processes any in-dialog request; register
	// dialog handlers here to avoid missing an early INFO, BYE, etc.
	Setup func(*Dialog)
}

// CreateUAS answers an incoming INVITE with 200 OK (RFC 3261 §13.3.1.4), or a
// SUBSCRIBE with 202 Accepted (RFC 6665), and returns the resulting dialog. The dialog is returned once drachtio has sent
// the 200, not when the ACK arrives (use Dialog.OnAck for that).
//
// If the caller CANCELs first, a *SipError with status 487 is returned.
func (c *Client) CreateUAS(ctx context.Context, req *Request, opts UASOptions) (*Dialog, error) {
	d, err := c.answer(ctx, req, opts, nil)
	if err != nil {
		return nil, err
	}
	d.start(opts.Setup)
	return d, nil
}

// answer sends the 2xx and builds (but does not start) the UAS dialog.
// afterAck, if set, runs once when the ACK for the 2xx arrives.
func (c *Client) answer(ctx context.Context, req *Request, opts UASOptions, afterAck func(*Request)) (*Dialog, error) {
	status := 200
	switch req.Method {
	case sip.INVITE:
	case sip.SUBSCRIBE:
		status = 202 // RFC 6665 §4.2.1.1 (200 is also allowed; 202 is conventional)
	default:
		return nil, errors.New("drachtio: CreateUAS supports INVITE and SUBSCRIBE only")
	}
	// A dialog-creating request must carry a Contact (RFC 3261 §8.1.1.8);
	// without one there is no remote target for in-dialog requests.
	if !req.HasHeader("Contact") {
		return nil, errors.New("drachtio: INVITE has no Contact header")
	}
	if req.IsCanceled() {
		return nil, &SipError{Status: 487, Reason: reasonPhrase(487)}
	}

	body := opts.LocalSDP
	if opts.LocalSDPFunc != nil {
		var err error
		if body, err = opts.LocalSDPFunc(ctx); err != nil {
			return nil, err
		}
	}
	headers := opts.Headers.Clone()
	if _, ok := headers.Get("Content-Type"); !ok && body != "" && req.IsInvite() {
		headers["Content-Type"] = "application/sdp"
	}

	// The 2xx reserves its dialog id, so an ACK or BYE that races ahead of
	// Dialog registration is buffered rather than rejected.
	type result struct {
		sent *SentResponse
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		sent, err := req.Res.send(ctx, status, "", &SendOptions{Headers: headers, Body: body},
			sendMode{wait: true, reserveDialog: true})
		ch <- result{sent, err}
	}()

	select {
	case <-req.Canceled():
		// If the 200 still went out, nothing will claim its reservation.
		go func() {
			if r := <-ch; r.err == nil && r.sent != nil {
				c.releaseReservation(r.sent.Meta.DialogID)
			}
		}()
		return nil, &SipError{Status: 487, Reason: reasonPhrase(487)}
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		d, err := newUASDialog(c, req, r.sent, opts.Auth)
		if err != nil {
			c.releaseReservation(r.sent.Meta.DialogID)
			return nil, err
		}
		d.afterAck = afterAck
		return d, nil
	}
}
