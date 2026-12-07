package realtime

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Gemini Live defaults: the stable Live model and the API's default voice.
const (
	DefaultGeminiModel = "gemini-4-live"
	DefaultGeminiVoice = "Zephyr"
)

const (
	geminiURL = "wss://generativelanguage.googleapis.com/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
	// geminiRate is the rate of the model's speech.
	geminiRate = 24000
	dialWait   = 10 * time.Second
	sendWait   = 2 * time.Second
	readLimit  = 4 << 20
	// greetPrompt opens the call, as the model otherwise waits for the caller.
	greetPrompt = "The caller has just connected. Greet them by saying: "
)

// audioHead and audioTail wrap base64 caller audio in a realtimeInput
// message. The Live API takes telephone-rate audio as is.
var (
	audioHead = []byte(`{"realtimeInput":{"audio":{"mimeType":"audio/pcm;rate=8000","data":"`)
	audioTail = []byte(`"}}}`)
)

// errResume moves a session to a new socket.
var errResume = errors.New("resume on a new connection")

// Gemini is the Gemini Live API: one WebSocket per session carrying JSON
// messages, audio as base64 PCM both ways. The key travels in a header so it
// never appears in a URL.
type Gemini struct {
	Key string
	// Model replaces DefaultGeminiModel when set.
	Model string
	url   string
}

func (g *Gemini) Open(ctx context.Context, o Options, ev Events) (Session, error) {
	o.Model = cmp.Or(o.Model, g.Model, DefaultGeminiModel)
	o.Voice = cmp.Or(o.Voice, DefaultGeminiVoice)
	sctx, cancel := context.WithCancel(ctx)
	s := &geminiSession{g: g, o: o, ev: ev, ctx: sctx, cancel: cancel, down: newResampler(geminiRate, Rate)}
	conn, err := s.connect("")
	if err != nil {
		cancel()
		return nil, err
	}
	if o.Greeting != "" {
		msg, _ := json.Marshal(map[string]any{"realtimeInput": map[string]string{"text": greetPrompt + o.Greeting}})
		if err := s.write(conn, msg); err != nil {
			conn.CloseNow()
			cancel()
			return nil, fmt.Errorf("gemini greeting: %w", err)
		}
	}
	s.conn = conn
	go s.run(conn)
	return s, nil
}

type geminiSession struct {
	g      *Gemini
	o      Options
	ev     Events
	ctx    context.Context
	cancel context.CancelFunc

	// mu guards the socket Send writes to and its message buffer.
	mu   sync.Mutex
	conn *websocket.Conn
	msg  []byte

	// The rest belongs to run.
	in       bytes.Buffer
	down     *resampler
	heard    strings.Builder
	said     strings.Builder
	speaking bool
	handle   string
	goAway   bool
}

// geminiMessage is what a call uses of a BidiGenerateContentServerMessage.
type geminiMessage struct {
	SetupComplete *struct{} `json:"setupComplete"`
	ServerContent *struct {
		ModelTurn *struct {
			Parts []struct {
				InlineData *struct {
					MimeType string `json:"mimeType"`
					Data     []byte `json:"data"`
				} `json:"inlineData"`
			} `json:"parts"`
		} `json:"modelTurn"`
		Interrupted         bool              `json:"interrupted"`
		TurnComplete        bool              `json:"turnComplete"`
		InputTranscription  *geminiTranscript `json:"inputTranscription"`
		OutputTranscription *geminiTranscript `json:"outputTranscription"`
	} `json:"serverContent"`
	SessionResumptionUpdate *struct {
		NewHandle string `json:"newHandle"`
		Resumable bool   `json:"resumable"`
	} `json:"sessionResumptionUpdate"`
	GoAway *struct{} `json:"goAway"`
}

type geminiTranscript struct {
	Text string `json:"text"`
}

func (s *geminiSession) Send(pcm []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return nil
	}
	s.msg = append(s.msg[:0], audioHead...)
	s.msg = base64.StdEncoding.AppendEncode(s.msg, pcm)
	s.msg = append(s.msg, audioTail...)
	return s.write(s.conn, s.msg)
}

func (s *geminiSession) Close() error {
	s.cancel()
	return nil
}

func (s *geminiSession) write(conn *websocket.Conn, b []byte) error {
	ctx, cancel := context.WithTimeout(s.ctx, sendWait)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, b)
}

// connect opens a socket and sets the session up on it, resuming the one
// handle names, if any.
func (s *geminiSession) connect(handle string) (*websocket.Conn, error) {
	ctx, cancel := context.WithTimeout(s.ctx, dialWait)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, cmp.Or(s.g.url, geminiURL), &websocket.DialOptions{
		HTTPHeader: http.Header{"X-Goog-Api-Key": {s.g.Key}},
	})
	if err != nil {
		return nil, fmt.Errorf("gemini: %w", err)
	}
	conn.SetReadLimit(readLimit)
	if err := s.setUp(ctx, conn, handle); err != nil {
		conn.CloseNow()
		return nil, fmt.Errorf("gemini setup: %w", err)
	}
	return conn, nil
}

