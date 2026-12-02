package dispatch

import (
	"context"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
)

func sign(t *testing.T, secret string, c WidgetClaims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func claims(mod func(*WidgetClaims)) WidgetClaims {
	c := WidgetClaims{Type: "widget", KeyID: 7, Owner: "1001", Destination: "+14155550100", CallerID: "+15550001111",
		RegisteredClaims: jwt.RegisteredClaims{Issuer: "enjoys-voice", ExpiresAt: jwt.NewNumericDate(time.Now().Add(2 * time.Minute))}}
	if mod != nil {
		mod(&c)
	}
	return c
}

func TestWidgetVerify(t *testing.T) {
	v := NewWidgetVerifier("s3cret", "enjoys-voice")
	if c := v.Verify(sign(t, "s3cret", claims(nil))); c == nil || c.Owner != "1001" || c.route() != "trunk" {
		t.Fatalf("valid token: %+v", c)
	}
	bad := map[string]string{
		"wrong secret": sign(t, "other", claims(nil)),
		"wrong issuer": sign(t, "s3cret", claims(func(c *WidgetClaims) { c.Issuer = "someone" })),
		"expired":      sign(t, "s3cret", claims(func(c *WidgetClaims) { c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute)) })),
		"no expiry":    sign(t, "s3cret", claims(func(c *WidgetClaims) { c.ExpiresAt = nil })),
		"not a widget": sign(t, "s3cret", claims(func(c *WidgetClaims) { c.Type = "access" })),
		"no target":    sign(t, "s3cret", claims(func(c *WidgetClaims) { c.Destination = "" })),
		"garbage":      "not.a.token",
	}
	for name, tok := range bad {
		if v.Verify(tok) != nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestWidgetAllows(t *testing.T) {
	c := &WidgetClaims{Destination: "+1 (415) 555-0100"}
	for n, want := range map[string]bool{"14155550100": true, "4155550100": true, "5550100": true, "550100": false, "4155550199": false} {
		if c.Allows(n) != want {
			t.Errorf("%s: want %v", n, want)
		}
	}
}

func TestApplyWidget(t *testing.T) {
	r := newRouter(false)
	ctx := context.Background()
	pstn, _ := r.resolve(ctx, uri("sip:4155550100@voice.test"))
	ext, _ := r.resolve(ctx, uri("sip:1002@voice.test"))

	trunk := &Call{Dialed: "4155550100", Route: pstn, Widget: &WidgetClaims{Destination: "+14155550100"}}
	if !r.applyWidget(trunk, r.Log) || trunk.Route.Type != dialplan.External || trunk.Route.Target != "+14155550100" {
		t.Fatalf("trunk key: %+v", trunk.Route)
	}
	toExt := &Call{Dialed: "1002", Route: ext, Widget: &WidgetClaims{Destination: "1002", RouteType: "extension"}}
	if !r.applyWidget(toExt, r.Log) || toExt.Route.Type != dialplan.Internal {
		t.Fatalf("extension key: %+v", toExt.Route)
	}
	escape := &Call{Dialed: "4155550100", Route: pstn, Widget: &WidgetClaims{Destination: "+14155550100", RouteType: "ivr"}}
	if r.applyWidget(escape, r.Log) {
		t.Fatal("ivr key reached the PSTN")
	}
	otherRoute, _ := r.resolve(ctx, uri("sip:4155550199@voice.test"))
	other := &Call{Dialed: "4155550199", Route: otherRoute, Widget: &WidgetClaims{Destination: "+14155550100"}}
	if r.applyWidget(other, r.Log) {
		t.Fatal("destination mismatch accepted")
	}
}

func TestTeamsNeedsRegisteredCaller(t *testing.T) {
	r := newRouter(false)
	route := dialplan.Route{Type: dialplan.Teams, Target: "123456"}
	if status, _, _ := r.screen(context.Background(), phone, "1001", "", route); status != 0 {
		t.Fatalf("registered caller: %d", status)
	}
	if status, _, _ := r.screen(context.Background(), phone, "1002", "", route); status != 403 {
		t.Fatalf("unregistered caller: %d", status)
	}
}
