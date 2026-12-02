package registrar

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/icholy/digest"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/sipauth"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
)

type users map[string]bool

func (u users) Exists(_ context.Context, ext string) (bool, error) { return u[ext], nil }

type passwords map[string]string

func (p passwords) Password(_ context.Context, ext string) (string, error) { return p[ext], nil }

type bindings struct{ saved map[string]store.Registration }

func (b *bindings) Save(_ context.Context, ext string, r store.Registration) error {
	b.saved[ext] = r
	return nil
}
func (b *bindings) Remove(_ context.Context, ext string) error {
	delete(b.saved, ext)
	return nil
}

func newTestRegistrar(guard sipauth.GuardConfig) (*Registrar, *bindings) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	b := &bindings{saved: map[string]store.Registration{}}
	auth := sipauth.New("voice.test", []byte("k"), passwords{"1001": "s3cret", "1002": "other"})
	return New(users{"1001": true, "1002": true}, b, auth, sipauth.NewGuard(guard, log), log), b
}

func lenient() sipauth.GuardConfig {
	return sipauth.GuardConfig{RateLimit: 100, RateWindow: time.Minute, BanAfter: 3, BanWindow: time.Minute, BanDuration: time.Hour}
}

// answer builds the Authorization a SIP client would send for a 401.
func answer(t *testing.T, wwwAuth, user, pass string) string {
	t.Helper()
	chal, err := digest.ParseChallenge(wwwAuth)
	if err != nil {
		t.Fatal(err)
	}
	cred, err := digest.Digest(chal, digest.Options{Method: "REGISTER", URI: "sip:voice.test", Username: user, Password: pass, Count: 1})
	if err != nil {
		t.Fatal(err)
	}
	return cred.String()
}

func reg(user, auth string) request {
	return request{IP: "198.51.100.7", Port: 5060, Protocol: "udp", User: user,
		Contact: "<sip:" + user + "@198.51.100.7:5060>", Expires: 600, Authorization: auth}
}

func TestDigestRegistration(t *testing.T) {
	r, b := newTestRegistrar(lenient())
	ctx := context.Background()

	first := r.process(ctx, reg("1001", ""))
	chal := first.Headers["WWW-Authenticate"]
	if first.Status != 401 || !strings.Contains(chal, `realm="voice.test"`) || !strings.Contains(chal, "qop=") {
		t.Fatalf("expected challenge, got %d %q", first.Status, chal)
	}

	ok := r.process(ctx, reg("1001", answer(t, chal, "1001", "s3cret")))
	if ok.Status != 200 || ok.Headers["Expires"] != "600" || b.saved["1001"].Source.Address != "198.51.100.7" {
		t.Fatalf("expected 200, got %+v binding %+v", ok, b.saved["1001"])
	}

	if res := r.process(ctx, reg("1001", answer(t, chal, "1001", "wrong"))); res.Status != 403 {
		t.Fatalf("wrong password: %d", res.Status)
	}
	// 1002's valid credentials must not register 1001.
	if res := r.process(ctx, reg("1001", answer(t, chal, "1002", "other"))); res.Status != 403 {
		t.Fatalf("impersonation: %d", res.Status)
	}
}

func TestRepeatedFailuresBanTheIP(t *testing.T) {
	r, _ := newTestRegistrar(lenient())
	chal := r.process(context.Background(), reg("1001", "")).Headers["WWW-Authenticate"]
	for range 3 {
		r.process(context.Background(), reg("1001", answer(t, chal, "1001", "guess")))
	}
	if res := r.process(context.Background(), reg("1001", answer(t, chal, "1001", "s3cret"))); res.Status != 403 {
		t.Fatalf("banned IP must be refused even with the right password, got %d", res.Status)
	}
}

func TestUnregisterAndExpiryBounds(t *testing.T) {
	r, b := newTestRegistrar(lenient())
	ctx := context.Background()
	chal := r.process(ctx, reg("1001", "")).Headers["WWW-Authenticate"]
	auth := answer(t, chal, "1001", "s3cret")

	r.process(ctx, reg("1001", auth))
	short := reg("1001", auth)
	short.Expires = 30
	if res := r.process(ctx, short); res.Status != 423 || res.Headers["Min-Expires"] != "60" {
		t.Fatalf("expected 423, got %+v", res)
	}
	long := reg("1001", auth)
	long.Expires = 86400
	if res := r.process(ctx, long); res.Headers["Expires"] != "3600" {
		t.Fatalf("expiry not capped: %+v", res)
	}
	bye := reg("1001", auth)
	bye.Expires = 0
	if res := r.process(ctx, bye); res.Status != 200 {
		t.Fatalf("unregister: %d", res.Status)
	}
	if _, ok := b.saved["1001"]; ok {
		t.Fatal("binding not removed")
	}
}

func TestRateLimit(t *testing.T) {
	g := lenient()
	g.RateLimit = 2
	r, _ := newTestRegistrar(g)
	codes := []int{}
	for range 3 {
		codes = append(codes, r.process(context.Background(), reg("1001", "")).Status)
	}
	if codes[2] != 429 {
		t.Fatalf("codes %v", codes)
	}
}

func TestParsing(t *testing.T) {
	if u := aorUser(`"Alice" <sip:1001@voice.test>;tag=x`); u != "1001" {
		t.Fatalf("aor %q", u)
	}
	if u := aorUser("<sips:1002;user=phone@voice.test>"); u != "1002" {
		t.Fatalf("aor %q", u)
	}
	cases := map[[2]string]int{
		{"120", ""}:                       120,
		{"", "<sip:1001@h>;expires=300"}:  300,
		{"", "<sip:1001@h>"}:              defaultExpires,
		{"0", "<sip:1001@h>;expires=300"}: 0,
	}
	for in, want := range cases {
		if got := requestedExpires(in[0], in[1]); got != want {
			t.Errorf("%v: got %d want %d", in, got, want)
		}
	}
}

func TestPresenceHook(t *testing.T) {
	r, _ := newTestRegistrar(lenient())
	var seen []string
	r.OnPresence(func(ext string) { seen = append(seen, ext) })
	ctx := context.Background()
	chal := r.process(ctx, reg("1001", "")).Headers["WWW-Authenticate"]
	auth := answer(t, chal, "1001", "s3cret")
	r.process(ctx, reg("1001", auth))
	r.process(ctx, reg("1001", answer(t, chal, "1001", "wrong")))
	bye := reg("1001", auth)
	bye.Expires = 0
	r.process(ctx, bye)
	if len(seen) != 2 || seen[0] != "1001" || seen[1] != "1001" {
		t.Fatalf("presence calls %v", seen)
	}
}
