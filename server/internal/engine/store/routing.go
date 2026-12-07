package store

import (
	"context"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

const (
	maxCachedRules   = 10_000
	maxRulesPerMatch = 50
	policyTTL        = 15 * time.Second
)

// RoutingRules finds the enabled routing rules for a dialled number, in the
// order they are tried: rules for that exact number before the owner's
// catch-all rules, then by priority. Lookups, including misses, are cached
// briefly since most calls have none.
type RoutingRules struct {
	db  *gorm.DB
	ttl time.Duration

	mu      sync.Mutex
	entries map[string]ruleEntry
}

type ruleEntry struct {
	rules   []models.RoutingRule
	expires time.Time
}

func NewRoutingRules(db *gorm.DB, ttl time.Duration) *RoutingRules {
	return &RoutingRules{db: db, ttl: ttl, entries: map[string]ruleEntry{}}
}

func (r *RoutingRules) Match(ctx context.Context, number string) ([]models.RoutingRule, error) {
	now := time.Now()
	r.mu.Lock()
	e, ok := r.entries[number]
	r.mu.Unlock()
	if ok && now.Before(e.expires) {
		return e.rules, nil
	}

	var rows []models.RoutingRule
	err := r.db.WithContext(ctx).Raw(`
		SELECT * FROM routing_rules
		 WHERE enabled = TRUE
		   AND ((match_type = 'number' AND match_number = ?) OR (match_type = 'all' AND owner_extension = ?))
		 ORDER BY (match_type = 'number') DESC, priority ASC, id ASC
		 LIMIT ?`, number, number, maxRulesPerMatch).Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	r.mu.Lock()
	if len(r.entries) >= maxCachedRules {
		clear(r.entries)
	}
	r.entries[number] = ruleEntry{rules: rows, expires: now.Add(r.ttl)}
	r.mu.Unlock()
	return rows, nil
}

// Destination is where a call goes when nobody answers: extension,
// voicemail, queue or ivr; an empty Type ends the call.
type Destination struct {
	Type   string
	Target string
}

// RingGroup rings several phones, all at once or one after another.
type RingGroup struct {
	Extension  string
	Name       string
	Sequential bool
	Members    []string
	Ring       time.Duration
	NoAnswer   Destination
}

// RingGroups reads ring groups by their number.
type RingGroups struct {
	db *gorm.DB
}

func NewRingGroups(db *gorm.DB) *RingGroups { return &RingGroups{db: db} }

// Get returns the enabled group dialled as ext, or nil.
func (s *RingGroups) Get(ctx context.Context, ext string) (*RingGroup, error) {
	var rows []models.RingGroup
	if err := s.db.WithContext(ctx).Where("extension = ? AND enabled = TRUE", ext).Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	g := rows[0]
	return &RingGroup{
		Extension: g.Extension, Name: g.Name, Sequential: g.Strategy == "sequential",
		Members: splitCSV(g.Members), Ring: time.Duration(g.RingSecs) * time.Second,
		NoAnswer: Destination{Type: g.NoAnswerType, Target: g.NoAnswerTarget},
	}, nil
}

func (s *RingGroups) Has(ctx context.Context, ext string) (bool, error) {
	g, err := s.Get(ctx, ext)
	return g != nil, err
}

// FollowMe is the numbers to try for ext, one after another; none when it
// is off.
func (p *Profiles) FollowMe(ctx context.Context, ext string) ([]string, time.Duration, error) {
	var rows []models.FollowMe
	if err := p.db.WithContext(ctx).Where("extension = ? AND enabled = TRUE", ext).Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, 0, err
	}
	return splitCSV(rows[0].Numbers), time.Duration(rows[0].RingSecs) * time.Second, nil
}

// CallerPolicy applies the company-wide block list and the reject
// anonymous setting, cached briefly.
type CallerPolicy struct {
	db *gorm.DB

	mu        sync.Mutex
	patterns  []string
	anonymous bool
	expires   time.Time
}

func NewCallerPolicy(db *gorm.DB) *CallerPolicy { return &CallerPolicy{db: db} }

// Screen returns the SIP status to turn caller away with, or 0: 433 for a
// withheld number when anonymous callers are rejected (RFC 5079), 603 for
// a blocked one.
func (p *CallerPolicy) Screen(ctx context.Context, caller string) (int, error) {
	patterns, anonymous, err := p.load(ctx)
	if err != nil {
		return 0, err
	}
	if dialplan.IsAnonymous(caller) {
		if anonymous {
			return 433, nil
		}
		return 0, nil
	}
	if dialplan.MatchCaller(patterns, caller) {
		return 603, nil
	}
	return 0, nil
}

func (p *CallerPolicy) load(ctx context.Context) ([]string, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Now().Before(p.expires) {
		return p.patterns, p.anonymous, nil
	}
	var patterns []string
	if err := p.db.WithContext(ctx).Raw(`SELECT pattern FROM blocked_callers`).Scan(&patterns).Error; err != nil {
		return nil, false, err
	}
	var anonymous bool
	if err := p.db.WithContext(ctx).Raw(`SELECT COALESCE((SELECT reject_anonymous FROM system_settings WHERE id = ?), FALSE)`, models.SystemSettingsID).Scan(&anonymous).Error; err != nil {
		return nil, false, err
	}
	p.patterns, p.anonymous, p.expires = patterns, anonymous, time.Now().Add(policyTTL)
	return patterns, anonymous, nil
}

func splitCSV(raw string) []string {
	var out []string
	for _, s := range strings.Split(raw, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
