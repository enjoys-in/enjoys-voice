package main

import (
	"context"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/extension"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/schedule"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

const scheduleCacheTTL = 30 * time.Second

func newCallRouter(cfg config.EngineConfig, sec *sipSecurity, db *gorm.DB, valkey cache.Cache, log *slog.Logger,
	sip func() *drachtio.Client, media func() *mrf.MediaServer) *dispatch.Router {
	calls := store.NewCalls(db)
	users := store.NewUserDirectory(db)
	registrations := store.NewRegistrations(valkey)
	hours := schedule.New(service.NewScheduleService(repository.NewScheduleRepository(db)), scheduleCacheTTL)

	r := dispatch.New(dispatch.Deps{
		Plan:          dialplan.New(cfg.Routing.EmergencyNumbers, dialplan.ParsePeers(cfg.Routing.SipPeers)),
		Auth:          sec.auth,
		Guard:         sec.guard,
		Trunks:        dispatch.ParseSources(cfg.Routing.TrunkSources),
		Users:         users,
		Registrations: registrations,
		Flows:         store.NewFlows(db, valkey),
		Rules:         store.NewRoutingRules(db, cfg.Routing.RuleCacheTTL),
		Calls:         calls,
		Log:           log,
	})

	ivrSvc := newIVR(cfg, db, valkey, hours, log, media)
	r.Handle(dialplan.IVR, func(ctx context.Context, c *dispatch.Call, req *drachtio.Request, res *drachtio.Response) {
		ivrSvc.Answer(ctx, ivr.Call{ID: c.ID, Caller: c.Caller, Dialed: c.Dialed}, c.Route.Target, req, res)
	})

	ext := extension.New(extension.Deps{
		SIP:           sip,
		Media:         ivrSvc,
		Users:         users,
		Registrations: registrations,
		Profiles:      store.NewProfiles(db),
		Hours:         hours,
		Calls:         calls,
		RingTimeout:   cfg.Routing.RingTimeout,
		Log:           log,
	})
	r.Handle(dialplan.Internal, ext.Handle)
	r.Handle(dialplan.Voicemail, ext.HandleVoicemail)
	return r
}
