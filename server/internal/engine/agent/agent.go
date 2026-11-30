// Package agent runs an AI voice agent on a live call: the caller's speech
// is recognised, the agent's model replies, and the reply is spoken back on
// the channel. A caller who speaks over a reply cuts it short.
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
)

// pending is how many caller utterances wait while the agent is replying.
const pending = 8

var ErrNoAgent = errors.New("ai agent not found or disabled")

// Voice speaks on the call's channel.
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
}

type Runner struct {
	Profiles Profiles
	STT      stt.Config
	Keys     llm.Keys
	Lines    Lines
	Taps     Taps
	Log      *slog.Logger
	// newSTT and newLLM build the providers (replaced in tests).
	newSTT func(name string, cfg stt.Config) (stt.Provider, error)
	newLLM func(keys llm.Keys, o llm.Options) (llm.Responder, error)
}

// Call is the call an agent answers.
type Call struct {
	ID      string
	Channel string
	AgentID string
	Voice   Voice
	// Stream asks FreeSWITCH to stream the channel's audio in AI mode.
	Stream func(ctx context.Context) error
}

// Run holds the conversation until ctx ends. It fails without saying
// anything when the agent is missing or its providers are not set up.
func (r *Runner) Run(ctx context.Context, c Call) error {
	id, err := strconv.ParseUint(c.AgentID, 10, 0)
	if err != nil {
		return fmt.Errorf("agent id %q: %w", c.AgentID, ErrNoAgent)
	}
	p, err := r.Profiles.Get(ctx, uint(id))
	if err != nil {
		return err
	}
	if p == nil {
		return ErrNoAgent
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
		return err
	}
	responder, err := newLLM(r.Keys, llm.Options{Provider: p.LlmProvider, Model: p.LlmModel, SystemPrompt: p.SystemPrompt, Temperature: p.Temperature})
	if err != nil {
		return err
	}
	log := r.Log.With("call_id", c.ID, "agent", p.ID)

	heard := make(chan string, pending)
	sess, err := recognizer.Open(ctx, p.Language, func(text string) {
		c.Voice.Interrupt(ctx)
		select {
		case heard <- text:
		default:
			log.Warn("ai agent busy: caller utterance dropped")
		}
	})
	if err != nil {
		return fmt.Errorf("speech-to-text: %w", err)
	}
	defer sess.Close()
	defer r.Taps.Attach(c.Channel, &listener{sess: sess, log: log})()
	if err := c.Stream(ctx); err != nil {
		return fmt.Errorf("audio stream: %w", err)
	}

	log.Info("ai agent answering", "name", p.Name, "stt", p.SttProvider, "llm", p.LlmProvider, "model", p.LlmModel)
	if p.Greeting != "" {
		r.say(ctx, c, p.Greeting)
	}
	for {
		select {
		case <-ctx.Done():
			log.Info("ai agent call ended")
			return nil
		case text := <-heard:
			r.Lines.Add(c.ID, mediastream.Caller, text)
			reply, err := responder.Respond(ctx, text)
			if err != nil {
				if ctx.Err() == nil {
					log.Warn("ai agent reply failed", "err", err)
				}
				continue
			}
			if reply != "" {
				r.say(ctx, c, reply)
			}
		}
	}
}

func (r *Runner) say(ctx context.Context, c Call, text string) {
	r.Lines.Add(c.ID, mediastream.Agent, text)
	c.Voice.Say(ctx, text)
}

// listener feeds the channel's audio to speech-to-text.
type listener struct {
	sess   stt.Session
	log    *slog.Logger
	failed atomic.Bool
}

func (l *listener) Audio(pcm []byte) {
	if l.failed.Load() {
		return
	}
	if err := l.sess.Send(pcm); err != nil {
		l.failed.Store(true)
		l.log.Warn("speech-to-text stopped", "err", err)
	}
}

func (l *listener) Close() {}
