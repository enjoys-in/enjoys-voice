package drachtio

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/sdp"
)

// timerB is the INVITE client transaction timeout, 64*T1 (RFC 3261 §17.1.1.2).
// After cancelling we wait at most this long for the final response.
const timerB = 32 * time.Second

// maxRedirects bounds 3xx recursion (drachtio-srf uses the same limit).
const maxRedirects = 5

// UACOptions configures CreateUAC and CreateUACOffer.
type UACOptions struct {
	// Method is INVITE (default) or SUBSCRIBE. A SUBSCRIBE needs an Event
	// header (and usually Expires and Accept) in Headers (RFC 6665).
	Method string
	// Headers to put on the request.
	Headers Headers
	// LocalSDP is the offer. Leave empty for a third-party-call-control
	// (offerless) INVITE. Not used for SUBSCRIBE (put a body in Body).
	LocalSDP string
	// Body is a non-SDP body for a SUBSCRIBE; its Content-Type goes in Headers.
	Body string
	// Proxy sends the INVITE via an outbound proxy (sip URI or host[:port]).
	Proxy string
	// Auth answers digest challenges, here and later in the dialog.
	Auth *Auth

	// CallingNumber / CallingName build the From (and Contact) when no From
	// header is given; drachtio-server substitutes its own host.
	CallingNumber string
	CallingName   string
	// CalledNumber is used as the user part when uri is a bare host[:port].
	CalledNumber string

	// FollowRedirects retries on 3xx using the first Contact.
	FollowRedirects bool
	// KeepURIOnRedirect keeps the Request-URI and sends via the 3xx Contact.
	KeepURIOnRedirect bool

	// OnRequest receives each INVITE as sent (e.g. to Cancel it later).
	OnRequest func(*SentRequest)
	// OnProvisional receives each 1xx response.
	OnProvisional func(*ReceivedResponse)
	// Setup runs before the dialog processes any in-dialog request.
	Setup func(*Dialog)

	// cancelHeaders supplies headers for a CANCEL sent on ctx cancellation
	// (the B2BUA forwards Reason from the A leg).
	cancelHeaders func() Headers
}

// CreateUAC sends an INVITE (or a SUBSCRIBE, see UACOptions.Method) and returns
// the dialog once it is answered with
// 2xx (and the ACK sent). A non-2xx final response is returned as *SipError.
//
// Cancelling ctx before the INVITE is answered sends CANCEL (RFC 3261 §9.1);
// should a 2xx still arrive, it is acknowledged and the dialog ended with BYE
// (§15), and ctx.Err() is returned.
//
// With an empty LocalSDP the INVITE is offerless; the answer's SDP is
// acknowledged with a recvonly "black hole" so no media flows until the
// session is modified. Use CreateUACOffer to supply the ACK SDP yourself.
func (c *Client) CreateUAC(ctx context.Context, uri string, opts UACOptions) (*Dialog, error) {
	sr, res, err := c.invite(ctx, uri, opts)
	if err != nil {
		return nil, err
	}
	if sr.Method == sip.SUBSCRIBE {
		// No ACK: SUBSCRIBE is not an INVITE transaction.
		d, err := newUACDialog(c, res.Req, res, opts.Auth)
		if err != nil {
			c.releaseReservation(res.Meta.DialogID)
			return nil, &SipError{Status: 500, Reason: "No Contact header in response", Res: res}
		}
		d.start(opts.Setup)
		return d, nil
	}
	ack := AckOptions{}
	if opts.LocalSDP == "" && len(res.Body()) > 0 {
		ack.Body = sdp.BlackHoleAnswer(res.BodyString())
		ack.Headers = Headers{"Content-Type": "application/sdp"}
	}
	d, err := c.confirmUAC(sr, res, ack, opts.Auth)
	if err != nil {
		return nil, err
	}
	d.start(opts.Setup)
	return d, nil
}

// PendingUAC is an answered offerless INVITE whose ACK (carrying our answer,
// RFC 3264 §2) has not yet been sent.
type PendingUAC struct {
	// SDP is the offer from the far end's 2xx.
	SDP string
	// Response is the 2xx.
	Response *ReceivedResponse

	client *Client
	req    *SentRequest
	opts   UACOptions
}

