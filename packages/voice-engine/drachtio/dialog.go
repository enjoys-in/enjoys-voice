package drachtio

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/emiago/sipgo/sip"

	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/internal/serial"
	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/sdp"
)

// DialogType is the role we play in a dialog.
type DialogType string

const (
	DialogUAS DialogType = "uas" // we answered the INVITE
	DialogUAC DialogType = "uac" // we sent the INVITE
)

// Session describes one side of a dialog.
type Session struct {
	URI     string // remote target / local contact URI
	SDP     string
	Contact string // full Contact header value (local side only)
}

// Dialog is an established INVITE dialog (RFC 3261 §12) or SUBSCRIBE dialog
// (RFC 6665).
//
// Incoming in-dialog requests are processed one at a time, in arrival order.
// Requests with no registered handler are answered automatically. Handlers
// run on a per-dialog worker that exists only while requests are queued:
// keep them short or hand long work off.
type Dialog struct {
	ID        string // drachtio stack dialog id
	Type      DialogType
	Method    sip.RequestMethod // INVITE or SUBSCRIBE: the request that created it
	CallID    string
	LocalTag  string
	RemoteTag string

	client *Client
	auth   *Auth
	done   chan struct{}
	queue  serial.Queue // in-dialog requests, in order

	mu          sync.Mutex
	conn        *conn
	connected   bool
	finished    bool
	onHold      bool
	local       Session
	remote      Session
	peer        *Dialog
	reinviting  bool
	handlers    map[string]Handler
	onDestroy   []func(req *Request, reason string)
	onAck       func(*Request)
	onHoldFn    func(*Request)
	onUnholdFn  func(*Request)
	onRefreshFn func(*Request)
	// afterAck runs once, on the first ACK, before onAck (B2BUA bookkeeping).
	afterAck func(*Request)
	// subscriptions are the active subscriptions of a SUBSCRIBE dialog, by
	// Event type and id (RFC 6665 §4.1.2.1).
	subscriptions map[string]struct{}
	event         string // Event header of the creating SUBSCRIBE
	onUnsubscribe func(*Request)

	modifyMu sync.Mutex // one outgoing re-INVITE at a time (RFC 3261 §14.1)
}

func newDialog(c *Client, cn *conn, typ DialogType, method sip.RequestMethod, id, cid, localTag, remoteTag string, local, remote Session, auth *Auth) *Dialog {
	d := &Dialog{
		ID:        id,
		Type:      typ,
		Method:    method,
		CallID:    cid,
		LocalTag:  localTag,
		RemoteTag: remoteTag,
		client:    c,
		conn:      cn,
		auth:      auth,
		done:      make(chan struct{}),
		connected: true,
		local:     local,
		remote:    remote,
	}
	d.queue.OnPanic = func(r any) { c.log.Error("panic in dialog handler", "dialog", id, "panic", r) }
	d.queue.Pause() // released by start once setup has run
	return d
}

// newUASDialog builds a dialog from an INVITE or SUBSCRIBE we answered with 2xx.
func newUASDialog(c *Client, req *Request, sent *SentResponse, auth *Auth) (*Dialog, error) {
	localURI, err := firstContactURI(sent.Response)
	if err != nil {
		return nil, err
	}
	remoteURI, err := firstContactURI(req.Request)
	if err != nil {
		return nil, err
	}
	d := newDialog(c, req.conn, DialogUAS, req.Method, sent.Meta.DialogID, callID(sent.Response),
		toTag(sent.Response), fromTag(req.Request),
		Session{URI: localURI, SDP: sdpOf(req.Method, string(sent.Body())), Contact: headerValue(sent.Response, "Contact")},
		Session{URI: remoteURI, SDP: sdpOf(req.Method, req.BodyString())},
		auth)
	d.trackSubscription(req.Header("Event"))
	return d, nil
}

