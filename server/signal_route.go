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
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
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
	conf   conferences
}

// conferences is the API's side of conference rooms, shared by the
// signaling socket and the Conferences tab.
type conferences struct {
	rdb   *redis.Client
	rooms *rooms.Store
	media *signal.EngineControl
	svc   service.ConferenceService
}

// newConferences needs GO_ENGINE_URL and INTERNAL_API_KEY for controls (the
// engine runs the FreeSWITCH side).
func newConferences(cfg *config.Config, db *gorm.DB) conferences {
	c := conferences{rdb: newPubSubClient(cfg)}
	c.rooms = rooms.NewStore(c.rdb, rooms.Config{}).WithSchedules(rooms.DBSchedules{DB: db})
	var media service.ConferenceMedia
	if engineURL := strings.TrimSpace(os.Getenv("GO_ENGINE_URL")); engineURL != "" && cfg.InternalAPIKey != "" {
		c.media = &signal.EngineControl{BaseURL: engineURL, Key: cfg.InternalAPIKey}
		media = c.media
	}
	c.svc = service.NewConferenceService(db, c.rooms, media, cfg.ConferenceRecordingsDir)
	return c
}

// mountSignal serves the signaling WebSocket and starts relaying its Valkey
// feeds for the life of the process. Queues come from the database.
func mountSignal(r *gin.Engine, cfg *config.Config, d signalDeps) {
	rdb := d.conf.rdb
	logger := slog.Default()
	queueCatalog := queues.NewCatalog(store.NewQueues(d.db), d.valkey, logger)
	go queueCatalog.Run(context.Background())
	deps := signal.Deps{
		Tokens:        d.tokens,
		Users:         d.users,
		Registrations: store.NewRegistrations(d.valkey),
		Calls:         d.calls,
		Audit:         d.audit,
		Rooms:         d.conf.rooms,
		Recordings:    d.conf.svc,
		Queues: queues.NewAgents(acd.NewStore(rdb), queueCatalog, store.NewRegistrations(d.valkey), logger).
			WithNames(store.NewUserDirectory(d.db)),
		PubSub: rdb,
		Log:    logger,
	}
	if d.conf.media != nil {
		deps.ConfMedia = d.conf.media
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
