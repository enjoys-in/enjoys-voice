// Package tts synthesizes speech for IVR prompts through an external engine.
package tts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

var ErrDisabled = errors.New("tts synthesis disabled")

const maxAudioBytes = 20 << 20

type Synthesizer interface {
	Enabled() bool
	Synthesize(ctx context.Context, text, voice string) ([]byte, error)
}

// Kokoro talks to a Kokoro-FastAPI server over its OpenAI-compatible speech endpoint.
type Kokoro struct {
	baseURL string
	model   string
	client  *http.Client
}

type speechRequest struct {
	Model          string `json:"model"`
	Input          string `json:"input"`
	Voice          string `json:"voice"`
	ResponseFormat string `json:"response_format"`
}

func NewKokoro(baseURL, model string, timeout time.Duration) *Kokoro {
	return &Kokoro{
		baseURL: strings.TrimRight(baseURL, "/"),
		model:   model,
		client:  &http.Client{Timeout: timeout},
	}
}

func (k *Kokoro) Enabled() bool {
	return k != nil && k.baseURL != ""
}

func (k *Kokoro) Synthesize(ctx context.Context, text, voice string) ([]byte, error) {
	if !k.Enabled() {
		return nil, ErrDisabled
	}

	body, err := json.Marshal(speechRequest{Model: k.model, Input: text, Voice: voice, ResponseFormat: "wav"})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, k.baseURL+"/v1/audio/speech", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := k.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("kokoro request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("kokoro status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	audio, err := io.ReadAll(io.LimitReader(resp.Body, maxAudioBytes))
	if err != nil {
		return nil, fmt.Errorf("kokoro read: %w", err)
	}
	if len(audio) == 0 {
		return nil, errors.New("kokoro returned empty audio")
	}
	return audio, nil
}
