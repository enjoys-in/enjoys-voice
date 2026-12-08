package mediastream

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"time"

	"github.com/coder/websocket"
)

const sendWait = 2 * time.Second

// cloudMessage is a Twilio Media Streams or Plivo Audio Streaming event.
type cloudMessage struct {
	Event     string `json:"event"`
	StreamSid string `json:"streamSid"`
	StreamID  string `json:"streamId"`
	Start     struct {
		StreamSid        string            `json:"streamSid"`
		StreamID         string            `json:"streamId"`
		CallSid          string            `json:"callSid"`
		CallID           string            `json:"callId"`
		CustomParameters map[string]string `json:"customParameters"`
	} `json:"start"`
	Media struct {
		Payload string `json:"payload"`
	} `json:"media"`
}

// serveJSON runs a Twilio or Plivo stream: connected, start, media…, stop.
// Plivo has no custom parameters, so its routing rides on the URL query.
func (s *Server) serveJSON(ctx context.Context, conn *websocket.Conn, provider string, q url.Values, tokenOK bool) {
	var c Consumer
	var st Stream
	defer func() {
		if c != nil {
			c.Close()
			s.Log.Info("media stream ended", "call_id", st.CallID, "mode", st.Mode)
		}
	}()
	for {
		typ, b, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var m cloudMessage
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		switch m.Event {
		case "start":
			if c != nil {
				continue
			}
			st = startedStream(provider, &m, q)
			if !tokenOK && !s.tokenOK(st.Params.Get("token")) {
				s.Log.Warn("media stream refused: bad token", "provider", provider)
				_ = conn.Close(websocket.StatusPolicyViolation, "unauthorized")
				return
			}
			st.Out = &cloudOutput{conn: conn, provider: provider, streamID: st.UUID}
			if c = s.open(ctx, conn, &st); c == nil {
				return
			}
		case "media":
			if c == nil {
				continue
			}
			if audio, err := base64.StdEncoding.DecodeString(m.Media.Payload); err == nil {
				c.Audio(MulawToPCM(audio))
			}
		case "stop":
			return
		}
	}
}

func startedStream(provider string, m *cloudMessage, q url.Values) Stream {
	st := Stream{Provider: provider, Params: url.Values{}}
	if provider == Plivo {
		st.UUID, st.CallID = first(m.StreamID, m.Start.StreamID), m.Start.CallID
		for k, v := range q {
			st.Params[k] = v
		}
	} else {
		st.UUID, st.CallID = first(m.StreamSid, m.Start.StreamSid), m.Start.CallSid
		for k, v := range m.Start.CustomParameters {
			st.Params.Set(k, v)
		}
	}
	st.Mode = st.Params.Get("mode")
	if id := st.Params.Get("callId"); id != "" {
		st.CallID = id
	}
	if st.CallID == "" {
		st.CallID = st.UUID
	}
	return st
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// cloudOutput plays audio back over a Twilio or Plivo stream.
type cloudOutput struct {
	conn     *websocket.Conn
	provider string
	streamID string
}

func (o *cloudOutput) Play(pcm []byte) error {
	payload := base64.StdEncoding.EncodeToString(PCMToMulaw(pcm))
	if o.provider == Plivo {
		return o.send(map[string]any{"event": "playAudio", "media": map[string]any{
			"contentType": "audio/x-mulaw", "sampleRate": 8000, "payload": payload}})
	}
	return o.send(map[string]any{"event": "media", "streamSid": o.streamID, "media": map[string]string{"payload": payload}})
}

func (o *cloudOutput) Clear() error {
	if o.provider == Plivo {
		return o.send(map[string]string{"event": "clearAudio", "streamId": o.streamID})
	}
	return o.send(map[string]string{"event": "clear", "streamSid": o.streamID})
}

func (o *cloudOutput) Hangup() { _ = o.conn.Close(websocket.StatusNormalClosure, "hangup") }

func (o *cloudOutput) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sendWait)
	defer cancel()
	return o.conn.Write(ctx, websocket.MessageText, b)
}
