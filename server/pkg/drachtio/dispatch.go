package drachtio

import (
	"slices"
	"strings"

	"github.com/emiago/sipgo/sip"
)

// onFrame handles one message from drachtio-server.
func (c *Client) onFrame(cn *conn, msg string) {
	t, raw := splitMessage(msg)
	switch kind := tok(t, 1); {
	case kind == "sip":
		c.onSip(cn, t, raw)
	case kind == "response":
		c.onReply(cn, t, raw)
	case strings.HasPrefix(kind, "cdr:"):
		c.onCDR(t, raw)
	default:
		c.log.Warn("unknown drachtio message type", "type", kind)
	}
}

// onReply routes drachtio's acknowledgement of a message we sent.
func (c *Client) onReply(cn *conn, t []string, raw string) {
	keep := tok(t, 12) == "continue"
	if fn, ok := cn.takeReply(tok(t, 2), keep); ok {
		fn(t, raw, nil)
	}
}

func (c *Client) onCDR(t []string, raw string) {
	verb := tok(t, 1)
	c.mu.Lock()
	fn := c.cdrHandlers[verb]
	c.mu.Unlock()
	if fn == nil {
		return
	}
	msg, err := parseMessage(raw)
	if err != nil {
		c.log.Warn("unparseable CDR message", "err", err)
		return
	}
	cdr := CDR{Kind: strings.TrimPrefix(verb, "cdr:"), Source: tok(t, 2), Time: tok(t, 3), Message: msg}
	if cdr.Kind != "attempt" {
		cdr.Extra = tok(t, 4)
	}
	c.goSafely(func() { fn(cdr) })
}

// onSip handles a SIP message relayed by drachtio-server.
func (c *Client) onSip(cn *conn, t []string, raw string) {
	if len(t) <= 9 {
		return
	}
	msg, err := parseMessage(raw)
	if err != nil {
		c.log.Warn("unparseable SIP message from drachtio", "err", err)
		return
	}
	meta := metaFromSip(t)
	switch m := msg.(type) {
	case *sip.Request:
		switch {
		case meta.Source == "network":
			c.onNetworkRequest(cn, m, meta)
		case meta.Source == "application" && meta.TransactionID == "unsolicited":
			// drachtio generated this itself (e.g. BYE after an ACK timeout)
			// and has already answered it.
			req := newRequest(c, cn, m, meta)
			req.Res.discard = true
			c.dispatch(req)
		}
	case *sip.Response:
		if meta.Source == "network" {
			c.onNetworkResponse(cn, m, meta, tok(t, 9))
		}
	}
}

func (c *Client) onNetworkRequest(cn *conn, m *sip.Request, meta Meta) {
	cid := callID(m)

	// CANCEL: drachtio-server has answered it; signal the matching INVITE.
	if m.IsCancel() {
		cn.mu.Lock()
		inv := cn.pendingInvites[cid]
		delete(cn.pendingInvites, cid)
		cn.mu.Unlock()
		if inv != nil {
			inv.markCanceled(m)
		}
		return
	}

	req := newRequest(c, cn, m, meta)
	switch m.Method {
	case sip.INVITE:
		cn.mu.Lock()
		cn.pendingInvites[cid] = req
		cn.mu.Unlock()

	case sip.PRACK:
		// RFC 3262 §3: a PRACK matching a reliable provisional we sent is
		// answered 200; one matching nothing gets 481.
		if fn := cn.takeAck(meta.DialogID); fn != nil {
			_ = req.Res.Send(200, "", nil)
			c.goSafely(func() { fn(req) })
		} else {
			_ = req.Res.Send(481, "", nil)
		}
		return

	case sip.ACK:
		if fn := cn.takeAck(meta.DialogID); fn != nil {
			c.goSafely(func() { fn(req) })
		}

	case sip.UPDATE:
		// RFC 3311 UPDATE inside an early dialog of a pending INVITE.
		cn.mu.Lock()
		inv := cn.pendingInvites[cid]
		cn.mu.Unlock()
		if inv != nil {
			if h := inv.updateHandler(); h != nil {
				c.goSafely(func() { h(req, req.Res) })
			} else {
				_ = req.Res.Send(500, "", &SendOptions{Headers: Headers{"Retry-After": "5"}})
			}
			return
		}
		if sr := cn.pendingByCallID(cid); sr != nil {
			if h := sr.updateHandler(); h != nil {
				c.goSafely(func() { h(req, req.Res) })
				return
			}
		}
	}
	c.dispatch(req)
}

