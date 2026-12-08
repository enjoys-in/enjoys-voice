package main

import (
	"context"
	"log/slog"
	"path"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/connector"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivrcall"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/prompt"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/queues"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/rooms"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/schedule"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/transcribe"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

func newIVR(cfg config.EngineConfig, db *gorm.DB, valkey cache.Cache, calls ivrcall.Calls, hours *schedule.Hours, pub *events.Publisher, agents *queues.Agents,
	trunk ivrcall.Trunk, groups ivrcall.RingGroups, conferences *rooms.Store, ai ivrcall.AIAgents, log *slog.Logger, sip func() *drachtio.Client, media func() *mrf.MediaServer) *ivrcall.Service {
	c := cfg.IVR
	policy := connector.Policy{AllowPrivate: c.HTTPAllowPrivate, AllowedHosts: c.HTTPAllowedHosts, Timeout: c.HTTPTimeout}
	connectors := repository.NewConnectorRepository(db)
	voicemails := store.NewVoicemails(db, c.VoicemailFSDir)

	return ivrcall.New(ivrcall.Config{
		TTSEngine: c.TTSEngine,
		TTSVoice:  c.TTSVoice,
		Voicemail: ivrcall.VoicemailConfig{
			Enabled:    c.VoicemailEnabled,
			FSDir:      c.VoicemailFSDir,
			HostDir:    c.VoicemailHostDir,
			MaxSeconds: c.VoicemailMaxSeconds,
		},
		AIStream: ivrcall.StreamConfig{Enabled: c.AIStreamEnabled, Address: c.AIStreamAddress, Token: c.AIStreamToken,
			Fork: c.AudioFork, ForkMode: c.AudioForkMode},
		Queue: ivrcall.QueueConfig{
			MOH:         cfg.Queues.MOH,
			RingTimeout: cfg.Queues.RingTimeout,
			MaxWait:     cfg.Queues.MaxWait,
			Domain:      cfg.SIP.Realm,
		},
		Teams: ivrcall.TeamsConfig{DTMFDelay: cfg.Teams.DTMFDelay, JoinFail: cfg.Teams.JoinFail},
		Conference: ivrcall.ConferenceConfig{
			Profile:  cfg.Conferences.Profile,
			NamesDir: path.Join(cfg.Conferences.RecordingsDir, "conference", "names"),
			MOH:      cfg.Queues.MOH,
		},
	}, ivrcall.Deps{
		Media:       media,
		Flows:       store.NewFlows(db, valkey),
		Calls:       calls,
		Voicemails:  voicemails,
		Transcriber: newTranscriber(cfg, voicemails, valkey, pub, log),
		AI:          ai,
		Prompts: prompt.New(prompt.Config{
			Enabled:     c.TTSCacheEnabled,
			RenderURL:   c.TTSRenderURL,
			InternalKey: c.TTSInternalKey,
			Voice:       c.TTSCacheVoice,
			SoundsPath:  cfg.SoundsPath,
			Timeout:     c.TTSTimeout,
		}, valkey, log),
		Services: ivr.Services{
			Connectors:  connector.NewRunner(connectors.Get, log, connector.NewWebhook(policy), connector.NewEmail(policy.Timeout)),
			Schedule:    hours,
			Meetings:    connector.NewMeetings(policy),
			Conferences: guestRooms{conferences},
			SoundsPath:  cfg.SoundsPath,
		},
		Events:        pub,
		SIP:           sip,
		Agents:        agents,
		History:       store.NewQueueCalls(db),
		Registrations: store.NewRegistrations(valkey),
		Trunk:         trunk,
		Rooms:         conferences,
		Groups:        groups,
		Log:           log,
	})
}

// newTranscriber transcribes voicemails when a Whisper server is set.
func newTranscriber(cfg config.EngineConfig, voicemails *store.Voicemails, valkey cache.Cache, pub *events.Publisher, log *slog.Logger) ivrcall.Transcriber {
	t := cfg.Transcription
	tr := transcribe.New(transcribe.Config{URL: t.URL, Model: t.Model, Language: t.Language, Timeout: t.Timeout, HostDir: cfg.IVR.VoicemailHostDir},
		voicemails, valkey, pub, log)
	if tr == nil {
		return nil
	}
	log.Info("voicemail transcription on", "model", t.Model)
	return tr
}

// guestRooms admits IVR phone callers to conference rooms by id and PIN.
type guestRooms struct{ *rooms.Store }

func (g guestRooms) AdmitGuest(ctx context.Context, room, pin, caller string) (string, error) {
	a, err := g.Store.AdmitGuest(ctx, room, pin, caller)
	return string(a), err
}
