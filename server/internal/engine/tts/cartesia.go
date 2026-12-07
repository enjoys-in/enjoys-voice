package tts

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"strings"
)

// Defaults from https://docs.cartesia.ai (API version 2026-08-14).
const (
	cartesiaAPI     = "https://api.cartesia.ai"
	cartesiaVersion = "2026-08-14"
	cartesiaModel   = "sonic-3.6"
	// cartesiaVoice is Skylar, a stable en-US voice Cartesia recommends for agents.
	cartesiaVoice = "db6b0ed5-d5d3-463d-ae85-518a07d3c2b4"
)

// Cartesia uses Sonic through the bytes endpoint, which returns raw PCM at
// the requested rate.
type Cartesia struct {
	key, version, model, voice, language, url string
	rate                                      int
	client                                    *http.Client
}

func newCartesia(voice, language string, c Config) Synthesizer {
	return &Cartesia{key: c.CartesiaKey, version: cmp.Or(c.CartesiaVersion, cartesiaVersion), model: cmp.Or(c.CartesiaModel, cartesiaModel),
		voice: cmp.Or(voice, cartesiaVoice), language: language, url: cartesiaAPI + "/tts/bytes", rate: c.rate(), client: c.httpClient()}
}

func (c *Cartesia) Synthesize(ctx context.Context, text string) ([]byte, error) {
	body := map[string]any{
		"model_id":      c.model,
		"transcript":    text,
		"voice":         map[string]string{"mode": "id", "id": c.voice},
		"output_format": map[string]any{"container": "raw", "encoding": "pcm_s16le", "sample_rate": c.rate},
	}
	if lang := baseLanguage(c.language); lang != "" {
		body["language"] = lang
	}
	b, err := post(ctx, c.client, c.url, cartesiaHeader(c.key, c.version), body)
	if err != nil {
		return nil, fmt.Errorf("cartesia tts: %w", err)
	}
	return b[:len(b)/2*2], nil
}

func cartesiaHeader(key, version string) http.Header {
	return http.Header{"X-Api-Key": {key}, "Cartesia-Version": {version}}
}

// baseLanguage turns "en-US" or "en_us" into "en".
func baseLanguage(l string) string {
	base, _, _ := strings.Cut(strings.ReplaceAll(strings.TrimSpace(l), "_", "-"), "-")
	return strings.ToLower(base)
}
