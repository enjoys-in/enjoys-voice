package dispatch

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/sipauth"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

type set map[string]bool

func (s set) Exists(_ context.Context, k string) (bool, error) { return s[k], nil }
func (s set) Name(_ context.Context, k string) (string, error) {
	if s[k] {
		return "User " + k, nil
	}
	return "", nil
}
func (s set) Active(_ context.Context, k string) (bool, error) { return s[k], nil }
func (s set) Has(_ context.Context, k string) (bool, error)    { return s[k], nil }

type passwords map[string]string

func (p passwords) Password(_ context.Context, ext string) (string, error) { return p[ext], nil }

type rules map[string]*models.RoutingRule

func (r rules) Match(_ context.Context, n string) ([]models.RoutingRule, error) {
	if rule := r[n]; rule != nil {
		return []models.RoutingRule{*rule}, nil
	}
	return nil, nil
}

const (
	attacker = "203.0.113.9"
	phone    = "198.51.100.7"
)

func newRouter(auth bool) *Router {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := Deps{
		Plan:          dialplan.New([]string{"911"}, dialplan.ParsePeers("partner.example")),
		Guard:         sipauth.NewGuard(sipauth.GuardConfig{RateLimit: 100, RateWindow: time.Minute, BanAfter: 3, BanWindow: time.Minute, BanDuration: time.Hour}, log),
		Trunks:        ParseSources([]string{"54.172.60.0/30", "192.0.2.10", "trunk.example.com"}),
		Users:         set{"1001": true, "1002": true},
		Registrations: set{"1001": true},
		Flows:         set{"6002": true},
		Log:           log,
	}
	if auth {
		d.Auth = sipauth.New("voice.test", []byte("k"), passwords{"1001": "s3cret"})
	}
	return New(d)
}

func uri(s string) sip.Uri {
	var u sip.Uri
	if err := sip.ParseUri(s, &u); err != nil {
		panic(err)
	}
	return u
}

func TestResolve(t *testing.T) {
	r := newRouter(false)
	cases := map[string]dialplan.Type{
		"sip:1002@voice.test":           dialplan.Internal,
		"sip:6002@voice.test":           dialplan.IVR,
		"sip:5000@voice.test":           dialplan.IVR,
		"sip:9999@voice.test":           dialplan.Internal,
		"sip:bob@partner.example":       dialplan.SipURI,
		"sip:+14155550100@voice.test":   dialplan.External,
		"sip:confteam@voice.test":       dialplan.Conference,
		"sip:911@voice.test;user=phone": dialplan.Emergency,
	}
	for u, want := range cases {
		got, err := r.resolve(context.Background(), uri(u))
		if err != nil || got.Type != want {
			t.Errorf("%s: got %v (%v) want %v", u, got.Type, err, want)
		}
	}
}

func TestScreenWithoutAuthMatchesNode(t *testing.T) {
	r := newRouter(false)
	ctx := context.Background()
	route := func(n string) dialplan.Route { got, _ := r.resolve(ctx, uri("sip:"+n+"@voice.test")); return got }
	cases := []struct {
		caller, dialed string
		want           int
	}{
		{"1001", "1002", 0},
		{"anon", "1002", 0},
		{"anon", "9999", 403},
		{"1001", "+14155550100", 0},
		{"1002", "+14155550100", 403},
		{"anon", "5000", 0},
		{"anon", "911", 0},
		{"anon", "confteam", 403},
	}
	for _, c := range cases {
		status, _, err := r.screen(ctx, phone, c.caller, "", route(c.dialed))
		if err != nil || status != c.want {
			t.Errorf("%s -> %s: got %d (%v) want %d", c.caller, c.dialed, status, err, c.want)
		}
	}
}