// newUACDialog builds a dialog from an INVITE or SUBSCRIBE we sent and its 2xx.
func newUACDialog(c *Client, sr *SentRequest, res *ReceivedResponse, auth *Auth) (*Dialog, error) {
	remoteURI, err := firstContactURI(res.Response)
	if err != nil {
		return nil, err
	}
	d := newDialog(c, sr.conn, DialogUAC, sr.Method, res.Meta.DialogID, callID(res.Response),
		fromTag(sr.Request), toTag(res.Response),
		Session{URI: sr.Recipient.String(), SDP: sdpOf(sr.Method, string(sr.Body())), Contact: headerValue(sr.Request, "Contact")},
		Session{URI: remoteURI, SDP: sdpOf(sr.Method, res.BodyString())},
		auth)
	d.trackSubscription(sr.Header("Event"))
	return d, nil
}

// sdpOf keeps bodies as session descriptions only for INVITE dialogs.
func sdpOf(method sip.RequestMethod, body string) string {
	if method == sip.INVITE {
		return body
	}
	return ""
}

// start registers the dialog and begins processing its requests. setup runs
// first, so handlers are in place before any in-dialog request is handled.
func (d *Dialog) start(setup func(*Dialog)) {
	d.client.addDialog(d) // requests queue up: the dialog was created paused
	if setup != nil {
		setup(d)
	}
	d.resume()
}

// ---------------------------------------------------------------------------
// State

// Done is closed when the dialog ends, from either side.
func (d *Dialog) Done() <-chan struct{} { return d.done }

// Connected reports whether the dialog is still established.
func (d *Dialog) Connected() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.connected
}

// IsOnHold reports whether the session is on hold.
func (d *Dialog) IsOnHold() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.onHold
}

// Local returns our side of the session.
func (d *Dialog) Local() Session {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.local
}

// Remote returns the far side of the session.
func (d *Dialog) Remote() Session {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.remote
}

// Peer returns the other leg when this dialog is part of a B2BUA.
func (d *Dialog) Peer() *Dialog {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.peer
}

func (d *Dialog) setPeer(p *Dialog) {
	d.mu.Lock()
	d.peer = p
	d.mu.Unlock()
}

// ---------------------------------------------------------------------------
// Event registration

// OnDestroy is called when the far end ends the dialog with BYE. reason is
// taken from a Reason header on a drachtio-generated BYE, else "normal release".
// It is not called when we end the dialog with Destroy; use Done for both.
func (d *Dialog) OnDestroy(fn func(req *Request, reason string)) {
	d.mu.Lock()
	d.onDestroy = append(d.onDestroy, fn)
	d.mu.Unlock()
}

// OnRequest handles in-dialog requests of a method instead of the default:
//
//	INVITE (re-INVITE): the handler must answer; default is 200 with our SDP
//	INFO, NOTIFY, OPTIONS, MESSAGE, UPDATE: default 200
//	REFER, PUBLISH, SUBSCRIBE: default rejection (405 / 489)
func (d *Dialog) OnRequest(method string, h Handler) {
	d.mu.Lock()
	if d.handlers == nil {
		d.handlers = make(map[string]Handler, 2)
	}
	d.handlers[strings.ToUpper(method)] = h
	d.mu.Unlock()
}

// OnAck is called with the ACK that confirms the dialog or a re-INVITE.
func (d *Dialog) OnAck(fn func(*Request)) { d.mu.Lock(); d.onAck = fn; d.mu.Unlock() }

// OnHold is called when the far end puts the session on hold (RFC 3264 §8.4).
func (d *Dialog) OnHold(fn func(*Request)) { d.mu.Lock(); d.onHoldFn = fn; d.mu.Unlock() }

// OnUnhold is called when the far end resumes a held session.
func (d *Dialog) OnUnhold(fn func(*Request)) { d.mu.Lock(); d.onUnholdFn = fn; d.mu.Unlock() }

// OnRefresh is called for a session refresh (re-INVITE with an unchanged
// SDP version, RFC 4028).
func (d *Dialog) OnRefresh(fn func(*Request)) { d.mu.Lock(); d.onRefreshFn = fn; d.mu.Unlock() }

// ---------------------------------------------------------------------------
// Outgoing requests

