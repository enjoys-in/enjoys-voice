package prompt

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
)

type memCache struct {
	mu   sync.Mutex
	keys map[string]string
}

func (m *memCache) Get(_ context.Context, k string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.keys[k], nil
}
func (m *memCache) Set(_ context.Context, k, v string, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keys[k] = v
	return nil
}
func (m *memCache) Del(_ context.Context, ks ...string) error { return nil }
func (m *memCache) IncrBy(_ context.Context, _ string, d int64, _ time.Duration) (int64, error) {
	return d, nil
}
func (m *memCache) Exists(_ context.Context, k string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.keys[k]
	return ok, nil
}

func TestResolve(t *testing.T) {
	var rendered []map[string]any
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Internal-Key") != "k" || r.URL.Path != "/internal/tts/render" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		rendered = append(rendered, body)
		w.WriteHeader(status)
	}))
	defer srv.Close()

	store := &memCache{keys: map[string]string{}}
	c := New(Config{Enabled: true, RenderURL: srv.URL, InternalKey: "k", Voice: "af_heart", SoundsPath: "/snd/", Timeout: time.Second},
		store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	if got := c.Resolve(ctx, "/snd/ivr/welcome.wav"); got != "/snd/ivr/welcome.wav" {
		t.Fatalf("file passthrough: %q", got)
	}

	hash := cache.TtsHash("af_heart", "Hello there")
	want := "/snd/ivr/tts/" + hash + ".wav"
	if got := c.Resolve(ctx, "say:  Hello   there "); got != want || len(rendered) != 1 || rendered[0]["ephemeral"] != false {
		t.Fatalf("render miss: %q %v", got, rendered)
	}

	_ = store.Set(ctx, cache.TtsKey(hash), "x", 0)
	if got := c.Resolve(ctx, "say:Hello there"); got != want || len(rendered) != 1 {
		t.Fatalf("cache hit should not render: %q %d", got, len(rendered))
	}

	if got := c.Resolve(ctx, "say-once:Your code is 42"); len(rendered) != 2 || rendered[1]["ephemeral"] != true || got == "say:Your code is 42" {
		t.Fatalf("say-once: %q %v", got, rendered)
	}

	status = http.StatusServiceUnavailable
	if got := c.Resolve(ctx, "say-once:Bye now"); got != "say:Bye now" {
		t.Fatalf("fallback: %q", got)
	}
}
