// Package stt streams call audio to speech-to-text services and reports each
// finished utterance. Audio is 16-bit little-endian PCM, 8 kHz mono, as
// FreeSWITCH's mod_audio_stream sends it.
package stt

import (
	"context"
	"errors"
	"fmt"
)

// SampleRate is the rate of the audio every session takes.
const SampleRate = 8000

// Session recognises one call's audio.
type Session interface {
	// Send passes on one frame of audio.
	Send(pcm []byte) error
	// Close ends the audio and waits briefly for the last results.
	Close() error
}

// Provider opens recognition sessions; onFinal receives each finished
// utterance, from the session's own goroutine.
type Provider interface {
	Open(ctx context.Context, language string, onFinal func(text string)) (Session, error)
}

// Config holds every provider's endpoint and credentials.
type Config struct {
	VoskURL         string
	DeepgramKey     string
	DeepgramModel   string
	SpeechmaticsKey string
	SpeechmaticsURL string
	// Empty CartesiaVersion / CartesiaModel use this package's defaults.
	CartesiaKey     string
	CartesiaVersion string
	CartesiaModel   string
}

var ErrNotConfigured = errors.New("speech-to-text provider not configured")

// New returns the named provider: vosk, deepgram, speechmatics or cartesia.
func New(name string, cfg Config) (Provider, error) {
	switch name {
	case "cartesia":
		if cfg.CartesiaKey == "" {
			return nil, fmt.Errorf("cartesia: %w (CARTESIA_API_KEY)", ErrNotConfigured)
		}
		return &Cartesia{Key: cfg.CartesiaKey, Version: cfg.CartesiaVersion, Model: cfg.CartesiaModel}, nil
	case "vosk":
		if cfg.VoskURL == "" {
			return nil, fmt.Errorf("vosk: %w (VOSK_URL)", ErrNotConfigured)
		}
		return &Vosk{URL: cfg.VoskURL}, nil
	case "deepgram":
		if cfg.DeepgramKey == "" {
			return nil, fmt.Errorf("deepgram: %w (DEEPGRAM_API_KEY)", ErrNotConfigured)
		}
		return &Deepgram{Key: cfg.DeepgramKey, Model: cfg.DeepgramModel}, nil
	case "speechmatics", "":
		if cfg.SpeechmaticsKey == "" {
			return nil, fmt.Errorf("speechmatics: %w (SPEECHMATICS_API_KEY)", ErrNotConfigured)
		}
		return &Speechmatics{Key: cfg.SpeechmaticsKey, URL: cfg.SpeechmaticsURL}, nil
	}
	return nil, fmt.Errorf("unknown speech-to-text provider %q", name)
}
