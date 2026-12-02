// Package agent runs an AI voice agent on a live call: the caller's speech
// is recognised, the agent's model replies, and the reply is spoken back. A
// caller who speaks over a reply cuts it short. IVR calls speak on their
// FreeSWITCH channel; Twilio and Plivo streams speak in the agent's chosen
// provider voice, sent back on the stream.
package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync/atomic"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/llm"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/mediastream"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/stt"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/tts"
)

// pending is how many caller utterances wait while the agent is replying.
const pending = 8

var ErrNoAgent = errors.New("ai agent not found or disabled")

// Voice speaks on the call.
type Voice interface {
	Say(ctx context.Context, text string)
	// Interrupt stops whatever is playing.
	Interrupt(ctx context.Context)
}

type Profiles interface {
	Get(ctx context.Context, id uint) (*store.AgentProfile, error)
}

type Lines interface {
	Add(callID, speaker, text string)
}

type Taps interface {
	Attach(channel string, c mediastream.Consumer) (detach func())
	Open(ctx context.Context, s mediastream.Stream) (mediastream.Consumer, error)
}

type Runner struct {
	Profiles Profiles
	STT      stt.Config
	Keys     llm.Keys
	TTS      tts.Config
	Lines    Lines
	Taps     Taps
	Log      *slog.Logger
	// newSTT, newLLM and newTTS build the providers (replaced in tests).
	newSTT func(name string, cfg stt.Config) (stt.Provider, error)
	newLLM func(keys llm.Keys, o llm.Options) (llm.Responder, error)
	newTTS func(provider, voice, language string, cfg tts.Config) (tts.Synthesizer, error)
}

// Call is an IVR call an agent answers.
type Call struct {
	ID      string
	Channel string
	AgentID string
	Voice   Voice
	// Stream asks FreeSWITCH to stream the channel's audio in AI mode.
	Stream func(ctx context.Context) error
}

// Run holds an IVR call's conversation until ctx ends. It fails without
// saying anything when the agent is missing or its providers are not set up.
func (r *Runner) Run(ctx context.Context, c Call) error {
	conv, err := r.begin(ctx, c.ID, c.AgentID, func(*store.AgentProfile) (Voice, error) { return c.Voice, nil })
	if err != nil {
		return err
	}
	defer r.Taps.Attach(c.Channel, conv)()
	if err := c.Stream(ctx); err != nil {
		_ = conv.sess.Close()
		return fmt.Errorf("audio stream: %w", err)
	}
	conv.talk(ctx)
	return nil
}

// Open takes an AI-mode stream: the IVR agent waiting on its channel, else,
// for a two-way cloud stream, a new agent named by its agentId parameter.
func (r *Runner) Open(ctx context.Context, s mediastream.Stream) (mediastream.Consumer, error) {
	if c, err := r.Taps.Open(ctx, s); err == nil {
		return c, nil
	}
	if s.Out == nil {
		return nil, errors.New("no ai agent is waiting for this channel")
	}
	cctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	conv, err := r.begin(cctx, s.CallID, s.Params.Get("agentId"), func(p *store.AgentProfile) (Voice, error) {
		newTTS := r.newTTS
		if newTTS == nil {
			newTTS = tts.New
		}
		synth, err := newTTS(p.TtsProvider, p.TtsVoice, p.Language, r.TTS)
		if err != nil {
			return nil, err
		}
		return &streamVoice{out: s.Out, synth: synth, log: r.Log.With("call_id", s.CallID)}, nil
	})
	if err != nil {
		cancel()
		return nil, err
	}
	go conv.talk(cctx)
	return &streamCall{conversation: conv, cancel: cancel}, nil
}

// begin loads the agent, builds its providers and starts recognising the
// caller.
func (r *Runner) begin(ctx context.Context, callID, agentID string, voiceFor func(*store.AgentProfile) (Voice, error)) (*conversation, error) {
	id, err := strconv.ParseUint(agentID, 10, 0)
	if err != nil {
		return nil, fmt.Errorf("agent id %q: %w", agentID, ErrNoAgent)
	}
	p, err := r.Profiles.Get(ctx, uint(id))
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, ErrNoAgent
	}
	newSTT, newLLM := r.newSTT, r.newLLM
	if newSTT == nil {
		newSTT = stt.New
	}
	if newLLM == nil {
		newLLM = llm.New
	}
	recognizer, err := newSTT(p.SttProvider, r.STT)
	if err != nil {
		return nil, err
	}
	responder, err := newLLM(r.Keys, llm.Options{Provider: p.LlmProvider, Model: p.LlmModel, SystemPrompt: p.SystemPrompt, Temperature: p.Temperature})
	if err != nil {
		return nil, err
	}
	voice, err := voiceFor(p)
	if err != nil {
		return nil, err
	}
	c := &conversation{r: r, callID: callID, profile: p, responder: responder, voice: voice,
		heard: make(chan string, pending), log: r.Log.With("call_id", callID, "agent", p.ID)}
	c.sess, err = recognizer.Open(ctx, p.Language, func(text string) {
		voice.Interrupt(ctx)
		select {
		case c.heard <- text:
		default:
			c.log.Warn("ai agent busy: caller utterance dropped")
		}
	})
	if err != nil {
		return nil, fmt.Errorf("speech-to-text: %w", err)
	}
	return c, nil
}

// conversation is one call's exchange with an agent; it receives the
// caller's audio.
type conversation struct {
	r         *Runner
	callID    string
	profile   *store.AgentProfile
	responder llm.Responder
	voice     Voice
	sess      stt.Session
	heard     chan string
	failed    atomic.Bool
	log       *slog.Logger
}

// talk greets the caller and answers each utterance until ctx ends.
func (c *conversation) talk(ctx context.Context) {
	defer c.sess.Close()
	p := c.profile
	c.log.Info("ai agent answering", "name", p.Name, "stt", p.SttProvider, "llm", p.LlmProvider, "model", p.LlmModel)
	if p.Greeting != "" {
		c.say(ctx, p.Greeting)
	}
	for {
		select {
		case <-ctx.Done():
			c.log.Info("ai agent call ended")
			return
		case text := <-c.heard:
			c.r.Lines.Add(c.callID, mediastream.Caller, text)
			reply, err := c.responder.Respond(ctx, text)
			if err != nil {
				if ctx.Err() == nil {
					c.log.Warn("ai agent reply failed", "err", err)
				}
				continue
			}
			if reply != "" {
				c.say(ctx, reply)
			}
		}
	}
}

func (c *conversation) say(ctx context.Context, text string) {
	c.r.Lines.Add(c.callID, mediastream.Agent, text)
	c.voice.Say(ctx, text)
}

func (c *conversation) Audio(pcm []byte) {
	if c.failed.Load() {
		return
	}
	if err := c.sess.Send(pcm); err != nil {
		c.failed.Store(true)
		c.log.Warn("speech-to-text stopped", "err", err)
	}
}

func (c *conversation) Close() {}

// streamCall ends a cloud stream's conversation when the stream ends.
type streamCall struct {
	*conversation
	cancel context.CancelFunc
}

func (s *streamCall) Close() { s.cancel() }
