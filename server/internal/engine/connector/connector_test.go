package connector

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func loaderFor(c *models.Connector) Loader {
	return func(context.Context, uint) (*models.Connector, error) {
		if c == nil {
			return nil, errors.New("not found")
		}
		return c, nil
	}
}

func TestWebhookSignsAndParses(t *testing.T) {
	var gotSig, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody, gotSig = string(b), r.Header.Get("X-Webhook-Signature")
		_, _ = w.Write([]byte(`{"customer":{"tier":"gold"}}`))
	}))
	defer srv.Close()

	cfg, _ := json.Marshal(map[string]any{"url": srv.URL, "secret": "s3cret"})
	r := NewRunner(loaderFor(&models.Connector{Name: "crm", Type: "webhook", Enabled: true, Config: cfg}), quiet,
		NewWebhook(Policy{AllowPrivate: true, Timeout: time.Second}))
	res := r.Run(context.Background(), "7", "webhook", ivr.WebhookRequest{Body: map[string]any{"caller": "555"}}, "c1")
	if !res.OK {
		t.Fatal("expected success")
	}
	resp := res.Data.(ivr.WebhookResponse)
	if resp.Status != 200 || resp.Data.(map[string]any)["customer"] == nil {
		t.Fatalf("response %+v", resp)
	}
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write([]byte(gotBody))
	if gotSig != "sha256="+hex.EncodeToString(mac.Sum(nil)) || gotBody != `{"caller":"555"}` {
		t.Fatalf("signature %q body %q", gotSig, gotBody)
	}
}

func TestWebhookBlocksPrivateAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	cfg, _ := json.Marshal(map[string]any{"url": srv.URL})
	r := NewRunner(loaderFor(&models.Connector{Type: "webhook", Enabled: true, Config: cfg}), quiet,
		NewWebhook(Policy{Timeout: time.Second}))
	if res := r.Run(context.Background(), "1", "webhook", ivr.WebhookRequest{Body: map[string]any{}}, "c"); res.OK {
		t.Fatal("loopback webhook must be refused")
	}
}

func TestWebhookGetSendsQueryAndRejectsRedirects(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		query = r.URL.RawQuery
	}))
	defer srv.Close()
	w := NewWebhook(Policy{AllowPrivate: true, Timeout: time.Second})

	cfg, _ := json.Marshal(map[string]any{"url": srv.URL + "/q", "method": "GET"})
	if _, err := w.Send(context.Background(), cfg, ivr.WebhookRequest{Body: map[string]any{"a": "1", "skip": map[string]any{}}}); err != nil {
		t.Fatal(err)
	}
	if query != "a=1" {
		t.Fatalf("query %q", query)
	}
	cfg, _ = json.Marshal(map[string]any{"url": srv.URL + "/redirect"})
	if _, err := w.Send(context.Background(), cfg, ivr.WebhookRequest{Body: map[string]any{}}); err == nil {
		t.Fatal("redirect must fail")
	}
}

func TestRunnerRejectsWrongOrDisabledConnector(t *testing.T) {
	w := NewWebhook(Policy{AllowPrivate: true})
	cases := map[string]*models.Connector{
		"wrong type": {Type: "email", Enabled: true},
		"disabled":   {Type: "webhook", Enabled: false},
		"missing":    nil,
	}
	for name, c := range cases {
		r := NewRunner(loaderFor(c), quiet, w)
		if r.Run(context.Background(), "3", "webhook", ivr.WebhookRequest{}, "c").OK {
			t.Errorf("%s: expected failure", name)
		}
	}
	if NewRunner(loaderFor(cases["missing"]), quiet, w).Run(context.Background(), "", "webhook", nil, "c").OK {
		t.Error("empty connector id must fail")
	}
}

func TestMeetingLookup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("id") == "42" {
			_, _ = w.Write([]byte(`{"success":true,"result":"room42@conf.example.com"}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":false}`))
	}))
	defer srv.Close()
	m := NewMeetings(Policy{AllowPrivate: true, Timeout: time.Second})
	if got, err := m.Lookup(context.Background(), srv.URL+"?id=42", "GET"); err != nil || got != "room42@conf.example.com" {
		t.Fatalf("got %q err %v", got, err)
	}
	if got, _ := m.Lookup(context.Background(), srv.URL+"?id=1", "GET"); got != "" {
		t.Fatalf("unknown meeting resolved to %q", got)
	}
}

func TestBuildEmail(t *testing.T) {
	from := &mail.Address{Name: "Enjoys Voice", Address: "ivr@example.com"}
	to, _ := mail.ParseAddressList("a@example.com, b@example.com")
	msg := string(build(from, to, "Café call", "line1\nline2"))
	for _, want := range []string{
		`From: "Enjoys Voice" <ivr@example.com>`,
		"To: <a@example.com>, <b@example.com>",
		"Subject: =?utf-8?q?Caf=C3=A9_call?=",
		"Content-Transfer-Encoding: quoted-printable",
		"line1\r\nline2",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message missing %q:\n%s", want, msg)
		}
	}
}

func TestIsPrivate(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1": true, "10.1.2.3": true, "192.168.1.1": true, "169.254.1.1": true,
		"100.64.0.1": true, "::1": true, "fd00::1": true, "::ffff:127.0.0.1": true,
		"8.8.8.8": false, "2606:4700::1111": false,
	} {
		if got := isPrivate(netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: got %v", addr, got)
		}
	}
}
