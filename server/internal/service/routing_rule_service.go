package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
	"gorm.io/gorm"
)

// ErrRoutingRuleNotFound is returned when a rule id doesn't exist (404).
var ErrRoutingRuleNotFound = errors.New("routing rule not found")

// ErrRoutingRuleInvalid is returned when the rule fails validation (400).
var ErrRoutingRuleInvalid = errors.New("invalid routing rule: check match and destination")

// RoutingRuleInput is a partial create/update of a routing rule. Only non-nil
// fields are applied.
type RoutingRuleInput struct {
	MatchType        *string `json:"matchType"`
	MatchNumber      *string `json:"matchNumber"`
	DestinationType  *string `json:"destinationType"`
	DestinationValue *string `json:"destinationValue"`
	Enabled          *bool   `json:"enabled"`
	Priority         *int    `json:"priority"`
	CallerMatch      *string `json:"callerMatch"`
	TimeMatch        *string `json:"timeMatch"`
	Days             *string `json:"days"`
	StartMinute      *int    `json:"startMinute"`
	EndMinute        *int    `json:"endMinute"`
}

// RoutingRuleView is the API view of a routing rule.
type RoutingRuleView struct {
	ID               uint      `json:"id"`
	OwnerExtension   string    `json:"ownerExtension"`
	MatchType        string    `json:"matchType"`
	MatchNumber      string    `json:"matchNumber,omitempty"`
	DestinationType  string    `json:"destinationType"`
	DestinationValue string    `json:"destinationValue,omitempty"`
	Enabled          bool      `json:"enabled"`
	Priority         int       `json:"priority"`
	CallerMatch      string    `json:"callerMatch"`
	TimeMatch        string    `json:"timeMatch"`
	Days             string    `json:"days"`
	StartMinute      int       `json:"startMinute"`
	EndMinute        int       `json:"endMinute"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// RoutingRuleService owns CRUD over users' per-user inbound routing rules.
type RoutingRuleService interface {
	ListByOwner(ctx context.Context, owner string) ([]RoutingRuleView, error)
	Get(ctx context.Context, id uint) (*RoutingRuleView, error)
	Create(ctx context.Context, owner string, input *RoutingRuleInput) (*RoutingRuleView, error)
	Update(ctx context.Context, id uint, input *RoutingRuleInput) (*RoutingRuleView, error)
	Delete(ctx context.Context, id uint) error
}

type routingRuleService struct {
	repo repository.RoutingRuleRepository
}

func NewRoutingRuleService(repo repository.RoutingRuleRepository) RoutingRuleService {
	return &routingRuleService{repo: repo}
}

func (s *routingRuleService) ListByOwner(ctx context.Context, owner string) ([]RoutingRuleView, error) {
	rules, err := s.repo.ListByOwner(ctx, owner)
	if err != nil {
		return nil, err
	}
	out := make([]RoutingRuleView, 0, len(rules))
	for i := range rules {
		out = append(out, toRoutingRuleView(&rules[i]))
	}
	return out, nil
}

func (s *routingRuleService) Get(ctx context.Context, id uint) (*RoutingRuleView, error) {
	rule, err := s.repo.Get(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRoutingRuleNotFound
		}
		return nil, err
	}
	v := toRoutingRuleView(rule)
	return &v, nil
}

func (s *routingRuleService) Create(ctx context.Context, owner string, input *RoutingRuleInput) (*RoutingRuleView, error) {
	// New rules default to enabled unless the caller explicitly disables them.
	rule := &models.RoutingRule{OwnerExtension: owner, MatchType: "all", Enabled: true}
	applyRoutingRuleInput(rule, input)
	if err := validateRoutingRule(rule); err != nil {
		return nil, err
	}
	if err := s.repo.Create(ctx, rule); err != nil {
		return nil, err
	}
	v := toRoutingRuleView(rule)
	return &v, nil
}

func (s *routingRuleService) Update(ctx context.Context, id uint, input *RoutingRuleInput) (*RoutingRuleView, error) {
	rule, err := s.repo.Get(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRoutingRuleNotFound
		}
		return nil, err
	}
	applyRoutingRuleInput(rule, input)
	if err := validateRoutingRule(rule); err != nil {
		return nil, err
	}
	if err := s.repo.Update(ctx, rule); err != nil {
		return nil, err
	}
	v := toRoutingRuleView(rule)
	return &v, nil
}

func (s *routingRuleService) Delete(ctx context.Context, id uint) error {
	if _, err := s.repo.Get(ctx, id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrRoutingRuleNotFound
		}
		return err
	}
	return s.repo.Delete(ctx, id)
}

// applyRoutingRuleInput copies non-nil, trimmed input fields onto the rule.
func applyRoutingRuleInput(r *models.RoutingRule, input *RoutingRuleInput) {
	if input.MatchType != nil {
		r.MatchType = strings.ToLower(strings.TrimSpace(*input.MatchType))
	}
	if input.MatchNumber != nil {
		r.MatchNumber = strings.TrimSpace(*input.MatchNumber)
	}
	if input.DestinationType != nil {
		r.DestinationType = strings.ToLower(strings.TrimSpace(*input.DestinationType))
	}
	if input.DestinationValue != nil {
		r.DestinationValue = strings.TrimSpace(*input.DestinationValue)
	}
	if input.Enabled != nil {
		r.Enabled = *input.Enabled
	}
	if input.Priority != nil {
		r.Priority = *input.Priority
	}
	if input.CallerMatch != nil {
		r.CallerMatch = strings.TrimSpace(*input.CallerMatch)
	}
	if input.TimeMatch != nil {
		r.TimeMatch = strings.ToLower(strings.TrimSpace(*input.TimeMatch))
	}
	if input.Days != nil {
		r.Days = strings.TrimSpace(*input.Days)
	}
	if input.StartMinute != nil {
		r.StartMinute = *input.StartMinute
	}
	if input.EndMinute != nil {
		r.EndMinute = *input.EndMinute
	}
}

// validateRoutingRule normalizes and checks a rule's match + destination,
// blanking fields that don't apply to the chosen type.
func validateRoutingRule(r *models.RoutingRule) error {
	switch r.MatchType {
	case "all":
		r.MatchNumber = ""
	case "number":
		if r.MatchNumber == "" {
			return ErrRoutingRuleInvalid
		}
	default:
		return ErrRoutingRuleInvalid
	}

	switch r.DestinationType {
	case "ivr", "extension", "pstn", "ring_group":
		if r.DestinationValue == "" {
			return ErrRoutingRuleInvalid
		}
	case "voicemail":
		r.DestinationValue = ""
	default:
		return ErrRoutingRuleInvalid
	}
	return validateRuleConditions(r)
}

// validateRuleConditions checks the caller and time conditions, clearing
// window fields a rule doesn't use.
func validateRuleConditions(r *models.RoutingRule) error {
	if r.Priority < 0 || r.Priority > 1000 {
		return fmt.Errorf("%w: priority must be 0-1000", ErrRoutingRuleInvalid)
	}
	patterns := dialplan.CallerPatterns(r.CallerMatch)
	if len(patterns) > 20 {
		return fmt.Errorf("%w: at most 20 caller patterns", ErrRoutingRuleInvalid)
	}
	for _, p := range patterns {
		if !dialplan.ValidCallerPattern(p) {
			return fmt.Errorf("%w: caller %q must be a number, a prefix ending in *, or anonymous", ErrRoutingRuleInvalid, p)
		}
	}
	r.CallerMatch = strings.Join(patterns, ",")
	switch r.TimeMatch {
	case "", "open", "closed":
		r.Days, r.StartMinute, r.EndMinute = "", 0, 0
	case "window":
		days, ok := dialplan.ParseDays(r.Days)
		if !ok || days == [7]bool{} {
			return fmt.Errorf("%w: pick the days the window applies to", ErrRoutingRuleInvalid)
		}
		if r.StartMinute < 0 || r.StartMinute >= 1440 || r.EndMinute < 0 || r.EndMinute >= 1440 {
			return fmt.Errorf("%w: window times must be within the day", ErrRoutingRuleInvalid)
		}
	default:
		return fmt.Errorf("%w: time condition must be open, closed or window", ErrRoutingRuleInvalid)
	}
	return nil
}

func toRoutingRuleView(r *models.RoutingRule) RoutingRuleView {
	return RoutingRuleView{
		ID:               r.ID,
		OwnerExtension:   r.OwnerExtension,
		MatchType:        r.MatchType,
		MatchNumber:      r.MatchNumber,
		DestinationType:  r.DestinationType,
		DestinationValue: r.DestinationValue,
		Enabled:          r.Enabled,
		Priority:         r.Priority,
		CallerMatch:      r.CallerMatch,
		TimeMatch:        r.TimeMatch,
		Days:             r.Days,
		StartMinute:      r.StartMinute,
		EndMinute:        r.EndMinute,
		CreatedAt:        r.CreatedAt,
		UpdatedAt:        r.UpdatedAt,
	}
}
