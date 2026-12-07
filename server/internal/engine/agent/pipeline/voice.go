package pipeline

import (
	"context"
	"log/slog"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/mediastream"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/tts"
)

// chunk is how much speech (200 ms of 8 kHz 16-bit audio) goes out per
// stream message.
const chunk = 3200

// streamVoice speaks on a Twilio or Plivo stream, which plays what it is
// sent in order and drops it on Clear.
type streamVoice struct {
	out   mediastream.Output
	synth tts.Synthesizer
	log   *slog.Logger
}

// NewStreamVoice speaks with synth on a two-way stream.
func NewStreamVoice(out mediastream.Output, synth tts.Synthesizer, log *slog.Logger) Voice {
	return &streamVoice{out: out, synth: synth, log: log}
}

func (v *streamVoice) Say(ctx context.Context, text string) {
	audio, err := v.synth.Synthesize(ctx, text)
	if err != nil {
		v.log.Warn("ai agent speech failed", "err", err)
		return
	}
	for len(audio) > 0 {
		n := min(chunk, len(audio))
		if err := v.out.Play(audio[:n]); err != nil {
			return
		}
		audio = audio[n:]
	}
}

func (v *streamVoice) Interrupt(context.Context) { _ = v.out.Clear() }
