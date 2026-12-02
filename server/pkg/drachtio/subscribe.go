package drachtio

import (
	"context"
	"strings"

	"github.com/emiago/sipgo/sip"
)

// SUBSCRIBE dialogs (RFC 6665). A dialog may carry several subscriptions,
// each identified by its Event package and "id" parameter (§4.1.2.1, §4.5.2).
// The dialog ends when its last subscription is terminated.

// subscriptionKey identifies a subscription from an Event header value,
// e.g. "presence;id=7" -> "presence;id=7", "dialog" -> "dialog".
func subscriptionKey(event string) string {
	pkg, params, _ := strings.Cut(event, ";")
	key := strings.TrimSpace(pkg)
	for _, p := range strings.Split(params, ";") {
		name, value, _ := strings.Cut(strings.TrimSpace(p), "=")
		if strings.EqualFold(name, "id") {
			return key + ";id=" + strings.TrimSpace(value)
		}
	}
	return key
}

// trackSubscription records a subscription on a SUBSCRIBE dialog.
func (d *Dialog) trackSubscription(event string) {
	if d.Method != sip.SUBSCRIBE || event == "" {
		return
	}
	d.mu.Lock()
	if d.subscriptions == nil {
		d.subscriptions = make(map[string]struct{}, 1)
		d.event = event
	}
	d.subscriptions[subscriptionKey(event)] = struct{}{}
	d.mu.Unlock()
}

// untrackSubscription removes a subscription and reports how many remain.
func (d *Dialog) untrackSubscription(event string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.subscriptions, subscriptionKey(event))
	return len(d.subscriptions)
}

// Event returns the Event header of the SUBSCRIBE that created the dialog.
func (d *Dialog) Event() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.event
}

// SubscriptionCount returns the number of active subscriptions.
func (d *Dialog) SubscriptionCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.subscriptions)
}

// OnUnsubscribe is called for an in-dialog SUBSCRIBE with Expires: 0. It has
// already been answered 202; the notifier should now send a final NOTIFY with
// Subscription-State: terminated (RFC 6665 §4.2.1.4).
func (d *Dialog) OnUnsubscribe(fn func(*Request)) {
	d.mu.Lock()
	d.onUnsubscribe = fn
	d.mu.Unlock()
}

// isTerminated reports whether a Subscription-State value is "terminated".
func isTerminated(state string) bool {
	s, _, _ := strings.Cut(state, ";")
	return strings.EqualFold(strings.TrimSpace(s), "terminated")
}

// endSubscriptions terminates a SUBSCRIBE dialog from our side: a notifier
// sends a final NOTIFY (RFC 6665 §4.2.2), a subscriber unsubscribes with
// Expires: 0 (§4.1.2.3).
func (d *Dialog) endSubscriptions(ctx context.Context, cn *conn, headers Headers) error {
	h := headers.Clone()
	event := d.Event()
	if _, ok := h.Get("Event"); !ok && event != "" {
		h["Event"] = event
	}
	method := "NOTIFY"
	if d.Type == DialogUAC {
		method = "SUBSCRIBE"
		h["Expires"] = "0"
	} else if _, ok := h.Get("Subscription-State"); !ok {
		h["Subscription-State"] = "terminated"
	}
	sr, err := d.client.sendRequest(ctx, requestParams{
		Method:   method,
		DialogID: d.ID,
		Headers:  h,
		Auth:     d.auth,
	}, sendExtras{conn: cn})
	if err != nil {
		return err
	}
	_, err = finalResponse(ctx, sr)
	return err
}

// handleNotify processes an in-dialog NOTIFY. It returns true when the
// NOTIFY ended the dialog's last subscription.
func (d *Dialog) handleNotify(req *Request, h Handler) bool {
	ended := false
	if d.Method == sip.SUBSCRIBE && isTerminated(req.Header("Subscription-State")) {
		ended = d.untrackSubscription(req.Header("Event")) == 0
	}
	if h != nil {
		h(req, req.Res)
	} else {
		_ = req.Res.Send(200, "", nil)
	}
	return ended
}

// handleSubscribe processes an in-dialog SUBSCRIBE (refresh, new event
// package on the dialog, or unsubscribe).
func (d *Dialog) handleSubscribe(req *Request, h Handler) {
	if strings.TrimSpace(req.Header("Expires")) == "0" {
		_ = req.Res.Send(202, "", nil)
		d.mu.Lock()
		fn := d.onUnsubscribe
		d.mu.Unlock()
		if fn != nil {
			fn(req)
		}
		return
	}
	if h == nil {
		_ = req.Res.Send(489, "", nil) // Bad Event (RFC 6665 §4.2.1.1)
		return
	}
	d.trackSubscription(req.Header("Event"))
	h(req, req.Res)
}
