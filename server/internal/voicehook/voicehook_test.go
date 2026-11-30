package voicehook

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
)

type lookup struct {
	owner, target string
	blocked       bool
	online        map[string]bool
	forward       string
	agent         string
	err           error
}

func (l *lookup) InboundRoute(context.Context, string) (string, string, error) {
	return l.owner, l.target, l.err
}
func (l *lookup) Blocked(context.Context, string, string) (bool, error) { return l.blocked, nil }
func (l *lookup) Online(_ context.Context, ext string) (bool, error)    { return l.online[ext], nil }
func (l *lookup) ForwardUnavailable(context.Context, string) (string, error) {
	return l.forward, nil
}
func (l *lookup) AgentFor(context.Context, string, string) (string, error) { return l.agent, nil }

func TestDecide(t *testing.T) {
	ctx := context.Background()
	all := Policy{AI: true, Voicemail: true}
	for _, c := range []struct {
		name   string
		l      lookup
		p      Policy
		want   string
		reason string
	}{
		{"nobody owns the number", lookup{}, all, Reject, "no-owner"},
		{"blocked caller", lookup{owner: "1001", target: "1001", blocked: true, online: map[string]bool{"1001": true}}, all, Reject, "blocked"},
		{"target online", lookup{owner: "1001", target: "1002", online: map[string]bool{"1002": true}}, all, Bridge, ""},
		{"owner online", lookup{owner: "1001", target: "1002", online: map[string]bool{"1001": true}}, all, Bridge, ""},
		{"forward when offline", lookup{owner: "1001", target: "1001", forward: "+15550001111"}, all, Forward, ""},
		{"ai when offline", lookup{owner: "1001", target: "1001", agent: "4"}, all, AI, ""},
		{"voicemail without ai", lookup{owner: "1001", target: "1001"}, Policy{Voicemail: true}, Voicemail, ""},
		{"ai on but no agent", lookup{owner: "1001", target: "1001"}, all, Voicemail, ""},
		{"nothing left", lookup{owner: "1001", target: "1001"}, Policy{}, Reject, "unavailable"},
	} {
		d, err := Decide(ctx, &c.l, c.p, "+15557654321", "+15551112222")
		if err != nil || d.Action != c.want || d.Reason != c.reason {
			t.Errorf("%s: %+v %v", c.name, d, err)
		}
	}
	if _, err := Decide(ctx, &lookup{err: errors.New("db down")}, all, "x", "y"); err == nil {
		t.Fatal("lookup errors are returned")
	}
}

func TestDialects(t *testing.T) {
	tw := TwiML{}.Stream("wss://voice.example/media", map[string]string{"mode": "bridge", "from": `+1 "555" & co`, "token": "t"})
	want := `<Connect><Stream url="wss://voice.example/media"><Parameter name="from" value="+1 &#34;555&#34; &amp; co"/><Parameter name="mode" value="bridge"/><Parameter name="token" value="t"/></Stream></Connect>`
	if !strings.Contains(tw, want) {
		t.Fatalf("twiml %s", tw)
	}
	pl := PlivoXML{}.Stream("wss://voice.example/media", map[string]string{"mode": "ai", "agentId": "4", "token": "t"})
	if !strings.Contains(pl, `bidirectional="true"`) || !strings.Contains(pl, "wss://voice.example/media?agentId=4&amp;mode=ai&amp;provider=plivo&amp;token=t</Stream>") {
		t.Fatalf("plivo %s", pl)
	}
	if !strings.Contains(TwiML{}.Forward("+15550001111", "+1555"), `<Dial answerOnBridge="true" callerId="+1555">+15550001111</Dial>`) {
		t.Fatal("twilio forward")
	}
	if !strings.Contains(PlivoXML{}.Forward("+15550001111", ""), `<Dial><Number>+15550001111</Number></Dial>`) {
		t.Fatal("plivo forward")
	}
	vm := TwiML{}.Voicemail("Leave a message", 120, "https://h/cb?mailbox=1001&from=x")
	if !strings.Contains(vm, `maxLength="120"`) || !strings.Contains(vm, `recordingStatusCallback="https://h/cb?mailbox=1001&amp;from=x"`) {
		t.Fatalf("twilio voicemail %s", vm)
	}
	if !strings.Contains(PlivoXML{}.Voicemail("x", 60, "https://h/cb"), `fileFormat="wav"`) {
		t.Fatal("plivo records wav so the apps can play it")
	}
	if (PlivoXML{}).Reject() == (TwiML{}).Reject() {
		t.Fatal("plivo has no <Reject>")
	}
}