// dispatch hands a request to its dialog, else to the method handler, else
// answers it per RFC 3261.
func (c *Client) dispatch(req *Request) {
	if id := req.Meta.DialogID; id != "" {
		if d := c.FindDialog(id); d != nil {
			d.deliver(req)
			return
		}
		if c.bufferIfReserved(req) {
			return
		}
	}
	c.mu.Lock()
	h := c.handlers[string(req.Method)]
	c.mu.Unlock()
	if h != nil {
		c.goSafely(func() { h(req, req.Res) })
		return
	}
	c.answerUnhandled(req)
}

// answerUnknownDialog answers an in-dialog request whose dialog is unknown.
func (c *Client) answerUnknownDialog(req *Request) {
	if !req.IsAck() {
		_ = req.Res.Send(481, "", nil) // RFC 3261 §12.2.2
	}
}

// answerUnhandled answers a request no handler or dialog took.
func (c *Client) answerUnhandled(req *Request) {
	switch {
	case req.IsAck():
		// ACK is never answered.
	case toTag(req.Request) != "":
		// In-dialog request for a dialog we do not know (RFC 3261 §12.2.2).
		_ = req.Res.Send(481, "", nil)
	default:
		// Method not handled by this application (RFC 3261 §8.2.1).
		_ = req.Res.Send(405, "", &SendOptions{Headers: Headers{"Allow": c.allowHeader()}})
	}
}

func (c *Client) allowHeader() string {
	c.mu.Lock()
	methods := make([]string, 0, len(c.handlers)+4)
	for m := range c.handlers {
		methods = append(methods, m)
	}
	c.mu.Unlock()
	// Methods every INVITE dialog accepts.
	methods = append(methods, "ACK", "BYE", "CANCEL")
	slices.Sort(methods)
	return strings.Join(slices.Compact(methods), ", ")
}

func (c *Client) onNetworkResponse(cn *conn, m *sip.Response, meta Meta, dialogID string) {
	cn.mu.Lock()
	sr := cn.pendingSip[meta.TransactionID]
	if sr != nil && m.StatusCode >= 200 {
		delete(cn.pendingSip, meta.TransactionID)
	}
	cn.mu.Unlock()
	if sr == nil {
		return
	}

	rr := &ReceivedResponse{Response: m, Meta: meta, Req: sr}
	switch {
	case m.StatusCode >= 200 && sr.IsInvite():
		// RFC 3261 §13.2.2.4: the UAC acknowledges 2xx end to end.
		rr.ack = func(o AckOptions) error { return c.sendAck(cn, sip.ACK, dialogID, sr, o) }
	case isReliableProvisional(m):
		rr.ack = func(o AckOptions) error {
			// RFC 3262 §7.2: RAck = RSeq, CSeq number, CSeq method.
			o.Headers = o.Headers.Clone()
			o.Headers["RAck"] = headerValue(m, "RSeq") + " " + headerValue(sr.Request, "CSeq")
			return c.sendAck(cn, sip.PRACK, dialogID, sr, o)
		}
	}

	if m.StatusCode >= 200 && m.StatusCode < 300 && sr.createsDialog && (sr.IsInvite() || sr.Method == sip.SUBSCRIBE) {
		c.reserveDialog(dialogID)
	}
	if (m.StatusCode == 401 || m.StatusCode == 407) && sr.params.Auth != nil && !sr.authAttempted {
		sr.mu.Lock()
		sr.authInFlight = true
		sr.mu.Unlock()
		c.goSafely(func() { c.retryWithAuth(cn, sr, rr) })
		return
	}
	sr.responses.push(rr)
}

func (cn *conn) takeAck(dialogID string) func(*Request) {
	cn.mu.Lock()
	defer cn.mu.Unlock()
	fn := cn.pendingAck[dialogID]
	delete(cn.pendingAck, dialogID)
	return fn
}

// pendingByCallID finds an outstanding request we sent with this Call-ID.
func (cn *conn) pendingByCallID(cid string) *SentRequest {
	cn.mu.Lock()
	defer cn.mu.Unlock()
	for _, sr := range cn.pendingSip {
		if callID(sr.Request) == cid {
			return sr
		}
	}
	return nil
}
