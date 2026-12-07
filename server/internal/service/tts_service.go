package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/enjoys-in/enjoys-voice/api/internal/audio"
	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/tts"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"golang.org/x/sync/singleflight"
)

var (
	ErrTtsEmptyText    = errors.New("text is required")
	ErrTtsTextTooLong  = errors.New("text is too long")
	ErrTtsInvalidVoice = errors.New("invalid voice")
	errTtsNoAudio      = errors.New("text-to-speech provider returned no audio")
)

const (
	maxTtsChars     = 1000
	maxPreviewChars = 300
	ttsRenderBudget = 60 * time.Second
	ttsSubdir       = "tts"
	// ttsRate is the FreeSWITCH prompt rate (audio.Transcoder), which every
	// provider can render to.
	ttsRate      = 16000
	ttsVoicesTTL = 5 * time.Minute

	// Cache-entry lifetimes. The Node engine renews ttsStaticTTL on every play
	// (keep in sync with src/services/tts/prompt-cache.ts); ephemeral renders
	// are per-call ${var} prompts. The janitor deletes files whose entry expired.
	ttsStaticTTL    = 30 * 24 * time.Hour
	ttsEphemeralTTL = time.Hour
	ttsSweepGrace   = 10 * time.Minute
)

var (
	ttsVoicePattern = regexp.MustCompile(`^[A-Za-z0-9_.+-]{1,64}$`)
	ttsHashPattern  = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

type ttsService struct {
	cfg        tts.Config
	provider   string
	voice      string
	transcoder *audio.Transcoder
	cache      cache.Cache
	dir        string
	inflight   singleflight.Group

	mu     sync.Mutex
	voices map[string]voiceList
}

type voiceList struct {
	list    []tts.Voice
	expires time.Time
}

// NewTtsService renders prompts into dir (the "tts" folder under the
// FreeSWITCH-readable IVR sound dir) and indexes them in the shared cache.
// provider (Kokoro when empty) is the workspace default; voice is Kokoro's.
func NewTtsService(cfg tts.Config, provider, voice string, transcoder *audio.Transcoder, c cache.Cache, dir string) TtsService {
	cfg.Rate = ttsRate
	return &ttsService{cfg: cfg, provider: cmp.Or(provider, "kokoro"), voice: voice, transcoder: transcoder,
		cache: c, dir: dir, voices: map[string]voiceList{}}
}

func (s *ttsService) Render(ctx context.Context, text, provider, voice string, ephemeral bool) (string, error) {
	text, err := speechText(text, maxTtsChars)
	if err != nil {
		return "", err
	}
	if provider, voice, err = s.choose(provider, voice); err != nil {
		return "", err
	}
	synth, err := tts.New(provider, voice, "", s.cfg)
	if err != nil {
		return "", err
	}

	hash := cache.TtsHashFor(provider, voice, text)
	name := hash + ".wav"
	rel := ttsSubdir + "/" + name

	_, err, _ = s.inflight.Do(hash, func() (any, error) {
		dst := filepath.Join(s.dir, name)
		if _, err := os.Stat(dst); err != nil {
			if err := s.synthesize(ctx, synth, text, dst); err != nil {
				return nil, err
			}
		}
		s.remember(context.WithoutCancel(ctx), hash, rel, ephemeral)
		return nil, nil
	})
	if err != nil {
		return "", err
	}
	return rel, nil
}

func (s *ttsService) Preview(ctx context.Context, text, provider, voice, language string) ([]byte, error) {
	text, err := speechText(text, maxPreviewChars)
	if err != nil {
		return nil, err
	}
	if provider, voice, err = s.choose(provider, voice); err != nil {
		return nil, err
	}
	synth, err := tts.New(provider, voice, language, s.cfg)
	if err != nil {
		return nil, err
	}
	pcm, err := synth.Synthesize(ctx, text)
	if err != nil {
		return nil, err
	}
	if len(pcm) == 0 {
		return nil, errTtsNoAudio
	}
	return tts.WAV(pcm, ttsRate), nil
}

func (s *ttsService) Providers() []TtsProvider {
	out := make([]TtsProvider, len(tts.Providers))
	for i, id := range tts.Providers {
		out[i] = TtsProvider{ID: id, Configured: s.cfg.Check(id) == nil}
	}
	return out
}

func (s *ttsService) Voices(ctx context.Context, provider string) ([]tts.Voice, error) {
	provider = cmp.Or(provider, s.provider)
	s.mu.Lock()
	cached, ok := s.voices[provider]
	s.mu.Unlock()
	if ok && time.Now().Before(cached.expires) {
		return cached.list, nil
	}
	list, err := tts.Voices(ctx, provider, s.cfg)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.voices[provider] = voiceList{list: list, expires: time.Now().Add(ttsVoicesTTL)}
	s.mu.Unlock()
	return list, nil
}

// choose fills in the workspace default provider, and Kokoro's default voice.
func (s *ttsService) choose(provider, voice string) (string, string, error) {
	provider = cmp.Or(provider, s.provider)
	if provider == "kokoro" {
		voice = cmp.Or(voice, s.voice)
	}
	if voice != "" && !ttsVoicePattern.MatchString(voice) {
		return "", "", ErrTtsInvalidVoice
	}
	return provider, voice, nil
}

// PrewarmGraph renders a flow's fixed prompts ahead of the first call, each
// in its own voice or else the flow's. Prompts whose provider isn't
// configured are skipped; the engine falls back to FreeSWITCH TTS for them.
func (s *ttsService) PrewarmGraph(graph models.JSONB, voice ivr.Voice) {
	var todo []speech
	for _, sp := range speechTexts(graph, voice) {
		if s.cfg.Check(cmp.Or(sp.voice.Provider, s.provider)) == nil {
			todo = append(todo, sp)
		}
	}
	if len(todo) == 0 {
		return
	}
	go func() {
		for _, sp := range todo {
			if _, err := s.Render(context.Background(), sp.text, sp.voice.Provider, sp.voice.ID, false); err != nil {
				log.Printf("tts prewarm: %v", err)
			}
		}
	}()
}

// CheckVoice reports whether a flow or prompt may use voice.
func CheckVoice(v ivr.Voice) error {
	if v.Provider != "" && !slices.Contains(tts.Providers, v.Provider) {
		return tts.ErrUnknownProvider
	}
	if v.ID != "" && !ttsVoicePattern.MatchString(v.ID) {
		return ErrTtsInvalidVoice
	}
	return nil
}

// remember indexes a rendered file. An ephemeral render never shortens the
// lifetime of an entry a static prompt already holds.
func (s *ttsService) remember(ctx context.Context, hash, rel string, ephemeral bool) {
	key := cache.TtsKey(hash)
	if ephemeral {
		if exists, _ := s.cache.Exists(ctx, key); exists {
			return
		}
		_ = s.cache.Set(ctx, key, rel, ttsEphemeralTTL)
		return
	}
	_ = s.cache.Set(ctx, key, rel, ttsStaticTTL)
}

// StartJanitor periodically removes rendered files whose cache entry expired,
// plus stale temp files, until ctx is cancelled.
func (s *ttsService) StartJanitor(ctx context.Context, every time.Duration) {
	go func() {
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if removed := s.sweep(ctx); removed > 0 {
					log.Printf("tts janitor: removed %d expired file(s)", removed)
				}
			}
		}
	}()
}

