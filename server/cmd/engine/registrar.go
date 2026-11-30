package main

import (
	"log/slog"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/queues"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/registrar"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/sipauth"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/sipsecret"
	"github.com/enjoys-in/enjoys-voice/api/internal/token"
)

// sipSecurity is shared by REGISTER and INVITE so a source banned on one is
// refused on both.
type sipSecurity struct {
	auth    *sipauth.Auth
	guard   *sipauth.Guard
	widgets *dispatch.WidgetVerifier
	// tokens reads the API's login tokens (browser bridge).
	tokens *token.Manager
}

func newSIPSecurity(cfg config.SIPConfig, jwtSecret string, db *gorm.DB, valkey cache.Cache, log *slog.Logger) (*sipSecurity, error) {
	sec := &sipSecurity{guard: sipauth.NewGuard(sipauth.GuardConfig{
		RateLimit:   cfg.RateLimit,
		RateWindow:  cfg.RateWindow,
		BanAfter:    cfg.BanAfter,
		BanWindow:   cfg.BanWindow,
		BanDuration: cfg.BanDuration,
		FirewallCmd: cfg.FirewallCmd,
		TrustedIPs:  cfg.TrustedIPs,
		Bans:        sipauth.NewCacheBans(valkey, log),
	}, log), tokens: token.NewManager(jwtSecret, "", 0, 0)}
	if !cfg.RequireAuth {
		log.Warn("SIP digest authentication is off: callers and registrations are not verified")
		return sec, nil
	}
	key := sipsecret.Key(cfg.SecretKey, jwtSecret)
	box, err := sipsecret.New(key)
	if err != nil {
		return nil, err
	}
	sec.auth = sipauth.New(cfg.Realm, key, store.NewSipPasswords(db, box))
	return sec, nil
}

func newRegistrar(sec *sipSecurity, db *gorm.DB, valkey cache.Cache, agents *queues.Agents, log *slog.Logger) *registrar.Registrar {
	r := registrar.New(store.NewUserDirectory(db), store.NewRegistrations(valkey), sec.auth, sec.guard, log)
	r.OnPresence(agents.PresenceChanged)
	return r
}