type saved struct {
	mu   sync.Mutex
	rows []string
	done chan struct{}
}

func (s *saved) Save(_ context.Context, mailbox, from, file string, seconds int, transcribe bool) (int64, error) {
	s.mu.Lock()
	s.rows = append(s.rows, mailbox+"|"+from+"|"+file)
	s.mu.Unlock()
	close(s.done)
	return 42, nil
}

type notified struct{ got []string }

func (n *notified) Notify(ext, event string, data events.Data) {
	n.got = append(n.got, ext+" "+event+" "+data["id"].(string))
}

func newHandler(t *testing.T, cfg Config, l Lookup) (*Handler, *gin.Engine, *saved, *notified) {
	gin.SetMode(gin.TestMode)
	vm, ev := &saved{done: make(chan struct{})}, &notified{}
	h := New(cfg, l, vm, ev, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r := gin.New()
	r.POST("/api/g/media/voice", h.Voice)
	r.POST("/api/g/media/voicemail-status", h.VoicemailStatus)
	r.GET("/api/g/media/bridge", h.BridgeTest)
	return h, r, vm, ev
}

func post(r http.Handler, path string, form url.Values, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range header {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestTwilioVoiceWebhook(t *testing.T) {
	cfg := Config{Provider: "twilio", StreamURL: "wss://voice.example/media", StreamToken: "stream-secret",
		PublicURL: "https://voice.example", BasePath: "/api/g/media", AuthToken: "tw-token", Policy: Policy{Voicemail: true}, VoicemailMax: 90}
	l := &lookup{owner: "1001", target: "1002", online: map[string]bool{"1002": true}}
	_, r, _, _ := newHandler(t, cfg, l)
	form := url.Values{"To": {"+15557654321"}, "From": {"+15551112222"}, "CallSid": {"CA1"}}
	sig := TwilioSignature("tw-token", "https://voice.example/api/g/media/voice", form)

	if w := post(r, "/api/g/media/voice", form, map[string]string{"X-Twilio-Signature": "forged"}); w.Code != http.StatusForbidden {
		t.Fatalf("forged signature: %d", w.Code)
	}
	w := post(r, "/api/g/media/voice", form, map[string]string{"X-Twilio-Signature": sig})
	body := w.Body.String()
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/xml") {
		t.Fatalf("%d %s", w.Code, w.Header().Get("Content-Type"))
	}
	for _, p := range []string{`<Parameter name="bridgeId" value="1002"/>`, `<Parameter name="extension" value="1001"/>`,
		`<Parameter name="from" value="+15551112222"/>`, `<Parameter name="mode" value="bridge"/>`, `<Parameter name="token" value="stream-secret"/>`} {
		if !strings.Contains(body, p) {
			t.Errorf("missing %s in %s", p, body)
		}
	}

	l.online = nil
	w = post(r, "/api/g/media/voice", form, map[string]string{"X-Twilio-Signature": sig})
	if !strings.Contains(w.Body.String(), `recordingStatusCallback="https://voice.example/api/g/media/voicemail-status?from=%2B15551112222&amp;mailbox=1001"`) {
		t.Fatalf("voicemail %s", w.Body.String())
	}
}

func TestPlivoSignature(t *testing.T) {
	cfg := Config{Provider: "plivo", StreamURL: "wss://voice.example/media", BasePath: "/api/g/media", AuthToken: "pl-token"}
	_, r, _, _ := newHandler(t, cfg, &lookup{})
	form := url.Values{"To": {"+1555"}, "From": {"+1666"}}
	hdr := map[string]string{"X-Plivo-Signature-V2-Nonce": "12345", "Host": "voice.example", "X-Forwarded-Proto": "https"}
	hdr["X-Plivo-Signature-V2"] = PlivoSignatureV2("pl-token", "https://voice.example/api/g/media/voice?ignored=1", "12345")
	if w := post(r, "/api/g/media/voice", form, hdr); w.Code != 200 || !strings.Contains(w.Body.String(), `<Hangup reason="rejected"/>`) {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	hdr["X-Plivo-Signature-V2-Nonce"] = "99999"
	if w := post(r, "/api/g/media/voice", form, hdr); w.Code != http.StatusForbidden {
		t.Fatalf("a signature over another nonce must fail: %d", w.Code)
	}
}

func TestVoicemailRecording(t *testing.T) {
	var auth string
	rec := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, "RIFF-voicemail")
	}))
	defer rec.Close()
	dir := t.TempDir()
	cfg := Config{Provider: "twilio", BasePath: "/api/g/media", AuthToken: "tw-token", AccountID: "AC1", VoicemailDir: dir}
	h, r, vm, ev := newHandler(t, cfg, &lookup{})
	h.client = rec.Client()
	recHost, _ := url.Parse(rec.URL)
	h.hosts = func(u *url.URL) bool { return u.Host == recHost.Host }

	path := "/api/g/media/voicemail-status?mailbox=1001&from=%2B15551112222"
	form := url.Values{"RecordingUrl": {rec.URL + "/Recordings/RE1"}, "RecordingDuration": {"7"}}
	hdr := map[string]string{"Host": "example.com", "X-Twilio-Signature": TwilioSignature("tw-token", "http://example.com"+path, form)}
	if w := post(r, path, form, hdr); w.Code != 200 || !strings.Contains(w.Body.String(), "<Response/>") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	select {
	case <-vm.done:
	case <-time.After(3 * time.Second):
		t.Fatal("voicemail never saved")
	}
	parts := strings.Split(vm.rows[0], "|")
	if parts[0] != "1001" || parts[1] != "+15551112222" || !strings.HasPrefix(parts[2], "1001/") || !strings.HasSuffix(parts[2], ".wav") {
		t.Fatalf("row %v", vm.rows)
	}
	if b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(parts[2]))); err != nil || string(b) != "RIFF-voicemail" {
		t.Fatalf("file %q %v", b, err)
	}
	if !strings.HasPrefix(auth, "Basic ") {
		t.Fatal("twilio recordings are fetched with the account credentials")
	}
	waitFor(t, func() bool { return len(ev.got) == 1 })
	if ev.got[0] != "1001 voicemail 42" {
		t.Fatalf("notified %v", ev.got)
	}
}

