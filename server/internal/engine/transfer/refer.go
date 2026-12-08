package transfer

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

// byeGrace is how long a transferor has to send BYE after the final NOTIFY
// (RFC 5589 §6) before the engine hangs them up.
const byeGrace = 4 * time.Second

type target struct {
	user       string
	replaces   *replaces
	route      dialplan.Route
	event      string
	noSub      bool
	referredBy string
}

// onRefer answers a REFER from l: 202 Accepted, then the transfer runs and
// its progress goes to l in NOTIFYs (RFC 3515), unless l asked for none
// with Refer-Sub: false (RFC 4488).
func (b *Bridge) onRefer(from *Leg) drachtio.Handler {
	return func(req *drachtio.Request, res *drachtio.Response) {
		b.mu.Lock()
		to, busy, over := b.other(from), b.busy, b.over
		b.mu.Unlock()
		switch {
		case over || to == nil:
			_ = res.Send(481, "", nil)
			return
		case from.User == "":
			_ = res.Send(403, "", nil)
			return
		case busy:
			_ = res.Send(491, "", nil)
			return
		}
		t, err := parseReferTo(req.Header("Refer-To"))
		if err != nil {
			_ = res.Send(400, "Bad Refer-To", nil)
			return
		}
		t.noSub = strings.EqualFold(strings.TrimSpace(req.Header("Refer-Sub")), "false")
		t.event = "refer"
		if id, _, _ := strings.Cut(strings.TrimSpace(req.Header("CSeq")), " "); id != "" {
			t.event += ";id=" + id
		}
		t.referredBy = req.Header("Referred-By")
		if t.replaces == nil {
			route, err := b.s.Dest.Resolve(b.ctx, t.user)
			if err != nil {
				_ = res.Send(500, "", nil)
				return
			}
			if !b.s.allowed(route) {
				b.log.Info("transfer target not allowed", "target", t.user, "type", route.Type)
				_ = res.Send(403, "", nil)
				return
			}
			t.route = route
		}
		b.mu.Lock()
		if b.busy || b.over {
			b.mu.Unlock()
			_ = res.Send(491, "", nil)
			return
		}
		b.busy = true
		b.mu.Unlock()
		var h drachtio.Headers
		if t.noSub {
			h = drachtio.Headers{"Refer-Sub": "false"}
		}
		_ = res.Send(202, "", &drachtio.SendOptions{Headers: h})
		go b.transfer(from, to, t)
	}
}

func (s *Service) allowed(r dialplan.Route) bool {
	switch r.Type {
	case dialplan.Internal, dialplan.IVR, dialplan.Queue, dialplan.RingGroup:
		return true
	case dialplan.External:
		return s.Trunk != nil
	case dialplan.Park:
		return s.park != nil
	}
	return false
}

