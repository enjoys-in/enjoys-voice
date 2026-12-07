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

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
)

var (
	ErrRingGroupNotFound = errors.New("ring group not found")
	ErrRingGroupTaken    = errors.New("this number is already a user, IVR flow or ring group")
	ErrRoutingInvalid    = errors.New("invalid routing setting")
	ErrBlockedCallerDup  = errors.New("this caller is already blocked")
)

const (
	maxGroupMembers   = 20
	maxFollowMeNumber = 5
)

var (
	localNumber  = regexp.MustCompile(`^\d{4,7}$`)
	phoneMember  = regexp.MustCompile(`^\+?\d{7,15}$`)
	destinations = []string{"", "extension", "voicemail", "queue", "ivr"}
)

func routingInvalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRoutingInvalid, fmt.Sprintf(format, args...))
}

// cleanMembers trims, de-duplicates and checks a list of extensions and
// phone numbers.
func cleanMembers(in []string, limit int) ([]string, error) {
	out := make([]string, 0, len(in))
	for _, m := range in {
		m = strings.ReplaceAll(strings.TrimSpace(m), " ", "")
		if m == "" || slices.Contains(out, m) {
			continue
		}
		if !localNumber.MatchString(m) && !phoneMember.MatchString(m) {
			return nil, routingInvalid("%q is not an extension or phone number", m)
		}
		out = append(out, m)
	}
	if len(out) > limit {
		return nil, routingInvalid("at most %d numbers", limit)
	}
	return out, nil
}

// validDestination checks a no-answer / overflow destination.
func validDestination(kind, target string) (string, error) {
	if !slices.Contains(destinations, kind) {
		return "", routingInvalid("unknown destination %q", kind)
	}
	switch kind {
	case "":
		return "", nil
	case "queue":
		target = strings.ToLower(target)
		if !queueSlug.MatchString(target) {
			return "", routingInvalid("destination queue must be a queue id")
		}
	default:
		if !queueExt.MatchString(target) {
			return "", routingInvalid("destination %s needs an extension number", kind)
		}
	}
	return target, nil
}

