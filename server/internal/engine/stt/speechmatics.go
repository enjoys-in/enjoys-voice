package stt

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	speechmaticsURL = "wss://eu2.rt.speechmatics.com/v2"
	startWait       = 10 * time.Second
)

// Speechmatics uses the Speechmatics real-time API, authenticated with the
// API key (server side, so no temporary key is needed).
type Speechmatics struct {
	Key string
	URL string
}

type smMessage struct {
	Message  string `json:"message"`
	Reason   string `json:"reason"`
	Type     string `json:"type"`
	Metadata struct {
		Transcript string `json:"transcript"`
	} `json:"metadata"`
}

func (sm *Speechmatics) Open(ctx context.Context, language string, onFinal func(string)) (Session, error) {
	endpoint := sm.URL
	if endpoint == "" {
		endpoint = speechmaticsURL
	}
	if language == "" {
		language = "en"
	}
	conn, err := dial(ctx, endpoint, http.Header{"Authorization": {"Bearer " + sm.Key}})
	if err != nil {
		return nil, err
	}
	start, _ := json.Marshal(map[string]any{
		"message":              "StartRecognition",
		"audio_format":         map[string]any{"type": "raw", "encoding": "pcm_s16le", "sample_rate": SampleRate},
		"transcription_config": map[string]any{"language": language, "enable_partials": false},
	})
	if err := awaitStarted(ctx, conn, start); err != nil {
		conn.CloseNow()
		return nil, err
	}

	s := &smSession{}
	s.wsSession = newWSSession(ctx, conn, func(b []byte) {
		var m smMessage
		if json.Unmarshal(b, &m) != nil || m.Message != "AddTranscript" {
			return
		}
		if t := strings.TrimSpace(m.Metadata.Transcript); t != "" {
			onFinal(t)
		}
	}, func(ctx context.Context) error {
		b, _ := json.Marshal(map[string]any{"message": "EndOfStream", "last_seq_no": s.sent.Load()})
		return s.writeText(ctx, b)
	})
	return s, nil
}

// awaitStarted begins recognition and waits until the service accepts it.
func awaitStarted(ctx context.Context, conn *websocket.Conn, start []byte) error {
	ctx, cancel := context.WithTimeout(ctx, startWait)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, start); err != nil {
		return err
	}
	for {
		_, b, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var m smMessage
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		switch m.Message {
		case "RecognitionStarted":
			return nil
		case "Error":
			return fmt.Errorf("speechmatics: %s %s", m.Type, m.Reason)
		}
	}
}

// smSession counts the audio chunks sent, which EndOfStream must report.
type smSession struct {
	*wsSession
	sent atomic.Int64
}

func (s *smSession) Send(pcm []byte) error {
	if err := s.wsSession.Send(pcm); err != nil {
		return err
	}
	s.sent.Add(1)
	return nil
}
