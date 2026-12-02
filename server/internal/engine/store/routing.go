package store

import (
	"context"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

const maxCachedRules = 10_000

// RoutingRules finds the enabled routing rule for a dialled number: a rule
// for that exact number wins over an owner's catch-all rule, as in Node.
// Lookups, including misses, are cached briefly since most calls have none.
type RoutingRules struct {
	db  *gorm.DB
	ttl time.Duration

	mu      sync.Mutex
	entries map[string]ruleEntry
}

type ruleEntry struct {
	rule    *models.RoutingRule
	expires time.Time
}

func NewRoutingRules(db *gorm.DB, ttl time.Duration) *RoutingRules {
	return &RoutingRules{db: db, ttl: ttl, entries: map[string]ruleEntry{}}
}

func (r *RoutingRules) Match(ctx context.Context, number string) (*models.RoutingRule, error) {
	now := time.Now()
	r.mu.Lock()
	e, ok := r.entries[number]
	r.mu.Unlock()
	if ok && now.Before(e.expires) {
		return e.rule, nil
	}

	var rows []models.RoutingRule
	err := r.db.WithContext(ctx).Raw(`
		SELECT * FROM routing_rules
		 WHERE enabled = TRUE
		   AND ((match_type = 'number' AND match_number = ?) OR (match_type = 'all' AND owner_extension = ?))
		 ORDER BY (match_type = 'number') DESC, id ASC
		 LIMIT 1`, number, number).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	var rule *models.RoutingRule
	if len(rows) > 0 {
		rule = &rows[0]
	}

	r.mu.Lock()
	if len(r.entries) >= maxCachedRules {
		clear(r.entries)
	}
	r.entries[number] = ruleEntry{rule: rule, expires: now.Add(r.ttl)}
	r.mu.Unlock()
	return rule, nil
}