func TestRecordingHosts(t *testing.T) {
	tw := New(Config{Provider: "twilio"}, &lookup{}, nil, nil, slog.Default())
	pl := New(Config{Provider: "plivo"}, &lookup{}, nil, nil, slog.Default())
	for _, c := range []struct {
		h    *Handler
		url  string
		want bool
	}{
		{tw, "https://api.twilio.com/2010-04-01/Accounts/AC/Recordings/RE1", true},
		{tw, "http://api.twilio.com/x", false},
		{tw, "https://api.twilio.com.evil.example/x", false},
		{tw, "https://169.254.169.254/latest", false},
		{pl, "https://media.plivo.com/v1/Account/x/Recording/y.wav", true},
		{pl, "https://evilplivo.com/x", false},
	} {
		u, _ := url.Parse(c.url)
		if got := c.h.hosts(u); got != c.want {
			t.Errorf("%s: %v", c.url, got)
		}
	}
}

func TestBridgeTestPage(t *testing.T) {
	_, r, _, _ := newHandler(t, Config{}, &lookup{})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/g/media/bridge", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Your extension") {
		t.Fatalf("%d", w.Code)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for range 100 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met")
}

// The example from Twilio's webhook security documentation.
func TestTwilioSignatureVector(t *testing.T) {
	form := url.Values{"CallSid": {"CA1234567890ABCDE"}, "Caller": {"+12349013030"}, "Digits": {"1234"}, "From": {"+12349013030"}, "To": {"+18005551212"}}
	if got := TwilioSignature("12345", "https://mycompany.com/myapp.php?foo=1&bar=2", form); got != "0/KCTR6DLpKmkAf8muzZqo1nDgQ=" {
		t.Fatalf("signature %s", got)
	}
}