func TestScreenAuthenticatesLocalCallers(t *testing.T) {
	r := newRouter(true)
	ctx := context.Background()
	internal, _ := r.resolve(ctx, uri("sip:1002@voice.test"))
	pstn, _ := r.resolve(ctx, uri("sip:+14155550100@voice.test"))

	status, h, _ := r.screen(ctx, phone, "1001", "", pstn)
	if status != 401 || h["WWW-Authenticate"] == "" {
		t.Fatalf("pstn call without credentials: %d %v", status, h)
	}
	chal := h["WWW-Authenticate"]
	if status, _, _ := r.screen(ctx, phone, "1001", answer(t, chal, "s3cret"), pstn); status != 0 {
		t.Fatalf("valid credentials rejected: %d", status)
	}
	if status, _, _ := r.screen(ctx, attacker, "1001", answer(t, chal, "guess"), pstn); status != 403 {
		t.Fatalf("spoofed caller to pstn: %d", status)
	}
	if status, _, _ := r.screen(ctx, attacker, "1001", "", internal); status != 401 {
		t.Fatalf("caller claiming a local user must be challenged: %d", status)
	}
	if status, _, _ := r.screen(ctx, phone, "anon", "", internal); status != 0 {
		t.Fatalf("anonymous caller to an extension: %d", status)
	}
}

func TestOffendersAreBanned(t *testing.T) {
	r := newRouter(true)
	ctx := context.Background()
	garbage, _ := r.resolve(ctx, uri("sip:9999@voice.test"))
	for range 3 {
		r.screen(ctx, attacker, "anon", "", garbage)
	}
	if !r.Guard.Banned(attacker) {
		t.Fatal("scanner not banned")
	}
}

func TestRoutingRules(t *testing.T) {
	r := newRouter(false)
	r.Rules = rules{
		"1002":       {ID: 1, OwnerExtension: "1002", DestinationType: "voicemail"},
		"+912200000": {ID: 2, OwnerExtension: "1001", DestinationType: "ivr", DestinationValue: "6002"},
		"1001":       {ID: 3, OwnerExtension: "1001", DestinationType: "pstn", DestinationValue: "98765 43210"},
		"5000":       {ID: 4, OwnerExtension: "1001", DestinationType: "bogus"},
	}
	log := r.Log
	cases := map[string]dialplan.Route{
		"1002":       {Type: dialplan.Voicemail, Target: "1002"},
		"+912200000": {Type: dialplan.IVR, Target: "6002"},
		"1001":       {Type: dialplan.External, Target: "+919876543210"},
		"5000":       {Type: dialplan.IVR, Target: "5000"},
	}
	for dialed, want := range cases {
		call := &Call{Dialed: dialed, Route: dialplan.Route{Type: dialplan.IVR, Target: dialed}}
		r.applyRule(context.Background(), call, log)
		if call.Route.Type != want.Type || call.Route.Target != want.Target {
			t.Errorf("%s: got %+v want %+v", dialed, call.Route, want)
		}
	}
}

type ruleList []models.RoutingRule

func (l ruleList) Match(context.Context, string) ([]models.RoutingRule, error) { return l, nil }

type hours ivr.BusinessHours

func (h hours) Status(context.Context, time.Time) (ivr.BusinessHours, error) {
	return ivr.BusinessHours(h), nil
}
func (hours) Location(context.Context) *time.Location { return time.UTC }

