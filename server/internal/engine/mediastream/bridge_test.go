package mediastream

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type fakeOut struct {
	mu     sync.Mutex
	played int
	hungUp chan struct{}
}

func (o *fakeOut) Play(pcm []byte) error {
	o.mu.Lock()
	o.played += len(pcm)
	o.mu.Unlock()
	return nil
}

func (o *fakeOut) Clear() error { return nil }
func (o *fakeOut) Hangup()      { close(o.hungUp) }

func (o *fakeOut) bytes() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.played
}

// headerIdentity signs a request in as the X-Ext header.
func headerIdentity(r *http.Request) (string, bool) {
	ext := r.Header.Get("X-Ext")
	return ext, ext != ""
}

func browser(t *testing.T, base, ext, origin, query string) (*websocket.Conn, *http.Response, error) {
	h := http.Header{}
	if ext != "" {
		h.Set("X-Ext", ext)
	}
	if origin != "" {
		h.Set("Origin", origin)
	}
	return websocket.Dial(context.Background(), base+"/"+query, &websocket.DialOptions{HTTPHeader: h})
}

func TestBridgeAuth(t *testing.T) {
	b := &Bridge{Identify: headerIdentity, Log: quiet()}
	srv := httptest.NewServer(b)
	defer srv.Close()
	base := "ws" + strings.TrimPrefix(srv.URL, "http")

	for _, c := range []struct {
		ext, origin, query string
		status             int
	}{
		{"", "", "", http.StatusUnauthorized},
		{"1001", "https://evil.example", "", http.StatusForbidden},
		{"1001", "", "?id=1002", http.StatusForbidden},
	} {
		if _, res, err := browser(t, base, c.ext, c.origin, c.query); err == nil || res.StatusCode != c.status {
			t.Errorf("%+v: %v", c, err)
		}
	}
	conn, _, err := browser(t, base, "1001", "http://localhost:4500", "?id=1001")
	if err != nil {
		t.Fatal(err)
	}
	conn.Close(websocket.StatusNormalClosure, "")
}

func TestBridgePairsCallAndBrowser(t *testing.T) {
	b := &Bridge{Identify: headerIdentity, Log: quiet()}
	srv := httptest.NewServer(b)
	defer srv.Close()
	base := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx := context.Background()

	if _, err := b.Open(ctx, Stream{CallID: "one-way"}); err == nil {
		t.Fatal("a one-way stream cannot be bridged")
	}

	out := &fakeOut{hungUp: make(chan struct{})}
	call, err := b.Open(ctx, Stream{CallID: "CA1", Params: url.Values{"bridgeId": {"1001"}, "from": {"+15551234567"}}, Out: out})
	if err != nil {
		t.Fatal(err)
	}

	page, _, err := browser(t, base, "1001", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if m := readJSON(t, page); m["type"] != "linked" || m["from"] != "+15551234567" || m["callId"] != "CA1" {
		t.Fatalf("linked %v", m)
	}

	call.Audio(make([]byte, 320))
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	typ, audio, err := page.Read(rctx)
	if err != nil || typ != websocket.MessageBinary || len(audio) != 320 {
		t.Fatalf("caller audio %v %d %v", typ, len(audio), err)
	}

	_ = page.Write(ctx, websocket.MessageBinary, make([]byte, 640))
	waitUntil(t, func() bool { return out.bytes() == 640 })

	_ = page.Write(ctx, websocket.MessageText, []byte(`{"type":"hangup"}`))
	select {
	case <-out.hungUp:
	case <-time.After(2 * time.Second):
		t.Fatal("hangup not passed on")
	}

	call.Close()
	if m := readJSON(t, page); m["type"] != "stop" {
		t.Fatalf("stop %v", m)
	}
	page.Close(websocket.StatusNormalClosure, "")
	waitUntil(t, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(b.pairs) == 0
	})
}

func TestBridgeBrowserFirst(t *testing.T) {
	b := &Bridge{Identify: headerIdentity, Log: quiet()}
	srv := httptest.NewServer(b)
	defer srv.Close()
	page, _, err := browser(t, "ws"+strings.TrimPrefix(srv.URL, "http"), "1002", "", "")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { _, br := b.side("1002"); return br != nil })
	if _, err := b.Open(context.Background(), Stream{CallID: "CA2", Params: url.Values{"bridgeId": {"1002"}}, Out: &fakeOut{}}); err != nil {
		t.Fatal(err)
	}
	if m := readJSON(t, page); m["type"] != "linked" || m["callId"] != "CA2" {
		t.Fatalf("linked %v", m)
	}
}

func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	for range 200 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met")
}
