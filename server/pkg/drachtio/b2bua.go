package drachtio

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo/sip"
)

// timerH bounds the wait for the ACK to a 2xx we sent, 64*T1 (RFC 3261 §17.2.1).
const timerH = 32 * time.Second

// B2BUAOptions configures CreateB2BUA.
type B2BUAOptions struct {
	// Headers to put on the B-leg INVITE.
	Headers Headers
	// ProxyRequestHeaders are copied unchanged from the A-leg INVITE to the
	// B-leg INVITE. ["all", "X-Foo", ...] copies every end-to-end header
	// except the ones listed after "all".
	ProxyRequestHeaders []string
	// ProxyResponseHeaders are copied from B-leg responses to A-leg
	// responses; "all" works as above.
	ProxyResponseHeaders []string
	// ResponseHeaders are added to every response relayed to the A leg.
	ResponseHeaders Headers
	// ResponseHeadersFunc, if set, computes the A-leg response headers from
	// the B-leg response and the headers copied so far.
	ResponseHeadersFunc func(res *ReceivedResponse, copied Headers) Headers

	// LocalSDPA is the SDP to answer the A leg with. Default: the B leg's SDP.
	LocalSDPA string
	// LocalSDPAFunc computes the A-leg SDP from the B leg's (e.g. through a
	// media proxy). It is called once per distinct B-leg SDP.
	LocalSDPAFunc func(ctx context.Context, sdpB string, res *ReceivedResponse) (string, error)
	// LocalSDPB is the offer sent to the B leg. Default: the A-leg offer.
	// When neither exists the B leg is invited offerless (3pcc) and the A
	// leg's answer in its ACK is passed on in the B leg's ACK.
	LocalSDPB string
	// LocalSDPBFunc, for 3pcc, transforms the A-leg ACK SDP for the B leg.
	LocalSDPBFunc func(ctx context.Context, ackSDP string) (string, error)

	// NoPassFailure stops a B-leg failure being relayed to the A leg, so the
	// caller can try another destination with the same request.
	NoPassFailure bool
	// NoPassProvisional stops B-leg 1xx responses being relayed.
	NoPassProvisional bool

	Proxy         string
	Auth          *Auth
	CallingNumber string
	CallingName   string
	CalledNumber  string

	// OnRequest receives the B-leg INVITE as sent.
	OnRequest func(*SentRequest)
	// OnProvisional receives B-leg 1xx responses.
	OnProvisional func(*ReceivedResponse)
	// OnFinalizedUAC receives the B-leg dialog as soon as B answers.
	OnFinalizedUAC func(*Dialog)
	// SetupUAS / SetupUAC run before each dialog handles in-dialog requests.
	SetupUAS func(*Dialog)
	SetupUAC func(*Dialog)
}

// CreateB2BUA connects an incoming INVITE (A leg) to a new outgoing INVITE
// (B leg) as a back-to-back user agent, relaying provisional responses, the
// final outcome and SDP between them. It returns both dialogs once the call
// is connected. A CANCEL from A is propagated to B.
//
// The B-leg dialog does not process in-dialog requests until the A leg has
// ACKed, so B cannot re-INVITE before A is confirmed.
func (c *Client) CreateB2BUA(ctx context.Context, req *Request, uri string, opts B2BUAOptions) (uas, uac *Dialog, err error) {
	b := &b2bua{c: c, req: req, opts: opts}
	return b.run(ctx, uri)
}

type b2bua struct {
	c    *Client
	req  *Request
	opts B2BUAOptions

	mu             sync.Mutex
	remoteSDPB     string // last B-leg SDP translated
	translatedSDPB string // its A-leg translation
	pracks         int    // reliable 1xx relayed to A awaiting PRACK
}

