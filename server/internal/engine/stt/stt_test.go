package stt

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeService runs fn on each accepted WebSocket.
func fakeService(t *testing.T, fn func(r *http.Request, c *websocket.Conn)) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		fn(r, c)
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

type finals struct {
	mu   sync.Mutex
	list []string
}

func (f *finals) add(s string) {
	f.mu.Lock()
	f.list = append(f.list, s)
	f.mu.Unlock()
}

func (f *finals) get() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.list...)
}

func readText(ctx context.Context, c *websocket.Conn) map[string]any {
	for {
		typ, b, err := c.Read(ctx)
		if err != nil {
			return nil
		}
		if typ == websocket.MessageText {
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			return m
		}
	}
}

// audioUntilText counts binary frames until the next text message.
func audioUntilText(ctx context.Context, c *websocket.Conn) (int, map[string]any) {
	frames := 0
	for {
		typ, b, err := c.Read(ctx)
		if err != nil {
			return frames, nil
		}
		if typ == websocket.MessageBinary {
			frames++
			continue
		}
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return frames, m
	}
}

func run(t *testing.T, p Provider, frames int) []string {
	t.Helper()
	var got finals
	sess, err := p.Open(context.Background(), "en", got.add)
	if err != nil {
		t.Fatal(err)
	}
	for range frames {
		if err := sess.Send(make([]byte, 320)); err != nil {
			t.Fatal(err)
		}
	}
	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
	return got.get()
}

func TestVosk(t *testing.T) {
	var cfg map[string]any
	var received int
	url := fakeService(t, func(r *http.Request, c *websocket.Conn) {
		ctx := r.Context()
		cfg = readText(ctx, c)
		n, end := audioUntilText(ctx, c)
		received = n
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"partial":"hel"}`))
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"text":"hello world"}`))
		if end["eof"] == float64(1) {
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"text":" bye "}`))
		}
		c.Close(websocket.StatusNormalClosure, "")
	})
	got := run(t, &Vosk{URL: url}, 5)
	if strings.Join(got, "|") != "hello world|bye" {
		t.Fatalf("finals %q", got)
	}
	if received != 5 || cfg["config"].(map[string]any)["sample_rate"] != float64(8000) {
		t.Fatalf("frames %d config %v", received, cfg)
	}
}

func TestDeepgram(t *testing.T) {
	var query, auth string
	url := fakeService(t, func(r *http.Request, c *websocket.Conn) {
		query, auth = r.URL.RawQuery, r.Header.Get("Authorization")
		ctx := r.Context()
		_, end := audioUntilText(ctx, c)
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"Results","is_final":false,"channel":{"alternatives":[{"transcript":"interim"}]}}`))
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"Metadata"}`))
		if end["type"] == "CloseStream" {
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"Results","is_final":true,"channel":{"alternatives":[{"transcript":"Call me back."}]}}`))
		}
		c.Close(websocket.StatusNormalClosure, "")
	})
	got := run(t, &Deepgram{Key: "dg-key", URL: url}, 3)
	if strings.Join(got, "|") != "Call me back." {
		t.Fatalf("finals %q", got)
	}
	if auth != "Token dg-key" {
		t.Fatalf("auth %q", auth)
	}
	for _, p := range []string{"encoding=linear16", "sample_rate=8000", "model=nova-3", "language=en", "interim_results=false"} {
		if !strings.Contains(query, p) {
			t.Errorf("query %s lacks %s", query, p)
		}
	}
}

func TestSpeechmatics(t *testing.T) {
	var start, end map[string]any
	var auth string
	url := fakeService(t, func(r *http.Request, c *websocket.Conn) {
		auth = r.Header.Get("Authorization")
		ctx := r.Context()
		start = readText(ctx, c)
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"message":"RecognitionStarted","id":"x"}`))
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"message":"AddTranscript","metadata":{"transcript":"Hello there."}}`))
		_, end = audioUntilText(ctx, c)
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"message":"AddTranscript","metadata":{"transcript":"Goodbye."}}`))
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"message":"EndOfTranscript"}`))
		c.Close(websocket.StatusNormalClosure, "")
	})
	got := run(t, &Speechmatics{Key: "sm-key", URL: url}, 4)
	if strings.Join(got, "|") != "Hello there.|Goodbye." {
		t.Fatalf("finals %q", got)
	}
	if auth != "Bearer sm-key" || start["message"] != "StartRecognition" {
		t.Fatalf("auth %q start %v", auth, start)
	}
	if f := start["audio_format"].(map[string]any); f["encoding"] != "pcm_s16le" || f["sample_rate"] != float64(8000) {
		t.Fatalf("audio format %v", f)
	}
	if end["message"] != "EndOfStream" || end["last_seq_no"] != float64(4) {
		t.Fatalf("end %v", end)
	}
}

func TestSpeechmaticsRefused(t *testing.T) {
	url := fakeService(t, func(r *http.Request, c *websocket.Conn) {
		readText(r.Context(), c)
		_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"message":"Error","type":"not_authorised","reason":"bad key"}`))
		time.Sleep(100 * time.Millisecond)
	})
	_, err := (&Speechmatics{Key: "k", URL: url}).Open(context.Background(), "en", func(string) {})
	if err == nil || !strings.Contains(err.Error(), "bad key") {
		t.Fatalf("err %v", err)
	}
}

func TestCartesia(t *testing.T) {
	var query url.Values
	var key string
	var received int
	var end map[string]any
	u := fakeService(t, func(r *http.Request, c *websocket.Conn) {
		query, key = r.URL.Query(), r.Header.Get("X-API-Key")
		ctx := r.Context()
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"connected","request_id":"r"}`))
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"turn.start","turn_id":1}`))
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"turn.update","transcript":"I need to"}`))
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"turn.eager_end","transcript":"I need to cancel"}`))
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"turn.end","transcript":"I need to cancel."}`))
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"turn.end","transcript":""}`))
		received, end = audioUntilText(ctx, c)
		if end["type"] == "close" {
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"turn.end","transcript":" Thanks. "}`))
		}
		c.Close(websocket.StatusNormalClosure, "")
	})
	got := run(t, &Cartesia{Key: "ck", URL: u}, 3)
	if strings.Join(got, "|") != "I need to cancel.|Thanks." {
		t.Fatalf("finals %q", got)
	}
	if key != "ck" || received != 3 {
		t.Fatalf("key %q frames %d", key, received)
	}
	want := url.Values{"model": {"ink-2"}, "encoding": {"pcm_s16le"}, "sample_rate": {"8000"}, "cartesia_version": {"2026-08-14"}}
	if query.Encode() != want.Encode() {
		t.Fatalf("query %s", query.Encode())
	}
}

func TestNew(t *testing.T) {
	if _, err := New("deepgram", Config{}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("deepgram without key: %v", err)
	}
	if _, err := New("cartesia", Config{}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("cartesia without key: %v", err)
	}
	if p, err := New("cartesia", Config{CartesiaKey: "k", CartesiaModel: "ink-preview"}); err != nil || p.(*Cartesia).Model != "ink-preview" {
		t.Fatalf("cartesia %v", err)
	}
	if _, err := New("whisperx", Config{}); err == nil {
		t.Fatal("unknown provider")
	}
	if p, err := New("vosk", Config{VoskURL: "ws://x"}); err != nil || p.(*Vosk).URL != "ws://x" {
		t.Fatalf("vosk %v", err)
	}
}
