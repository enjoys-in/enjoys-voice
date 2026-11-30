package service

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/metrics"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
)

const engineTimeout = 3 * time.Second

type systemService struct {
	users     repository.UserRepository
	presence  *store.Registrations
	cache     cache.Cache
	engineURL string
	client    *http.Client
	cfg       *config.Config
}

func NewSystemService(users repository.UserRepository, c cache.Cache, cfg *config.Config) SystemService {
	return &systemService{
		users:     users,
		presence:  store.NewRegistrations(c),
		cache:     c,
		engineURL: cfg.EngineURL,
		client:    &http.Client{Timeout: engineTimeout},
		cfg:       cfg,
	}
}

func (s *systemService) Directory(ctx context.Context) ([]DirectoryEntry, error) {
	users, err := s.users.GetAll(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]DirectoryEntry, 0, len(users))
	for _, u := range users {
		online, _ := s.presence.Active(ctx, u.Extension)
		out = append(out, DirectoryEntry{Extension: u.Extension, Name: u.Name, Username: u.Username, Registered: online})
	}
	return out, nil
}

// Health asks the call engine how it is doing; an engine that cannot be
// reached reads as offline.
func (s *systemService) Health(ctx context.Context) SystemHealth {
	h := SystemHealth{Status: "offline", TrunkEnabled: s.cfg.Sip.TrunkEnabled}
	if s.engineURL == "" {
		return h
	}
	var health struct {
		Status     string `json:"status"`
		Drachtio   bool   `json:"drachtio"`
		FreeSwitch bool   `json:"freeswitch"`
	}
	if !s.engineJSON(ctx, "/healthz", &health) {
		return h
	}
	var m struct {
		UptimeSeconds float64 `json:"uptime_seconds"`
	}
	s.engineJSON(ctx, "/metrics", &m)
	h.Status, h.SipConnected, h.IvrActive, h.Uptime = health.Status, health.Drachtio, health.FreeSwitch, m.UptimeSeconds
	return h
}

// Metrics is the latest live-call snapshot the engines published, or zeros
// when no engine is running.
func (s *systemService) Metrics(ctx context.Context) (json.RawMessage, error) {
	raw, err := s.cache.Get(ctx, metrics.SnapshotKey)
	if err != nil {
		return nil, err
	}
	if raw != "" {
		return json.RawMessage(raw), nil
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return json.Marshal(metrics.Snapshot{Since: now, UpdatedAt: now})
}

func (s *systemService) Config() map[string]any {
	return map[string]any{
		"domain":     s.cfg.Sip.Domain,
		"sipWsPort":  s.cfg.Sip.SipWsPort,
		"wsPort":     s.cfg.Sip.WsPort,
		"ivrEnabled": s.cfg.IvrEnabled,
		"ivrEntry":   s.cfg.IvrEntry,
	}
}

// engineJSON GETs path from the engine. A draining or degraded engine
// answers 503 with a body, which still decodes.
func (s *systemService) engineJSON(ctx context.Context, path string, v any) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.engineURL+path, nil)
	if err != nil {
		return false
	}
	res, err := s.client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return json.NewDecoder(res.Body).Decode(v) == nil
}