// Destroy ends the dialog and waits for the response: BYE for an INVITE
// dialog (RFC 3261 §15.1.1); for a SUBSCRIBE dialog a final NOTIFY from the
// notifier or an unsubscribe (Expires: 0) from the subscriber (RFC 6665).
// Destroying an ended dialog is a no-op.
func (d *Dialog) Destroy(ctx context.Context, headers Headers) error {
	d.mu.Lock()
	if !d.connected {
		d.mu.Unlock()
		return nil
	}
	d.connected = false
	cn := d.conn
	d.mu.Unlock()
	defer d.finish()

	if d.Method == sip.SUBSCRIBE {
		return d.endSubscriptions(ctx, cn, headers)
	}
	sr, err := d.client.sendRequest(ctx, requestParams{
		Method:   "BYE",
		DialogID: d.ID,
		Headers:  headers,
		Auth:     d.auth,
	}, sendExtras{conn: cn})
	if err != nil {
		return err
	}
	_, err = finalResponse(ctx, sr)
	return err
}

// Request sends a request within the dialog (INFO, NOTIFY, REFER, OPTIONS,
// MESSAGE, UPDATE, ...) and returns its final response. Use Modify for
// re-INVITE and Destroy for BYE.
func (d *Dialog) Request(ctx context.Context, method string, headers Headers, body string) (*ReceivedResponse, error) {
	method = strings.ToUpper(method)
	if method == "INVITE" || method == "BYE" || method == "ACK" || method == "CANCEL" {
		return nil, fmt.Errorf("drachtio: use the dedicated Dialog method for %s", method)
	}
	d.mu.Lock()
	connected, cn := d.connected, d.conn
	d.mu.Unlock()
	if !connected {
		return nil, ErrDialogTerminated
	}
	sr, err := d.client.sendRequest(ctx, requestParams{
		Method:   method,
		DialogID: d.ID,
		Headers:  headers,
		Body:     body,
		Auth:     d.auth,
	}, sendExtras{conn: cn})
	if err != nil {
		return nil, err
	}
	res, err := finalResponse(ctx, sr)
	if err == nil && method == "NOTIFY" && d.Method == sip.SUBSCRIBE {
		if state, _ := headers.Get("Subscription-State"); isTerminated(state) {
			event, _ := headers.Get("Event")
			if event == "" {
				event = d.Event()
			}
			// Our final NOTIFY ended the last subscription (RFC 6665 §4.2.2).
			if d.untrackSubscription(event) == 0 {
				d.finish()
			}
		}
	}
	return res, err
}

// Modify sends a re-INVITE offering newSDP and returns the answer SDP
// (RFC 3261 §14, RFC 3264). Re-INVITEs from this side are serialised. A 491
// (glare, §14.1) is returned as a *SipError for the caller to retry later.
func (d *Dialog) Modify(ctx context.Context, newSDP string) (string, error) {
	return d.reinvite(ctx, func(string) string { return newSDP })
}

// Hold puts the session on hold by offering a=sendonly (RFC 3264 §8.4).
func (d *Dialog) Hold(ctx context.Context) error {
	_, err := d.reinvite(ctx, func(cur string) string { return sdp.SetMediaDirection(cur, "sendonly") })
	if err == nil {
		d.mu.Lock()
		d.onHold = true
		d.mu.Unlock()
	}
	return err
}

// Unhold resumes a held session by offering a=sendrecv.
func (d *Dialog) Unhold(ctx context.Context) error {
	_, err := d.reinvite(ctx, func(cur string) string { return sdp.SetMediaDirection(cur, "sendrecv") })
	if err == nil {
		d.mu.Lock()
		d.onHold = false
		d.mu.Unlock()
	}
	return err
}

