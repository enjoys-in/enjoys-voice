// Package dispatch is the engine's front door for new calls: it screens each
// INVITE, resolves where it goes and hands it to the handler for that route.
package dispatch

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/sipauth"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/uid"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

// Call is an accepted inbound call, already logged as ringing. Its handler
// sends the final response and ends the call record.
type Call struct {
	ID         string
	Caller     string
	CallerName string
	Dialed     string
	Route      dialplan.Route
	Source     string
	FromTrunk  bool
	// Rule is the routing rule that chose Route, if any.
	Rule *models.RoutingRule
	// Widget is the click-to-call token that authorised the call, if any.
	Widget *WidgetClaims
}

// TeamsHeader carries the Teams conference id to join.
const TeamsHeader = "X-Teams-Conf-Id"

type Handler func(ctx context.Context, call *Call, req *drachtio.Request, res *drachtio.Response)

type Users interface {
	Exists(ctx context.Context, ext string) (bool, error)
	Name(ctx context.Context, ext string) (string, error)
}

type Registrations interface {
	Active(ctx context.Context, ext string) (bool, error)
}

type Flows interface {
	Has(ctx context.Context, ext string) (bool, error)
}

// Rules lists the routing rules for a dialled number in the order to try.
type Rules interface {
	Match(ctx context.Context, number string) ([]models.RoutingRule, error)
}

// Groups knows which numbers are ring groups.
type Groups interface {
	Has(ctx context.Context, ext string) (bool, error)
}

// Policy turns away callers company-wide, returning the SIP status or 0.
type Policy interface {
	Screen(ctx context.Context, caller string) (int, error)
}

// Hours is the company's business hours and timezone, for rule conditions.
type Hours interface {
	Status(ctx context.Context, now time.Time) (ivr.BusinessHours, error)
	Location(ctx context.Context) *time.Location
}

// Inbound maps a number dialled from the trunk to the extension it reaches.
type Inbound interface {
	InboundTarget(ctx context.Context, number string) (string, error)
}

type Calls interface {
	Start(ctx context.Context, s store.CallStart, status string) error
	End(ctx context.Context, callID, status string, endedAt time.Time) error
}

type Deps struct {
	Plan *dialplan.Plan
	// Auth, when set, requires digest credentials from callers that claim to
	// be a local user or dial a route only users may use.
	Auth          *sipauth.Auth
	Guard         *sipauth.Guard
	Trunks        []netip.Prefix
	Users         Users
	Registrations Registrations
	Flows         Flows
	Rules         Rules
	Groups        Groups
	Policy        Policy
	Hours         Hours
	Inbound       Inbound
	Widgets       *WidgetVerifier
	Calls         Calls
	// Routed, when set, hears of calls a routing rule redirected.
	Routed func(callID string)
	Log    *slog.Logger
}

type Router struct {
	Deps
	handlers map[dialplan.Type]Handler
}

func New(d Deps) *Router {
	d.Log = d.Log.With("component", "dispatch")
	return &Router{Deps: d, handlers: map[dialplan.Type]Handler{}}
}

func (r *Router) Handle(t dialplan.Type, h Handler) { r.handlers[t] = h }

