package main

import (
	"log/slog"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/connector"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivrcall"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/prompt"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/schedule"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

const scheduleCacheTTL = 30 * time.Second

func newIVR(cfg config.EngineConfig, db *gorm.DB, valkey cache.Cache, log *slog.Logger, media func() *mrf.MediaServer) *ivrcall.Service {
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
	}, ivrcall.Deps{
		Media:      media,
		Flows:      store.NewFlows(db, valkey),
		Calls:      store.NewCalls(db),
		Voicemails: store.NewVoicemails(db, c.VoicemailFSDir),
		Users:      repository.NewUserRepository(db),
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
			Schedule:   schedule.New(service.NewScheduleService(repository.NewScheduleRepository(db)), scheduleCacheTTL),
			Meetings:   connector.NewMeetings(policy),
			SoundsPath: cfg.SoundsPath,
		},
		Log: log,
	})
}
