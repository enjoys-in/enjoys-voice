package realtime

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// liveServer stands in for the Live API; script runs each connection after
// its setup message, numbered from 1.
func liveServer(t *testing.T, script func(ctx context.Context, n int, conn *websocket.Conn, setup string)) *Gemini {
	t.Helper()
	var conns atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Goog-Api-Key") != "key" {
			http.Error(w, "no key", http.StatusForbidden)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		_, setup, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		script(r.Context(), int(conns.Add(1)), conn, string(setup))
	}))
	t.Cleanup(srv.Close)
	return &Gemini{Key: "key", url: "ws" + strings.TrimPrefix(srv.URL, "http")}
}

// events records a session's events in order.
type events struct {
	mu  sync.Mutex
	log []string
	end chan error
}

func newEvents() *events { return &events{end: make(chan error, 1)} }

func (e *events) add(s string) {
	e.mu.Lock()
	e.log = append(e.log, s)
	e.mu.Unlock()
}

func (e *events) get() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.log)
}

func (e *events) Events() Events {
	return Events{
		Audio:       func(pcm []byte) { e.add(fmt.Sprint("audio ", samples(pcm))) },
		Interrupted: func() { e.add("interrupted") },
		Caller:      func(text string) { e.add("caller: " + text) },
		Agent:       func(text string) { e.add("agent: " + text) },
		End:         func(err error) { e.end <- err },
	}
}

