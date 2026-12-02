package mediastream

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/stt"
)

// LinesChannel must match the API signaling server's ChannelTranscripts.
const LinesChannel = "voice:transcript-lines"

const lineWait = 5 * time.Second

// Speakers of a transcript line.
const (
	Caller = "caller"
	Agent  = "agent"
)

// Publisher is the Valkey client's publish.
type Publisher interface {
	Publish(ctx context.Context, channel string, message any) *redis.IntCmd
}

type TranscriptStore interface {
	Add(ctx context.Context, callID, speaker, text string) error
}

// Lines saves transcript lines and streams them to anyone watching the call.
type Lines struct {
	Store TranscriptStore
	RDB   Publisher
	Log   *slog.Logger
}

func (l *Lines) Add(callID, speaker, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), lineWait)
	defer cancel()
	if err := l.Store.Add(ctx, callID, speaker, text); err != nil {
		l.Log.Warn("transcript line not saved", "call_id", callID, "err", err)
	}
	b, _ := json.Marshal(map[string]string{
		"callId": callID, "speaker": speaker, "text": text, "createdAt": time.Now().UTC().Format(time.RFC3339Nano),
	})
	if err := l.RDB.Publish(ctx, LinesChannel, b).Err(); err != nil {
		l.Log.Warn("transcript line not published", "call_id", callID, "err", err)
	}
}

// Transcribe turns a stream's audio into live transcript lines.
type Transcribe struct {
	STT      stt.Provider
	Language string
	Lines    *Lines
	Log      *slog.Logger
}

func (t *Transcribe) Open(ctx context.Context, s Stream) (Consumer, error) {
	sess, err := t.STT.Open(ctx, t.Language, func(text string) { t.Lines.Add(s.CallID, Caller, text) })
	if err != nil {
		return nil, err
	}
	return &transcribing{sess: sess, log: t.Log.With("call_id", s.CallID)}, nil
}

type transcribing struct {
	sess   stt.Session
	log    *slog.Logger
	failed bool
}

func (c *transcribing) Audio(pcm []byte) {
	if c.failed {
		return
	}
	if err := c.sess.Send(pcm); err != nil {
		c.failed = true
		c.log.Warn("speech-to-text stopped", "err", err)
	}
}

func (c *transcribing) Close() { _ = c.sess.Close() }

// Log only counts a stream's audio, to check streaming works.
type Log struct {
	Log *slog.Logger
}

func (l *Log) Open(_ context.Context, s Stream) (Consumer, error) {
	return &counting{log: l.Log.With("call_id", s.CallID)}, nil
}

type counting struct {
	log    *slog.Logger
	frames atomic.Int64
	bytes  atomic.Int64
}

func (c *counting) Audio(pcm []byte) {
	c.frames.Add(1)
	c.bytes.Add(int64(len(pcm)))
}

func (c *counting) Close() {
	c.log.Info("media stream audio", "frames", c.frames.Load(), "bytes", c.bytes.Load())
}
