package store

import (
	"context"

	"gorm.io/gorm"
)

// AgentProfile is an enabled AI voice agent's configuration.
type AgentProfile struct {
	ID           uint
	Name         string
	Greeting     string
	Language     string
	SttProvider  string
	LlmProvider  string
	LlmModel     string
	SystemPrompt string
	Temperature  float64
}

type Agents struct {
	db *gorm.DB
}

func NewAgents(db *gorm.DB) *Agents { return &Agents{db: db} }

// Get returns the enabled agent with id, or nil.
func (a *Agents) Get(ctx context.Context, id uint) (*AgentProfile, error) {
	var p AgentProfile
	res := a.db.WithContext(ctx).Raw(`
		SELECT id, name, COALESCE(greeting, '') AS greeting, language, stt_provider, llm_provider, llm_model,
		       COALESCE(system_prompt, '') AS system_prompt, temperature
		  FROM ai_agents WHERE id = ? AND enabled`, id).Scan(&p)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, res.Error
	}
	return &p, nil
}