// Ack sends the ACK with our answer and returns the established dialog.
func (p *PendingUAC) Ack(localSDP string) (*Dialog, error) {
	ack := AckOptions{Body: localSDP}
	if localSDP != "" {
		ack.Headers = Headers{"Content-Type": "application/sdp"}
	}
	d, err := p.client.confirmUAC(p.req, p.Response, ack, p.opts.Auth)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.local.SDP = localSDP
	d.mu.Unlock()
	d.start(p.opts.Setup)
	return d, nil
}

// Discard acknowledges the 2xx and immediately ends the call with BYE, for
// when no answer can be produced. Either Ack or Discard must be called.
func (p *PendingUAC) Discard() { p.client.discardAnswered(p.Response) }

// CreateUACOffer sends an offerless INVITE (third party call control) and
// returns once it is answered, leaving the ACK to PendingUAC.Ack (or
// PendingUAC.Discard).
func (c *Client) CreateUACOffer(ctx context.Context, uri string, opts UACOptions) (*PendingUAC, error) {
	if opts.LocalSDP != "" || (opts.Method != "" && !strings.EqualFold(opts.Method, "INVITE")) {
		return nil, errors.New("drachtio: CreateUACOffer needs an INVITE with an empty LocalSDP")
	}
	sr, res, err := c.invite(ctx, uri, opts)
	if err != nil {
		return nil, err
	}
	return &PendingUAC{SDP: res.BodyString(), Response: res, client: c, req: sr, opts: opts}, nil
}

// confirmUAC sends the ACK and builds the (not yet started) dialog.
func (c *Client) confirmUAC(sr *SentRequest, res *ReceivedResponse, ack AckOptions, auth *Auth) (*Dialog, error) {
	if err := res.Ack(ack); err != nil {
		c.releaseReservation(res.Meta.DialogID)
		return nil, err
	}
	d, err := newUACDialog(c, res.Req, res, auth)
	if err != nil {
		// A 2xx without Contact gives no remote target (RFC 3261 §12.1.2);
		// the dialog cannot be used.
		c.releaseReservation(res.Meta.DialogID)
		return nil, &SipError{Status: 500, Reason: "No Contact header in response", Res: res}
	}
	return d, nil
}

// invite sends the dialog-creating request (following redirects) and returns
// its 2xx.
func (c *Client) invite(ctx context.Context, uri string, opts UACOptions) (*SentRequest, *ReceivedResponse, error) {
	method := strings.ToUpper(opts.Method)
	switch method {
	case "":
		method = "INVITE"
	case "INVITE":
	case "SUBSCRIBE":
		if opts.LocalSDP != "" {
			return nil, nil, errors.New("drachtio: SUBSCRIBE carries no SDP; use Body")
		}
	default:
		return nil, nil, fmt.Errorf("drachtio: CreateUAC supports INVITE and SUBSCRIBE, not %s", method)
	}
	target := normalizeTarget(uri, opts.CalledNumber)
	proxy := opts.Proxy
	headers := opts.Headers.Clone()
	if opts.CallingNumber != "" {
		from := callingAddress(target, opts.CallingNumber, opts.CallingName)
		if _, ok := headers.Get("From"); !ok {
			headers["From"] = from
		}
		if _, ok := headers.Get("Contact"); !ok {
			headers["Contact"] = from
		}
	}
	if _, ok := headers.Get("Content-Type"); !ok && opts.LocalSDP != "" {
		headers["Content-Type"] = "application/sdp"
	}
	localSDP := opts.LocalSDP
	body := localSDP
	if method == "SUBSCRIBE" {
		body = opts.Body
	}

	for redirects := 0; ; redirects++ {
		sr, err := c.sendRequest(ctx, requestParams{
			Method:  method,
			URI:     target,
			Headers: headers,
			Body:    body,
			Proxy:   proxy,
			Auth:    opts.Auth,
		}, sendExtras{
			createsDialog: true,
			// An UPDATE during the early dialog (RFC 3311) is answered with
			// our current offer, as drachtio-srf does.
			onUpdate: func(_ *Request, res *Response) {
				o := &SendOptions{}
				if localSDP != "" {
					o.Body = localSDP
					o.Headers = Headers{"Content-Type": "application/sdp"}
				}
				_ = res.Send(200, "", o)
			},
		})
		if err != nil {
			return nil, nil, err
		}
		if opts.OnRequest != nil {
			opts.OnRequest(sr)
		}

		res, err := c.awaitFinal(ctx, sr, opts.OnProvisional, opts.cancelHeaders)
		if err != nil {
			return nil, nil, err
		}
		switch {
		case res.StatusCode < 300:
			return sr, res, nil
		case res.StatusCode < 400 && opts.FollowRedirects && redirects+1 < maxRedirects:
			contact, cerr := firstContactURI(res.Response)
			if cerr != nil {
				return nil, nil, &SipError{Status: res.StatusCode, Reason: res.Reason, Res: res}
			}
			if opts.KeepURIOnRedirect {
				proxy = contact
			} else {
				target = contact
			}
			continue
		default:
			return nil, nil, &SipError{Status: res.StatusCode, Reason: res.Reason, Res: res}
		}
	}
}

