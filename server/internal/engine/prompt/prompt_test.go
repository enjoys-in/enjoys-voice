package prompt

import (
	"cmp"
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

// api mimics /internal/tts/render, filling in its default provider and voice.
func api(t *testing.T, defaultProvider *string, status *int, rendered *[]map[string]any) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Internal-Key") != "k" || r.URL.Path != "/internal/tts/render" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body struct {
			Text, Provider, Voice string
			Ephemeral             bool
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		*rendered = append(*rendered, m)
		provider := cmp.Or(body.Provider, *defaultProvider)
		if provider == "kokoro" {
			body.Voice = cmp.Or(body.Voice, "af_heart")
		}
		w.WriteHeader(*status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]string{"file": "tts/" + cache.TtsHashFor(provider, body.Voice, body.Text) + ".wav"}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestResolveWith(t *testing.T) {
	var rendered []map[string]any
	status, apiDefault := http.StatusOK, "kokoro"
	store := &memCache{keys: map[string]string{}}
	c := New(Config{Enabled: true, RenderURL: api(t, &apiDefault, &status, &rendered), InternalKey: "k", Voice: "af_heart", SoundsPath: "/snd", Timeout: time.Second},
		store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	hash := cache.TtsHashFor("cartesia", "v1", "Hello there")
	want := "/snd/ivr/tts/" + hash + ".wav"
	if got := c.ResolveWith(ctx, "say:Hello there", "cartesia", "v1"); got != want || rendered[0]["provider"] != "cartesia" || rendered[0]["voice"] != "v1" {
		t.Fatalf("explicit provider: %q %v", got, rendered)
	}
	_ = store.Set(ctx, cache.TtsKey(hash), "x", 0)
	if got := c.ResolveWith(ctx, "say:Hello there", "cartesia", "v1"); got != want || len(rendered) != 1 {
		t.Fatalf("cache hit should not render: %q %d", got, len(rendered))
	}
	if got := c.Resolve(ctx, "say@cartesia/v1:Hello there"); got != want || len(rendered) != 1 {
		t.Fatalf("voice carried in the prompt: %q %d", got, len(rendered))
	}
	if got := c.Resolve(ctx, "say-once@sarvam/anushka:Bye"); len(rendered) != 2 || rendered[1]["provider"] != "sarvam" || rendered[1]["voice"] != "anushka" || rendered[1]["ephemeral"] != true || got == "say:Bye" {
		t.Fatalf("per-call prompt with a voice: %q %v", got, rendered)
	}

	// The API's default can differ from the engine's guess: play what it rendered.
	apiDefault = "deepgram"
	if got := c.Resolve(ctx, "say:Hi"); got != "/snd/ivr/tts/"+cache.TtsHashFor("deepgram", "", "Hi")+".wav" {
		t.Fatalf("api default: %q", got)
	}
}

func TestResolve(t *testing.T) {
	var rendered []map[string]any
	status, apiDefault := http.StatusOK, "kokoro"
	store := &memCache{keys: map[string]string{}}
	c := New(Config{Enabled: true, RenderURL: api(t, &apiDefault, &status, &rendered), InternalKey: "k", Voice: "af_heart", SoundsPath: "/snd/", Timeout: time.Second},
		store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	if got := c.Resolve(ctx, "/snd/ivr/welcome.wav"); got != "/snd/ivr/welcome.wav" {
		t.Fatalf("file passthrough: %q", got)
	}

	hash := cache.TtsHash("af_heart", "Hello there")
	want := "/snd/ivr/tts/" + hash + ".wav"
	if got := c.Resolve(ctx, "say:  Hello   there "); got != want || len(rendered) != 1 || rendered[0]["ephemeral"] != false || rendered[0]["provider"] != "" {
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
