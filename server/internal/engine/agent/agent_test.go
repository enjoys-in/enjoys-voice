package agent

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/agent/realtime"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/llm"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/mediastream"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/stt"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/tts"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

type profiles map[uint]*store.AgentProfile

func (p profiles) Get(_ context.Context, id uint) (*store.AgentProfile, error) { return p[id], nil }

type record struct {
	mu  sync.Mutex
	log []string
}

func (r *record) add(s string) {
	r.mu.Lock()
	r.log = append(r.log, s)
	r.mu.Unlock()
}

func (r *record) get() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.log...)
}

type voice struct{ *record }

func (v voice) Say(_ context.Context, text string) { v.add("say " + text) }
func (v voice) Interrupt(context.Context)          { v.add("interrupt") }

type lines struct{ *record }

func (l lines) Add(callID, speaker, text string) { l.add(callID + " " + speaker + ": " + text) }

// fakeSTT hears "what are your hours" on the third frame.
type fakeSTT struct {
	lang    string
	onFinal func(string)
	frames  int
	closed  bool
}

func (f *fakeSTT) Open(_ context.Context, lang string, onFinal func(string)) (stt.Session, error) {
	f.lang, f.onFinal = lang, onFinal
	return f, nil
}

func (f *fakeSTT) Send([]byte) error {
	f.frames++
	if f.frames == 3 {
		f.onFinal("what are your hours")
	}
	return nil
}

func (f *fakeSTT) Close() error { f.closed = true; return nil }

type fakeLLM struct{ opts llm.Options }

func (f *fakeLLM) Respond(_ context.Context, text string) (string, error) {
	return "We are open nine to five.", nil
}

func runner(rec *record, asr *fakeSTT, model *fakeLLM, taps *mediastream.Taps) *Runner {
	return &Runner{
		Profiles: profiles{
			4: {ID: 4, Name: "Front desk", Greeting: "Hi, how can I help?", Language: "en-IN", Mode: models.AiAgentPipeline,
				SttProvider: "deepgram", LlmProvider: "openai", LlmModel: "gpt-4o-mini"},
			5: {ID: 5, Name: "Concierge", Greeting: "Hello!", Language: "hi", Mode: models.AiAgentRealtime, SystemPrompt: "Be brief.",
				RealtimeProvider: "gemini", RealtimeModel: "gemini-4-live", RealtimeVoice: "Kore"},
		},
		Lines:  lines{rec},
		Taps:   taps,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		newSTT: func(string, stt.Config) (stt.Provider, error) { return asr, nil },
		newLLM: func(_ llm.Keys, o llm.Options) (llm.Responder, error) {
			model.opts = o
			return model, nil
		},
	}
}

func TestConversation(t *testing.T) {
	rec, asr, model, taps := &record{}, &fakeSTT{}, &fakeLLM{}, &mediastream.Taps{}
	r := runner(rec, asr, model, taps)
	ctx, hangup := context.WithCancel(context.Background())

	var consumer mediastream.Consumer
	done := make(chan error, 1)
	go func() {
		done <- r.Run(ctx, Call{ID: "call-1", Channel: "chan-1", AgentID: "4", Voice: voice{rec},
			Stream: func(ctx context.Context) error {
				var err error
				consumer, err = taps.Open(ctx, mediastream.Stream{UUID: "chan-1"})
				return err
			}})
	}()

	waitFor(t, func() bool { return len(rec.get()) >= 2 })
	for range 3 {
		consumer.Audio(make([]byte, 320))
	}
	waitFor(t, func() bool { return len(rec.get()) >= 6 })
	hangup()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	want := []string{
		"call-1 agent: Hi, how can I help?",
		"say Hi, how can I help?",
		"interrupt",
		"call-1 caller: what are your hours",
		"call-1 agent: We are open nine to five.",
		"say We are open nine to five.",
	}
	if got := rec.get(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("conversation:\n%s", strings.Join(got, "\n"))
	}
	if asr.lang != "en-IN" || !asr.closed || model.opts.Model != "gpt-4o-mini" {
		t.Fatalf("lang %q closed %v model %+v", asr.lang, asr.closed, model.opts)
	}
	if _, err := taps.Open(context.Background(), mediastream.Stream{UUID: "chan-1"}); err == nil {
		t.Fatal("the channel must be detached after the call")
	}
}

