package main

import (
	"log/slog"
	"net/http"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/mediastream"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/stt"
)

// newMediaStream serves the call audio FreeSWITCH forks to the engine. A
// stream asks for live transcription or logging; anything else is logged.
func newMediaStream(cfg config.EngineConfig, db *gorm.DB, rdb *redis.Client, log *slog.Logger) http.Handler {
	ms := cfg.MediaStream
	log = log.With("component", "mediastream")
	handlers := map[string]mediastream.Handler{"log": &mediastream.Log{Log: log}}

	recognizer, err := stt.New(ms.LiveSTT, stt.Config{
		VoskURL: ms.VoskURL, DeepgramKey: ms.DeepgramKey, DeepgramModel: ms.DeepgramModel,
		SpeechmaticsKey: ms.SpeechmaticsKey, SpeechmaticsURL: ms.SpeechmaticsURL,
	})
	if err != nil {
		log.Warn("live transcription off", "err", err)
	} else {
		lines := &mediastream.Lines{Store: store.NewTranscripts(db), RDB: rdb, Log: log}
		handlers["transcribe"] = &mediastream.Transcribe{STT: recognizer, Language: ms.LiveLanguage, Lines: lines, Log: log}
	}
	log.Info("media stream server on", "addr", ms.ListenAddr, "live_stt", ms.LiveSTT)
	return &mediastream.Server{Token: cfg.IVR.AIStreamToken, Handlers: handlers, Fallback: "log", Log: log}
}
