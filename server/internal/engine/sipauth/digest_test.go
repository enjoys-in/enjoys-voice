package sipauth

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/icholy/digest"
)

type passwords map[string]string

func (p passwords) Password(_ context.Context, ext string) (string, error) { return p[ext], nil }

func answer(t *testing.T, chal, method, user, pass string) string {
	t.Helper()
	c, err := digest.ParseChallenge(chal)
	if err != nil {
		t.Fatal(err)
	}
	cred, err := digest.Digest(c, digest.Options{Method: method, URI: "sip:1002@voice.test", Username: user, Password: pass, Count: 1})
	if err != nil {
		t.Fatal(err)
	}
	return cred.String()
}

func TestVerify(t *testing.T) {
	a := New("voice.test", []byte("k"), passwords{"1001": "s3cret"})
	ctx := context.Background()

	err := a.Verify(ctx, "INVITE", "1001", "")
	status, h := a.Reject(err)
	if status != 401 || !strings.Contains(h["WWW-Authenticate"], `realm="voice.test"`) {
		t.Fatalf("expected challenge, got %d %v", status, h)
	}
	chal := h["WWW-Authenticate"]

	if err := a.Verify(ctx, "INVITE", "1001", answer(t, chal, "INVITE", "1001", "s3cret")); err != nil {
		t.Fatalf("valid credentials: %v", err)
	}
	if err := a.Verify(ctx, "REGISTER", "1001", answer(t, chal, "INVITE", "1001", "s3cret")); err != ErrBadCredentials {
		t.Fatalf("method mismatch must fail, got %v", err)
	}
	if err := a.Verify(ctx, "INVITE", "1001", answer(t, chal, "INVITE", "1001", "nope")); err != ErrBadCredentials {
		t.Fatalf("wrong password: %v", err)
	}
	if status, _ := a.Reject(ErrBadCredentials); status != 403 {
		t.Fatalf("bad credentials status %d", status)
	}

	other := New("voice.test", []byte("other-key"), passwords{"1001": "s3cret"})
	if err := other.Verify(ctx, "INVITE", "1001", answer(t, chal, "INVITE", "1001", "s3cret")); err != ErrBadCredentials {
		t.Fatalf("nonce from another key must fail, got %v", err)
	}
}

func TestStaleNonce(t *testing.T) {
	a := New("voice.test", []byte("k"), passwords{"1001": "s3cret"})
	_, h := a.Reject(ErrNoCredentials)
	a.now = func() time.Time { return time.Now().Add(NonceTTL + time.Minute) }
	err := a.Verify(context.Background(), "REGISTER", "1001", answer(t, h["WWW-Authenticate"], "REGISTER", "1001", "s3cret"))
	if err != ErrStaleNonce {
		t.Fatalf("expected stale, got %v", err)
	}
	if _, h := a.Reject(err); !strings.Contains(strings.ToLower(h["WWW-Authenticate"]), "stale=true") {
		t.Fatalf("stale flag missing: %v", h)
	}
}

func TestGuardBansAndTrusts(t *testing.T) {
	g := NewGuard(GuardConfig{RateLimit: 2, RateWindow: time.Minute, BanAfter: 2, BanWindow: time.Minute, BanDuration: time.Hour,
		TrustedIPs: []string{"10.0.0.1"}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	g.Offense("203.0.113.5", "x")
	if g.Banned("203.0.113.5") {
		t.Fatal("banned too early")
	}
	g.Offense("203.0.113.5", "x")
	if !g.Banned("203.0.113.5") {
		t.Fatal("not banned after threshold")
	}
	for range 5 {
		g.Offense("10.0.0.1", "x")
		if !g.Allow("10.0.0.1") {
			t.Fatal("trusted ip rate limited")
		}
	}
	if g.Banned("10.0.0.1") {
		t.Fatal("trusted ip banned")
	}
}