func TestRunFailsBeforeSpeaking(t *testing.T) {
	rec := &record{}
	r := runner(rec, &fakeSTT{}, &fakeLLM{}, &mediastream.Taps{})
	call := Call{ID: "c", Channel: "ch", Voice: voice{rec}, Stream: func(context.Context) error { return nil }}

	call.AgentID = "99"
	if err := r.Run(context.Background(), call); !errors.Is(err, ErrNoAgent) {
		t.Fatalf("missing agent: %v", err)
	}
	call.AgentID = "front-desk"
	if err := r.Run(context.Background(), call); !errors.Is(err, ErrNoAgent) {
		t.Fatalf("bad id: %v", err)
	}

	call.AgentID = "4"
	r.newLLM = func(llm.Keys, llm.Options) (llm.Responder, error) { return nil, llm.ErrNotConfigured }
	if err := r.Run(context.Background(), call); !errors.Is(err, llm.ErrNotConfigured) {
		t.Fatalf("no llm key: %v", err)
	}

	r = runner(rec, &fakeSTT{}, &fakeLLM{}, &mediastream.Taps{})
	call.Stream = func(context.Context) error { return errors.New("-ERR no such channel") }
	if err := r.Run(context.Background(), call); err == nil || !strings.Contains(err.Error(), "audio stream") {
		t.Fatalf("stream failure: %v", err)
	}
	if len(rec.get()) != 0 {
		t.Fatalf("nothing may be said when the agent cannot start: %v", rec.get())
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for range 100 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met")
}

type streamOut struct {
	mu      sync.Mutex
	plays   []int
	clear   int
	hangups int
}

func (o *streamOut) Play(pcm []byte) error {
	o.mu.Lock()
	o.plays = append(o.plays, len(pcm))
	o.mu.Unlock()
	return nil
}

func (o *streamOut) Clear() error {
	o.mu.Lock()
	o.clear++
	o.mu.Unlock()
	return nil
}

func (o *streamOut) Hangup() {
	o.mu.Lock()
	o.hangups++
	o.mu.Unlock()
}

func (o *streamOut) snapshot() ([]int, int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]int(nil), o.plays...), o.clear
}

type fakeTTS struct{ said []string }

func (f *fakeTTS) Synthesize(_ context.Context, text string) ([]byte, error) {
	f.said = append(f.said, text)
	return make([]byte, 8000), nil
}

func TestCloudStream(t *testing.T) {
	rec, asr, model := &record{}, &fakeSTT{}, &fakeLLM{}
	r := runner(rec, asr, model, &mediastream.Taps{})
	voice := &fakeTTS{}
	var ttsArgs string
	r.newTTS = func(provider, v, lang string, _ tts.Config) (tts.Synthesizer, error) {
		ttsArgs = provider + "|" + v + "|" + lang
		return voice, nil
	}
	r.Profiles.(profiles)[4].TtsProvider, r.Profiles.(profiles)[4].TtsVoice = "sarvam", "anushka"

	out := &streamOut{}
	c, err := r.Open(context.Background(), mediastream.Stream{Provider: mediastream.Twilio, UUID: "MZ1", CallID: "CA1",
		Params: url.Values{"agentId": {"4"}}, Out: out})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { p, _ := out.snapshot(); return len(p) == 3 })
	if p, _ := out.snapshot(); p[0] != 3200 || p[1] != 3200 || p[2] != 1600 {
		t.Fatalf("the greeting must go out in 200 ms chunks: %v", p)
	}
	for range 3 {
		c.Audio(make([]byte, 320))
	}
	waitFor(t, func() bool { p, _ := out.snapshot(); return len(p) == 6 })
	if _, cleared := out.snapshot(); cleared != 1 {
		t.Fatalf("barge-in must clear queued speech: %d", cleared)
	}
	c.Close()
	waitFor(t, func() bool { return asr.closed })
	if ttsArgs != "sarvam|anushka|en-IN" || strings.Join(voice.said, "|") != "Hi, how can I help?|We are open nine to five." {
		t.Fatalf("tts %s said %v", ttsArgs, voice.said)
	}
	if got := rec.get(); len(got) != 3 || got[1] != "CA1 caller: what are your hours" {
		t.Fatalf("transcript %v", got)
	}

	if _, err := r.Open(context.Background(), mediastream.Stream{UUID: "chan-x", Params: url.Values{"agentId": {"4"}}}); err == nil {
		t.Fatal("a one-way stream with nobody waiting is refused")
	}
}

