// Package agent puts an AI voice agent on a live call in the mode the agent
// picks: a pipeline (speech recognised, the model's text reply spoken back)
// or a realtime speech-to-speech session. IVR calls stream the caller's audio
// one way and speak on their FreeSWITCH channel, so they take pipeline agents
// only; Twilio and Plivo streams are two-way and take both.
package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/agent/pipeline"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/agent/realtime"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/llm"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/mediastream"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/stt"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/tts"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

var (
	ErrNoAgent = errors.New("ai agent not found or disabled")
	// ErrRealtimeNeedsTwoWay refuses a realtime agent on a call that cannot
	// carry the model's audio back, such as an IVR call on FreeSWITCH.
	ErrRealtimeNeedsTwoWay = errors.New("realtime ai agent needs a two-way audio stream")
)

// Voice speaks on the call.
type Voice = pipeline.Voice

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
	Realtime realtime.Config
	Lines    Lines
	Taps     Taps
	Log      *slog.Logger
	// newSTT, newLLM, newTTS and newRealtime build the providers (replaced in
	// tests).
	newSTT      func(name string, cfg stt.Config) (stt.Provider, error)
	newLLM      func(keys llm.Keys, o llm.Options) (llm.Responder, error)
	newTTS      func(provider, voice, language string, cfg tts.Config) (tts.Synthesizer, error)
	newRealtime func(name string, cfg realtime.Config) (realtime.Provider, error)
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
// saying anything when the agent is missing, its providers are not set up,
// or it is a realtime agent.
func (r *Runner) Run(ctx context.Context, c Call) error {
	p, err := r.profile(ctx, c.AgentID)
	if err != nil {
		return err
	}
	if p.Mode == models.AiAgentRealtime {
		return ErrRealtimeNeedsTwoWay
	}
	conv, err := r.startPipeline(ctx, c.ID, p, func() (Voice, error) { return c.Voice, nil })
	if err != nil {
		return err
	}
	defer r.Taps.Attach(c.Channel, conv)()
	if err := c.Stream(ctx); err != nil {
		conv.Stop()
		return fmt.Errorf("audio stream: %w", err)
	}
	conv.Talk(ctx)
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
	p, err := r.profile(ctx, s.Params.Get("agentId"))
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var c mediastream.Consumer
	if p.Mode == models.AiAgentRealtime {
		c, err = r.startRealtime(cctx, s, p)
	} else {
		c, err = r.streamPipeline(cctx, s, p)
	}
	if err != nil {
		cancel()
		return nil, err
	}
	return &streamCall{Consumer: c, cancel: cancel}, nil
}

// profile loads the enabled agent agentID names.
func (r *Runner) profile(ctx context.Context, agentID string) (*store.AgentProfile, error) {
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
	return p, nil
}

// startPipeline builds a pipeline agent's providers and starts recognising
// the caller.
func (r *Runner) startPipeline(ctx context.Context, callID string, p *store.AgentProfile, voice func() (Voice, error)) (*pipeline.Conversation, error) {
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
	v, err := voice()
	if err != nil {
		return nil, err
	}
	a := pipeline.Agent{Profile: p, Recognizer: recognizer, Responder: responder, Voice: v}
	return pipeline.Start(ctx, callID, a, r.Lines, r.Log.With("call_id", callID, "agent", p.ID))
}

// streamPipeline runs a pipeline agent on a two-way stream, speaking in the
// agent's chosen provider voice.
func (r *Runner) streamPipeline(ctx context.Context, s mediastream.Stream, p *store.AgentProfile) (mediastream.Consumer, error) {
	conv, err := r.startPipeline(ctx, s.CallID, p, func() (Voice, error) {
		newTTS := r.newTTS
		if newTTS == nil {
			newTTS = tts.New
		}
		synth, err := newTTS(p.TtsProvider, p.TtsVoice, p.Language, r.TTS)
		if err != nil {
			return nil, err
		}
		return pipeline.NewStreamVoice(s.Out, synth, r.Log.With("call_id", s.CallID)), nil
	})
	if err != nil {
		return nil, err
	}
	go conv.Talk(ctx)
	return conv, nil
}

// startRealtime runs a realtime agent on a two-way stream.
func (r *Runner) startRealtime(ctx context.Context, s mediastream.Stream, p *store.AgentProfile) (mediastream.Consumer, error) {
	newRealtime := r.newRealtime
	if newRealtime == nil {
		newRealtime = realtime.New
	}
	provider, err := newRealtime(p.RealtimeProvider, r.Realtime)
	if err != nil {
		return nil, err
	}
	log := r.Log.With("call_id", s.CallID, "agent", p.ID)
	log.Info("ai agent answering", "name", p.Name, "mode", p.Mode, "provider", p.RealtimeProvider, "model", p.RealtimeModel)
	o := realtime.Options{Model: p.RealtimeModel, Voice: p.RealtimeVoice, Language: p.Language,
		Instructions: p.SystemPrompt, Greeting: p.Greeting}
	return realtime.Start(ctx, s.CallID, provider, o, s.Out, r.Lines, log)
}

// streamCall ends a cloud stream's conversation when the stream ends.
type streamCall struct {
	mediastream.Consumer
	cancel context.CancelFunc
}

func (s *streamCall) Close() {
	s.Consumer.Close()
	s.cancel()
}