func (d *Dialog) reinvite(ctx context.Context, offer func(current string) string) (string, error) {
	if d.Method != sip.INVITE {
		return "", errors.New("drachtio: re-INVITE is only valid in an INVITE dialog")
	}
	d.modifyMu.Lock()
	defer d.modifyMu.Unlock()

	d.mu.Lock()
	if !d.connected {
		d.mu.Unlock()
		return "", ErrDialogTerminated
	}
	body := offer(d.local.SDP)
	d.local.SDP = body
	d.reinviting = true
	contact, cn := d.local.Contact, d.conn
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.reinviting = false
		d.mu.Unlock()
	}()

	headers := Headers{"Contact": contact}
	if body != "" {
		headers["Content-Type"] = "application/sdp"
	}
	sr, err := d.client.sendRequest(ctx, requestParams{
		Method:   "INVITE",
		DialogID: d.ID,
		Headers:  headers,
		Body:     body,
		Auth:     d.auth,
	}, sendExtras{conn: cn})
	if err != nil {
		return "", err
	}
	res, err := finalResponse(ctx, sr)
	if err != nil {
		return "", err
	}
	// 2xx must be ACKed end to end; non-2xx is ACKed by the transaction layer.
	if err := res.Ack(AckOptions{}); err != nil {
		return "", err
	}
	answer := res.BodyString()
	d.mu.Lock()
	d.remote.SDP = answer
	d.mu.Unlock()
	return answer, nil
}

// finalResponse waits for a final response; non-2xx becomes a *SipError.
func finalResponse(ctx context.Context, sr *SentRequest) (*ReceivedResponse, error) {
	for {
		res, err := sr.nextResponse(ctx)
		if err != nil {
			return nil, err
		}
		if res.StatusCode < 200 {
			continue
		}
		if res.StatusCode >= 300 {
			return res, &SipError{Status: res.StatusCode, Reason: res.Reason, Res: res}
		}
		return res, nil
	}
}

// ---------------------------------------------------------------------------
// Incoming requests

// In-dialog requests are processed in order on a serial.Queue, whose worker
// goroutine exists only while requests are pending: an idle dialog (the
// normal state of a call in progress) holds no goroutine.

// deliver queues an in-dialog request.
func (d *Dialog) deliver(req *Request) {
	if !d.queue.Go(func() { d.process(req) }) {
		d.client.answerUnknownDialog(req)
	}
}

func (d *Dialog) process(req *Request) {
	d.mu.Lock()
	finished := d.finished
	d.mu.Unlock()
	if finished {
		// Queued before the dialog ended (RFC 3261 §12.2.2).
		d.client.answerUnknownDialog(req)
		return
	}
	d.handle(req)
}

// pause holds in-dialog requests until resume. A new dialog starts paused
// until its setup has run; the B2BUA also pauses the B leg until A has ACKed.
func (d *Dialog) pause()  { d.queue.Pause() }
func (d *Dialog) resume() { d.queue.Resume() }

var reasonTextRe = regexp.MustCompile(`text="([^"]*)"`)

func (d *Dialog) handle(req *Request) {
	res := req.Res
	d.mu.Lock()
	h := d.handlers[string(req.Method)]
	d.mu.Unlock()

	switch req.Method {
	case sip.BYE:
		reason := "normal release"
		if req.Meta.Source == "application" {
			if v := req.Header("Reason"); v != "" {
				reason = v
				if m := reasonTextRe.FindStringSubmatch(v); m != nil {
					reason = m[1]
				}
			}
		}
		_ = res.Send(200, "", nil)
		d.endedByPeer(req, reason)

	case sip.INVITE:
		d.handleReinvite(req, h)

	case sip.ACK:
		d.mu.Lock()
		fn, once := d.onAck, d.afterAck
		d.afterAck = nil
		d.mu.Unlock()
		if once != nil {
			once(req)
		}
		if fn != nil {
			fn(req)
		}

	case sip.UPDATE:
		if h != nil {
			h(req, res)
			return
		}
		opts := &SendOptions{}
		if len(req.Body()) > 0 {
			opts.Body = d.Local().SDP
		}
		_ = res.Send(200, "", opts)

	case sip.NOTIFY:
		if d.handleNotify(req, h) {
			d.endedByPeer(req, "subscription terminated")
		}

	case sip.INFO, sip.OPTIONS, sip.MESSAGE:
		if h != nil {
			h(req, res)
			return
		}
		_ = res.Send(200, "", nil)

	case sip.REFER, sip.PUBLISH:
		if h != nil {
			h(req, res)
			return
		}
		_ = res.Send(405, "", &SendOptions{Headers: Headers{"Allow": d.allow()}})

	case sip.SUBSCRIBE:
		d.handleSubscribe(req, h)

	default:
		_ = res.Send(501, "", nil)
	}
}

