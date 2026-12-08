package main

import (
	"log/slog"
	"net/http"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/agent"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/agent/realtime"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/llm"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/mediastream"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/stt"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/tts"
	"github.com/enjoys-in/enjoys-voice/api/internal/token"
)

// mediaPipeline is what call audio forked to the engine feeds: live
// transcription and AI voice agents.
type mediaPipeline struct {
	server *mediastream.Server
	bridge *mediastream.Bridge
	agents *agent.Runner
}

func newMediaPipeline(cfg config.EngineConfig, db *gorm.DB, rdb *redis.Client, tokens *token.Manager, log *slog.Logger) *mediaPipeline {
	ms := cfg.MediaStream
	log = log.With("component", "mediastream")
	sttCfg := stt.Config{
		VoskURL: ms.VoskURL, DeepgramKey: ms.DeepgramKey, DeepgramModel: ms.DeepgramModel,
		SpeechmaticsKey: ms.SpeechmaticsKey, SpeechmaticsURL: ms.SpeechmaticsURL,
		CartesiaKey: ms.CartesiaKey, CartesiaVersion: ms.CartesiaVersion, CartesiaModel: ms.CartesiaSTTModel,
	}
	lines := &mediastream.Lines{Store: store.NewTranscripts(db), RDB: rdb, Log: log}
	taps := &mediastream.Taps{}
	bridge := &mediastream.Bridge{Identify: loggedIn(tokens), AllowedOrigins: ms.AllowedOrigins, Log: log.With("component", "bridge")}
	agents := &agent.Runner{
		Profiles: store.NewAgents(db),
		STT:      sttCfg,
		Keys:     llm.Keys{OpenAI: ms.OpenAIKey, Gemini: ms.GeminiKey},
		TTS: tts.Config{DeepgramKey: ms.DeepgramKey, SarvamKey: ms.SarvamKey, SpeechmaticsKey: ms.SpeechmaticsKey,
			SpeechmaticsURL: ms.SpeechmaticsTTSURL, SpeechmaticsRate: ms.SpeechmaticsTTSRate,
			CartesiaKey: ms.CartesiaKey, CartesiaVersion: ms.CartesiaVersion, CartesiaModel: ms.CartesiaTTSModel},
		Realtime: realtime.Config{GeminiKey: ms.GeminiKey, GeminiModel: ms.GeminiLiveModel},
		Lines:    lines,
		Taps:     taps,
		Log:      log.With("component", "agent"),
	}
	handlers := map[string]mediastream.Handler{"log": &mediastream.Log{Log: log}, "ai": agents, "bridge": bridge}

	if recognizer, err := stt.New(ms.LiveSTT, sttCfg); err != nil {
		log.Warn("live transcription off", "err", err)
	} else {
		handlers["transcribe"] = &mediastream.Transcribe{STT: recognizer, Language: ms.LiveLanguage, Lines: lines, Log: log}
	}
	log.Info("media stream server on", "addr", ms.ListenAddr, "bridge", ms.BridgeAddr, "provider", ms.Provider, "live_stt", ms.LiveSTT)
	return &mediaPipeline{
		server: &mediastream.Server{Token: cfg.IVR.AIStreamToken, Handlers: handlers, Fallback: "log", Provider: ms.Provider, Log: log},
		bridge: bridge,
		agents: agents,
	}
}

// loggedIn identifies a browser by the access token cookie the API set at
// login.
func loggedIn(tokens *token.Manager) mediastream.Identity {
	return func(r *http.Request) (string, bool) {
		c, err := r.Cookie("token")
		if err != nil || c.Value == "" {
			return "", false
		}
		claims, err := tokens.Parse(c.Value)
		if err != nil || claims.Type != token.TypeAccess || claims.Extension == "" {
			return "", false
		}
		return claims.Extension, true
	}
}