func (r *Router) HandleInvite(ctx context.Context, req *drachtio.Request, res *drachtio.Response) {
	ip := req.Meta.Address
	if r.Guard.Banned(ip) {
		_ = res.Send(403, "", nil)
		return
	}
	if !r.Guard.Allow(ip) {
		r.Guard.Offense(ip, "invite_flood")
		_ = res.Send(429, "", nil)
		return
	}

	call := &Call{Source: ip, Dialed: req.CalledNumber(), FromTrunk: r.fromTrunk(ip)}
	call.Caller = callerOf(req, call.FromTrunk)
	if call.Widget = r.Widgets.Verify(req.Header(WidgetHeader)); call.Widget != nil && call.Widget.CallerID != "" {
		call.Caller = call.Widget.CallerID
	}
	log := r.Log.With("from", call.Caller, "to", call.Dialed, "ip", ip)

	route, err := r.resolve(ctx, req.Recipient)
	if err != nil {
		log.Error("route lookup failed", "err", err)
		_ = res.Send(500, "", nil)
		return
	}
	if conf := digitsOf(req.Header(TeamsHeader)); conf != "" && call.Widget == nil {
		route = dialplan.Route{Type: dialplan.Teams, Target: conf, Original: call.Dialed, Normalized: "teams:" + conf}
	}
	if !call.FromTrunk && call.Widget == nil {
		status, headers, err := r.screen(ctx, ip, call.Caller, req.Header("Authorization"), route)
		if err != nil {
			log.Error("invite screening failed", "err", err)
			_ = res.Send(500, "", nil)
			return
		}
		if status != 0 {
			if status == 403 {
				log.Warn("invite rejected", "route", route.Type)
			}
			_ = res.Send(status, "", &drachtio.SendOptions{Headers: headers})
			return
		}
	}

	call.ID = uid.New()
	call.Route = route
	call.CallerName = r.callerName(ctx, req, call.Caller)
	log = log.With("call_id", call.ID)
	start := store.CallStart{ID: call.ID, From: call.Caller, To: call.Dialed, FromName: call.CallerName, Direction: direction(call), StartedAt: time.Now()}
	if call.CallerName != call.Caller {
		start.FromExt = call.Caller
	}
	if err := r.Calls.Start(ctx, start, "ringing"); err != nil {
		log.Warn("call log failed", "err", err)
	}

	if status := r.turnAway(ctx, call, log); status != 0 {
		_ = res.Send(status, "", nil)
		r.end(call.ID, "declined")
		return
	}
	if call.Widget != nil {
		if !r.applyWidget(call, log) {
			_ = res.Send(403, "", nil)
			r.end(call.ID, "failed")
			return
		}
	} else {
		r.applyRule(ctx, call, log)
	}
	if call.FromTrunk && call.Widget == nil && call.Rule == nil && !r.routeInbound(ctx, call, log) {
		log.Info("no user for inbound number")
		_ = res.Send(480, "", nil)
		r.end(call.ID, "missed")
		return
	}
	log.Info("call routed", "route", call.Route.Type, "target", call.Route.Target)

	h := r.handlers[call.Route.Type]
	if h == nil {
		log.Info("no handler for route", "route", call.Route.Type)
		_ = res.Send(480, "", nil)
		r.end(call.ID, "missed")
		return
	}
	h(ctx, call, req, res)
}

// resolve applies the dial plan; an internal number that is not a user but
// is the entry of an IVR flow goes to that flow.
func (r *Router) resolve(ctx context.Context, uri sip.Uri) (dialplan.Route, error) {
	if route, ok := r.Plan.ResolvePeer(uri.User, uri.Host, uri.String()); ok {
		return route, nil
	}
	route := r.Plan.Resolve(uri.User)
	if route.Type != dialplan.Internal {
		return route, nil
	}
	if ok, err := r.Users.Exists(ctx, route.Target); err != nil || ok {
		return route, err
	}
	if r.Groups != nil {
		if ok, err := r.Groups.Has(ctx, route.Target); err != nil || ok {
			if ok {
				route.Type = dialplan.RingGroup
			}
			return route, err
		}
	}
	if ok, err := r.Flows.Has(ctx, route.Target); err != nil || !ok {
		return route, err
	}
	route.Type = dialplan.IVR
	return route, nil
}

// Resolve routes a dialled number as an INVITE to it would be, for
// transfer targets.
func (r *Router) Resolve(ctx context.Context, number string) (dialplan.Route, error) {
	return r.resolve(ctx, sip.Uri{User: number})
}

