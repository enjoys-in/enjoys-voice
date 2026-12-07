package tts

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"strings"
)

const (
	kokoroSpeech = "/v1/audio/speech"
	kokoroVoices = "/v1/audio/voices"
	kokoroModel  = "kokoro"
	kokoroVoice  = "af_heart"
)

// Kokoro is a self-hosted Kokoro-FastAPI server, through its OpenAI-compatible
// speech endpoint.
type Kokoro struct {
	url, model, voice string
	rate              int
	client            *http.Client
}

func newKokoro(voice, _ string, c Config) Synthesizer {
	return &Kokoro{url: strings.TrimRight(c.KokoroURL, "/") + kokoroSpeech, model: cmp.Or(c.KokoroModel, kokoroModel),
		voice: cmp.Or(voice, kokoroVoice), rate: c.rate(), client: c.httpClient()}
}

func (k *Kokoro) Synthesize(ctx context.Context, text string) ([]byte, error) {
	// A streamed WAV has no sizes in its header, so ask for the whole file.
	body := map[string]any{"model": k.model, "input": text, "voice": k.voice, "response_format": "wav", "stream": false}
	b, err := post(ctx, k.client, k.url, http.Header{}, body)
	if err != nil {
		return nil, fmt.Errorf("kokoro tts: %w", err)
	}
	a, err := parseWAV(b)
	if err != nil {
		return nil, fmt.Errorf("kokoro tts: %w", err)
	}
	return a.resample(k.rate), nil
}
