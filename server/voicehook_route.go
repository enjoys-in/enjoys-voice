package main

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/voicehook"
)

const (
	mediaPath    = "/api/g/media"
	ruleCacheTTL = 30 * time.Second
)

// mountVoiceHook answers cloud trunk voice webhooks when media streaming is
// on: point the Twilio number's Voice URL (or the Plivo answer URL) at
// <public base>/api/g/media/voice.
func mountVoiceHook(r *gin.Engine, cfg *config.Config, db *gorm.DB, valkey cache.Cache) {
	m := cfg.Media
	if !m.Enabled {
		return
	}
	log := slog.Default()
	hc := voicehook.Config{
		Provider: m.Provider, StreamURL: m.StreamURL, StreamToken: m.StreamToken, PublicURL: m.PublicURL,
		BasePath: mediaPath, Policy: voicehook.Policy{AI: m.AI, Voicemail: m.Voicemail},
		VoicemailMax: m.VoicemailMax, VoicemailDir: cfg.VoicemailDir,
		AuthToken: cfg.Twilio.AuthToken, AccountID: cfg.Twilio.AccountSID,
	}
	if m.Provider == "plivo" {
		hc.AuthToken, hc.AccountID = m.PlivoAuthToken, m.PlivoAuthID
	}
	if hc.AuthToken == "" {
		log.Warn("cloud voice webhook signatures are not checked: set the provider auth token")
	}
	lookup := voiceLookup{
		subscribers: store.NewSubscribers(db, cfg.CallerIDVerifyTTL),
		profiles:    store.NewProfiles(db),
		online:      store.NewRegistrations(valkey),
		rules:       store.NewRoutingRules(db, ruleCacheTTL),
		agents:      store.NewAgents(db),
	}
	h := voicehook.New(hc, lookup, store.NewVoicemails(db, cfg.VoicemailDir), events.NewPublisher(newPubSubClient(cfg), log), log)
	g := r.Group(mediaPath)
	g.POST("/voice", h.Voice)
	g.GET("/voice", h.Voice)
	g.POST("/voicemail-status", h.VoicemailStatus)
	g.GET("/bridge", h.BridgeTest)
}

// voiceLookup reads the routing decision's inputs from the shared stores.
type voiceLookup struct {
	subscribers *store.Subscribers
	profiles    *store.Profiles
	online      *store.Registrations
	rules       *store.RoutingRules
	agents      *store.Agents
}

func (l voiceLookup) InboundRoute(ctx context.Context, number string) (string, string, error) {
	return l.subscribers.InboundRoute(ctx, number)
}

func (l voiceLookup) Blocked(ctx context.Context, ext, number string) (bool, error) {
	return l.profiles.Blocked(ctx, ext, number)
}

func (l voiceLookup) Online(ctx context.Context, ext string) (bool, error) {
	if ext == "" {
		return false, nil
	}
	return l.online.Active(ctx, ext)
}

func (l voiceLookup) ForwardUnavailable(ctx context.Context, ext string) (string, error) {
	f, err := l.profiles.Forwarding(ctx, ext)
	return f.Unavailable, err
}

func (l voiceLookup) AgentFor(ctx context.Context, owner, number string) (string, error) {
	rules, err := l.rules.Match(ctx, number)
	if err != nil {
		return "", err
	}
	if len(rules) > 0 && rules[0].DestinationType == "ai_agent" && rules[0].DestinationValue != "" {
		return rules[0].DestinationValue, nil
	}
	id, err := l.agents.DefaultFor(ctx, owner)
	if err != nil || id == 0 {
		return "", err
	}
	return strconv.FormatUint(uint64(id), 10), nil
}