// screen rejects probes and spoofed callers before any call record exists.
// It returns a non-zero status to reject with.
func (r *Router) screen(ctx context.Context, ip, caller, authorization string, route dialplan.Route) (int, drachtio.Headers, error) {
	var legit bool
	var err error
	switch route.Type {
	case dialplan.Internal:
		legit, err = r.Users.Exists(ctx, route.Target)
	case dialplan.External, dialplan.SipURI, dialplan.Conference, dialplan.Queue, dialplan.Teams, dialplan.Park:
		legit, err = r.Registrations.Active(ctx, caller)
	case dialplan.IVR, dialplan.Emergency:
		legit = true
	}
	if err != nil {
		return 0, nil, err
	}
	if !legit {
		r.Guard.Offense(ip, "unroutable:"+string(route.Type))
		return 403, nil, nil
	}
	if r.Auth == nil {
		return 0, nil, nil
	}

	needsUser := route.Type != dialplan.Internal && route.Type != dialplan.IVR && route.Type != dialplan.Emergency
	if !needsUser {
		if needsUser, err = r.Users.Exists(ctx, caller); err != nil {
			return 0, nil, err
		}
	}
	if !needsUser {
		return 0, nil, nil
	}
	if err := r.Auth.Verify(ctx, "INVITE", caller, authorization); err != nil {
		if errors.Is(err, sipauth.ErrBadCredentials) {
			r.Guard.Offense(ip, "invite_auth")
		}
		status, headers := r.Auth.Reject(err)
		return status, headers, nil
	}
	return 0, nil, nil
}

// turnAway screens callers from the trunk against the company block list
// and the reject anonymous setting; lookup errors let the call through.
func (r *Router) turnAway(ctx context.Context, call *Call, log *slog.Logger) int {
	if r.Policy == nil || !call.FromTrunk || call.Widget != nil {
		return 0
	}
	status, err := r.Policy.Screen(ctx, call.Caller)
	if err != nil {
		log.Warn("caller policy lookup failed", "err", err)
		return 0
	}
	if status != 0 {
		log.Info("caller turned away by company policy", "status", status)
	}
	return status
}

// applyRule lets the callee's first routing rule whose conditions hold
// override the dialled route.
func (r *Router) applyRule(ctx context.Context, call *Call, log *slog.Logger) {
	rules, err := r.Rules.Match(ctx, call.Dialed)
	if err != nil {
		log.Warn("routing rule lookup failed", "err", err)
		return
	}
	for i := range rules {
		rule := &rules[i]
		if !r.ruleHolds(ctx, rule, call, log) {
			continue
		}
		route, ok := ruleRoute(rule, call.Dialed)
		if !ok {
			continue
		}
		call.Route, call.Rule = route, rule
		log.Info("routing rule applied", "rule", rule.ID, "owner", rule.OwnerExtension, "destination", rule.DestinationType)
		if r.Routed != nil {
			r.Routed(call.ID)
		}
		return
	}
}

// ruleHolds checks a rule's caller and time conditions. When business hours
// cannot be read, time conditions do not hold.
func (r *Router) ruleHolds(ctx context.Context, rule *models.RoutingRule, call *Call, log *slog.Logger) bool {
	if patterns := dialplan.CallerPatterns(rule.CallerMatch); len(patterns) > 0 && !dialplan.MatchCaller(patterns, call.Caller) {
		return false
	}
	if rule.TimeMatch == "" {
		return true
	}
	if r.Hours == nil {
		return false
	}
	now := time.Now()
	switch rule.TimeMatch {
	case "open", "closed":
		status, err := r.Hours.Status(ctx, now)
		if err != nil {
			log.Warn("business hours lookup failed", "err", err)
			return false
		}
		return (status == ivr.Open) == (rule.TimeMatch == "open")
	case "window":
		days, ok := dialplan.ParseDays(rule.Days)
		return ok && dialplan.InWindow(days, rule.StartMinute, rule.EndMinute, now.In(r.Hours.Location(ctx)))
	}
	return false
}