func (s *ttsService) sweep(ctx context.Context) int {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-ttsSweepGrace)
	removed := 0
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || e.IsDir() || info.ModTime().After(cutoff) {
			continue
		}
		name := e.Name()
		if hash, ok := strings.CutSuffix(name, ".wav"); ok && ttsHashPattern.MatchString(hash) {
			if exists, err := s.cache.Exists(ctx, cache.TtsKey(hash)); err != nil || exists {
				continue
			}
		} else if !strings.HasPrefix(name, ".raw-") && !strings.HasSuffix(name, ".part") {
			continue
		}
		if os.Remove(filepath.Join(s.dir, name)) == nil {
			removed++
		}
	}
	return removed
}

func (s *ttsService) synthesize(ctx context.Context, synth tts.Synthesizer, text, dst string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ttsRenderBudget)
	defer cancel()

	pcm, err := synth.Synthesize(ctx, text)
	if err != nil {
		return err
	}
	if len(pcm) == 0 {
		return errTtsNoAudio
	}

	raw, err := os.CreateTemp(s.dir, ".raw-*.wav")
	if err != nil {
		return err
	}
	defer os.Remove(raw.Name())
	if _, err := raw.Write(tts.WAV(pcm, ttsRate)); err != nil {
		raw.Close()
		return err
	}
	if err := raw.Close(); err != nil {
		return err
	}

	if !s.transcoder.Enabled() {
		return os.Rename(raw.Name(), dst)
	}

	part := dst + ".part"
	if err := s.transcoder.ToFreeswitchWav(ctx, raw.Name(), part); err != nil {
		return err
	}
	return os.Rename(part, dst)
}

func normalizeSpeech(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// speechText normalizes text and checks it is at most limit characters.
func speechText(text string, limit int) (string, error) {
	text = normalizeSpeech(text)
	if text == "" {
		return "", ErrTtsEmptyText
	}
	if utf8.RuneCountInString(text) > limit {
		return "", fmt.Errorf("%w (max %d characters)", ErrTtsTextTooLong, limit)
	}
	return text, nil
}

type speech struct {
	text  string
	voice ivr.Voice
}

// speechTexts collects every TTS prompt ({mode:"tts", text}) from a flow
// graph's node data, with the voice it is spoken in (its own, else flow's).
func speechTexts(graph models.JSONB, flow ivr.Voice) []speech {
	var g struct {
		Nodes []struct {
			Data map[string]json.RawMessage `json:"data"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(graph, &g); err != nil {
		return nil
	}

	seen := make(map[speech]bool)
	var out []speech
	for _, node := range g.Nodes {
		for _, field := range node.Data {
			var p ivr.Prompt
			if len(field) == 0 || field[0] != '{' || json.Unmarshal(field, &p) != nil {
				continue
			}
			sp := speech{text: normalizeSpeech(p.Text), voice: ivr.Voice{Provider: p.Provider, ID: p.Voice}.Or(flow)}
			// ${var} prompts are filled in per call, so they can't be rendered ahead of time.
			if p.Mode == "tts" && sp.text != "" && !strings.Contains(sp.text, "${") && !seen[sp] {
				seen[sp] = true
				out = append(out, sp)
			}
		}
	}
	return out
}