// transfer moves to, the party from is talking with, to t.
func (b *Bridge) transfer(from, to *Leg, t target) {
	ctx, cancel := context.WithCancel(b.ctx)
	defer cancel()
	go func() {
		select {
		case <-to.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	log := b.log.With("transferor", from.User, "target", t.user, "attended", t.replaces != nil)
	log.Info("transfer requested")
	b.notify(from, t, "100 Trying", false)

	var next *Leg
	var consult *Bridge
	var err error
	switch {
	case t.replaces != nil:
		next, consult, err = b.replaced(*t.replaces)
	case t.route.Type == dialplan.Internal:
		next, err = b.s.ring(ctx, t.route.Target, to, t.referredBy)
	case t.route.Type == dialplan.External:
		next, err = b.s.dialTrunk(ctx, from.User, t.route.Target)
	default:
		err = b.handOff(ctx, from, to, t.route)
	}
	if err == nil && next != nil {
		if err = to.EP.Bridge(ctx, next.EP); err != nil {
			next.Release()
		} else if !b.swap(from, next) {
			next.Release()
			err = errors.New("call ended")
		}
	}
	if consult != nil {
		consult.finish("ended")
	}
	b.mu.Lock()
	b.busy = false
	fromGone, toGone := b.gone[from], b.gone[to]
	delete(b.gone, from)
	b.mu.Unlock()
	if err == nil && toGone {
		err = errors.New("transferee hung up")
	}

	if err != nil {
		status, reason := failure(err)
		log.Info("transfer failed", "status", status, "err", err)
		b.notify(from, t, fmt.Sprintf("%d %s", status, reason), true)
		if fromGone || toGone || ctx.Err() != nil {
			b.finish("ended")
		}
		return
	}
	log.Info("call transferred")
	b.notify(from, t, "200 OK", true)
	go func() {
		select {
		case <-from.Done():
		case <-time.After(byeGrace):
		}
		from.Release()
	}()
}

// handOff gives to to a park slot, IVR flow, queue or ring group; the call
// is over for the bridge once they leave it.
func (b *Bridge) handOff(ctx context.Context, from, to *Leg, route dialplan.Route) error {
	var run func() string
	if route.Type == dialplan.Park {
		slot, err := b.s.park.claim(ctx, to, from.User, route.Target)
		if err != nil {
			return err
		}
		run = func() string { return b.s.park.hold(b.ctx, b.CallID, to, from.User, slot) }
	} else {
		run = func() string {
			status, ok := b.s.Dest.HandOff(b.ctx, b.CallID, to, route)
			if !ok {
				to.Release()
				return "ended"
			}
			return status
		}
	}
	if err := to.EP.Unbridge(ctx); err != nil {
		b.log.Warn("unbridge before handoff failed", "err", err)
	}
	ch := make(chan string, 1)
	b.mu.Lock()
	b.handoff = ch
	b.mu.Unlock()
	b.detach(to)
	b.mu.Lock()
	b.rearm()
	b.mu.Unlock()
	go func() { ch <- run() }()
	return nil
}

// replaced takes the far party of the call r names: an attended transfer,
// where the transferor consulted them on a second call (RFC 5589 §7). The
// caller ends that call once the far party is bridged elsewhere.
func (b *Bridge) replaced(r replaces) (*Leg, *Bridge, error) {
	other, mine := b.s.find(r)
	if other == nil {
		return nil, nil, &drachtio.SipError{Status: 481, Reason: "Call/Transaction Does Not Exist"}
	}
	if other == b {
		return nil, nil, &drachtio.SipError{Status: 400, Reason: "Bad Request"}
	}
	other.mu.Lock()
	far := other.other(mine)
	other.mu.Unlock()
	if far == nil {
		return nil, nil, &drachtio.SipError{Status: 481, Reason: "Call/Transaction Does Not Exist"}
	}
	other.detach(far)
	return far, other, nil
}

// ring calls ext with an offerless INVITE (late offer, so WebRTC phones
// offer in their 2xx) and answers their offer from a new endpoint.
func (s *Service) ring(ctx context.Context, ext string, caller *Leg, referredBy string) (*Leg, error) {
	contact := s.Dest.Contact(ctx, ext)
	srf, ms := s.SIP(), s.Media()
	switch {
	case contact == "":
		return nil, &drachtio.SipError{Status: 480, Reason: "Temporarily Unavailable"}
	case srf == nil || ms == nil || !ms.Connected():
		return nil, &drachtio.SipError{Status: 503, Reason: "Service Unavailable"}
	}
	var h drachtio.Headers
	if referredBy != "" {
		h = drachtio.Headers{"Referred-By": referredBy}
	}
	rctx, cancel := context.WithTimeout(ctx, s.RingTimeout)
	pending, err := srf.CreateUACOffer(rctx, contactURI(contact), drachtio.UACOptions{
		Headers: h, CallingNumber: caller.Number, CallingName: caller.Name, CalledNumber: ext,
	})
	timedOut := errors.Is(rctx.Err(), context.DeadlineExceeded)
	cancel()
	if err != nil {
		if timedOut {
			return nil, &drachtio.SipError{Status: 408, Reason: "Request Timeout"}
		}
		return nil, err
	}
	var d *drachtio.Dialog
	ep, err := ms.ConnectOffer(ctx, pending.SDP, mrf.EndpointOptions{}, func(answer string) error {
		var aerr error
		d, aerr = pending.Ack(answer)
		return aerr
	})
	if err != nil {
		if d == nil {
			pending.Discard()
		} else {
			tctx, tcancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
			_ = d.Destroy(tctx, nil)
			tcancel()
		}
		return nil, &drachtio.SipError{Status: 488, Reason: "Not Acceptable Here"}
	}
	return &Leg{Dialog: d, EP: ep, User: ext, Number: ext}, nil
}

// dialTrunk calls number through the trunk on payer's account, logged and
// billed as its own call.
func (s *Service) dialTrunk(ctx context.Context, payer, number string) (*Leg, error) {
	ms := s.Media()
	if ms == nil || !ms.Connected() {
		return nil, &drachtio.SipError{Status: 503, Reason: "Service Unavailable"}
	}
	ep, err := ms.CreateEndpoint(ctx, mrf.EndpointOptions{})
	if err != nil {
		return nil, err
	}
	id := s.NewID()
	s.startLog(ctx, store.CallStart{ID: id, From: payer, FromExt: payer, To: number, Direction: "outbound", StartedAt: time.Now()})
	rctx, cancel := context.WithTimeout(ctx, s.RingTimeout*2)
	d, bill, err := s.Trunk.DialBilled(rctx, id, payer, number, ep.Local().SDP)
	cancel()
	if err == nil {
		_, err = ep.Modify(ctx, d.Remote().SDP)
		if err != nil {
			tctx, tcancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
			_ = d.Destroy(tctx, nil)
			tcancel()
		}
	}
	if err != nil {
		tctx, tcancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
		_ = ep.Destroy(tctx)
		_ = s.Calls.End(tctx, id, "failed", time.Now())
		tcancel()
		return nil, err
	}
	if err := s.Calls.SetStatus(ctx, id, "answered"); err != nil {
		s.Log.Warn("call log failed", "call_id", id, "err", err)
	}
	at := time.Now()
	l := &Leg{Dialog: d, EP: ep, Number: number}
	l.OnRelease = func() {
		bill(time.Since(at))
		tctx, tcancel := context.WithTimeout(context.Background(), teardownTimeout)
		defer tcancel()
		_ = s.Calls.End(tctx, id, "ended", time.Now())
	}
	return l, nil
}

func (s *Service) startLog(ctx context.Context, c store.CallStart) {
	if err := s.Calls.Start(ctx, c, "ringing"); err != nil {
		s.Log.Warn("call log failed", "call_id", c.ID, "err", err)
	}
}

// notify reports transfer progress to the transferor as a sipfrag
// (RFC 3420) of the target's response.
func (b *Bridge) notify(to *Leg, t target, status string, final bool) {
	if t.noSub {
		return
	}
	state := "active;expires=60"
	if final {
		state = "terminated;reason=noresource"
	}
	ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
	defer cancel()
	_, err := to.Dialog.Request(ctx, "NOTIFY", drachtio.Headers{
		"Event":              t.event,
		"Subscription-State": state,
		"Content-Type":       "message/sipfrag;version=2.0",
	}, "SIP/2.0 "+status+"\r\n")
	if err != nil && !errors.Is(err, drachtio.ErrDialogTerminated) {
		b.log.Info("transfer NOTIFY failed", "err", err)
	}
}

// failure is the SIP status and reason to report for err.
func failure(err error) (int, string) {
	var se *drachtio.SipError
	if errors.As(err, &se) && se.Status >= 300 {
		reason := se.Reason
		if reason == "" {
			reason = "Failed"
		}
		return se.Status, reason
	}
	return 503, "Service Unavailable"
}

// replaces is the dialog a Replaces header names (RFC 3891 §6.1).
type replaces struct {
	callID, toTag, fromTag string
}

// matches compares tags as either side of the dialog sees them.
func (r replaces) matches(d *drachtio.Dialog) bool {
	if d.CallID != r.callID {
		return false
	}
	return (d.LocalTag == r.toTag && d.RemoteTag == r.fromTag) || (d.LocalTag == r.fromTag && d.RemoteTag == r.toTag)
}

// parseReferTo reads the target user and any embedded Replaces from a
// Refer-To header such as
// <sip:1003@example.com?Replaces=abc%40host%3Bto-tag%3D1%3Bfrom-tag%3D2>.
func parseReferTo(h string) (target, error) {
	h = strings.TrimSpace(h)
	if i := strings.IndexByte(h, '<'); i >= 0 {
		j := strings.IndexByte(h[i:], '>')
		if j < 0 {
			return target{}, errors.New("unterminated Refer-To")
		}
		h = h[i+1 : i+j]
	}
	uri, query, _ := strings.Cut(h, "?")
	scheme, rest, ok := strings.Cut(uri, ":")
	if !ok || (!strings.EqualFold(scheme, "sip") && !strings.EqualFold(scheme, "sips") && !strings.EqualFold(scheme, "tel")) {
		return target{}, errors.New("unsupported Refer-To scheme")
	}
	rest, _, _ = strings.Cut(rest, ";")
	user, _, _ := strings.Cut(rest, "@")
	user, err := url.PathUnescape(user)
	if err != nil || user == "" {
		return target{}, errors.New("Refer-To has no user")
	}
	t := target{user: strings.TrimSpace(user)}
	for _, kv := range strings.Split(query, "&") {
		k, v, _ := strings.Cut(kv, "=")
		if !strings.EqualFold(k, "Replaces") {
			continue
		}
		v, err := url.QueryUnescape(v)
		if err != nil {
			return target{}, err
		}
		r, err := parseReplaces(v)
		if err != nil {
			return target{}, err
		}
		t.replaces = &r
	}
	return t, nil
}

func parseReplaces(v string) (replaces, error) {
	parts := strings.Split(v, ";")
	r := replaces{callID: strings.TrimSpace(parts[0])}
	for _, p := range parts[1:] {
		k, val, _ := strings.Cut(strings.TrimSpace(p), "=")
		switch strings.ToLower(k) {
		case "to-tag":
			r.toTag = val
		case "from-tag":
			r.fromTag = val
		}
	}
	if r.callID == "" || r.toTag == "" || r.fromTag == "" {
		return replaces{}, errors.New("incomplete Replaces")
	}
	return r, nil
}

func contactURI(contact string) string {
	if i := strings.IndexByte(contact, '<'); i >= 0 {
		if j := strings.IndexByte(contact[i:], '>'); j > 0 {
			return contact[i+1 : i+j]
		}
	}
	uri, _, _ := strings.Cut(strings.TrimSpace(contact), ";")
	return uri
}