func splitList(raw string) []string {
	out := []string{}
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ── Ring groups ─────────────────────────────────────────────

type RingGroupInput struct {
	Extension      *string   `json:"extension"`
	Name           *string   `json:"name"`
	Strategy       *string   `json:"strategy"`
	Members        *[]string `json:"members"`
	RingSecs       *int      `json:"ringSecs"`
	NoAnswerType   *string   `json:"noAnswerType"`
	NoAnswerTarget *string   `json:"noAnswerTarget"`
	Enabled        *bool     `json:"enabled"`
}

type RingGroupView struct {
	ID             uint      `json:"id"`
	Extension      string    `json:"extension"`
	Name           string    `json:"name"`
	Strategy       string    `json:"strategy"`
	Members        []string  `json:"members"`
	RingSecs       int       `json:"ringSecs"`
	NoAnswerType   string    `json:"noAnswerType"`
	NoAnswerTarget string    `json:"noAnswerTarget"`
	Enabled        bool      `json:"enabled"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

type RingGroupService interface {
	List(ctx context.Context) ([]RingGroupView, error)
	Get(ctx context.Context, id uint) (*RingGroupView, error)
	Create(ctx context.Context, in *RingGroupInput) (*RingGroupView, error)
	Update(ctx context.Context, id uint, in *RingGroupInput) (*RingGroupView, error)
	Delete(ctx context.Context, id uint) error
}

type ringGroupService struct {
	repo repository.RingGroupRepository
}

func NewRingGroupService(repo repository.RingGroupRepository) RingGroupService {
	return &ringGroupService{repo: repo}
}

func (s *ringGroupService) List(ctx context.Context) ([]RingGroupView, error) {
	rows, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]RingGroupView, 0, len(rows))
	for i := range rows {
		out = append(out, toRingGroupView(&rows[i]))
	}
	return out, nil
}

func (s *ringGroupService) Get(ctx context.Context, id uint) (*RingGroupView, error) {
	g, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	v := toRingGroupView(g)
	return &v, nil
}

func (s *ringGroupService) Create(ctx context.Context, in *RingGroupInput) (*RingGroupView, error) {
	g := &models.RingGroup{Strategy: "simultaneous", Enabled: true}
	return s.save(ctx, g, in)
}

func (s *ringGroupService) Update(ctx context.Context, id uint, in *RingGroupInput) (*RingGroupView, error) {
	g, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.save(ctx, g, in)
}

func (s *ringGroupService) Delete(ctx context.Context, id uint) error {
	if _, err := s.load(ctx, id); err != nil {
		return err
	}
	return s.repo.Delete(ctx, id)
}

func (s *ringGroupService) load(ctx context.Context, id uint) (*models.RingGroup, error) {
	g, err := s.repo.Get(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrRingGroupNotFound
	}
	return g, err
}

func (s *ringGroupService) save(ctx context.Context, g *models.RingGroup, in *RingGroupInput) (*RingGroupView, error) {
	if in.Extension != nil {
		g.Extension = strings.TrimSpace(*in.Extension)
	}
	if in.Name != nil {
		g.Name = strings.TrimSpace(*in.Name)
	}
	if in.Strategy != nil {
		g.Strategy = strings.ToLower(strings.TrimSpace(*in.Strategy))
	}
	if in.RingSecs != nil {
		g.RingSecs = *in.RingSecs
	}
	if in.NoAnswerType != nil {
		g.NoAnswerType = strings.ToLower(strings.TrimSpace(*in.NoAnswerType))
	}
	if in.NoAnswerTarget != nil {
		g.NoAnswerTarget = strings.TrimSpace(*in.NoAnswerTarget)
	}
	if in.Enabled != nil {
		g.Enabled = *in.Enabled
	}
	members := splitList(g.Members)
	if in.Members != nil {
		members = *in.Members
	}
	if g.Name == "" {
		g.Name = g.Extension
	}
	clean, err := cleanMembers(members, maxGroupMembers)
	switch {
	case err != nil:
		return nil, err
	case !localNumber.MatchString(g.Extension):
		return nil, routingInvalid("the group number must be 4-7 digits")
	case len(g.Name) > 100:
		return nil, routingInvalid("name is too long")
	case g.Strategy != "simultaneous" && g.Strategy != "sequential":
		return nil, routingInvalid("strategy must be simultaneous or sequential")
	case len(clean) == 0:
		return nil, routingInvalid("add at least one member")
	case slices.Contains(clean, g.Extension):
		return nil, routingInvalid("a group cannot ring itself")
	case g.RingSecs != 0 && (g.RingSecs < 5 || g.RingSecs > 120):
		return nil, routingInvalid("ring time must be 5-120 seconds")
	}
	if g.NoAnswerTarget, err = validDestination(g.NoAnswerType, g.NoAnswerTarget); err != nil {
		return nil, err
	}
	if g.NoAnswerType == "extension" && g.NoAnswerTarget == g.Extension {
		return nil, routingInvalid("a group cannot overflow to itself")
	}
	g.Members = strings.Join(clean, ",")
	taken, err := s.repo.ExtensionTaken(ctx, g.Extension, g.ID)
	if err != nil {
		return nil, err
	}
	if taken {
		return nil, ErrRingGroupTaken
	}
	if err := s.repo.Save(ctx, g); err != nil {
		return nil, err
	}
	v := toRingGroupView(g)
	return &v, nil
}

func toRingGroupView(g *models.RingGroup) RingGroupView {
	return RingGroupView{
		ID: g.ID, Extension: g.Extension, Name: g.Name, Strategy: g.Strategy, Members: splitList(g.Members),
		RingSecs: g.RingSecs, NoAnswerType: g.NoAnswerType, NoAnswerTarget: g.NoAnswerTarget, Enabled: g.Enabled,
		CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt,
	}
}

// ── Follow-me ───────────────────────────────────────────────

type FollowMeView struct {
	Extension string   `json:"extension"`
	Enabled   bool     `json:"enabled"`
	Numbers   []string `json:"numbers"`
	RingSecs  int      `json:"ringSecs"`
}

type FollowMeService interface {
	Get(ctx context.Context, ext string) (*FollowMeView, error)
	Set(ctx context.Context, ext string, in *FollowMeView) (*FollowMeView, error)
}

type followMeService struct {
	repo repository.FollowMeRepository
}

func NewFollowMeService(repo repository.FollowMeRepository) FollowMeService {
	return &followMeService{repo: repo}
}

func (s *followMeService) Get(ctx context.Context, ext string) (*FollowMeView, error) {
	f, err := s.repo.Get(ctx, ext)
	if err != nil {
		return nil, err
	}
	if f == nil {
		return &FollowMeView{Extension: ext, Numbers: []string{}}, nil
	}
	return &FollowMeView{Extension: ext, Enabled: f.Enabled, Numbers: splitList(f.Numbers), RingSecs: f.RingSecs}, nil
}

func (s *followMeService) Set(ctx context.Context, ext string, in *FollowMeView) (*FollowMeView, error) {
	numbers, err := cleanMembers(in.Numbers, maxFollowMeNumber)
	switch {
	case err != nil:
		return nil, err
	case slices.Contains(numbers, ext):
		return nil, routingInvalid("follow-me cannot ring your own extension")
	case in.RingSecs != 0 && (in.RingSecs < 5 || in.RingSecs > 60):
		return nil, routingInvalid("ring time must be 5-60 seconds")
	case in.Enabled && len(numbers) == 0:
		return nil, routingInvalid("add at least one number")
	}
	f := &models.FollowMe{Extension: ext, Enabled: in.Enabled, Numbers: strings.Join(numbers, ","), RingSecs: in.RingSecs, UpdatedAt: time.Now()}
	if err := s.repo.Upsert(ctx, f); err != nil {
		return nil, err
	}
	return &FollowMeView{Extension: ext, Enabled: f.Enabled, Numbers: numbers, RingSecs: f.RingSecs}, nil
}

// ── Company block list ──────────────────────────────────────

type BlockedCallerInput struct {
	Pattern string `json:"pattern"`
	Note    string `json:"note"`
}

type BlockedCallerService interface {
	List(ctx context.Context) ([]models.BlockedCaller, error)
	Add(ctx context.Context, by string, in *BlockedCallerInput) (*models.BlockedCaller, error)
	Remove(ctx context.Context, id uint) error
}

type blockedCallerService struct {
	repo repository.BlockedCallerRepository
}

func NewBlockedCallerService(repo repository.BlockedCallerRepository) BlockedCallerService {
	return &blockedCallerService{repo: repo}
}

func (s *blockedCallerService) List(ctx context.Context) ([]models.BlockedCaller, error) {
	out, err := s.repo.List(ctx)
	if out == nil {
		out = []models.BlockedCaller{}
	}
	return out, err
}

func (s *blockedCallerService) Add(ctx context.Context, by string, in *BlockedCallerInput) (*models.BlockedCaller, error) {
	p := strings.ReplaceAll(strings.TrimSpace(in.Pattern), " ", "")
	note := strings.TrimSpace(in.Note)
	switch {
	case strings.EqualFold(p, dialplan.Anonymous):
		return nil, routingInvalid("use the reject anonymous callers setting instead")
	case !dialplan.ValidCallerPattern(p):
		return nil, routingInvalid("enter a number, or a prefix ending in *")
	case len(note) > 200:
		return nil, routingInvalid("note is too long")
	}
	if dup, err := s.repo.Exists(ctx, p); err != nil || dup {
		if err == nil {
			err = ErrBlockedCallerDup
		}
		return nil, err
	}
	b := &models.BlockedCaller{Pattern: p, Note: note, CreatedBy: by}
	if err := s.repo.Create(ctx, b); err != nil {
		return nil, err
	}
	return b, nil
}

func (s *blockedCallerService) Remove(ctx context.Context, id uint) error {
	ok, err := s.repo.Delete(ctx, id)
	if err == nil && !ok {
		err = gorm.ErrRecordNotFound
	}
	return err
}
