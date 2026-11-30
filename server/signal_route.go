package main

import (
	"context"
	"log"
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/signal"
	"github.com/enjoys-in/enjoys-voice/api/internal/token"
)

// signalPath is the browser signaling WebSocket (the web app's SIGNAL_URL).
const signalPath = "/api/g/signal"

// mountSignal serves the signaling WebSocket and starts relaying its Valkey
// feeds for the life of the process.
func mountSignal(r *gin.Engine, cfg *config.Config, tm *token.Manager, users signal.Users, calls signal.Calls, audit signal.Audit, valkey cache.Cache) {
	srv := signal.New(signal.ConfigFromEnv(cfg.Sip.SipWsURL(), cfg.AdminExtensions), signal.Deps{
		Tokens:        tm,
		Users:         users,
		Registrations: store.NewRegistrations(valkey),
		Calls:         calls,
		Audit:         audit,
		PubSub:        newPubSubClient(cfg),
		Log:           slog.Default(),
	})
	go srv.Run(context.Background())
	r.GET(signalPath, srv.Handle)
}

func newPubSubClient(cfg *config.Config) *redis.Client {
	opts := &redis.Options{Addr: cfg.ValkeyAddr, Username: cfg.ValkeyUser, Password: cfg.ValkeyPass, DB: cfg.ValkeyDB}
	if cfg.ValkeyURL != "" {
		parsed, err := redis.ParseURL(cfg.ValkeyURL)
		if err != nil {
			log.Fatalf("Invalid VALKEY_URL: %v", err)
		}
		opts = parsed
	}
	client := redis.NewClient(opts)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		log.Fatalf("Failed to connect to Valkey for signaling: %v", err)
	}
	return client
}
