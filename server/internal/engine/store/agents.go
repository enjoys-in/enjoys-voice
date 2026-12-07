package store

import (
	"context"

	"gorm.io/gorm"
)

// AgentProfile is an enabled AI voice agent's configuration.
type AgentProfile struct {
	ID               uint
	Name             string
	Greeting         string
	Language         string
	Mode             string
	RealtimeProvider string
	RealtimeModel    string
	RealtimeVoice    string
	SttProvider      string
	LlmProvider      string
	LlmModel         string
	SystemPrompt     string
	Temperature      float64
	TtsProvider      string
	TtsVoice         string
}

type Agents struct {
	db *gorm.DB
}

func NewAgents(db *gorm.DB) *Agents { return &Agents{db: db} }

// Get returns the enabled agent with id, or nil.
func (a *Agents) Get(ctx context.Context, id uint) (*AgentProfile, error) {
	var p AgentProfile
	res := a.db.WithContext(ctx).Raw(`
		SELECT id, name, COALESCE(greeting, '') AS greeting, language,
		       COALESCE(mode, 'pipeline') AS mode, COALESCE(realtime_provider, '') AS realtime_provider,
		       COALESCE(realtime_model, '') AS realtime_model, COALESCE(realtime_voice, '') AS realtime_voice,
		       stt_provider, llm_provider, llm_model,
		       COALESCE(system_prompt, '') AS system_prompt, temperature,
		       tts_provider, COALESCE(tts_voice, '') AS tts_voice
		  FROM ai_agents WHERE id = ? AND enabled`, id).Scan(&p)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, res.Error
	}
	return &p, nil
}

// DefaultFor returns the id of the owner's first enabled agent, or 0.
func (a *Agents) DefaultFor(ctx context.Context, owner string) (uint, error) {
	var id uint
	err := a.db.WithContext(ctx).Raw(`SELECT id FROM ai_agents WHERE owner_extension = ? AND enabled ORDER BY id LIMIT 1`, owner).Scan(&id).Error
	return id, err
}