// awaitFinal collects responses until a final one, sending PRACK for reliable
// provisionals (RFC 3262) and CANCEL if ctx ends first.
func (c *Client) awaitFinal(ctx context.Context, sr *SentRequest, onProvisional func(*ReceivedResponse), cancelHeaders func() Headers) (*ReceivedResponse, error) {
	wait := ctx
	var cancelErr error
	for {
		res, err := sr.nextResponse(wait)
		if err != nil {
			if cancelErr == nil && ctx.Err() != nil {
				// Caller gave up: CANCEL and wait (bounded) for the outcome.
				cancelErr = ctx.Err()
				var hdrs Headers
				if cancelHeaders != nil {
					hdrs = cancelHeaders()
				}
				// Send without blocking the response loop.
				go func() {
					if cerr := sr.Cancel(hdrs); cerr != nil {
						c.log.Warn("CANCEL failed", "err", cerr)
					}
				}()
				var stop context.CancelFunc
				wait, stop = context.WithTimeout(context.Background(), timerB)
				defer stop()
				continue
			}
			if cancelErr != nil {
				return nil, cancelErr
			}
			return nil, err
		}

		if res.StatusCode < 200 {
			if isReliableProvisional(res.Response) {
				if err := res.Ack(AckOptions{}); err != nil {
					c.log.Warn("PRACK failed", "err", err)
				}
			}
			if onProvisional != nil && cancelErr == nil {
				onProvisional(res)
			}
			continue
		}

		if cancelErr != nil {
			if res.StatusCode < 300 {
				// 2xx crossed our CANCEL: confirm, then end it (RFC 3261 §15).
				c.discardAnswered(res)
			}
			return nil, cancelErr
		}
		return res, nil
	}
}

// discardAnswered ACKs a 2xx we no longer want and immediately sends BYE.
func (c *Client) discardAnswered(res *ReceivedResponse) {
	defer c.releaseReservation(res.Meta.DialogID)
	if err := res.Ack(AckOptions{}); err != nil {
		c.log.Warn("ACK for unwanted 2xx failed", "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timerB)
	defer cancel()
	sr, err := c.sendRequest(ctx, requestParams{Method: "BYE", DialogID: res.Meta.DialogID}, sendExtras{conn: res.Req.conn})
	if err == nil {
		_, err = finalResponse(ctx, sr)
	}
	if err != nil {
		c.log.Warn("BYE for unwanted 2xx failed", "err", err)
	}
}

// normalizeTarget turns "host[:port]" or "user@host" into a SIP URI,
// matching drachtio-srf.
func normalizeTarget(uri, calledNumber string) string {
	lower := strings.ToLower(uri)
	if strings.HasPrefix(lower, "sip:") || strings.HasPrefix(lower, "sips:") || strings.HasPrefix(lower, "tel:") {
		return uri
	}
	if !strings.Contains(uri, "@") && calledNumber != "" {
		return "sip:" + calledNumber + "@" + uri
	}
	return "sip:" + uri
}

// callingAddress builds the From value used when only a calling number is
// given. drachtio-server replaces "localhost" with its own address.
func callingAddress(target, number, name string) string {
	scheme := "sip"
	if strings.HasPrefix(strings.ToLower(target), "sips:") {
		scheme = "sips"
	}
	if name != "" {
		return fmt.Sprintf(`"%s" <%s:%s@localhost>`, name, scheme, number)
	}
	return fmt.Sprintf("<%s:%s@localhost>", scheme, number)
}
