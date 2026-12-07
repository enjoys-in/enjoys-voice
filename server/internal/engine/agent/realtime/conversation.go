package realtime

import (
	"context"
	"log/slog"
	"sync/atomic"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/mediastream"
)

// chunk is how much speech (200 ms) goes out per stream message.
const chunk = Rate / 5 * 2

type Lines interface {
	Add(callID, speaker, text string)
}

// Conversation is one call's session on a two-way stream; it receives the
// caller's audio.
type Conversation struct {
	sess   Session
	warned atomic.Bool
	log    *slog.Logger
}

// Start opens a session that hears the caller and speaks on out until ctx
// ends or the stream closes. When the provider ends the session the call
// hangs up.
func Start(ctx context.Context, callID string, p Provider, o Options, out mediastream.Output, lines Lines, log *slog.Logger) (*Conversation, error) {
	sess, err := p.Open(ctx, o, Events{
		Audio: func(pcm []byte) {
			for len(pcm) > 0 {
				n := min(chunk, len(pcm))
				if out.Play(pcm[:n]) != nil {
					return
				}
				pcm = pcm[n:]
			}
		},
		Interrupted: func() { _ = out.Clear() },
		Caller:      func(text string) { lines.Add(callID, mediastream.Caller, text) },
		Agent:       func(text string) { lines.Add(callID, mediastream.Agent, text) },
		End: func(err error) {
			if err != nil {
				log.Warn("ai agent session failed", "err", err)
			} else {
				log.Info("ai agent session ended by provider")
			}
			out.Hangup()
		},
	})
	if err != nil {
		return nil, err
	}
	return &Conversation{sess: sess, log: log}, nil
}

func (c *Conversation) Audio(pcm []byte) {
	if err := c.sess.Send(pcm); err != nil && !c.warned.Swap(true) {
		c.log.Warn("ai agent audio not sent", "err", err)
	}
}

func (c *Conversation) Close() {
	_ = c.sess.Close()
	c.log.Info("ai agent call ended")
}
