// Package tts turns text into speech: AI agents' replies on calls without a
// FreeSWITCH channel to speak on, and IVR prompts the API renders to WAV.
// Every synthesizer returns 16-bit little-endian mono PCM at Config.Rate.
package tts

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	httpTimeout = 30 * time.Second
	maxAudio    = 20 << 20
	errLimit    = 200
	// SampleRate is the output rate when Config.Rate is unset.
	SampleRate = 8000
)

type Synthesizer interface {
	Synthesize(ctx context.Context, text string) ([]byte, error)
}

// Config holds the providers' endpoints and credentials.
type Config struct {
	KokoroURL       string
	KokoroModel     string
	DeepgramKey     string
	SarvamKey       string
	SpeechmaticsKey string
	// SpeechmaticsURL overrides the (preview) endpoint; SpeechmaticsRate is
	// the rate of raw PCM it returns.
	SpeechmaticsURL  string
	SpeechmaticsRate int
	// Empty CartesiaVersion / CartesiaModel use this package's defaults.
	CartesiaKey     string
	CartesiaVersion string
	CartesiaModel   string
	// Rate is the output sample rate (SampleRate when zero); Timeout bounds
	// each request (30 s when zero).
	Rate    int
	Timeout time.Duration
}

// Providers lists every provider, in the order a picker shows them.
var Providers = []string{"kokoro", "cartesia", "deepgram", "sarvam", "speechmatics"}

type provider struct {
	setting string
	value   func(Config) string
	build   func(voice, language string, cfg Config) Synthesizer
}

var registry = map[string]provider{
	"kokoro":       {"KOKORO_URL", func(c Config) string { return c.KokoroURL }, newKokoro},
	"cartesia":     {"CARTESIA_API_KEY", func(c Config) string { return c.CartesiaKey }, newCartesia},
	"deepgram":     {"DEEPGRAM_API_KEY", func(c Config) string { return c.DeepgramKey }, newDeepgram},
	"sarvam":       {"SARVAM_API_KEY", func(c Config) string { return c.SarvamKey }, newSarvam},
	"speechmatics": {"SPEECHMATICS_API_KEY", func(c Config) string { return c.SpeechmaticsKey }, newSpeechmatics},
}

var (
	ErrNotConfigured   = errors.New("text-to-speech provider not configured")
	ErrUnknownProvider = errors.New("unknown text-to-speech provider")
)

var client = &http.Client{Timeout: httpTimeout}

// New returns the named provider's voice; an empty provider is deepgram.
func New(provider, voice, language string, cfg Config) (Synthesizer, error) {
	provider = cmp.Or(provider, "deepgram")
	if err := cfg.Check(provider); err != nil {
		return nil, err
	}
	return registry[provider].build(voice, language, cfg), nil
}

// Check reports whether provider exists and has its credentials.
func (c Config) Check(name string) error {
	p, ok := registry[name]
	if !ok {
		return fmt.Errorf("%w %q", ErrUnknownProvider, name)
	}
	if p.value(c) == "" {
		return fmt.Errorf("%s: %w (%s)", name, ErrNotConfigured, p.setting)
	}
	return nil
}

func (c Config) rate() int { return cmp.Or(c.Rate, SampleRate) }

func (c Config) httpClient() *http.Client {
	if c.Timeout > 0 {
		return &http.Client{Timeout: c.Timeout}
	}
	return client
}

const deepgramURL = "https://api.deepgram.com/v1/speak"

// Deepgram uses Aura, which returns PCM at the requested rate.
type Deepgram struct {
	key, voice, url string
	rate            int
	client          *http.Client
}

func newDeepgram(voice, _ string, c Config) Synthesizer {
	return &Deepgram{key: c.DeepgramKey, voice: voice, url: deepgramURL, rate: c.rate(), client: c.httpClient()}
}

func (d *Deepgram) Synthesize(ctx context.Context, text string) ([]byte, error) {
	model := cmp.Or(d.voice, "aura-2-thalia-en")
	q := url.Values{"model": {model}, "encoding": {"linear16"}, "sample_rate": {strconv.Itoa(d.rate)}, "container": {"none"}}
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
	rate                      int
	client                    *http.Client
}

func newSarvam(voice, language string, c Config) Synthesizer {
	return &Sarvam{key: c.SarvamKey, voice: voice, language: language, url: sarvamURL, rate: c.rate(), client: c.httpClient()}
}

func (s *Sarvam) Synthesize(ctx context.Context, text string) ([]byte, error) {
	lang := strings.TrimSpace(s.language)
	if lang == "" {
		lang = "en"
	}
	if !strings.Contains(lang, "-") {
		lang = strings.ToLower(lang) + "-IN"
	}
	body := map[string]any{"text": text, "model": "bulbul:v2", "target_language_code": lang, "speech_sample_rate": s.rate}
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
	return a.resample(s.rate), nil
}

const (
	speechmaticsURL   = "https://preview.tts.speechmatics.com/generate"
	speechmaticsVoice = "sarah"
)

// Speechmatics returns WAV, or raw PCM at src; the voice is part of the path.
type Speechmatics struct {
	key, voice, url string
	src, rate       int
	client          *http.Client
}

func newSpeechmatics(voice, _ string, c Config) Synthesizer {
	return &Speechmatics{key: c.SpeechmaticsKey, voice: voice, url: cmp.Or(c.SpeechmaticsURL, speechmaticsURL),
		src: max(c.SpeechmaticsRate, 8000), rate: c.rate(), client: c.httpClient()}
}

func (s *Speechmatics) Synthesize(ctx context.Context, text string) ([]byte, error) {
	endpoint := strings.TrimRight(s.url, "/") + "/" + url.PathEscape(cmp.Or(s.voice, speechmaticsVoice))
	b, err := post(ctx, s.client, endpoint, http.Header{"Authorization": {"Bearer " + s.key}}, map[string]string{"text": text})
	if err != nil {
		return nil, fmt.Errorf("speechmatics tts: %w", err)
	}
	if len(b) == 0 {
		return nil, nil
	}
	a := pcm{data: b, rate: s.src, channels: 1}
	if bytes.HasPrefix(b, []byte("RIFF")) {
		if a, err = parseWAV(b); err != nil {
			return nil, fmt.Errorf("speechmatics tts: %w", err)
		}
	}
	return a.resample(s.rate), nil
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
	return send(c, req)
}

func getJSON(ctx context.Context, c *http.Client, url string, header http.Header, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header = header
	b, err := send(c, req)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func send(c *http.Client, req *http.Request) ([]byte, error) {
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