// setUp sends the session's settings and waits for the model to take them.
func (s *geminiSession) setUp(ctx context.Context, conn *websocket.Conn, handle string) error {
	speech := map[string]any{"voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]string{"voiceName": s.o.Voice}}}
	if s.o.Language != "" {
		speech["languageCode"] = s.o.Language
	}
	resume := map[string]string{}
	if handle != "" {
		resume["handle"] = handle
	}
	setup := map[string]any{
		"model":                    "models/" + strings.TrimPrefix(s.o.Model, "models/"),
		"generationConfig":         map[string]any{"responseModalities": []string{"AUDIO"}, "speechConfig": speech},
		"inputAudioTranscription":  struct{}{},
		"outputAudioTranscription": struct{}{},
		"contextWindowCompression": map[string]any{"slidingWindow": struct{}{}},
		"sessionResumption":        resume,
	}
	if s.o.Instructions != "" {
		setup["systemInstruction"] = map[string]any{"parts": []map[string]string{{"text": s.o.Instructions}}}
	}
	b, err := json.Marshal(map[string]any{"setup": setup})
	if err != nil {
		return err
	}
	if err := conn.Write(ctx, websocket.MessageText, b); err != nil {
		return err
	}
	_, b, err = conn.Read(ctx)
	if err != nil {
		return err
	}
	var m geminiMessage
	if json.Unmarshal(b, &m) != nil || m.SetupComplete == nil {
		return fmt.Errorf("unexpected reply %.200s", b)
	}
	return nil
}

// run reads the model's messages until the session ends, moving to a new
// socket when the provider is about to drop this one.
func (s *geminiSession) run(conn *websocket.Conn) {
	err := s.serve(conn)
	for errors.Is(err, errResume) {
		var next *websocket.Conn
		if next, err = s.connect(s.handle); err != nil {
			break
		}
		s.mu.Lock()
		s.conn = next
		s.mu.Unlock()
		conn.CloseNow()
		conn, s.goAway, s.speaking = next, false, false
		err = s.serve(conn)
	}
	flush(&s.heard, s.ev.Caller)
	flush(&s.said, s.ev.Agent)
	conn.CloseNow()
	if s.ctx.Err() == nil {
		s.cancel()
		if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
			err = nil
		}
		s.ev.End(err)
	}
}

// serve handles one socket's messages until it closes, or until the session
// should move to a new one (errResume).
func (s *geminiSession) serve(conn *websocket.Conn) error {
	for {
		_, r, err := conn.Reader(s.ctx)
		if err == nil {
			s.in.Reset()
			_, err = s.in.ReadFrom(r)
		}
		if err != nil {
			if s.goAway && s.handle != "" && s.ctx.Err() == nil {
				return errResume
			}
			return err
		}
		var m geminiMessage
		if json.Unmarshal(s.in.Bytes(), &m) != nil {
			continue
		}
		if s.receive(&m) {
			return errResume
		}
	}
}

// receive handles one message. It reports whether to move to a new socket
// now: the provider is about to drop this one and the model just finished
// its turn.
func (s *geminiSession) receive(m *geminiMessage) bool {
	if u := m.SessionResumptionUpdate; u != nil && u.Resumable && u.NewHandle != "" {
		s.handle = u.NewHandle
	}
	if m.GoAway != nil {
		s.goAway = true
	}
	c := m.ServerContent
	if c == nil {
		return false
	}
	if t := c.InputTranscription; t != nil {
		s.heard.WriteString(t.Text)
	}
	if c.ModelTurn != nil {
		for _, p := range c.ModelTurn.Parts {
			if d := p.InlineData; d != nil && strings.HasPrefix(d.MimeType, "audio/") {
				s.ev.Audio(s.down.convert(d.Data))
				s.speak()
			}
		}
	}
	if t := c.OutputTranscription; t != nil {
		s.speak()
		s.said.WriteString(t.Text)
	}
	if c.Interrupted {
		s.ev.Interrupted()
		s.speaking = false
		flush(&s.said, s.ev.Agent)
	}
	if c.TurnComplete {
		s.speaking = false
		flush(&s.heard, s.ev.Caller)
		flush(&s.said, s.ev.Agent)
	}
	return c.TurnComplete && s.goAway && s.handle != ""
}

// speak marks the model's reply under way, which ends the caller's line.
func (s *geminiSession) speak() {
	if !s.speaking {
		s.speaking = true
		flush(&s.heard, s.ev.Caller)
	}
}

// flush hands on a finished transcript line.
func flush(b *strings.Builder, to func(string)) {
	if text := strings.TrimSpace(b.String()); text != "" {
		to(text)
	}
	b.Reset()
}