func ruleRoute(rule *models.RoutingRule, dialed string) (dialplan.Route, bool) {
	route := dialplan.Route{Original: dialed, Target: rule.DestinationValue, Normalized: rule.DestinationValue}
	switch rule.DestinationType {
	case "ivr":
		route.Type = dialplan.IVR
	case "extension":
		route.Type = dialplan.Internal
	case "ring_group":
		route.Type = dialplan.RingGroup
	case "pstn":
		route.Type = dialplan.External
		route.Target = dialplan.NormalizeE164(rule.DestinationValue)
		route.Normalized = route.Target
	case "voicemail":
		route.Type = dialplan.Voicemail
		route.Target, route.Normalized = rule.OwnerExtension, rule.OwnerExtension
	default:
		return route, false
	}
	return route, true
}

// routeInbound sends a call from the trunk to the user who owns the dialled
// number, reporting false when nobody does.
func (r *Router) routeInbound(ctx context.Context, call *Call, log *slog.Logger) bool {
	if r.Inbound == nil {
		return false
	}
	target, err := r.Inbound.InboundTarget(ctx, call.Dialed)
	if err != nil {
		log.Warn("inbound number lookup failed", "err", err)
	}
	if target == "" {
		return false
	}
	route := r.Plan.Resolve(target)
	if route.Type != dialplan.Internal && route.Type != dialplan.IVR {
		log.Warn("inbound number maps to a non-local target", "target", target)
		return false
	}
	route.Original = call.Dialed
	call.Route = route
	return true
}

// applyWidget pins a widget call to its token: the dialled number must be
// the token's destination; trunk keys go out through the trunk, the others
// follow the dial plan but never to the PSTN.
func (r *Router) applyWidget(call *Call, log *slog.Logger) bool {
	w := call.Widget
	log = log.With("widget_key", w.KeyID, "owner", w.Owner)
	if !w.Allows(call.Dialed, call.Route.Normalized) {
		log.Warn("widget destination mismatch", "allowed", w.Destination)
		return false
	}
	if w.route() == "trunk" {
		target := w.Destination
		if w.Allows(call.Route.Normalized) && call.Route.Type == dialplan.External {
			target = call.Route.Normalized
		}
		call.Route = dialplan.Route{Type: dialplan.External, Target: target, Original: call.Dialed, Normalized: target}
		return true
	}
	if call.Route.Type == dialplan.External {
		log.Warn("widget key may not reach the PSTN", "route_type", w.RouteType)
		return false
	}
	return true
}

func direction(c *Call) string {
	switch c.Route.Type {
	case dialplan.External, dialplan.SipURI, dialplan.Emergency, dialplan.Teams:
		if !c.FromTrunk {
			return "outbound"
		}
	}
	return "inbound"
}

func (r *Router) callerName(ctx context.Context, req *drachtio.Request, caller string) string {
	if name, err := r.Users.Name(ctx, caller); err == nil && name != "" {
		return name
	}
	if name := req.CallingName(); name != "" {
		return name
	}
	return caller
}

func (r *Router) fromTrunk(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range r.Trunks {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func (r *Router) end(callID, status string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Calls.End(ctx, callID, status, time.Now()); err != nil {
		r.Log.Warn("call log failed", "call_id", callID, "err", err)
	}
}

// callerOf is the calling number. P-Asserted-Identity is only trusted from
// a trunk (RFC 3325); anyone else is identified by From.
func callerOf(req *drachtio.Request, fromTrunk bool) string {
	caller := ""
	if fromTrunk {
		caller = req.CallingNumber()
	} else if from := req.From(); from != nil {
		caller = from.Address.User
	}
	if caller == "" {
		return "unknown"
	}
	return caller
}

// ParseSources reads trusted source addresses: IPs or CIDR prefixes.
// Invalid entries (e.g. hostnames) are skipped.
func ParseSources(entries []string) []netip.Prefix {
	var out []netip.Prefix
	for _, e := range entries {
		if p, err := netip.ParsePrefix(e); err == nil {
			out = append(out, p.Masked())
		} else if a, err := netip.ParseAddr(e); err == nil {
			out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
		}
	}
	return out
}
