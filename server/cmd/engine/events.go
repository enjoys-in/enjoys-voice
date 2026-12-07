package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/queues"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
)

// newValkeyClient is the engine's own connection to the shared Valkey, for
// pub/sub and the queue state scripts.
func newValkeyClient(cfg *config.Config, log *slog.Logger) *redis.Client {
	opts := &redis.Options{Addr: cfg.ValkeyAddr, Username: cfg.ValkeyUser, Password: cfg.ValkeyPass, DB: cfg.ValkeyDB}
	if cfg.ValkeyURL != "" {
		parsed, err := redis.ParseURL(cfg.ValkeyURL)
		if err != nil {
			fatal(log, "valkey url", err)
		}
		opts = parsed
	}
	opts.PoolSize = 8
	client := redis.NewClient(opts)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		fatal(log, "connect valkey", err)
	}
	return client
}

// newQueueAgents serves the call queues saved in the database, reloading
// them for the life of the process when they change.
func newQueueAgents(db *gorm.DB, rdb *redis.Client, valkey cache.Cache, log *slog.Logger) *queues.Agents {
	cat := queues.NewCatalog(store.NewQueues(db), valkey, log)
	go cat.Run(context.Background())
	return queues.NewAgents(acd.NewStore(rdb), cat, store.NewRegistrations(valkey), log)
}
