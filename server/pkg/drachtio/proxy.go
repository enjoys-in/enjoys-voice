package drachtio

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"
)

// ProxyOptions configures ProxyRequest.
type ProxyOptions struct {
	// Destinations to try, in order (sip URIs or host[:port]). Default: the
	// request-URI.
	Destinations []string
	// RemainInDialog adds Record-Route so later in-dialog requests also pass
	// through drachtio (RFC 3261 §16.6 step 4).
	RemainInDialog bool
	// FollowRedirects recurses on 3xx instead of relaying it upstream.
	FollowRedirects bool
	// Simultaneous forks to all destinations at once (parallel forking);
	// otherwise they are tried one after another.
	Simultaneous bool
	// ProvisionalTimeout moves to the next destination if no 1xx arrives in time.
	ProvisionalTimeout time.Duration
	// FinalTimeout moves to the next destination if no final response arrives in time.
	FinalTimeout time.Duration
	// Headers to add to the proxied request.
	Headers Headers
}

// ProxiedResponse is one response seen while proxying.
type ProxiedResponse struct {
	Time   string
	Status int
	Msg    *sip.Response
}

// ProxyAttempt groups the responses received from one destination.
type ProxyAttempt struct {
	Address   string
	Port      int
	Responses []ProxiedResponse
}

// ProxyResult summarises a proxy operation.
type ProxyResult struct {
	// Connected is true when the final response was 200.
	Connected     bool
	FinalStatus   int
	FinalResponse *ProxiedResponse
	Attempts      []ProxyAttempt
}

// ProxyRequest proxies an incoming request statefully through drachtio-server
// (RFC 3261 §16) and waits for the outcome. drachtio relays the responses
// itself, so the request must not also be answered through req.Res.
func (c *Client) ProxyRequest(ctx context.Context, req *Request, opts ProxyOptions) (*ProxyResult, error) {
	if req.Meta.Source != "network" {
		return nil, errors.New("drachtio: only requests received from the network can be proxied")
	}
	dests := opts.Destinations
	if len(dests) == 0 {
		dests = []string{req.Recipient.String()}
	}
	dests = append([]string(nil), dests...)
	for i, d := range dests {
		lower := strings.ToLower(d)
		if !strings.HasPrefix(lower, "sip:") && !strings.HasPrefix(lower, "sips:") && !strings.HasPrefix(lower, "tel:") {
			dests[i] = "sip:" + d
		}
	}

	// From here on drachtio answers the request; mark it so a stray Send
	// fails instead of producing a second response.
	req.Res.mu.Lock()
	if req.Res.finished {
		req.Res.mu.Unlock()
		return nil, ErrFinalResponseSent
	}
	req.Res.finished = true
	req.Res.mu.Unlock()

	m, err := newRequestMessage(string(req.Method), dests[0], opts.Headers, "")
	if err != nil {
		return nil, err
	}
	payload := strings.Join([]string{
		"proxy",
		req.Meta.TransactionID,
		flag(opts.RemainInDialog, "remainInDialog"),
		"fullResponse",
		flag(opts.FollowRedirects, "followRedirects"),
		choose(opts.Simultaneous, "simultaneous", "serial"),
		durationArg(opts.ProvisionalTimeout),
		durationArg(opts.FinalTimeout),
		strings.Join(dests, "|"),
	}, "|") + crlf + m.String()

	cn := req.conn
	if cn == nil || cn.isClosed() {
		return nil, ErrNotConnected
	}
	result := &ProxyResult{}
	done := make(chan error, 1)
	_, err = cn.send(payload, func(t []string, raw string, err error) {
		switch {
		case err != nil:
			done <- err
		case tok(t, 3) != "OK":
			done <- &ServerError{Reason: tok(t, 4)}
		case tok(t, 4) == "done":
			result.Connected = result.FinalStatus == 200
			done <- nil
		default:
			result.add(t, raw)
		}
	})
	if err != nil {
		return nil, err
	}
	// Proxying owns the INVITE now; it no longer awaits our final response.
	cn.mu.Lock()
	delete(cn.pendingInvites, callID(req.Request))
	cn.mu.Unlock()

	select {
	case err := <-done:
		if err != nil {
			return nil, err
		}
		return result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// add records one relayed response, grouped by the destination that sent it.
// It runs on the reader goroutine, before the "done" reply is read.
func (r *ProxyResult) add(t []string, raw string) {
	msg, err := parseMessage(raw)
	res, ok := msg.(*sip.Response)
	if err != nil || !ok {
		return
	}
	meta := metaFromReply(t)
	pr := ProxiedResponse{Time: meta.Time, Status: res.StatusCode, Msg: res}
	n := len(r.Attempts)
	if n == 0 || r.Attempts[n-1].Address != meta.Address || r.Attempts[n-1].Port != meta.Port {
		r.Attempts = append(r.Attempts, ProxyAttempt{Address: meta.Address, Port: meta.Port})
		n++
	}
	r.Attempts[n-1].Responses = append(r.Attempts[n-1].Responses, pr)
	r.FinalStatus = res.StatusCode
	last := r.Attempts[n-1].Responses[len(r.Attempts[n-1].Responses)-1]
	r.FinalResponse = &last
}

func flag(on bool, name string) string {
	if on {
		return name
	}
	return ""
}

func choose(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}

// durationArg formats a timeout as drachtio expects ("1500ms"); empty = none.
func durationArg(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return strconv.FormatInt(d.Milliseconds(), 10) + "ms"
}

// RequestOptions configures an out-of-dialog request sent with Client.Request.
type RequestOptions struct {
	Method  string
	Headers Headers
	Body    string
	// Proxy sends the request via an outbound proxy.
	Proxy string
	// Auth answers a digest challenge.
	Auth *Auth
	// OnProvisional receives 1xx responses.
	OnProvisional func(*ReceivedResponse)
}

// Request sends an out-of-dialog request (OPTIONS, MESSAGE, REGISTER, INFO,
// NOTIFY, ...) and returns its final response. A non-2xx final response is
// returned together with a *SipError. For dialog-creating requests use
// CreateUAC.
func (c *Client) Request(ctx context.Context, uri string, opts RequestOptions) (*ReceivedResponse, error) {
	method := strings.ToUpper(opts.Method)
	switch method {
	case "":
		return nil, errors.New("drachtio: Request needs a method")
	case "INVITE", "SUBSCRIBE", "ACK", "CANCEL":
		return nil, fmt.Errorf("drachtio: use CreateUAC (or Cancel) for %s", method)
	}
	sr, err := c.sendRequest(ctx, requestParams{
		Method:  method,
		URI:     normalizeTarget(uri, ""),
		Headers: opts.Headers,
		Body:    opts.Body,
		Proxy:   opts.Proxy,
		Auth:    opts.Auth,
	}, sendExtras{})
	if err != nil {
		return nil, err
	}
	for {
		res, err := sr.nextResponse(ctx)
		if err != nil {
			return nil, err
		}
		if res.StatusCode < 200 {
			if opts.OnProvisional != nil {
				opts.OnProvisional(res)
			}
			continue
		}
		if res.StatusCode >= 300 {
			return res, &SipError{Status: res.StatusCode, Reason: res.Reason, Res: res}
		}
		return res, nil
	}
}