func (e *events) waitFor(t *testing.T, line string) {
	t.Helper()
	for range 500 {
		if slices.Contains(e.get(), line) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %q in %v", line, e.get())
}

func (e *events) waitEnd(t *testing.T) error {
	t.Helper()
	select {
	case err := <-e.end:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("session did not end")
		return nil
	}
}

func send(ctx context.Context, conn *websocket.Conn, msgs ...string) {
	for _, m := range msgs {
		_ = conn.Write(ctx, websocket.MessageBinary, []byte(m))
	}
}

func expect(t *testing.T, ctx context.Context, conn *websocket.Conn, want string) {
	t.Helper()
	if _, got, err := conn.Read(ctx); err != nil || string(got) != want {
		t.Errorf("got %s (%v)\nwant %s", got, err, want)
	}
}

func TestGeminiSession(t *testing.T) {
	speech := base64.StdEncoding.EncodeToString(pcm16(3, 6, 9, 30, 30, 30))
	caller := pcm16(1, -1, 2, -2)
	g := liveServer(t, func(ctx context.Context, _ int, conn *websocket.Conn, setup string) {
		want := `{"setup":{"contextWindowCompression":{"slidingWindow":{}},` +
			`"generationConfig":{"responseModalities":["AUDIO"],"speechConfig":{"languageCode":"en-IN","voiceConfig":{"prebuiltVoiceConfig":{"voiceName":"Kore"}}}},` +
			`"inputAudioTranscription":{},"model":"models/gemini-4-live","outputAudioTranscription":{},"sessionResumption":{},` +
			`"systemInstruction":{"parts":[{"text":"You are the front desk."}]}}}`
		if setup != want {
			t.Errorf("setup %s", setup)
		}
		send(ctx, conn, `{"setupComplete":{}}`)
		expect(t, ctx, conn, `{"realtimeInput":{"text":"The caller has just connected. Greet them by saying: Hi, how can I help?"}}`)
		expect(t, ctx, conn, `{"realtimeInput":{"audio":{"mimeType":"audio/pcm;rate=8000","data":"`+base64.StdEncoding.EncodeToString(caller)+`"}}}`)
		send(ctx, conn,
			`{"serverContent":{"inputTranscription":{"text":"what are"}}}`,
			`{"serverContent":{"inputTranscription":{"text":" your hours"}}}`,
			`{"serverContent":{"modelTurn":{"parts":[{"inlineData":{"mimeType":"audio/pcm;rate=24000","data":"`+speech+`"}}]}}}`,
			`{"serverContent":{"outputTranscription":{"text":"We are open"}}}`,
			`{"serverContent":{"interrupted":true}}`,
			`{"serverContent":{"inputTranscription":{"text":"thanks "}}}`,
			`{"serverContent":{"turnComplete":true}}`)
		_ = conn.Close(websocket.StatusNormalClosure, "")
	})
	ev := newEvents()
	sess, err := g.Open(context.Background(), Options{Model: "gemini-4-live", Voice: "Kore", Language: "en-IN",
		Instructions: "You are the front desk.", Greeting: "Hi, how can I help?"}, ev.Events())
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Send(caller); err != nil {
		t.Fatal(err)
	}
	if err := ev.waitEnd(t); err != nil {
		t.Fatalf("a normal close is no failure: %v", err)
	}
	want := []string{"audio [6 30]", "caller: what are your hours", "interrupted", "agent: We are open", "caller: thanks"}
	if got := ev.get(); !slices.Equal(got, want) {
		t.Fatalf("events:\n%s", strings.Join(got, "\n"))
	}
	if err := sess.Send(caller); err != nil {
		t.Fatalf("audio after the end is dropped: %v", err)
	}
}

func TestGeminiDefaults(t *testing.T) {
	g := liveServer(t, func(ctx context.Context, _ int, conn *websocket.Conn, setup string) {
		if !strings.Contains(setup, `"model":"models/gemini-live-test"`) || !strings.Contains(setup, `"voiceName":"Zephyr"`) ||
			strings.Contains(setup, "languageCode") || strings.Contains(setup, "systemInstruction") {
			t.Errorf("setup %s", setup)
		}
		send(ctx, conn, `{"setupComplete":{}}`)
		_ = conn.Close(websocket.StatusNormalClosure, "")
	})
	g.Model = "gemini-live-test"
	ev := newEvents()
	if _, err := g.Open(context.Background(), Options{}, ev.Events()); err != nil {
		t.Fatal(err)
	}
	ev.waitEnd(t)
}

func TestGeminiSetupRefused(t *testing.T) {
	g := liveServer(t, func(_ context.Context, _ int, conn *websocket.Conn, _ string) {
		_ = conn.Close(websocket.StatusPolicyViolation, "models/nope is not found")
	})
	_, err := g.Open(context.Background(), Options{Model: "nope"}, newEvents().Events())
	if err == nil || !strings.Contains(err.Error(), "models/nope is not found") {
		t.Fatalf("the refusal must say why: %v", err)
	}
	g.Key = "wrong"
	if _, err := g.Open(context.Background(), Options{}, newEvents().Events()); err == nil {
		t.Fatal("a bad key must fail")
	}
}

func TestGeminiResumesOnGoAway(t *testing.T) {
	caller := pcm16(5, 5)
	g := liveServer(t, func(ctx context.Context, n int, conn *websocket.Conn, setup string) {
		switch n {
		case 1:
			if !strings.Contains(setup, `"sessionResumption":{}`) {
				t.Errorf("first setup %s", setup)
			}
			send(ctx, conn, `{"setupComplete":{}}`,
				`{"sessionResumptionUpdate":{"newHandle":"h1","resumable":true}}`,
				`{"goAway":{"timeLeft":"10s"}}`,
				`{"serverContent":{"outputTranscription":{"text":"Goodbye for now."}}}`,
				`{"serverContent":{"turnComplete":true}}`)
			for {
				if _, _, err := conn.Read(ctx); err != nil {
					return
				}
			}
		case 2:
			if !strings.Contains(setup, `"sessionResumption":{"handle":"h1"}`) {
				t.Errorf("resumed setup %s", setup)
			}
			send(ctx, conn, `{"setupComplete":{}}`, `{"serverContent":{"inputTranscription":{"text":"still there?"}}}`,
				`{"serverContent":{"turnComplete":true}}`)
			expect(t, ctx, conn, `{"realtimeInput":{"audio":{"mimeType":"audio/pcm;rate=8000","data":"`+base64.StdEncoding.EncodeToString(caller)+`"}}}`)
			_ = conn.Close(websocket.StatusNormalClosure, "")
		default:
			t.Errorf("connection %d", n)
		}
	})
	ev := newEvents()
	sess, err := g.Open(context.Background(), Options{}, ev.Events())
	if err != nil {
		t.Fatal(err)
	}
	ev.waitFor(t, "caller: still there?")
	if err := sess.Send(caller); err != nil {
		t.Fatal(err)
	}
	if err := ev.waitEnd(t); err != nil {
		t.Fatal(err)
	}
	if got := ev.get(); !slices.Equal(got, []string{"agent: Goodbye for now.", "caller: still there?"}) {
		t.Fatalf("events %v", got)
	}
}

func TestGeminiClose(t *testing.T) {
	g := liveServer(t, func(ctx context.Context, _ int, conn *websocket.Conn, _ string) {
		send(ctx, conn, `{"setupComplete":{}}`,
			`{"serverContent":{"inputTranscription":{"text":"hello"}}}`,
			`{"serverContent":{"outputTranscription":{"text":"Hi there"}}}`)
		_, _, _ = conn.Read(ctx)
	})
	ev := newEvents()
	sess, err := g.Open(context.Background(), Options{}, ev.Events())
	if err != nil {
		t.Fatal(err)
	}
	ev.waitFor(t, "caller: hello")
	sess.Close()
	ev.waitFor(t, "agent: Hi there")
	select {
	case err := <-ev.end:
		t.Fatalf("a session we closed must not report an end: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
}
