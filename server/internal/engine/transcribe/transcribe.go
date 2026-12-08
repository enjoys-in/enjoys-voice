// Package transcribe turns saved voicemails into text in the background, one
// at a time so a burst of messages never competes with live calls for CPU.
package transcribe

import (
	"context"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
)

// Transcribed tells the mailbox owner's apps a transcript is ready.
const Transcribed = "voicemail_transcribed"

const (
	backlog   = 256
	sweepSize = 50
	sweepTick = 10 * time.Minute
	lockKey   = "voicemail:transcribing:"
	dbWait    = 5 * time.Second
)

type Store interface {
	PendingTranscripts(ctx context.Context, limit int) ([]int64, error)
	PendingTranscript(ctx context.Context, id int64) (mailbox, file string, ok bool, err error)
	SetTranscript(ctx context.Context, id int64, status, text string) error
}

// Locks keeps two engines from transcribing the same voicemail.
type Locks interface {
	IncrBy(ctx context.Context, key string, delta int64, ttl time.Duration) (int64, error)
	Del(ctx context.Context, keys ...string) error
}

type Notifier interface {
	Notify(ext, event string, data events.Data)
}

type Recognizer interface {
	Transcribe(ctx context.Context, file string) (string, error)
}

type Config struct {
	URL      string
	Model    string
	Language string
	Timeout  time.Duration
	// HostDir is where this process finds the voicemail files.
	HostDir string
}

type Transcriber struct {
	cfg    Config
	asr    Recognizer
	store  Store
	locks  Locks
	events Notifier
	log    *slog.Logger
	queue  chan int64
}

// New starts transcribing, picking up voicemails left pending, for the life
// of the process. It returns nil when no transcription server is set.
func New(cfg Config, st Store, locks Locks, ev Notifier, log *slog.Logger) *Transcriber {
	if cfg.URL == "" {
		return nil
	}
	asr := NewWhisper(cfg.URL, cfg.Model, cfg.Language, &http.Client{Timeout: cfg.Timeout})
	t := newTranscriber(cfg, asr, st, locks, ev, log)
	go t.run()
	return t
}

func newTranscriber(cfg Config, asr Recognizer, st Store, locks Locks, ev Notifier, log *slog.Logger) *Transcriber {
	return &Transcriber{cfg: cfg, asr: asr, store: st, locks: locks, events: ev,
		log: log.With("component", "transcribe"), queue: make(chan int64, backlog)}
}

// Queue asks for a voicemail to be transcribed. When the backlog is full it
// stays pending and the next sweep picks it up.
func (t *Transcriber) Queue(id int64) {
	select {
	case t.queue <- id:
	default:
	}
}

func (t *Transcriber) run() {
	t.sweep()
	tick := time.NewTicker(sweepTick)
	defer tick.Stop()
	for {
		select {
		case id := <-t.queue:
			t.process(id)
		case <-tick.C:
			t.sweep()
		}
	}
}

// sweep queues voicemails still pending, such as those a restart cut off.
func (t *Transcriber) sweep() {
	ctx, cancel := context.WithTimeout(context.Background(), dbWait)
	defer cancel()
	ids, err := t.store.PendingTranscripts(ctx, sweepSize)
	if err != nil {
		t.log.Warn("pending voicemails not loaded", "err", err)
		return
	}
	for _, id := range ids {
		t.Queue(id)
	}
}

func (t *Transcriber) process(id int64) {
	log := t.log.With("voicemail", id)
	ctx, cancel := context.WithTimeout(context.Background(), t.cfg.Timeout+time.Minute)
	defer cancel()

	key := lockKey + strconv.FormatInt(id, 10)
	n, err := t.locks.IncrBy(ctx, key, 1, t.cfg.Timeout+time.Minute)
	if err != nil || n != 1 {
		return
	}
	defer t.locks.Del(context.WithoutCancel(ctx), key)

	mailbox, file, ok, err := t.store.PendingTranscript(ctx, id)
	if err != nil {
		log.Warn("voicemail not loaded", "err", err)
		return
	}
	if !ok {
		return
	}
	text, err := t.asr.Transcribe(ctx, filepath.Join(t.cfg.HostDir, filepath.FromSlash(file)))
	if err != nil {
		log.Warn("transcription failed", "err", err)
		if err := t.store.SetTranscript(context.WithoutCancel(ctx), id, store.TranscriptFailed, ""); err != nil {
			log.Warn("transcript state not saved", "err", err)
		}
		return
	}
	if err := t.store.SetTranscript(context.WithoutCancel(ctx), id, store.TranscriptDone, text); err != nil {
		log.Warn("transcript not saved", "err", err)
		return
	}
	log.Info("voicemail transcribed", "chars", len(text))
	if t.events != nil {
		t.events.Notify(mailbox, Transcribed, events.Data{"id": strconv.FormatInt(id, 10)})
	}
}
