package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
)

// newPublisher connects the call-event publisher to the shared Valkey.
func newPublisher(cfg *config.Config, log *slog.Logger) *events.Publisher {
	opts := &redis.Options{Addr: cfg.ValkeyAddr, Username: cfg.ValkeyUser, Password: cfg.ValkeyPass, DB: cfg.ValkeyDB}
	if cfg.ValkeyURL != "" {
		parsed, err := redis.ParseURL(cfg.ValkeyURL)
		if err != nil {
			fatal(log, "valkey url", err)
		}
		opts = parsed
	}
	opts.PoolSize = 4
	client := redis.NewClient(opts)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		fatal(log, "connect valkey for events", err)
	}
	return events.NewPublisher(client, log)
}
