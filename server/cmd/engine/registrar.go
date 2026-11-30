package main

import (
	"log/slog"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/registrar"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/sipsecret"
)

func newRegistrar(cfg config.EngineConfig, jwtSecret string, db *gorm.DB, valkey cache.Cache, log *slog.Logger) (*registrar.Registrar, error) {
	c := cfg.Registrar
	key := sipsecret.Key(c.SecretKey, jwtSecret)
	box, err := sipsecret.New(key)
	if err != nil {
		return nil, err
	}
	if !c.RequireAuth {
		log.Warn("SIP digest authentication is off: any client can register any extension")
	}
	guard := registrar.NewGuard(registrar.GuardConfig{
		RateLimit:   c.RateLimit,
		RateWindow:  c.RateWindow,
		BanAfter:    c.BanAfter,
		BanWindow:   c.BanWindow,
		BanDuration: c.BanDuration,
		FirewallCmd: c.FirewallCmd,
		TrustedIPs:  c.TrustedIPs,
	}, log)
	return registrar.New(
		registrar.Config{Realm: c.Realm, RequireAuth: c.RequireAuth, NonceKey: key},
		store.NewUserDirectory(db),
		store.NewSipPasswords(db, box),
		store.NewRegistrations(valkey),
		guard,
		log,
	), nil
}
