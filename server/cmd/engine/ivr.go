package main

import (
	"log/slog"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/connector"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivrcall"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/prompt"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/queues"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/schedule"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

func newIVR(cfg config.EngineConfig, db *gorm.DB, valkey cache.Cache, hours *schedule.Hours, pub *events.Publisher, agents *queues.Agents,
	trunk ivrcall.Trunk, log *slog.Logger, sip func() *drachtio.Client, media func() *mrf.MediaServer) *ivrcall.Service {
	c := cfg.IVR
	policy := connector.Policy{AllowPrivate: c.HTTPAllowPrivate, AllowedHosts: c.HTTPAllowedHosts, Timeout: c.HTTPTimeout}
	connectors := repository.NewConnectorRepository(db)

	return ivrcall.New(ivrcall.Config{
		TTSEngine: c.TTSEngine,
		TTSVoice:  c.TTSVoice,
		Voicemail: ivrcall.VoicemailConfig{
			Enabled:    c.VoicemailEnabled,
			FSDir:      c.VoicemailFSDir,
			HostDir:    c.VoicemailHostDir,
			MaxSeconds: c.VoicemailMaxSeconds,
		},
		AIStream: ivrcall.StreamConfig{Enabled: c.AIStreamEnabled, Address: c.AIStreamAddress, Token: c.AIStreamToken},
		Queue: ivrcall.QueueConfig{
			MOH:         cfg.Queues.MOH,
			RingTimeout: cfg.Queues.RingTimeout,
			MaxWait:     cfg.Queues.MaxWait,
			Domain:      cfg.SIP.Realm,
		},
		Teams: ivrcall.TeamsConfig{DTMFDelay: cfg.Teams.DTMFDelay, JoinFail: cfg.Teams.JoinFail},
	}, ivrcall.Deps{
		Media:      media,
		Flows:      store.NewFlows(db, valkey),
		Calls:      store.NewCalls(db),
		Voicemails: store.NewVoicemails(db, c.VoicemailFSDir),
		Prompts: prompt.New(prompt.Config{
			Enabled:     c.TTSCacheEnabled,
			RenderURL:   c.TTSRenderURL,
			InternalKey: c.TTSInternalKey,
			Voice:       c.TTSCacheVoice,
			SoundsPath:  cfg.SoundsPath,
			Timeout:     c.TTSTimeout,
		}, valkey, log),
		Services: ivr.Services{
			Connectors: connector.NewRunner(connectors.Get, log, connector.NewWebhook(policy), connector.NewEmail(policy.Timeout)),
			Schedule:   hours,
			Meetings:   connector.NewMeetings(policy),
			SoundsPath: cfg.SoundsPath,
		},
		Events: pub,
		SIP:    sip,
		Agents: agents,
		Trunk:  trunk,
		Log:    log,
	})
}
