// Package pipeline runs an AI voice agent as a pipeline: the caller's speech
// is recognised, the agent's model replies in text and the reply is spoken
// back. A caller who speaks over a reply cuts it short.
package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/llm"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/mediastream"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/stt"
)

// pending is how many caller utterances wait while the agent is replying.
const pending = 8

// Voice speaks on the call.
type Voice interface {
	Say(ctx context.Context, text string)
	// Interrupt stops whatever is playing.
	Interrupt(ctx context.Context)
}

type Lines interface {
	Add(callID, speaker, text string)
}

// Agent is an agent's profile with the providers built for one call.
type Agent struct {
	Profile    *store.AgentProfile
	Recognizer stt.Provider
	Responder  llm.Responder
	Voice      Voice
}

// Conversation is one call's exchange with an agent; it receives the
// caller's audio.
type Conversation struct {
	callID string
	agent  Agent
	lines  Lines
	sess   stt.Session
	heard  chan string
	failed atomic.Bool
	log    *slog.Logger
}

// Start begins recognising the caller; Talk then holds the conversation.
func Start(ctx context.Context, callID string, a Agent, lines Lines, log *slog.Logger) (*Conversation, error) {
	c := &Conversation{callID: callID, agent: a, lines: lines, heard: make(chan string, pending), log: log}
	var err error
	c.sess, err = a.Recognizer.Open(ctx, a.Profile.Language, func(text string) {
		a.Voice.Interrupt(ctx)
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

// Talk greets the caller and answers each utterance until ctx ends.
func (c *Conversation) Talk(ctx context.Context) {
	defer c.sess.Close()
	p := c.agent.Profile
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
			c.lines.Add(c.callID, mediastream.Caller, text)
			reply, err := c.agent.Responder.Respond(ctx, text)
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

// Stop ends recognition for a conversation that will not talk.
func (c *Conversation) Stop() { _ = c.sess.Close() }

func (c *Conversation) say(ctx context.Context, text string) {
	c.lines.Add(c.callID, mediastream.Agent, text)
	c.agent.Voice.Say(ctx, text)
}

func (c *Conversation) Audio(pcm []byte) {
	if c.failed.Load() {
		return
	}
	if err := c.sess.Send(pcm); err != nil {
		c.failed.Store(true)
		c.log.Warn("speech-to-text stopped", "err", err)
	}
}

func (c *Conversation) Close() {}
