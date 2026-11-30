package drachtio

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"
)

// requestParams describes a request for drachtio-server to send.
type requestParams struct {
	Method  string
	URI     string
	Headers Headers
	Body    string
	// TxnID targets an existing transaction (CANCEL).
	TxnID string
	// DialogID sends the request within an existing dialog.
	DialogID string
	// Proxy sends the request via an outbound proxy (sip URI or host[:port]).
	Proxy string
	Auth  *Auth
}

// sendExtras carries internal state for re-sent requests.
type sendExtras struct {
	conn          *conn
	sink          *queue[*ReceivedResponse]
	authAttempted bool
	createsDialog bool // a 2xx to this INVITE will become a Dialog
	onUpdate      func(*Request, *Response)
}

// sendRequest asks drachtio-server to send a request and returns it as sent.
// Responses are delivered to the returned SentRequest.
//
// ctx is honoured only until the request is handed to drachtio: once written,
// the request is on its way to the network, so we always wait (bounded by
// RequestTimeout) for drachtio's acknowledgement and return the SentRequest,
// which the caller can then CANCEL. Abandoning it instead would leave an
// INVITE in flight that nothing could cancel.
func (c *Client) sendRequest(ctx context.Context, p requestParams, x sendExtras) (*SentRequest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cn, err := c.connFor(x.conn)
	if err != nil {
		return nil, err
	}
	uri := p.URI
	if uri == "" && p.DialogID != "" {
		uri = "sip:placeholder" // drachtio uses the dialog's remote target
	}
	m, err := newRequestMessage(p.Method, uri, p.Headers, p.Body)
	if err != nil {
		return nil, err
	}
	leader := "sip|" + p.TxnID + "|" + p.DialogID
	if p.Proxy != "" {
		leader += "|" + p.Proxy
	}
	sink := x.sink
	if sink == nil {
		sink = newQueue[*ReceivedResponse]()
	}
	// CANCEL and ACK receive no response routed back to the application.
	expectResponses := !strings.EqualFold(p.Method, "CANCEL") && !strings.EqualFold(p.Method, "ACK")

	type result struct {
		sr  *SentRequest
		err error
	}
	ch := make(chan result, 1)
	_, err = cn.send(leader+crlf+m.String(), func(t []string, raw string, err error) {
		if err != nil {
			ch <- result{err: err}
			return
		}
		if tok(t, 3) != "OK" {
			ch <- result{err: &ServerError{Reason: tok(t, 4)}}
			return
		}
		msg, perr := parseMessage(raw)
		sent, ok := msg.(*sip.Request)
		if perr != nil || !ok {
			ch <- result{err: fmt.Errorf("drachtio: unparseable sent request: %v", perr)}
			return
		}
		meta := metaFromReply(t)
		sr := &SentRequest{
			Request:       sent,
			Meta:          meta,
			client:        c,
			conn:          cn,
			params:        p,
			responses:     sink,
			authAttempted: x.authAttempted,
			createsDialog: x.createsDialog,
			txnID:         meta.TransactionID,
			onUpdate:      x.onUpdate,
		}
		if expectResponses {
			// Registered here, on the reader goroutine, so it is in place
			// before any response to this transaction can be read.
			cn.mu.Lock()
			cn.pendingSip[meta.TransactionID] = sr
			cn.mu.Unlock()
		}
		ch <- result{sr: sr}
	})
	if err != nil {
		return nil, err
	}
	timer := time.NewTimer(c.cfg.RequestTimeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.sr, r.err
	case <-timer.C:
		return nil, fmt.Errorf("drachtio: no acknowledgement for %s within %s", p.Method, c.cfg.RequestTimeout)
	}
}

// sendResponse asks drachtio-server to send a response to an incoming request.
func (c *Client) sendResponse(ctx context.Context, res *Response, m *sip.Response, onAck func(*Request), mode sendMode) (*SentResponse, error) {
	req := res.req
	cn := req.conn
	if cn == nil || cn.isClosed() {
		// drachtio tracks the server transaction on the socket the request
		// arrived on; it cannot be answered from another connection.
		return nil, ErrNotConnected
	}
	isInvite := req.IsInvite()
	final := m.StatusCode >= 200

	ch := make(chan reply, 1)
	_, err := cn.send("sip|"+req.Meta.TransactionID+"|"+crlf+m.String(), func(t []string, raw string, err error) {
		if err == nil && tok(t, 3) == "OK" {
			dialogID := tok(t, 11)
			is2xx := m.StatusCode >= 200 && m.StatusCode < 300
			is2xxInvite := isInvite && is2xx
			if mode.reserveDialog && is2xx && (isInvite || req.Method == sip.SUBSCRIBE) {
				c.reserveDialog(dialogID)
			}
			// Await ACK for a 2xx to INVITE, or PRACK for a reliable 1xx.
			if onAck != nil && (is2xxInvite || isReliableProvisional(m)) {
				cn.mu.Lock()
				cn.pendingAck[dialogID] = onAck
				cn.mu.Unlock()
			}
		}
		ch <- reply{tokens: t, raw: raw, err: err}
	})
	if final && isInvite {
		cn.mu.Lock()
		delete(cn.pendingInvites, callID(req.Request))
		cn.mu.Unlock()
	}
	if err != nil {
		return nil, err
	}
	if !mode.wait {
		return nil, nil
	}

	wctx, cancel := c.withTimeout(ctx)
	defer cancel()
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		if tok(r.tokens, 3) != "OK" {
			return nil, &ServerError{Reason: tok(r.tokens, 4)}
		}
		msg, perr := parseMessage(r.raw)
		sent, ok := msg.(*sip.Response)
		if perr != nil || !ok {
			return nil, fmt.Errorf("drachtio: unparseable sent response: %v", perr)
		}
		return &SentResponse{Response: sent, Meta: metaFromReply(r.tokens)}, nil
	case <-wctx.Done():
		return nil, wctx.Err()
	}
}

// sendAck sends an ACK or PRACK within the dialog drachtio identified.
func (c *Client) sendAck(cn *conn, method sip.RequestMethod, dialogID string, sr *SentRequest, o AckOptions) error {
	m, err := newRequestMessage(string(method), sr.Recipient.String(), o.Headers, o.Body)
	if err != nil {
		return err
	}
	_, err = cn.send("sip||"+dialogID+crlf+m.String(), func(t []string, _ string, err error) {
		if err == nil && tok(t, 3) != "OK" {
			c.log.Warn("drachtio rejected "+string(method), "reason", tok(t, 4), "dialog", dialogID)
		}
	})
	return err
}
