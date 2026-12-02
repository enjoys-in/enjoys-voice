// Command engine is the Go call engine: it handles calls through
// drachtio-server and FreeSWITCH, separately from the HTTP API (main.go) so
// each can be scaled and deployed on its own. It shares the API's database
// and cache but never migrates the schema; the API owns migrations.
package main

import (
	"context"
	stdlog "log"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
)

func main() {
	envFile, envErr := loadEnvFile()
	cfg := config.Load()
	ecfg := config.LoadEngine()
	log := newLogger(ecfg)
	if envErr != nil {
		fatal(log, "read "+envFile, envErr)
	}
	if envFile != "" {
		log.Info("environment file loaded", "file", envFile)
	}

	db, err := gorm.Open(postgres.Open(cfg.DatabaseURL), &gorm.Config{Logger: logger.New(stdlog.New(os.Stderr, "", stdlog.LstdFlags), logger.Config{
		SlowThreshold:             200 * time.Millisecond,
		LogLevel:                  logger.Warn,
		IgnoreRecordNotFoundError: true,
	})})
	if err != nil {
		fatal(log, "connect database", err)
	}
	if sqlDB, err := db.DB(); err == nil {
		// The call path reads a little per call; keep the pool small so many
		// engine instances do not exhaust Postgres connections.
		sqlDB.SetMaxOpenConns(10)
		sqlDB.SetMaxIdleConns(5)
		sqlDB.SetConnMaxIdleTime(5 * time.Minute)
	}

	valkey, err := cache.NewValkeyCache(cfg.ValkeyURL, cfg.ValkeyAddr, cfg.ValkeyUser, cfg.ValkeyPass, cfg.ValkeyDB)
	if err != nil {
		fatal(log, "connect valkey", err)
	}

	e := engine.New(ecfg, engine.Deps{DB: db, Cache: valkey, Log: log})
	if ecfg.Registrar || ecfg.Invite {
		sec, err := newSIPSecurity(ecfg.SIP, cfg.JWTSecret, db, valkey, log)
		if err != nil {
			fatal(log, "sip security", err)
		}
		sec.widgets = dispatch.NewWidgetVerifier(cfg.JWTSecret, cfg.JWTIssuer)
		rdb := newValkeyClient(cfg, log)
		agents := newQueueAgents(ecfg, rdb, valkey, log)
		if ecfg.Registrar {
			e.Route("REGISTER", newRegistrar(sec, db, valkey, agents, log).Handle)
		}
		if ecfg.Invite {
			e.Route("INVITE", newCallRouter(ecfg, sec, db, valkey, rdb, agents, log, e).HandleInvite)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := e.Run(ctx); err != nil {
		fatal(log, "engine", err)
	}
}

func newLogger(cfg config.EngineConfig) *slog.Logger {
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		level = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{Level: level}
	if strings.EqualFold(cfg.LogFormat, "json") {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}

func fatal(log *slog.Logger, what string, err error) {
	log.Error("engine failed", "step", what, "err", err)
	os.Exit(1)
}