func (b *b2bua) run(ctx context.Context, uri string) (*Dialog, *Dialog, error) {
	req, opts := b.req, b.opts

	uacOpts := UACOptions{
		Headers:       b.requestHeaders(),
		LocalSDP:      opts.LocalSDPB,
		Proxy:         opts.Proxy,
		Auth:          opts.Auth,
		CallingNumber: opts.CallingNumber,
		CallingName:   opts.CallingName,
		CalledNumber:  opts.CalledNumber,
		OnRequest:     opts.OnRequest,
		OnProvisional: func(res *ReceivedResponse) {
			b.relayProvisional(ctx, res)
			if opts.OnProvisional != nil {
				opts.OnProvisional(res)
			}
		},
		cancelHeaders: b.cancelHeaders,
	}
	if _, ok := uacOpts.Headers.Get("From"); !ok {
		if uacOpts.CallingNumber == "" {
			uacOpts.CallingNumber = req.CallingNumber()
		}
		if uacOpts.CallingName == "" {
			uacOpts.CallingName = req.CallingName()
		}
	}
	if _, ok := uacOpts.Headers.Get("To"); !ok && uacOpts.CalledNumber == "" {
		uacOpts.CalledNumber = req.CalledNumber()
	}
	if uacOpts.LocalSDP == "" {
		uacOpts.LocalSDP = req.BodyString()
	}
	is3pcc := uacOpts.LocalSDP == ""

	// A CANCEL from A cancels the B-leg INVITE (via its context).
	ictx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		select {
		case <-req.Canceled():
			_ = req.Res.Send(487, "", nil) // RFC 3261 §9.2
			stop()
		case <-ictx.Done():
		}
	}()

	// UPDATE from A while B is ringing (RFC 3311): answer with what we
	// currently have for A, if anything.
	req.OnUpdate(func(_ *Request, res *Response) {
		if sdpA := b.currentSDPA(); sdpA != "" {
			_ = res.Send(200, "", &SendOptions{Body: sdpA, Headers: Headers{"Content-Type": "application/sdp"}})
			return
		}
		_ = res.Send(500, "", &SendOptions{Headers: Headers{"Retry-After": "1"}})
	})

	sr, res, err := b.c.invite(ictx, uri, uacOpts)
	if err != nil {
		b.failA(err)
		return nil, nil, err
	}
	if is3pcc {
		return b.complete3PCC(ctx, sr, res)
	}

	uac, err := b.c.confirmUAC(sr, res, AckOptions{}, opts.Auth)
	if err != nil {
		b.failA(err)
		return nil, nil, err
	}
	// Hold B-leg requests until A has ACKed.
	uac.pause()
	uac.start(opts.SetupUAC)
	if opts.OnFinalizedUAC != nil {
		opts.OnFinalizedUAC(uac)
	}

	b.waitForPracks()
	uas, err := b.c.answer(ctx, req, UASOptions{
		Headers:      b.responseHeaders(res),
		LocalSDPFunc: func(ctx context.Context) (string, error) { return b.sdpForA(ctx, res) },
	}, func(*Request) { uac.resume() })
	if err != nil {
		// A failed after B answered: tear B down.
		b.destroyQuietly(uac)
		return nil, nil, err
	}
	uas.start(opts.SetupUAS)
	uas.setPeer(uac)
	uac.setPeer(uas)
	return uas, uac, nil
}

// complete3PCC answers A with B's offer and passes A's ACK answer to B.
func (b *b2bua) complete3PCC(ctx context.Context, sr *SentRequest, res *ReceivedResponse) (*Dialog, *Dialog, error) {
	acked := make(chan *Request, 1)
	uas, err := b.c.answer(ctx, b.req, UASOptions{
		Headers:      b.responseHeaders(res),
		LocalSDPFunc: func(ctx context.Context) (string, error) { return b.sdpForA(ctx, res) },
	}, func(ack *Request) { acked <- ack })
	if err != nil {
		b.c.discardAnswered(res)
		return nil, nil, err
	}
	uas.start(b.opts.SetupUAS)

	var ack *Request
	select {
	case ack = <-acked:
	case <-uas.Done():
		b.c.discardAnswered(res)
		return nil, nil, ErrDialogTerminated
	case <-time.After(timerH):
		b.destroyQuietly(uas)
		b.c.discardAnswered(res)
		return nil, nil, errors.New("drachtio: no ACK from A leg")
	}

	sdpB := ack.BodyString()
	if b.opts.LocalSDPBFunc != nil {
		if sdpB, err = b.opts.LocalSDPBFunc(ctx, sdpB); err != nil {
			b.destroyQuietly(uas)
			b.c.discardAnswered(res)
			return nil, nil, err
		}
	}
	pending := &PendingUAC{SDP: res.BodyString(), Response: res, client: b.c, req: sr,
		opts: UACOptions{Auth: b.opts.Auth, Setup: b.opts.SetupUAC}}
	uac, err := pending.Ack(sdpB)
	if err != nil {
		b.destroyQuietly(uas)
		return nil, nil, err
	}
	uas.setPeer(uac)
	uac.setPeer(uas)
	return uas, uac, nil
}

// relayProvisional passes a B-leg 1xx (other than 100) to the A leg.
func (b *b2bua) relayProvisional(ctx context.Context, prov *ReceivedResponse) {
	if prov.StatusCode <= 101 || b.opts.NoPassProvisional || b.req.Res.Finished() {
		return
	}
	headers := b.responseHeaders(prov)
	var onAck func(*Request)
	if v, ok := headers.Get("Require"); ok && listIncludes(v, "100rel") {
		// Relayed reliably (RFC 3262): the 2xx must wait for A's PRACK.
		b.mu.Lock()
		b.pracks++
		b.mu.Unlock()
		onAck = func(*Request) {
			b.mu.Lock()
			b.pracks--
			b.mu.Unlock()
		}
	}
	so := &SendOptions{Headers: headers, OnAck: onAck}
	if len(prov.Body()) > 0 {
		sdpA, err := b.sdpForA(ctx, prov)
		if err != nil {
			b.c.log.Warn("b2bua: producing A-leg SDP failed", "err", err)
			_ = b.req.Res.Send(500, "", nil)
			if sr := prov.Req; sr != nil {
				_ = sr.Cancel(nil)
			}
			return
		}
		so.Body = sdpA
		so.Headers["Content-Type"] = "application/sdp"
	}
	_ = b.req.Res.Send(prov.StatusCode, prov.Reason, so)
}

