package stt

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/coder/websocket"
)

// Vosk talks to a self-hosted vosk-server: a config message, PCM frames,
// then {"eof":1}.
type Vosk struct {
	URL string
}

func (v *Vosk) Open(ctx context.Context, _ string, onFinal func(string)) (Session, error) {
	conn, err := dial(ctx, v.URL, nil)
	if err != nil {
		return nil, err
	}
	cfg, _ := json.Marshal(map[string]any{"config": map[string]any{"sample_rate": SampleRate}})
	if err := conn.Write(ctx, websocket.MessageText, cfg); err != nil {
		conn.CloseNow()
		return nil, err
	}
	var s *wsSession
	s = newWSSession(ctx, conn, func(b []byte) {
		var r struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(b, &r) == nil {
			if t := strings.TrimSpace(r.Text); t != "" {
				onFinal(t)
			}
		}
	}, func(ctx context.Context) error { return s.writeText(ctx, []byte(`{"eof":1}`)) })
	return s, nil
}
