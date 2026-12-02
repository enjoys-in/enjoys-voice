// Package tts turns an AI agent's replies into speech for calls that have no
// FreeSWITCH channel to speak on, such as Twilio or Plivo media streams. Every
// synthesizer returns 16-bit little-endian PCM, 8 kHz mono.
package tts

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	httpTimeout = 30 * time.Second
	maxAudio    = 20 << 20
	errLimit    = 200
)

type Synthesizer interface {
	Synthesize(ctx context.Context, text string) ([]byte, error)
}

// Config holds the providers' credentials.
type Config struct {
	DeepgramKey     string
	SarvamKey       string
	SpeechmaticsKey string
	// SpeechmaticsURL overrides the (preview) endpoint; SpeechmaticsRate is
	// the rate of raw PCM it returns.
	SpeechmaticsURL  string
	SpeechmaticsRate int
}

var ErrNotConfigured = errors.New("text-to-speech provider not configured")

var client = &http.Client{Timeout: httpTimeout}

// New returns the named provider's voice: deepgram, sarvam or speechmatics.
func New(provider, voice, language string, cfg Config) (Synthesizer, error) {
	switch provider {
	case "deepgram", "":
		if cfg.DeepgramKey == "" {
			return nil, fmt.Errorf("deepgram: %w (DEEPGRAM_API_KEY)", ErrNotConfigured)
		}
		return &Deepgram{key: cfg.DeepgramKey, voice: voice, url: deepgramURL, client: client}, nil
	case "sarvam":
		if cfg.SarvamKey == "" {
			return nil, fmt.Errorf("sarvam: %w (SARVAM_API_KEY)", ErrNotConfigured)
		}
		return &Sarvam{key: cfg.SarvamKey, voice: voice, language: language, url: sarvamURL, client: client}, nil
	case "speechmatics":
		if cfg.SpeechmaticsKey == "" {
			return nil, fmt.Errorf("speechmatics: %w (SPEECHMATICS_API_KEY)", ErrNotConfigured)
		}
		u := cfg.SpeechmaticsURL
		if u == "" {
			u = speechmaticsURL
		}
		return &Speechmatics{key: cfg.SpeechmaticsKey, voice: voice, url: u, rate: max(cfg.SpeechmaticsRate, 8000), client: client}, nil
	}
	return nil, fmt.Errorf("unknown text-to-speech provider %q", provider)
}

const deepgramURL = "https://api.deepgram.com/v1/speak"

// Deepgram uses Aura, which can return 8 kHz PCM directly.
type Deepgram struct {
	key, voice, url string
	client          *http.Client
}

func (d *Deepgram) Synthesize(ctx context.Context, text string) ([]byte, error) {
	model := d.voice
	if model == "" {
		model = "aura-2-thalia-en"
	}
	q := url.Values{"model": {model}, "encoding": {"linear16"}, "sample_rate": {"8000"}, "container": {"none"}}
	b, err := post(ctx, d.client, d.url+"?"+q.Encode(), http.Header{"Authorization": {"Token " + d.key}}, map[string]string{"text": text})
	if err != nil {
		return nil, fmt.Errorf("deepgram tts: %w", err)
	}
	return b[:len(b)/2*2], nil
}

const sarvamURL = "https://api.sarvam.ai/text-to-speech"

// Sarvam returns base64 WAV; it is strong for Indian languages.
type Sarvam struct {
	key, voice, language, url string
	client                    *http.Client
}

func (s *Sarvam) Synthesize(ctx context.Context, text string) ([]byte, error) {
	lang := strings.TrimSpace(s.language)
	if lang == "" {
		lang = "en"
	}
	if !strings.Contains(lang, "-") {
		lang = strings.ToLower(lang) + "-IN"
	}
	body := map[string]any{"text": text, "model": "bulbul:v2", "target_language_code": lang, "speech_sample_rate": 8000}
	if s.voice != "" {
		body["speaker"] = s.voice
	}
	b, err := post(ctx, s.client, s.url, http.Header{"api-subscription-key": {s.key}}, body)
	if err != nil {
		return nil, fmt.Errorf("sarvam tts: %w", err)
	}
	var out struct {
		Audios []string `json:"audios"`
		Audio  string   `json:"audio"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("sarvam tts: %w", err)
	}
	enc := out.Audio
	if len(out.Audios) > 0 {
		enc = out.Audios[0]
	}
	if enc == "" {
		return nil, nil
	}
	wav, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return nil, fmt.Errorf("sarvam tts: %w", err)
	}
	a, err := parseWAV(wav)
	if err != nil {
		return nil, fmt.Errorf("sarvam tts: %w", err)
	}
	return a.to8k(), nil
}

const speechmaticsURL = "https://preview.tts.speechmatics.com/generate"

// Speechmatics returns WAV, or raw PCM at rate.
type Speechmatics struct {
	key, voice, url string
	rate            int
	client          *http.Client
}

func (s *Speechmatics) Synthesize(ctx context.Context, text string) ([]byte, error) {
	body := map[string]string{"text": text}
	if s.voice != "" {
		body["voice"] = s.voice
	}
	b, err := post(ctx, s.client, s.url, http.Header{"Authorization": {"Bearer " + s.key}}, body)
	if err != nil {
		return nil, fmt.Errorf("speechmatics tts: %w", err)
	}
	if len(b) == 0 {
		return nil, nil
	}
	a := pcm{data: b, rate: s.rate, channels: 1}
	if bytes.HasPrefix(b, []byte("RIFF")) {
		if a, err = parseWAV(b); err != nil {
			return nil, fmt.Errorf("speechmatics tts: %w", err)
		}
	}
	return a.to8k(), nil
}

func post(ctx context.Context, c *http.Client, url string, header http.Header, body any) ([]byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header = header
	req.Header.Set("Content-Type", "application/json")
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		detail, _ := io.ReadAll(io.LimitReader(res.Body, errLimit))
		return nil, fmt.Errorf("HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(detail)))
	}
	out, err := io.ReadAll(io.LimitReader(res.Body, maxAudio+1))
	if err == nil && len(out) > maxAudio {
		err = errors.New("audio too large")
	}
	return out, err
}
