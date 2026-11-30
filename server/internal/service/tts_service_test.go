package service

import (
	"strconv"
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/audio"
	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

type fakeSynth struct {
	mu    sync.Mutex
	calls int
}

func (f *fakeSynth) Enabled() bool { return true }

func (f *fakeSynth) Synthesize(context.Context, string, string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return []byte("RIFF0000WAVEdata"), nil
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

func TestRenderCachesAndReusesFile(t *testing.T) {
	dir := t.TempDir()
	synth := &fakeSynth{}
	kv := &memCache{data: map[string]string{}}
	svc := NewTtsService(synth, audio.NewTranscoder(""), kv, dir, "af_heart")

	first, err := svc.Render(context.Background(), "  Welcome   to Enjoys Voice. ", "", false)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	second, err := svc.Render(context.Background(), "Welcome to Enjoys Voice.", "af_heart", false)
	if err != nil {
		t.Fatalf("render again: %v", err)
	}

	hash := cache.TtsHash("af_heart", "Welcome to Enjoys Voice.")
	wantRel := "tts/" + hash + ".wav"
	if first != wantRel || second != wantRel {
		t.Fatalf("paths = %q, %q; want %q", first, second, wantRel)
	}
	if synth.calls != 1 {
		t.Fatalf("synthesized %d times, want 1", synth.calls)
	}
	if _, err := os.Stat(filepath.Join(dir, hash+".wav")); err != nil {
		t.Fatalf("cached file missing: %v", err)
	}
	if kv.data[cache.TtsKey(hash)] != wantRel {
		t.Fatalf("cache entry = %q", kv.data[cache.TtsKey(hash)])
	}
}

func TestRenderRejectsBadInput(t *testing.T) {
	svc := NewTtsService(&fakeSynth{}, audio.NewTranscoder(""), &memCache{data: map[string]string{}}, t.TempDir(), "af_heart")
	cases := map[string]struct{ text, voice string }{
		"empty":     {"   ", ""},
		"bad voice": {"hello", "../etc"},
	}
	for name, tc := range cases {
		if _, err := svc.Render(context.Background(), tc.text, tc.voice, false); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestSpeechTextsCollectsTtsPrompts(t *testing.T) {
	graph := models.JSONB(`{"nodes":[
		{"data":{"kind":"start","greeting":{"mode":"tts","text":"Hi there"}}},
		{"data":{"kind":"menu","prompt":{"mode":"tts","text":"Press 1"},"invalidPrompt":{"mode":"audio","audioFile":"x.wav"}}},
		{"data":{"kind":"play","prompt":{"mode":"tts","text":"Hi   there"}}},
		{"data":{"kind":"play","prompt":{"mode":"tts","text":"Your balance is ${balance}"}}}
	]}`)
	got := speechTexts(graph)
	if len(got) != 2 || got[0] != "Hi there" || got[1] != "Press 1" {
		t.Fatalf("speechTexts = %v", got)
	}
}

func TestRenderLifetimes(t *testing.T) {
	kv := &memCache{data: map[string]string{}}
	svc := NewTtsService(&fakeSynth{}, audio.NewTranscoder(""), kv, t.TempDir(), "af_heart")
	ctx := context.Background()

	if _, err := svc.Render(ctx, "Your balance is 42", "", true); err != nil {
		t.Fatal(err)
	}
	if got := kv.ttl[cache.TtsKey(cache.TtsHash("af_heart", "Your balance is 42"))]; got != ttsEphemeralTTL {
		t.Fatalf("ephemeral ttl = %v", got)
	}

	if _, err := svc.Render(ctx, "Welcome", "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Render(ctx, "Welcome", "", true); err != nil {
		t.Fatal(err)
	}
	if got := kv.ttl[cache.TtsKey(cache.TtsHash("af_heart", "Welcome"))]; got != ttsStaticTTL {
		t.Fatalf("ephemeral render downgraded a static entry to %v", got)
	}
}

func TestSweepRemovesExpiredFilesOnly(t *testing.T) {
	dir := t.TempDir()
	kv := &memCache{data: map[string]string{}}
	svc := NewTtsService(&fakeSynth{}, audio.NewTranscoder(""), kv, dir, "af_heart").(*ttsService)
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
