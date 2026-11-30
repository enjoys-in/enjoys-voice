package stt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const deepgramURL = "wss://api.deepgram.com/v1/listen"

// Deepgram uses Deepgram's live transcription socket.
type Deepgram struct {
	Key   string
	Model string
	// URL overrides the endpoint (tests).
	URL string
}

func (d *Deepgram) Open(ctx context.Context, language string, onFinal func(string)) (Session, error) {
	model, base := d.Model, d.URL
	if model == "" {
		model = "nova-3"
	}
	if base == "" {
		base = deepgramURL
	}
	if language == "" {
		language = "en"
	}
	q := url.Values{
		"model": {model}, "language": {language}, "encoding": {"linear16"},
		"sample_rate": {strconv.Itoa(SampleRate)}, "channels": {"1"},
		"punctuate": {"true"}, "smart_format": {"true"}, "interim_results": {"false"},
	}
	conn, err := dial(ctx, base+"?"+q.Encode(), http.Header{"Authorization": {"Token " + d.Key}})
	if err != nil {
		return nil, err
	}
	var s *wsSession
	s = newWSSession(ctx, conn, func(b []byte) {
		var r struct {
			Type    string `json:"type"`
			IsFinal bool   `json:"is_final"`
			Channel struct {
				Alternatives []struct {
					Transcript string `json:"transcript"`
				} `json:"alternatives"`
			} `json:"channel"`
		}
		if json.Unmarshal(b, &r) != nil || r.Type != "Results" || !r.IsFinal || len(r.Channel.Alternatives) == 0 {
			return
		}
		if t := strings.TrimSpace(r.Channel.Alternatives[0].Transcript); t != "" {
			onFinal(t)
		}
	}, func(ctx context.Context) error { return s.writeText(ctx, []byte(`{"type":"CloseStream"}`)) })
	return s, nil
}
