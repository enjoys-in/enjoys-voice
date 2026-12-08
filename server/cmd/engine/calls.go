package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/callback"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/confcontrol"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/extension"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivrcall"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/metrics"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/pstn"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/queues"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/rooms"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/schedule"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/teams"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/transfer"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/webhooks"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
	"github.com/enjoys-in/enjoys-voice/api/internal/uid"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

const scheduleCacheTTL = 30 * time.Second

func newCallRouter(cfg config.EngineConfig, sec *sipSecurity, db *gorm.DB, valkey cache.Cache, rdb *redis.Client, agents *queues.Agents,
	log *slog.Logger, e *engine.Engine) *dispatch.Router {
	sip, media := e.SIP, e.Media
	pub := events.NewPublisher(rdb, log)
	hooks := webhooks.New(store.NewWebhooks(db), rdb, cfg.Webhooks.AllowPrivate, log)
	calls := trackedCalls{store.NewCalls(db), metrics.New(rdb, log), hooks}
	users := store.NewUserDirectory(db)
	registrations := store.NewRegistrations(valkey)
	hours := schedule.New(service.NewScheduleService(repository.NewScheduleRepository(db)), scheduleCacheTTL)
	subscribers := store.NewSubscribers(db, cfg.Billing.CallerIDVerifyTTL)
	profiles := store.NewProfiles(db)
	plan := dialplan.New(cfg.Routing.EmergencyNumbers, dialplan.ParsePeers(cfg.Routing.SipPeers)).
		WithPark(cfg.Routing.ParkLot, cfg.Routing.ParkSlots)
	groups := store.NewRingGroups(db)

	r := dispatch.New(dispatch.Deps{
		Plan:          plan,
		Auth:          sec.auth,
		Guard:         sec.guard,
		Trunks:        dispatch.ParseSources(cfg.Routing.TrunkSources),
		Users:         users,
		Registrations: registrations,
		Flows:         store.NewFlows(db, valkey),
		Rules:         store.NewRoutingRules(db, cfg.Routing.RuleCacheTTL),
		Groups:        groups,
		Policy:        store.NewCallerPolicy(db),
		Hours:         hours,
		Inbound:       subscribers,
		Widgets:       sec.widgets,
		Calls:         calls,
		Routed:        func(callID string) { hooks.Fire(callID, webhooks.Routed) },
		Log:           log,
	})

	t := cfg.Trunk
	out := pstn.New(pstn.Deps{
		SIP: sip,
		Trunk: pstn.Trunk{Name: t.Name, Host: t.Host, Port: t.Port, Transport: t.Transport,
			Username: t.Username, Password: t.Password, CallerNumber: t.CallerNumber, Prefix: t.Prefix},
		Plan:          plan,
		Domain:        cfg.SIP.Realm,
		Billing:       pstn.Billing{Prepaid: cfg.Billing.Prepaid, BlockUnrated: cfg.Billing.BlockUnrated},
		Registrations: registrations,
		Subscribers:   subscribers,
		Rates:         store.NewRateBook(db, cfg.Billing.RatesTTL),
		Ledger:        store.NewLedger(db),
		Calls:         calls,
		Log:           log,
	})
	r.Handle(dialplan.External, out.Handle)
	r.Handle(dialplan.Emergency, out.HandleEmergency)
	r.Handle(dialplan.SipURI, out.HandlePeer)

	conferences := rooms.NewStore(rdb, rooms.Config{
		MaxMembers:     cfg.Conferences.MaxMembers,
		PINMaxFailures: cfg.Conferences.PINMaxFailures,
		PINLockout:     cfg.Conferences.PINLockout,
	}).WithSchedules(rooms.DBSchedules{DB: db})
	var ai ivrcall.AIAgents
	if cfg.IVR.AIStreamEnabled {
		mp := newMediaPipeline(cfg, db, rdb, sec.tokens, log)
		e.Listen(cfg.MediaStream.ListenAddr, mp.server)
		e.Listen(cfg.MediaStream.BridgeAddr, mp.bridge)
		ai = mp.agents
	}
	ivrSvc := newIVR(cfg, db, valkey, calls, hours, pub, agents, out, groups, conferences, ai, log, sip, media)
	transfers := transfer.New(transfer.Deps{
		SIP:         sip,
		Media:       media,
		Dest:        transferDest{router: r, registrations: registrations, ivr: ivrSvc},
		Trunk:       out,
		Calls:       calls,
		Events:      hookedEvents{pub, hooks},
		RingTimeout: cfg.Routing.RingTimeout,
		NewID:       uid.New,
		Log:         log,
	})
	ivrSvc.SetTransfers(transfers)
	if cfg.Routing.ParkLot > 0 && cfg.Routing.ParkSlots > 0 {
		park := transfers.EnablePark(rdb, cfg.Routing.ParkLot, cfg.Routing.ParkSlots, cfg.Routing.ParkTimeout, cfg.Queues.MOH)
		r.Handle(dialplan.Park, park.Pickup)
	}
	r.Handle(dialplan.IVR, func(ctx context.Context, c *dispatch.Call, req *drachtio.Request, res *drachtio.Response) {
		ivrSvc.Answer(ctx, ivr.Call{ID: c.ID, Caller: c.Caller, CallerName: c.CallerName, Dialed: c.Dialed}, c.Route.Target, req, res)
	})
	r.Handle(dialplan.RingGroup, func(ctx context.Context, c *dispatch.Call, req *drachtio.Request, res *drachtio.Response) {
		status := ""
		g, err := groups.Get(ctx, c.Route.Target)
		if err == nil && g != nil {
			status = ivrSvc.RingGroup(ctx, ivr.Call{ID: c.ID, Caller: c.Caller, CallerName: c.CallerName, Dialed: c.Dialed}, *g, c.FromTrunk, req, res)
		}
		if status == "" {
			log.Info("ring group unavailable", "call_id", c.ID, "ring_group", c.Route.Target, "err", err)
			if !res.Finished() {
				_ = res.Send(480, "", nil)
			}
			status = "missed"
		}
		ectx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := calls.End(ectx, c.ID, status, time.Now()); err != nil {
			log.Warn("call log failed", "call_id", c.ID, "err", err)
		}
	})
	if cfg.Conferences.Enabled {
		cr := &rooms.Route{Store: conferences, Media: ivrSvc, Calls: calls, Log: log}
		r.Handle(dialplan.Conference, cr.Handle)
		ctl := &confcontrol.Handler{Key: cfg.InternalKey, Media: media, RecordingsDir: cfg.Conferences.RecordingsDir, Log: log}
		if t.Host != "" {
			ctl.Dialer = ivrSvc
		}
		e.HandleHTTP(confcontrol.Pattern, ctl.ServeHTTP)
	}
	e.HandleHTTP(callback.Pattern, (&callback.Handler{
		Key: cfg.InternalKey, TrunkEnabled: t.Host != "", Media: ivrSvc, Calls: calls, Start: e.Start, Log: log,
	}).ServeHTTP)
	tm := &teams.Route{Media: ivrSvc, TrunkEnabled: t.Host != "", DefaultDialIn: cfg.Teams.DefaultDialIn, Calls: calls, Log: log}
	r.Handle(dialplan.Teams, tm.Handle)

	ext := extension.New(extension.Deps{
		SIP:           sip,
		Media:         ivrSvc,
		Users:         users,
		Registrations: registrations,
		Profiles:      profiles,
		Hours:         hours,
		Mobiles:       mobiles{subscribers, out},
		Events:        hookedEvents{pub, hooks},
		Calls:         calls,
		RingTimeout:   cfg.Routing.RingTimeout,
		BlockedRing:   cfg.Routing.BlockedRing,
		Anchor:        internalAnchor(cfg, sip, media),
		Transfers:     transfers,
		Push:          newPusher(cfg.Push, db, log),
		PushAlways:    cfg.Push.Always,
		WakeWait:      cfg.Push.WakeWait,
		Log:           log,
	})
	r.Handle(dialplan.Internal, ext.Handle)
	r.Handle(dialplan.Voicemail, ext.HandleVoicemail)

	if cfg.Queues.Enabled {
		q := &queues.Route{Agents: agents, Media: ivrSvc, Hours: hours, Prompts: profiles, Calls: calls, Log: log}
		r.Handle(dialplan.Queue, q.Handle)
		go ivrSvc.RunCallbacks(context.Background(), e.Start)
	}
	return r
}

// mobiles rings a user's own number: looked up in the directory, dialled
// through the trunk.
type mobiles struct {
	*store.Subscribers
	*pstn.Service
}

// transferDest resolves and reaches transfer targets for transfer.Service.
type transferDest struct {
	router        *dispatch.Router
	registrations *store.Registrations
	ivr           *ivrcall.Service
}

func (d transferDest) Resolve(ctx context.Context, number string) (dialplan.Route, error) {
	return d.router.Resolve(ctx, number)
}

func (d transferDest) Contact(ctx context.Context, ext string) string {
	reg, err := d.registrations.Get(ctx, ext)
	if err != nil || reg == nil {
		return ""
	}
	return reg.Contact
}

func (d transferDest) HandOff(ctx context.Context, callID string, l *transfer.Leg, route dialplan.Route) (string, bool) {
	return d.ivr.HandOff(ctx, callID, l, route)
}
