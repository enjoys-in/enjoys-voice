// Package prompt turns "say:" / "say-once:" prompts into TTS-rendered WAVs
// cached by the API, falling back to "say:" (FreeSWITCH TTS) on any failure.
package prompt

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
)

const maxReply = 4 << 10

type Config struct {
	Enabled     bool
	RenderURL   string
	InternalKey string
	// Provider ("" = kokoro) and Voice are the API's workspace defaults; they
	// only predict a cached file's name.
	Provider   string
	Voice      string
	SoundsPath string
	Timeout    time.Duration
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

// Resolve speaks the prompt in the voice it carries ("say@provider/voice:"),
// or the workspace default.
func (c *Cache) Resolve(ctx context.Context, prompt string) string {
	return c.ResolveWith(ctx, prompt, "", "")
}

// ResolveWith speaks the prompt with provider and voice; when both are empty
// the prompt's own voice, then the workspace default, is used.
func (c *Cache) ResolveWith(ctx context.Context, prompt, provider, voice string) string {
	raw, ephemeral, own, ok := ivr.ParseSay(prompt)
	if !ok {
		return prompt
	}
	if provider == "" && voice == "" {
		provider, voice = own.Provider, own.ID
	}
	fallback := ivr.SayPrefix + raw
	text := strings.Join(strings.Fields(raw), " ")
	if !c.cfg.Enabled || text == "" {
		return fallback
	}
	p, v := c.defaults(provider, voice)
	if hash := cache.TtsHashFor(p, v, text); c.cached(ctx, hash) {
		return c.path("tts/" + hash + ".wav")
	}
	if file := c.render(ctx, text, provider, voice, ephemeral); file != "" {
		return c.path(file)
	}
	return fallback
}

// defaults predicts the provider and voice the API fills in.
func (c *Cache) defaults(provider, voice string) (string, string) {
	provider = cmp.Or(provider, c.cfg.Provider, "kokoro")
	if provider == "kokoro" {
		voice = cmp.Or(voice, c.cfg.Voice)
	}
	return provider, voice
}

func (c *Cache) path(file string) string {
	return strings.TrimRight(c.cfg.SoundsPath, "/") + "/ivr/" + file
}

func (c *Cache) cached(ctx context.Context, hash string) bool {
	ok, err := c.store.Exists(ctx, cache.TtsKey(hash))
	return err == nil && ok
}

// render asks the API for the file; it returns the path under the IVR sound
// dir, or "" on failure.
func (c *Cache) render(ctx context.Context, text, provider, voice string, ephemeral bool) string {
	body, _ := json.Marshal(map[string]any{"text": text, "provider": provider, "voice": voice, "ephemeral": ephemeral})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.cfg.RenderURL, "/")+"/internal/tts/render", bytes.NewReader(body))
	if err != nil {
		return ""
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Internal-Key", c.cfg.InternalKey)
	res, err := c.client.Do(req)
	if err != nil {
		c.log.Warn("tts render unavailable, using FreeSWITCH TTS", "err", err)
		return ""
	}
	defer res.Body.Close()
	var out struct {
		Data struct {
			File string `json:"file"`
		} `json:"data"`
	}
	if res.StatusCode < 200 || res.StatusCode > 299 || json.NewDecoder(io.LimitReader(res.Body, maxReply)).Decode(&out) != nil {
		c.log.Warn("tts render failed, using FreeSWITCH TTS", "status", res.StatusCode, "provider", provider)
		return ""
	}
	return out.Data.File
}