func TestRuleConditions(t *testing.T) {
	r := newRouter(false)
	all := "0,1,2,3,4,5,6"
	r.Rules = ruleList{
		{ID: 1, OwnerExtension: "1001", CallerMatch: "+9198*", DestinationType: "extension", DestinationValue: "1002"},
		{ID: 2, OwnerExtension: "1001", TimeMatch: "closed", DestinationType: "voicemail"},
		{ID: 3, OwnerExtension: "1001", TimeMatch: "window", Days: all, StartMinute: 0, EndMinute: 1439, DestinationType: "ring_group", DestinationValue: "7000"},
	}
	cases := []struct {
		caller string
		hours  ivr.BusinessHours
		want   dialplan.Route
	}{
		{"+919812345678", ivr.Open, dialplan.Route{Type: dialplan.Internal, Target: "1002"}},
		{"+14155550100", ivr.Closed, dialplan.Route{Type: dialplan.Voicemail, Target: "1001"}},
		{"+14155550100", ivr.Open, dialplan.Route{Type: dialplan.RingGroup, Target: "7000"}},
	}
	for _, c := range cases {
		r.Hours = hours(c.hours)
		call := &Call{Dialed: "1001", Caller: c.caller, Route: dialplan.Route{Type: dialplan.Internal, Target: "1001"}}
		r.applyRule(context.Background(), call, r.Log)
		if call.Route.Type != c.want.Type || call.Route.Target != c.want.Target {
			t.Errorf("%s/%s: got %+v want %+v", c.caller, c.hours, call.Route, c.want)
		}
	}
	r.Hours = nil
	call := &Call{Dialed: "1001", Caller: "+14155550100", Route: dialplan.Route{Type: dialplan.Internal, Target: "1001"}}
	r.applyRule(context.Background(), call, r.Log)
	if call.Rule != nil {
		t.Errorf("time rule applied without business hours: %+v", call.Route)
	}
}

type policy int

func (p policy) Screen(context.Context, string) (int, error) { return int(p), nil }

func TestTurnAway(t *testing.T) {
	r := newRouter(false)
	r.Policy = policy(603)
	if got := r.turnAway(context.Background(), &Call{FromTrunk: true, Caller: "+1"}, r.Log); got != 603 {
		t.Errorf("trunk caller: got %d", got)
	}
	if got := r.turnAway(context.Background(), &Call{Caller: "1002"}, r.Log); got != 0 {
		t.Errorf("internal caller screened: %d", got)
	}
}

func TestTrunkSources(t *testing.T) {
	r := newRouter(false)
	for ip, want := range map[string]bool{"54.172.60.2": true, "54.172.60.4": false, "192.0.2.10": true, "::ffff:192.0.2.10": true, "bogus": false} {
		if got := r.fromTrunk(ip); got != want {
			t.Errorf("%s: got %v", ip, got)
		}
	}
}

func answer(t *testing.T, chal, pass string) string {
	t.Helper()
	c, err := digest.ParseChallenge(chal)
	if err != nil {
		t.Fatal(err)
	}
	cred, err := digest.Digest(c, digest.Options{Method: "INVITE", URI: "sip:+14155550100@voice.test", Username: "1001", Password: pass, Count: 1})
	if err != nil {
		t.Fatal(err)
	}
	return cred.String()
}

type inbound map[string]string

func (m inbound) InboundTarget(_ context.Context, n string) (string, error) { return m[n], nil }

func TestRouteInbound(t *testing.T) {
	r := newRouter(false)
	r.Inbound = inbound{"+919876543210": "1002", "+919000000000": "5000", "+918000000000": "+14155550100"}
	cases := map[string]dialplan.Type{"+919876543210": dialplan.Internal, "+919000000000": dialplan.IVR}
	for dialed, want := range cases {
		call := &Call{Dialed: dialed, FromTrunk: true}
		if !r.routeInbound(context.Background(), call, r.Log) || call.Route.Type != want || call.Route.Original != dialed {
			t.Errorf("%s: %+v", dialed, call.Route)
		}
	}
	for _, dialed := range []string{"+918000000000", "+911111111111"} {
		if r.routeInbound(context.Background(), &Call{Dialed: dialed, FromTrunk: true}, r.Log) {
			t.Errorf("%s must not route", dialed)
		}
	}
}

func TestDirection(t *testing.T) {
	out := &Call{Route: dialplan.Route{Type: dialplan.External}}
	in := &Call{Route: dialplan.Route{Type: dialplan.External}, FromTrunk: true}
	ext := &Call{Route: dialplan.Route{Type: dialplan.Internal}}
	if direction(out) != "outbound" || direction(in) != "inbound" || direction(ext) != "inbound" {
		t.Fatal("direction")
	}
}
