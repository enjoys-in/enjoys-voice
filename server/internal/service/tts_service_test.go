package service

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/audio"
	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/tts"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

// fakeProvider answers every request with reply and counts them.
type fakeProvider struct {
	mu     sync.Mutex
	calls  int
	paths  []string
	voices []string
}

func (f *fakeProvider) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func fakeServer(t *testing.T, reply []byte) (*fakeProvider, string) {
	f := &fakeProvider{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Voice string `json:"voice"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.calls++
		f.paths, f.voices = append(f.paths, r.URL.Path), append(f.voices, body.Voice)
		f.mu.Unlock()
		_, _ = w.Write(reply)
	}))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

// kokoro serves 0.1 s of 24 kHz speech.
func kokoro(t *testing.T) (*fakeProvider, tts.Config) {
	f, u := fakeServer(t, tts.WAV(make([]byte, 4800), 24000))
	return f, tts.Config{KokoroURL: u}
}

func newTts(cfg tts.Config, dir string) (*ttsService, *memCache) {
	kv := &memCache{data: map[string]string{}}
	return NewTtsService(cfg, "", "af_heart", audio.NewTranscoder(""), kv, dir).(*ttsService), kv
}

type memCache struct {
	mu   sync.Mutex
	data map[string]string
	ttl  map[string]time.Duration
}

func (m *memCache) Get(_ context.Context, k string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.data[k], nil
}

func (m *memCache) Set(_ context.Context, k, v string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[k] = v
	if m.ttl == nil {
		m.ttl = map[string]time.Duration{}
	}
	m.ttl[k] = ttl
	return nil
}

func (m *memCache) Del(_ context.Context, keys ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.data, k)
	}
	return nil
}

func (m *memCache) Exists(_ context.Context, k string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.data[k]
	return ok, nil
}

func (m *memCache) IncrBy(_ context.Context, k string, delta int64, ttl time.Duration) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, _ := strconv.ParseInt(m.data[k], 10, 64)
	n += delta
	m.data[k] = strconv.FormatInt(n, 10)
	return n, nil
}

// The Node engine (src/services/tts/prompt-cache.ts) must produce the same value.
func TestTtsHashMatchesNodeEngine(t *testing.T) {
	const want = "8afd41c5dcdedad261074b0952830d78"
	if got := cache.TtsHash("af_heart", "Welcome to Enjoys Voice."); got != want {
		t.Fatalf("hash = %s, want %s", got, want)
	}
}

func TestTtsHashForKeepsKokoroHashes(t *testing.T) {
	legacy := cache.TtsHash("af_heart", "Hi")
	if cache.TtsHashFor("", "af_heart", "Hi") != legacy || cache.TtsHashFor("kokoro", "af_heart", "Hi") != legacy {
		t.Fatal("Kokoro prompts rendered before providers existed must keep their files")
	}
	if got := cache.TtsHashFor("cartesia", "af_heart", "Hi"); got == legacy || got != cache.TtsHash("cartesia:af_heart", "Hi") {
		t.Fatal("other providers hash provider:voice")
	}
}

func TestRenderCachesAndReusesFile(t *testing.T) {
	dir := t.TempDir()
	k, cfg := kokoro(t)
	svc, kv := newTts(cfg, dir)

	first, err := svc.Render(context.Background(), "  Welcome   to Enjoys Voice. ", "", "", false)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	second, err := svc.Render(context.Background(), "Welcome to Enjoys Voice.", "kokoro", "af_heart", false)
	if err != nil {
		t.Fatalf("render again: %v", err)
	}

	hash := cache.TtsHash("af_heart", "Welcome to Enjoys Voice.")
	wantRel := "tts/" + hash + ".wav"
	if first != wantRel || second != wantRel {
		t.Fatalf("paths = %q, %q; want %q", first, second, wantRel)
	}
	if k.count() != 1 || k.voices[0] != "af_heart" {
		t.Fatalf("synthesized %d times (%v), want once", k.count(), k.voices)
	}
	b, err := os.ReadFile(filepath.Join(dir, hash+".wav"))
	if err != nil || len(b) < 44 || binary.LittleEndian.Uint32(b[24:]) != 16000 {
		t.Fatalf("cached file must be a 16 kHz WAV: %v", err)
	}
	if kv.data[cache.TtsKey(hash)] != wantRel {
		t.Fatalf("cache entry = %q", kv.data[cache.TtsKey(hash)])
	}
}

func TestRenderWithProvider(t *testing.T) {
	sm, u := fakeServer(t, make([]byte, 3200))
	svc, kv := newTts(tts.Config{SpeechmaticsKey: "k", SpeechmaticsURL: u, SpeechmaticsRate: 16000}, t.TempDir())
	ctx := context.Background()

	rel, err := svc.Render(ctx, "Hello", "speechmatics", "megan", false)
	hash := cache.TtsHashFor("speechmatics", "megan", "Hello")
	if err != nil || rel != "tts/"+hash+".wav" || sm.paths[0] != "/megan" {
		t.Fatalf("%q %v %v", rel, err, sm.paths)
	}
	if _, ok := kv.data[cache.TtsKey(hash)]; !ok {
		t.Fatal("render not indexed")
	}

	for name, tc := range map[string]struct {
		provider string
		want     error
	}{
		"default kokoro without KOKORO_URL": {"", tts.ErrNotConfigured},
		"cartesia without a key":            {"cartesia", tts.ErrNotConfigured},
		"unknown":                           {"polly", tts.ErrUnknownProvider},
	} {
		if _, err := svc.Render(ctx, "Hello", tc.provider, "", false); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRenderRejectsBadInput(t *testing.T) {
	_, cfg := kokoro(t)
	svc, _ := newTts(cfg, t.TempDir())
	cases := map[string]struct {
		text, voice string
		want        error
	}{
		"empty":     {"   ", "", ErrTtsEmptyText},
		"bad voice": {"hello", "../etc", ErrTtsInvalidVoice},
		"too long":  {strings.Repeat("a", maxTtsChars+1), "", ErrTtsTextTooLong},
	}
	for name, tc := range cases {
		if _, err := svc.Render(context.Background(), tc.text, "", tc.voice, false); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSpeechTextsCollectsTtsPrompts(t *testing.T) {
	graph := models.JSONB(`{"nodes":[
		{"data":{"kind":"start","greeting":{"mode":"tts","text":"Hi there"}}},
		{"data":{"kind":"menu","prompt":{"mode":"tts","text":"Press 1"},"invalidPrompt":{"mode":"audio","audioFile":"x.wav"}}},
		{"data":{"kind":"play","prompt":{"mode":"tts","text":"Hi   there"}}},
		{"data":{"kind":"play","prompt":{"mode":"tts","text":"Your balance is ${balance}"}}},
		{"data":{"kind":"play","prompt":{"mode":"tts","text":"Press 1","provider":"cartesia","voice":"v1"}}},
		{"data":{"kind":"play","prompt":{"mode":"tts","text":"Bye","voice":"af_bella"}}}
	]}`)
	flow := ivr.Voice{Provider: "kokoro", ID: "af_heart"}
	got := speechTexts(graph, flow)
	want := []speech{
		{"Hi there", flow},
		{"Press 1", flow},
		{"Press 1", ivr.Voice{Provider: "cartesia", ID: "v1"}},
		{"Bye", ivr.Voice{Provider: "kokoro", ID: "af_bella"}},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("speechTexts = %v", got)
	}
}

func TestCheckVoice(t *testing.T) {
	for v, want := range map[ivr.Voice]error{
		{}: nil,
		{Provider: "cartesia", ID: "db6b0ed5-d5d3-463d-ae85-518a07d3c2b4"}: nil,
		{Provider: "polly"}:             tts.ErrUnknownProvider,
		{Provider: "kokoro", ID: "a b"}: ErrTtsInvalidVoice,
	} {
		if err := CheckVoice(v); !errors.Is(err, want) {
			t.Errorf("CheckVoice(%+v) = %v, want %v", v, err, want)
		}
	}
}

func TestRenderLifetimes(t *testing.T) {
	_, cfg := kokoro(t)
	svc, kv := newTts(cfg, t.TempDir())
	ctx := context.Background()

	if _, err := svc.Render(ctx, "Your balance is 42", "", "", true); err != nil {
		t.Fatal(err)
	}
	if got := kv.ttl[cache.TtsKey(cache.TtsHash("af_heart", "Your balance is 42"))]; got != ttsEphemeralTTL {
		t.Fatalf("ephemeral ttl = %v", got)
	}

	if _, err := svc.Render(ctx, "Welcome", "", "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Render(ctx, "Welcome", "", "", true); err != nil {
		t.Fatal(err)
	}
	if got := kv.ttl[cache.TtsKey(cache.TtsHash("af_heart", "Welcome"))]; got != ttsStaticTTL {
		t.Fatalf("ephemeral render downgraded a static entry to %v", got)
	}
}

func TestPreview(t *testing.T) {
	k, cfg := kokoro(t)
	svc, kv := newTts(cfg, t.TempDir())
	ctx := context.Background()

	wav, err := svc.Preview(ctx, "Hi there", "", "", "en")
	if err != nil || string(wav[:4]) != "RIFF" || binary.LittleEndian.Uint32(wav[24:]) != 16000 {
		t.Fatalf("preview must be a 16 kHz WAV: %v", err)
	}
	if k.count() != 1 || len(kv.data) != 0 {
		t.Fatalf("calls %d, cached %v: previews are not cached", k.count(), kv.data)
	}
	if _, err := svc.Preview(ctx, strings.Repeat("a", maxPreviewChars+1), "", "", ""); !errors.Is(err, ErrTtsTextTooLong) {
		t.Fatalf("long preview: %v", err)
	}
}

func TestProvidersAndVoices(t *testing.T) {
	k, u := fakeServer(t, []byte(`{"voices":["af_heart","bm_george"]}`))
	svc, _ := newTts(tts.Config{KokoroURL: u}, t.TempDir())

	providers := svc.Providers()
	if len(providers) != len(tts.Providers) || providers[0] != (TtsProvider{ID: "kokoro", Configured: true}) || providers[1].Configured {
		t.Fatalf("providers %+v", providers)
	}

	for range 2 {
		voices, err := svc.Voices(context.Background(), "")
		if err != nil || len(voices) != 2 || voices[1].ID != "bm_george" {
			t.Fatalf("%+v %v", voices, err)
		}
	}
	if k.count() != 1 || k.paths[0] != "/v1/audio/voices" {
		t.Fatalf("voices fetched %d times from %v, want once", k.count(), k.paths)
	}
	if _, err := svc.Voices(context.Background(), "cartesia"); !errors.Is(err, tts.ErrNotConfigured) {
		t.Fatalf("unconfigured: %v", err)
	}
}

func TestSweepRemovesExpiredFilesOnly(t *testing.T) {
	dir := t.TempDir()
	svc, kv := newTts(tts.Config{}, dir)
	ctx := context.Background()

	live := cache.TtsHash("af_heart", "live")
	expired := cache.TtsHash("af_heart", "expired")
	fresh := cache.TtsHash("af_heart", "fresh")
	kv.data[cache.TtsKey(live)] = "tts/" + live + ".wav"

	old := time.Now().Add(-2 * ttsSweepGrace)
	for _, name := range []string{live + ".wav", expired + ".wav", ".raw-123.wav", "notes.txt"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, old, old)
	}
	if err := os.WriteFile(filepath.Join(dir, fresh+".wav"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if removed := svc.sweep(ctx); removed != 2 {
		t.Fatalf("removed = %d, want 2", removed)
	}
	for name, want := range map[string]bool{live + ".wav": true, expired + ".wav": false, ".raw-123.wav": false, "notes.txt": true, fresh + ".wav": true} {
		_, err := os.Stat(filepath.Join(dir, name))
		if (err == nil) != want {
			t.Errorf("%s exists=%v, want %v", name, err == nil, want)
		}
	}
}
