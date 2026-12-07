package stt

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Defaults from https://docs.cartesia.ai (API version 2026-08-14).
const (
	cartesiaURL     = "wss://api.cartesia.ai/stt/turns/websocket"
	cartesiaVersion = "2026-08-14"
	cartesiaModel   = "ink-2"
)

// Cartesia uses Ink on the turn-detection socket: each turn.end carries one
// finished utterance.
type Cartesia struct {
	Key     string
	Version string
	Model   string
	// URL overrides the endpoint (tests).
	URL string
}

func (c *Cartesia) Open(ctx context.Context, language string, onFinal func(string)) (Session, error) {
	model := cmp.Or(c.Model, cartesiaModel)
	q := url.Values{
		"model": {model}, "encoding": {"pcm_s16le"}, "sample_rate": {strconv.Itoa(SampleRate)},
		"cartesia_version": {cmp.Or(c.Version, cartesiaVersion)},
	}
	// ink-2 detects the language itself and rejects hints.
	if base, _, _ := strings.Cut(language, "-"); model == "ink-preview" && base != "" {
		q.Set("language_hint", strings.ToLower(base))
	}
	conn, err := dial(ctx, cmp.Or(c.URL, cartesiaURL)+"?"+q.Encode(), http.Header{"X-Api-Key": {c.Key}})
	if err != nil {
		return nil, err
	}
	var s *wsSession
	s = newWSSession(ctx, conn, func(b []byte) {
		var m struct {
			Type       string `json:"type"`
			Transcript string `json:"transcript"`
		}
		if json.Unmarshal(b, &m) != nil || m.Type != "turn.end" {
			return
		}
		if t := strings.TrimSpace(m.Transcript); t != "" {
			onFinal(t)
		}
	}, func(ctx context.Context) error { return s.writeText(ctx, []byte(`{"type":"close"}`)) })
	return s, nil
}
