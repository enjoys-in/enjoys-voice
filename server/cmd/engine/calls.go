package main

import (
	"context"
	"log/slog"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

func newCallRouter(cfg config.EngineConfig, sec *sipSecurity, db *gorm.DB, valkey cache.Cache, log *slog.Logger, media func() *mrf.MediaServer) *dispatch.Router {
	calls := store.NewCalls(db)
	r := dispatch.New(dispatch.Deps{
		Plan:          dialplan.New(cfg.Routing.EmergencyNumbers, dialplan.ParsePeers(cfg.Routing.SipPeers)),
		Auth:          sec.auth,
		Guard:         sec.guard,
		Trunks:        dispatch.ParseSources(cfg.Routing.TrunkSources),
		Users:         store.NewUserDirectory(db),
		Registrations: store.NewRegistrations(valkey),
		Flows:         store.NewFlows(db, valkey),
		Rules:         store.NewRoutingRules(db, cfg.Routing.RuleCacheTTL),
		Calls:         calls,
		Log:           log,
	})

	ivrSvc := newIVR(cfg, db, valkey, log, media)
	r.Handle(dialplan.IVR, func(ctx context.Context, c *dispatch.Call, req *drachtio.Request, res *drachtio.Response) {
		ivrSvc.Answer(ctx, ivr.Call{ID: c.ID, Caller: c.Caller, Dialed: c.Dialed}, c.Route.Target, req, res)
	})
	return r
}
