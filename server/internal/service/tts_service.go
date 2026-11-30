package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/audio"
	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/tts"
	"golang.org/x/sync/singleflight"
)

var (
	ErrTtsEmptyText    = errors.New("text is required")
	ErrTtsTextTooLong  = fmt.Errorf("text exceeds %d characters", maxTtsChars)
	ErrTtsInvalidVoice = errors.New("invalid voice")
)

const (
	maxTtsChars     = 1000
	ttsRenderBudget = 60 * time.Second
	ttsSubdir       = "tts"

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
	synth      tts.Synthesizer
	transcoder *audio.Transcoder
	cache      cache.Cache
	dir        string
	voice      string
	inflight   singleflight.Group
}

// NewTtsService renders prompts into dir (the "tts" folder under the
// FreeSWITCH-readable IVR sound dir) and indexes them in the shared cache.
func NewTtsService(synth tts.Synthesizer, transcoder *audio.Transcoder, c cache.Cache, dir, voice string) TtsService {
	return &ttsService{synth: synth, transcoder: transcoder, cache: c, dir: dir, voice: voice}
}

func (s *ttsService) Render(ctx context.Context, text, voice string, ephemeral bool) (string, error) {
	text = normalizeSpeech(text)
	if text == "" {
		return "", ErrTtsEmptyText
	}
	if len([]rune(text)) > maxTtsChars {
		return "", ErrTtsTextTooLong
	}
	if voice == "" {
		voice = s.voice
	}
	if !ttsVoicePattern.MatchString(voice) {
		return "", ErrTtsInvalidVoice
	}
	if !s.synth.Enabled() {
		return "", tts.ErrDisabled
	}

	hash := cache.TtsHash(voice, text)
	name := hash + ".wav"
	rel := ttsSubdir + "/" + name

	_, err, _ := s.inflight.Do(hash, func() (any, error) {
		dst := filepath.Join(s.dir, name)
		if _, err := os.Stat(dst); err != nil {
			if err := s.synthesize(ctx, text, voice, dst); err != nil {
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

func (s *ttsService) PrewarmGraph(graph models.JSONB) {
	if !s.synth.Enabled() {
		return
	}
	texts := speechTexts(graph)
	if len(texts) == 0 {
		return
	}
	go func() {
		for _, text := range texts {
			if _, err := s.Render(context.Background(), text, "", false); err != nil {
				log.Printf("tts prewarm: %v", err)
			}
		}
	}()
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

func (s *ttsService) synthesize(ctx context.Context, text, voice, dst string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ttsRenderBudget)
	defer cancel()

	data, err := s.synth.Synthesize(ctx, text, voice)
	if err != nil {
		return err
	}

	raw, err := os.CreateTemp(s.dir, ".raw-*.wav")
	if err != nil {
		return err
	}
	defer os.Remove(raw.Name())
	if _, err := raw.Write(data); err != nil {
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

// speechTexts collects every TTS prompt ({mode:"tts", text}) from a flow graph's node data.
func speechTexts(graph models.JSONB) []string {
	var g struct {
		Nodes []struct {
			Data map[string]json.RawMessage `json:"data"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(graph, &g); err != nil {
		return nil
	}

	seen := make(map[string]bool)
	var texts []string
	for _, node := range g.Nodes {
		for _, field := range node.Data {
			var p struct {
				Mode string `json:"mode"`
				Text string `json:"text"`
			}
			if len(field) == 0 || field[0] != '{' || json.Unmarshal(field, &p) != nil {
				continue
			}
			text := normalizeSpeech(p.Text)
			// ${var} prompts are filled in per call, so they can't be rendered ahead of time.
			if p.Mode == "tts" && text != "" && !strings.Contains(text, "${") && !seen[text] {
				seen[text] = true
				texts = append(texts, text)
			}
		}
	}
	return texts
}
