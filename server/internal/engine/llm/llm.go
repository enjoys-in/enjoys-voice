// Package llm gives an AI voice agent its replies from a chat model. Each
// Responder holds one call's conversation.
package llm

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

// maxTurns caps the history a call keeps (a turn is one message), oldest
// dropped first; the system prompt is always kept.
const (
	maxTurns    = 40
	httpTimeout = 30 * time.Second
	errLimit    = 200
)

// Responder turns what the caller said into the agent's reply.
type Responder interface {
	Respond(ctx context.Context, userText string) (string, error)
}

// Keys are the server-side provider credentials.
type Keys struct {
	OpenAI string
	Gemini string
}

// Options are one agent's model settings.
type Options struct {
	Provider     string
	Model        string
	SystemPrompt string
	Temperature  float64
}

var ErrNotConfigured = errors.New("llm provider not configured")

var client = &http.Client{Timeout: httpTimeout}

// New returns a fresh conversation with the agent's model: openai or gemini.
func New(keys Keys, o Options) (Responder, error) {
	switch o.Provider {
	case "openai", "":
		if keys.OpenAI == "" {
			return nil, fmt.Errorf("openai: %w (OPENAI_API_KEY)", ErrNotConfigured)
		}
		return newOpenAI(keys.OpenAI, o), nil
	case "gemini":
		if keys.Gemini == "" {
			return nil, fmt.Errorf("gemini: %w (GEMINI_API_KEY)", ErrNotConfigured)
		}
		return &Gemini{key: keys.Gemini, opts: o, client: client, url: geminiURL}, nil
	}
	return nil, fmt.Errorf("unknown llm provider %q", o.Provider)
}

// trim keeps the last max entries of history after keep leading ones.
func trim[T any](history []T, keep, max int) []T {
	if len(history)-keep <= max {
		return history
	}
	return append(history[:keep], history[len(history)-max:]...)
}

func post(ctx context.Context, c *http.Client, url string, header http.Header, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header = header
	req.Header.Set("Content-Type", "application/json")
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		detail, _ := io.ReadAll(io.LimitReader(res.Body, errLimit))
		return fmt.Errorf("HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(detail)))
	}
	return json.NewDecoder(res.Body).Decode(out)
}
