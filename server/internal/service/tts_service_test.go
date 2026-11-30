package service

import (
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
}

func (m *memCache) Get(_ context.Context, k string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.data[k], nil
}

func (m *memCache) Set(_ context.Context, k, v string, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[k] = v
	return nil
}

func (m *memCache) Del(context.Context, ...string) error         { return nil }
func (m *memCache) Exists(context.Context, string) (bool, error) { return false, nil }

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

	first, err := svc.Render(context.Background(), "  Welcome   to Enjoys Voice. ", "")
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	second, err := svc.Render(context.Background(), "Welcome to Enjoys Voice.", "af_heart")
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
		if _, err := svc.Render(context.Background(), tc.text, tc.voice); err == nil {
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
