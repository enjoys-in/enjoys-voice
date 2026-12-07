package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
)

var (
	ErrQueueNotFound  = errors.New("queue not found")
	ErrQueueSlugTaken = errors.New("a queue with this id already exists")
	ErrQueueInvalid   = errors.New("invalid queue")
)

const (
	maxQueueMembers   = 200
	maxMemberSkills   = 10
	queueVersionTTL   = 365 * 24 * time.Hour
	defaultServiceLvl = 20
)

var (
	queueSlug   = regexp.MustCompile(`^[a-z0-9]{2,32}$`)
	queueExt    = regexp.MustCompile(`^[0-9]{2,20}$`)
	queueSkill  = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	queueSound  = regexp.MustCompile(`^[A-Za-z0-9_./:%(),;@+=-]{0,255}$`)
	overflowFor = []string{"", acd.OverflowExtension, acd.OverflowVoicemail, acd.OverflowQueue, acd.OverflowIVR}
)

type QueueMemberInput struct {
	Extension string   `json:"extension"`
	Skills    []string `json:"skills"`
}

// QueueInput is a partial create/update; nil fields are left unchanged.
type QueueInput struct {
	Slug             *string             `json:"slug"`
	Name             *string             `json:"name"`
	Strategy         *string             `json:"strategy"`
	MOH              *string             `json:"moh"`
	RingTimeoutSecs  *int                `json:"ringTimeoutSecs"`
	MaxWaitSecs      *int                `json:"maxWaitSecs"`
	WrapUpSecs       *int                `json:"wrapUpSecs"`
	AnnounceSecs     *int                `json:"announceSecs"`
	OfferCallback    *bool               `json:"offerCallback"`
	OverflowType     *string             `json:"overflowType"`
	OverflowTarget   *string             `json:"overflowTarget"`
	ServiceLevelSecs *int                `json:"serviceLevelSecs"`
	Enabled          *bool               `json:"enabled"`
	Members          *[]QueueMemberInput `json:"members"`
}

type QueueMemberView struct {
	Extension string   `json:"extension"`
	Skills    []string `json:"skills"`
}

type QueueView struct {
	ID               uint              `json:"id"`
	Slug             string            `json:"slug"`
	Name             string            `json:"name"`
	Strategy         string            `json:"strategy"`
	MOH              string            `json:"moh"`
	RingTimeoutSecs  int               `json:"ringTimeoutSecs"`
	MaxWaitSecs      int               `json:"maxWaitSecs"`
	WrapUpSecs       int               `json:"wrapUpSecs"`
	AnnounceSecs     int               `json:"announceSecs"`
	OfferCallback    bool              `json:"offerCallback"`
	OverflowType     string            `json:"overflowType"`
	OverflowTarget   string            `json:"overflowTarget"`
	ServiceLevelSecs int               `json:"serviceLevelSecs"`
	Enabled          bool              `json:"enabled"`
	Members          []QueueMemberView `json:"members"`
	CreatedAt        time.Time         `json:"createdAt"`
	UpdatedAt        time.Time         `json:"updatedAt"`
}

type CallQueueService interface {
	List(ctx context.Context) ([]QueueView, error)
	Get(ctx context.Context, id uint) (*QueueView, error)
	Create(ctx context.Context, in *QueueInput) (*QueueView, error)
	Update(ctx context.Context, id uint, in *QueueInput) (*QueueView, error)
	Delete(ctx context.Context, id uint) error
	Stats(ctx context.Context, days int) (*models.QueueStatsReport, error)
	// Seed imports the legacy QUEUES env once, while no queue exists.
	Seed(ctx context.Context, defs []acd.Queue) (int, error)
}

type callQueueService struct {
	repo  repository.CallQueueRepository
	cache cache.Cache
}

func NewCallQueueService(repo repository.CallQueueRepository, c cache.Cache) CallQueueService {
	return &callQueueService{repo: repo, cache: c}
}

func (s *callQueueService) List(ctx context.Context) ([]QueueView, error) {
	rows, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]QueueView, 0, len(rows))
	for i := range rows {
		out = append(out, toQueueView(&rows[i]))
	}
	return out, nil
}

func (s *callQueueService) Get(ctx context.Context, id uint) (*QueueView, error) {
	q, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	v := toQueueView(q)
	return &v, nil
}

func (s *callQueueService) Create(ctx context.Context, in *QueueInput) (*QueueView, error) {
	q := &models.CallQueue{Strategy: string(acd.LongestIdle), ServiceLevelSecs: defaultServiceLvl, Enabled: true}
	if err := s.apply(ctx, q, in); err != nil {
		return nil, err
	}
	if err := s.repo.Create(ctx, q); err != nil {
		return nil, err
	}
	s.changed(ctx)
	v := toQueueView(q)
	return &v, nil
}