// waitForPracks gives A up to 500ms to PRACK relayed reliable provisionals:
// a 2xx must not be sent before (RFC 3262 §3).
func (b *b2bua) waitForPracks() {
	for _, d := range []time.Duration{100, 200, 200} {
		b.mu.Lock()
		n := b.pracks
		b.mu.Unlock()
		if n <= 0 {
			return
		}
		time.Sleep(d * time.Millisecond)
	}
}

// sdpForA returns the SDP to give A for a B-leg response, translating each
// distinct B-leg SDP once so repeated 18x/2xx answers stay consistent.
func (b *b2bua) sdpForA(ctx context.Context, res *ReceivedResponse) (string, error) {
	sdpB := res.BodyString()
	if sdpB == "" {
		return "", nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if sdpB == b.remoteSDPB {
		return b.translatedSDPB, nil
	}
	out := sdpB
	switch {
	case b.opts.LocalSDPAFunc != nil:
		var err error
		if out, err = b.opts.LocalSDPAFunc(ctx, sdpB, res); err != nil {
			return "", err
		}
	case b.opts.LocalSDPA != "":
		out = b.opts.LocalSDPA
	}
	b.remoteSDPB, b.translatedSDPB = sdpB, out
	return out, nil
}

func (b *b2bua) currentSDPA() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.translatedSDPB
}

// failA relays a B-leg failure to A unless disabled or already answered.
func (b *b2bua) failA(err error) {
	if b.opts.NoPassFailure || b.req.Res.Finished() || b.req.IsCanceled() {
		return
	}
	status, reason, headers := 500, "", Headers{}
	var se *SipError
	switch {
	case errors.As(err, &se):
		status, reason = se.Status, se.Reason
		if se.Res != nil {
			headers = b.responseHeaders(se.Res)
		}
	case errors.Is(err, context.DeadlineExceeded):
		status = 408
	case errors.Is(err, context.Canceled):
		status = 487
	}
	_ = b.req.Res.Send(status, reason, &SendOptions{Headers: headers})
}

func (b *b2bua) destroyQuietly(d *Dialog) {
	ctx, cancel := context.WithTimeout(context.Background(), timerB)
	defer cancel()
	if err := d.Destroy(ctx, nil); err != nil {
		b.c.log.Debug("b2bua: teardown failed", "dialog", d.ID, "err", err)
	}
}

// cancelHeaders forwards Reason / X-Reason from A's CANCEL (RFC 3326).
func (b *b2bua) cancelHeaders() Headers {
	h := Headers{}
	if cancel := b.req.CancelRequest(); cancel != nil {
		h.copyFrom(cancel, "Reason", "X-Reason")
	}
	return h
}

// requestHeaders builds the B-leg INVITE headers.
func (b *b2bua) requestHeaders() Headers {
	h := Headers{}
	copyNamed(h, b.req.Request, b.opts.ProxyRequestHeaders)
	for k, v := range b.opts.Headers {
		h[k] = v
	}
	return h
}

// responseHeaders builds A-leg response headers from a B-leg response.
func (b *b2bua) responseHeaders(res *ReceivedResponse) Headers {
	h := Headers{}
	if res != nil {
		copyNamed(h, res.Response, b.opts.ProxyResponseHeaders)
	}
	if b.opts.ResponseHeadersFunc != nil {
		for k, v := range b.opts.ResponseHeadersFunc(res, h.Clone()) {
			h[k] = v
		}
	} else {
		for k, v := range b.opts.ResponseHeaders {
			h[k] = v
		}
	}
	return h
}

// hopByHop lists headers that belong to one leg's transaction or dialog and
// must never be copied to the other leg (RFC 3261 §8.1.1, §12, §16.6).
var hopByHop = map[string]bool{
	"via": true, "from": true, "to": true, "call-id": true, "cseq": true,
	"contact": true, "max-forwards": true, "content-length": true,
	"route": true, "record-route": true, "rseq": true, "rack": true,
	"authorization": true, "proxy-authorization": true,
	"www-authenticate": true, "proxy-authenticate": true,
}

// copyNamed copies the listed headers from src into dst. A leading "all"
// copies every end-to-end header except hop-by-hop ones and those listed.
func copyNamed(dst Headers, src sip.Message, names []string) {
	if len(names) == 0 {
		return
	}
	if !strings.EqualFold(names[0], "all") {
		dst.copyFrom(src, names...)
		return
	}
	excluded := make(map[string]bool, len(names))
	for _, n := range names[1:] {
		excluded[strings.ToLower(n)] = true
	}
	for _, h := range allHeaders(src) {
		key := strings.ToLower(h.Name())
		if hopByHop[key] || excluded[key] {
			continue
		}
		dst[h.Name()] = headerValue(src, h.Name())
	}
}
