package mediastream

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/redis/go-redis/v9"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/stt"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

type recorder struct {
	mu      sync.Mutex
	streams []Stream
	frames  int
	closed  chan struct{}
	refuse  bool
}

func (r *recorder) Open(_ context.Context, s Stream) (Consumer, error) {
	if r.refuse {
		return nil, errors.New("no")
	}
	r.mu.Lock()
	r.streams = append(r.streams, s)
	r.mu.Unlock()
	return r, nil
}

func (r *recorder) Audio([]byte) {
	r.mu.Lock()
	r.frames++
	r.mu.Unlock()
}

func (r *recorder) Close() { close(r.closed) }

func serve(t *testing.T, s *Server) string {
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func stream(t *testing.T, url string, frames int) {
	t.Helper()
	ctx := context.Background()
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range frames {
		if err := c.Write(ctx, websocket.MessageBinary, make([]byte, 320)); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"ignored":true}`))
	c.Close(websocket.StatusNormalClosure, "")
}

func TestServerRoutesStreams(t *testing.T) {
	tr := &recorder{closed: make(chan struct{})}
	lg := &recorder{closed: make(chan struct{})}
	base := serve(t, &Server{Token: "s3cret", Handlers: map[string]Handler{"transcribe": tr, "log": lg}, Fallback: "log", Log: quiet()})

	if _, res, err := websocket.Dial(context.Background(), base+"/uuid-1?provider=freeswitch&mode=transcribe&token=wrong", nil); err == nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a wrong token must be refused: %v", err)
	}

	stream(t, base+"/uuid-1?provider=freeswitch&mode=transcribe&callId=call-9&token=s3cret", 6)
	select {
	case <-tr.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("stream never closed")
	}
	if tr.frames != 6 || len(tr.streams) != 1 {
		t.Fatalf("frames %d streams %d", tr.frames, len(tr.streams))
	}
	if s := tr.streams[0]; s.UUID != "uuid-1" || s.CallID != "call-9" || s.Mode != "transcribe" || s.Params.Get("provider") != "freeswitch" {
		t.Fatalf("stream %+v", s)
	}

	stream(t, base+"/uuid-2?provider=freeswitch&mode=ai&token=s3cret", 1)
	select {
	case <-lg.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("an unknown mode must fall back")
	}
	if s := lg.streams[0]; s.Mode != "log" || s.CallID != "uuid-2" {
		t.Fatalf("fallback stream %+v", s)
	}
}

func TestServerClosesRefusedStreams(t *testing.T) {
	base := serve(t, &Server{Handlers: map[string]Handler{"log": &recorder{refuse: true}}, Fallback: "log", Log: quiet()})
	c, _, err := websocket.Dial(context.Background(), base+"/uuid-3?provider=freeswitch", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _, err = c.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusTryAgainLater {
		t.Fatalf("closed with %v", err)
	}
}

type fakeSTT struct {
	got     int
	onFinal func(string)
	closed  bool
}

func (f *fakeSTT) Open(_ context.Context, lang string, onFinal func(string)) (stt.Session, error) {
	f.onFinal = onFinal
	return f, nil
}

func (f *fakeSTT) Send([]byte) error {
	f.got++
	if f.got == 2 {
		f.onFinal("I need help with my bill")
	}
	return nil
}

func (f *fakeSTT) Close() error { f.closed = true; return nil }

type lineStore struct{ lines []string }

func (s *lineStore) Add(_ context.Context, callID, speaker, text string) error {
	s.lines = append(s.lines, callID+"|"+speaker+"|"+text)
	return nil
}

type pub struct{ msgs []string }

func (p *pub) Publish(_ context.Context, channel string, m any) *redis.IntCmd {
	p.msgs = append(p.msgs, channel+" "+string(m.([]byte)))
	return redis.NewIntResult(1, nil)
}

func TestTranscribe(t *testing.T) {
	asr, st, p := &fakeSTT{}, &lineStore{}, &pub{}
	h := &Transcribe{STT: asr, Language: "en", Lines: &Lines{Store: st, RDB: p, Log: quiet()}, Log: quiet()}
	c, err := h.Open(context.Background(), Stream{UUID: "u", CallID: "call-1"})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		c.Audio(make([]byte, 320))
	}
	c.Close()
	if !asr.closed || asr.got != 3 {
		t.Fatalf("stt got %d closed %v", asr.got, asr.closed)
	}
	if len(st.lines) != 1 || st.lines[0] != "call-1|caller|I need help with my bill" {
		t.Fatalf("saved %v", st.lines)
	}
	if len(p.msgs) != 1 || !strings.HasPrefix(p.msgs[0], LinesChannel+" ") {
		t.Fatalf("published %v", p.msgs)
	}
	var line map[string]string
	_ = json.Unmarshal([]byte(strings.TrimPrefix(p.msgs[0], LinesChannel+" ")), &line)
	if line["callId"] != "call-1" || line["speaker"] != "caller" || line["text"] != "I need help with my bill" || line["createdAt"] == "" {
		t.Fatalf("line %v", line)
	}
}