// fakeRealtime is a speech-to-speech model the test speaks for.
type fakeRealtime struct {
	opts   realtime.Options
	ev     realtime.Events
	heard  int
	closed bool
}

func (f *fakeRealtime) Open(_ context.Context, o realtime.Options, ev realtime.Events) (realtime.Session, error) {
	f.opts, f.ev = o, ev
	return f, nil
}

func (f *fakeRealtime) Send(pcm []byte) error { f.heard += len(pcm); return nil }
func (f *fakeRealtime) Close() error          { f.closed = true; return nil }

func TestRealtimeStream(t *testing.T) {
	rec := &record{}
	r := runner(rec, &fakeSTT{}, &fakeLLM{}, &mediastream.Taps{})
	r.newSTT = func(string, stt.Config) (stt.Provider, error) {
		return nil, errors.New("realtime agents need no speech-to-text")
	}
	model := &fakeRealtime{}
	var provider string
	r.newRealtime = func(name string, _ realtime.Config) (realtime.Provider, error) {
		provider = name
		return model, nil
	}

	out := &streamOut{}
	c, err := r.Open(context.Background(), mediastream.Stream{Provider: mediastream.Twilio, UUID: "MZ2", CallID: "CA2",
		Params: url.Values{"agentId": {"5"}}, Out: out})
	if err != nil {
		t.Fatal(err)
	}
	want := realtime.Options{Model: "gemini-4-live", Voice: "Kore", Language: "hi", Instructions: "Be brief.", Greeting: "Hello!"}
	if provider != "gemini" || model.opts != want {
		t.Fatalf("provider %q options %+v", provider, model.opts)
	}

	for range 3 {
		c.Audio(make([]byte, 320))
	}
	model.ev.Audio(make([]byte, 8000))
	model.ev.Caller("what are your hours")
	model.ev.Agent("We are open nine to five.")
	model.ev.Interrupted()
	if plays, cleared := out.snapshot(); model.heard != 960 || !slices.Equal(plays, []int{3200, 3200, 1600}) || cleared != 1 {
		t.Fatalf("heard %d, played %v, cleared %d", model.heard, plays, cleared)
	}
	if got := rec.get(); strings.Join(got, "\n") != "CA2 caller: what are your hours\nCA2 agent: We are open nine to five." {
		t.Fatalf("transcript %v", got)
	}

	model.ev.End(nil)
	if out.hangups != 1 {
		t.Fatal("the call hangs up when the model ends the session")
	}
	c.Close()
	if !model.closed {
		t.Fatal("the session closes with the stream")
	}

	r.newRealtime = nil
	if _, err := r.Open(context.Background(), mediastream.Stream{UUID: "MZ3", Params: url.Values{"agentId": {"5"}}, Out: out}); !errors.Is(err, realtime.ErrNotConfigured) {
		t.Fatalf("no gemini key: %v", err)
	}
}

func TestRealtimeNeedsTwoWay(t *testing.T) {
	rec := &record{}
	r := runner(rec, &fakeSTT{}, &fakeLLM{}, &mediastream.Taps{})
	streamed := false
	err := r.Run(context.Background(), Call{ID: "c", Channel: "ch", AgentID: "5", Voice: voice{rec},
		Stream: func(context.Context) error { streamed = true; return nil }})
	if !errors.Is(err, ErrRealtimeNeedsTwoWay) || streamed || len(rec.get()) != 0 {
		t.Fatalf("a FreeSWITCH call must refuse a realtime agent up front: %v streamed %v said %v", err, streamed, rec.get())
	}
}