func (d *Dialog) allow() string {
	methods := []string{"ACK", "BYE", "CANCEL", "INFO", "INVITE", "MESSAGE", "NOTIFY", "OPTIONS", "UPDATE"}
	d.mu.Lock()
	for m := range d.handlers {
		methods = append(methods, m)
	}
	d.mu.Unlock()
	slices.Sort(methods)
	return strings.Join(slices.Compact(methods), ", ")
}

// handleReinvite classifies a re-INVITE as hold, unhold, refresh or modify
// and answers it unless the application handles modifications itself.
func (d *Dialog) handleReinvite(req *Request, h Handler) {
	res := req.Res
	d.mu.Lock()
	if d.reinviting {
		// Glare: we have a re-INVITE outstanding (RFC 3261 §14.2).
		d.mu.Unlock()
		_ = res.Send(491, "", nil)
		return
	}
	oldRemote := d.remote.SDP
	newRemote := req.BodyString()
	onHold := d.onHold
	holdFn, unholdFn, refreshFn := d.onHoldFn, d.onUnholdFn, d.onRefreshFn
	d.mu.Unlock()

	refresh, hold, unhold := false, false, false
	if newRemote != "" && oldRemote != "" {
		oldID, oldVer, ok1 := sdp.Origin(oldRemote)
		newID, newVer, ok2 := sdp.Origin(newRemote)
		refresh = ok1 && ok2 && oldID == newID && oldVer == newVer
		if !refresh {
			oldR, newR := sdp.RedactOrigin(oldRemote), sdp.RedactOrigin(newRemote)
			hold = holdFn != nil && sdp.SetMediaDirection(oldR, "sendonly") == newR
			unhold = unholdFn != nil && onHold && sdp.SetMediaDirection(oldR, "sendrecv") == newR
		}
	}

	d.mu.Lock()
	if newRemote != "" {
		d.remote.SDP = newRemote
	}
	switch {
	case hold:
		d.local.SDP = sdp.SetMediaDirection(d.local.SDP, "recvonly")
		d.onHold = true
	case unhold:
		d.local.SDP = sdp.SetMediaDirection(d.local.SDP, "sendrecv")
		d.onHold = false
	}
	local := d.local
	d.mu.Unlock()

	switch {
	case refresh && refreshFn != nil:
		refreshFn(req)
	case hold:
		holdFn(req)
	case unhold:
		unholdFn(req)
	case h != nil && !refresh:
		// Application answers the modification itself.
		h(req, res)
		return
	}
	_ = res.Send(200, "", &SendOptions{
		Body:    local.SDP,
		Headers: Headers{"Contact": local.Contact, "Content-Type": "application/sdp"},
	})
}

// endedByPeer ends the dialog because the far end terminated it and reports
// that to OnDestroy listeners.
func (d *Dialog) endedByPeer(req *Request, reason string) {
	d.mu.Lock()
	wasConnected := d.connected
	d.connected = false
	handlers := d.onDestroy
	d.mu.Unlock()
	d.finish()
	if wasConnected {
		for _, fn := range handlers {
			fn(req, reason)
		}
	}
}

// finish removes the dialog; requests still queued are answered 481.
func (d *Dialog) finish() {
	d.mu.Lock()
	if d.finished {
		d.mu.Unlock()
		return
	}
	d.finished = true
	d.connected = false
	close(d.done)
	d.mu.Unlock()
	d.client.removeDialog(d)
	d.queue.Close() // pending requests run and are answered 481
}
