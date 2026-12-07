// Package realtime runs an AI voice agent as one speech-to-speech session:
// the caller's audio goes to the provider's model and its speech comes back,
// with turn-taking and barge-in handled by the model. There is no separate
// speech-to-text, LLM or text-to-speech.
package realtime

import (
	"context"
	"errors"
	"fmt"
)

// Rate is the sample rate of the call audio sessions take and give: 16-bit
// little-endian PCM, mono.
const Rate = 8000

// Config holds every provider's credentials and defaults.
type Config struct {
	GeminiKey string
	// GeminiModel replaces DefaultGeminiModel when set.
	GeminiModel string
}

// Options are one agent's session settings; a blank Model or Voice is the
// provider's default.
type Options struct {
	Model        string
	Voice        string
	Language     string
	Instructions string
	// Greeting, when set, is spoken as the session starts.
	Greeting string
}

// Events receive what happens in a session, from the session's own
// goroutine. Every field must be set.
type Events struct {
	// Audio is the agent's speech at Rate; pcm is reused once Audio returns.
	Audio func(pcm []byte)
	// Interrupted reports that the caller spoke over the agent: speech not yet
	// played is stale.
	Interrupted func()
	// Caller and Agent receive each finished transcript line.
	Caller, Agent func(text string)
	// End reports that the provider ended the session; err is nil when it
	// closed normally. A session ended by Close or its context reports nothing.
	End func(err error)
}

// Session is one call's speech-to-speech session. It ends when the context
// it was opened with ends, on Close, or when the provider ends it.
type Session interface {
	// Send passes on the caller's audio at Rate.
	Send(pcm []byte) error
	Close() error
}

// Provider opens sessions.
type Provider interface {
	Open(ctx context.Context, o Options, ev Events) (Session, error)
}

var ErrNotConfigured = errors.New("realtime provider not configured")

// New returns the named provider: gemini.
func New(name string, cfg Config) (Provider, error) {
	switch name {
	case "gemini", "":
		if cfg.GeminiKey == "" {
			return nil, fmt.Errorf("gemini: %w (GEMINI_API_KEY)", ErrNotConfigured)
		}
		return &Gemini{Key: cfg.GeminiKey, Model: cfg.GeminiModel}, nil
	}
	return nil, fmt.Errorf("unknown realtime provider %q", name)
}