func (s *callQueueService) Update(ctx context.Context, id uint, in *QueueInput) (*QueueView, error) {
	q, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.apply(ctx, q, in); err != nil {
		return nil, err
	}
	if err := s.repo.Update(ctx, q); err != nil {
		return nil, err
	}
	s.changed(ctx)
	v := toQueueView(q)
	return &v, nil
}

func (s *callQueueService) Delete(ctx context.Context, id uint) error {
	if _, err := s.load(ctx, id); err != nil {
		return err
	}
	if err := s.repo.Delete(ctx, id); err != nil {
		return err
	}
	s.changed(ctx)
	return nil
}

func (s *callQueueService) Stats(ctx context.Context, days int) (*models.QueueStatsReport, error) {
	days = min(max(days, 1), 365)
	since := time.Now().AddDate(0, 0, -days)
	queues, err := s.repo.Stats(ctx, since)
	if err != nil {
		return nil, err
	}
	agents, err := s.repo.AgentStats(ctx, since)
	if err != nil {
		return nil, err
	}
	if queues == nil {
		queues = []models.QueueStatsRow{}
	}
	if agents == nil {
		agents = []models.QueueAgentStats{}
	}
	return &models.QueueStatsReport{RangeDays: days, Queues: queues, Agents: agents}, nil
}

func (s *callQueueService) Seed(ctx context.Context, defs []acd.Queue) (int, error) {
	if len(defs) == 0 {
		return 0, nil
	}
	if n, err := s.repo.Count(ctx); err != nil || n > 0 {
		return 0, err
	}
	seeded := 0
	for _, d := range defs {
		q := &models.CallQueue{Slug: d.ID, Name: d.Name, Strategy: string(d.Strategy), ServiceLevelSecs: defaultServiceLvl, Enabled: true}
		for _, ext := range d.Agents {
			q.Members = append(q.Members, models.CallQueueMember{Extension: ext})
		}
		if validateQueue(q) != nil {
			continue
		}
		if err := s.repo.Create(ctx, q); err != nil {
			return seeded, err
		}
		seeded++
	}
	if seeded > 0 {
		s.changed(ctx)
	}
	return seeded, nil
}

func (s *callQueueService) load(ctx context.Context, id uint) (*models.CallQueue, error) {
	q, err := s.repo.Get(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrQueueNotFound
	}
	return q, err
}

// changed bumps the config version so engines reload their queues.
func (s *callQueueService) changed(ctx context.Context) {
	if s.cache != nil {
		_, _ = s.cache.IncrBy(ctx, acd.ConfigVersionKey, 1, queueVersionTTL)
	}
}

func (s *callQueueService) apply(ctx context.Context, q *models.CallQueue, in *QueueInput) error {
	trim := func(p *string) string { return strings.TrimSpace(*p) }
	if in.Slug != nil {
		q.Slug = strings.ToLower(trim(in.Slug))
	}
	if in.Name != nil {
		q.Name = trim(in.Name)
	}
	if in.Strategy != nil {
		q.Strategy = strings.ToLower(trim(in.Strategy))
	}
	if in.MOH != nil {
		q.MOH = trim(in.MOH)
	}
	setInt := func(dst *int, src *int) {
		if src != nil {
			*dst = *src
		}
	}
	setInt(&q.RingTimeoutSecs, in.RingTimeoutSecs)
	setInt(&q.MaxWaitSecs, in.MaxWaitSecs)
	setInt(&q.WrapUpSecs, in.WrapUpSecs)
	setInt(&q.AnnounceSecs, in.AnnounceSecs)
	setInt(&q.ServiceLevelSecs, in.ServiceLevelSecs)
	if in.OfferCallback != nil {
		q.OfferCallback = *in.OfferCallback
	}
	if in.OverflowType != nil {
		q.OverflowType = strings.ToLower(trim(in.OverflowType))
	}
	if in.OverflowTarget != nil {
		q.OverflowTarget = trim(in.OverflowTarget)
	}
	if in.Enabled != nil {
		q.Enabled = *in.Enabled
	}
	if in.Members != nil {
		members := make([]models.CallQueueMember, 0, len(*in.Members))
		for _, m := range *in.Members {
			members = append(members, models.CallQueueMember{
				Extension: strings.TrimSpace(m.Extension),
				Skills:    strings.Join(acd.ParseSkills(strings.Join(m.Skills, ",")), ","),
			})
		}
		q.Members = members
	}
	if q.Name == "" {
		q.Name = q.Slug
	}
	if err := validateQueue(q); err != nil {
		return err
	}
	taken, err := s.repo.SlugTaken(ctx, q.Slug, q.ID)
	if err != nil {
		return err
	}
	if taken {
		return ErrQueueSlugTaken
	}
	return nil
}

func queueInvalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrQueueInvalid, fmt.Sprintf(format, args...))
}

func validateQueue(q *models.CallQueue) error {
	switch {
	case !queueSlug.MatchString(q.Slug):
		return queueInvalid("id must be 2-32 lowercase letters or digits")
	case len(q.Name) > 100:
		return queueInvalid("name is too long")
	case !slices.Contains(acd.Strategies, acd.Strategy(q.Strategy)):
		return queueInvalid("unknown strategy %q", q.Strategy)
	case !queueSound.MatchString(q.MOH) || strings.Contains(q.MOH, ".."):
		return queueInvalid("hold music must be a sound path or stream")
	case q.RingTimeoutSecs != 0 && (q.RingTimeoutSecs < 5 || q.RingTimeoutSecs > 300):
		return queueInvalid("ring timeout must be 5-300 seconds")
	case q.MaxWaitSecs != 0 && (q.MaxWaitSecs < 30 || q.MaxWaitSecs > 7200):
		return queueInvalid("max wait must be 30-7200 seconds")
	case q.WrapUpSecs < 0 || q.WrapUpSecs > 600:
		return queueInvalid("wrap-up must be 0-600 seconds")
	case q.AnnounceSecs != 0 && (q.AnnounceSecs < 20 || q.AnnounceSecs > 600):
		return queueInvalid("announcements must repeat every 20-600 seconds")
	case q.ServiceLevelSecs < 5 || q.ServiceLevelSecs > 600:
		return queueInvalid("service level target must be 5-600 seconds")
	case len(q.Members) > maxQueueMembers:
		return queueInvalid("at most %d agents", maxQueueMembers)
	}
	if err := validateOverflow(q); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, m := range q.Members {
		if !queueExt.MatchString(m.Extension) {
			return queueInvalid("agent %q is not an extension", m.Extension)
		}
		if seen[m.Extension] {
			return queueInvalid("agent %s is listed twice", m.Extension)
		}
		seen[m.Extension] = true
		skills := acd.ParseSkills(m.Skills)
		if len(skills) > maxMemberSkills {
			return queueInvalid("agent %s has more than %d skills", m.Extension, maxMemberSkills)
		}
		for _, sk := range skills {
			if !queueSkill.MatchString(sk) {
				return queueInvalid("skill %q may use only a-z, 0-9, _ and -", sk)
			}
		}
	}
	return nil
}

func validateOverflow(q *models.CallQueue) error {
	if !slices.Contains(overflowFor, q.OverflowType) {
		return queueInvalid("unknown overflow %q", q.OverflowType)
	}
	switch q.OverflowType {
	case "":
		q.OverflowTarget = ""
	case acd.OverflowQueue:
		q.OverflowTarget = strings.ToLower(q.OverflowTarget)
		if !queueSlug.MatchString(q.OverflowTarget) || q.OverflowTarget == q.Slug {
			return queueInvalid("overflow queue must be another queue's id")
		}
	default:
		if !queueExt.MatchString(q.OverflowTarget) {
			return queueInvalid("overflow %s needs an extension number", q.OverflowType)
		}
	}
	return nil
}

func toQueueView(q *models.CallQueue) QueueView {
	v := QueueView{
		ID: q.ID, Slug: q.Slug, Name: q.Name, Strategy: q.Strategy, MOH: q.MOH,
		RingTimeoutSecs: q.RingTimeoutSecs, MaxWaitSecs: q.MaxWaitSecs, WrapUpSecs: q.WrapUpSecs,
		AnnounceSecs: q.AnnounceSecs, OfferCallback: q.OfferCallback,
		OverflowType: q.OverflowType, OverflowTarget: q.OverflowTarget,
		ServiceLevelSecs: q.ServiceLevelSecs, Enabled: q.Enabled,
		Members:   make([]QueueMemberView, 0, len(q.Members)),
		CreatedAt: q.CreatedAt, UpdatedAt: q.UpdatedAt,
	}
	for _, m := range q.Members {
		skills := acd.ParseSkills(m.Skills)
		if skills == nil {
			skills = []string{}
		}
		v.Members = append(v.Members, QueueMemberView{Extension: m.Extension, Skills: skills})
	}
	return v
}
