// Package prompt turns "say:" / "say-once:" prompts into Kokoro-rendered WAVs
// cached by the API, falling back to "say:" (FreeSWITCH TTS) on any failure.
package prompt

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
)

type Config struct {
	Enabled     bool
	RenderURL   string
	InternalKey string
	Voice       string
	SoundsPath  string
	Timeout     time.Duration
}

type Cache struct {
	cfg    Config
	store  cache.Cache
	client *http.Client
	log    *slog.Logger
}

func New(cfg Config, store cache.Cache, log *slog.Logger) *Cache {
	return &Cache{cfg: cfg, store: store, client: &http.Client{Timeout: cfg.Timeout}, log: log}
}

func (c *Cache) Resolve(ctx context.Context, prompt string) string {
	raw, ephemeral := strings.CutPrefix(prompt, ivr.SayOncePrefix)
	if !ephemeral {
		var ok bool
		if raw, ok = strings.CutPrefix(prompt, ivr.SayPrefix); !ok {
			return prompt
		}
	}
	fallback := ivr.SayPrefix + raw
	text := strings.Join(strings.Fields(raw), " ")
	if !c.cfg.Enabled || text == "" {
		return fallback
	}
	hash := cache.TtsHash(c.cfg.Voice, text)
	if c.cached(ctx, hash) || c.render(ctx, text, ephemeral) {
		return strings.TrimRight(c.cfg.SoundsPath, "/") + "/ivr/tts/" + hash + ".wav"
	}
	return fallback
}

func (c *Cache) cached(ctx context.Context, hash string) bool {
	ok, err := c.store.Exists(ctx, cache.TtsKey(hash))
	return err == nil && ok
}

func (c *Cache) render(ctx context.Context, text string, ephemeral bool) bool {
	body, _ := json.Marshal(map[string]any{"text": text, "voice": c.cfg.Voice, "ephemeral": ephemeral})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.cfg.RenderURL, "/")+"/internal/tts/render", bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Internal-Key", c.cfg.InternalKey)
	res, err := c.client.Do(req)
	if err != nil {
		c.log.Warn("tts render unavailable, using FreeSWITCH TTS", "err", err)
		return false
	}
	res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		c.log.Warn("tts render failed, using FreeSWITCH TTS", "status", res.StatusCode)
		return false
	}
	return true
}
