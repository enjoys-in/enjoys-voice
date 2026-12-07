package main

import (
	"context"
	"log"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/queues"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/rooms"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/signal"
	"github.com/enjoys-in/enjoys-voice/api/internal/token"
)

// signalPath is the browser signaling WebSocket (the web app's SIGNAL_URL).
const signalPath = "/api/g/signal"

// signalDeps is what the signaling socket reads from the rest of the API.
type signalDeps struct {
	db     *gorm.DB
	tokens *token.Manager
	users  signal.Users
	calls  signal.Calls
	audit  signal.Audit
	valkey cache.Cache
}

// mountSignal serves the signaling WebSocket and starts relaying its Valkey
// feeds for the life of the process. Conferences need GO_ENGINE_URL and
// INTERNAL_API_KEY (the engine runs the FreeSWITCH side); queues come from
// the database.
func mountSignal(r *gin.Engine, cfg *config.Config, d signalDeps) {
	rdb := newPubSubClient(cfg)
	logger := slog.Default()
	queueCatalog := queues.NewCatalog(store.NewQueues(d.db), d.valkey, logger)
	go queueCatalog.Run(context.Background())
	deps := signal.Deps{
		Tokens:        d.tokens,
		Users:         d.users,
		Registrations: store.NewRegistrations(d.valkey),
		Calls:         d.calls,
		Audit:         d.audit,
		Rooms:         rooms.NewStore(rdb, rooms.Config{}),
		Queues: queues.NewAgents(acd.NewStore(rdb), queueCatalog, store.NewRegistrations(d.valkey), logger).
			WithNames(store.NewUserDirectory(d.db)),
		PubSub: rdb,
		Log:    logger,
	}
	if engineURL := strings.TrimSpace(os.Getenv("GO_ENGINE_URL")); engineURL != "" && cfg.InternalAPIKey != "" {
		deps.ConfMedia = &signal.EngineControl{BaseURL: engineURL, Key: cfg.InternalAPIKey}
	}
	srv := signal.New(signal.ConfigFromEnv(cfg.Sip.SipWsURL(), cfg.AdminExtensions), deps)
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
