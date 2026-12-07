package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

type RingGroupRepository interface {
	List(ctx context.Context) ([]models.RingGroup, error)
	Get(ctx context.Context, id uint) (*models.RingGroup, error)
	ExtensionTaken(ctx context.Context, ext string, exceptID uint) (bool, error)
	Save(ctx context.Context, g *models.RingGroup) error
	Delete(ctx context.Context, id uint) error
}

type ringGroupRepo struct{ db *gorm.DB }

func NewRingGroupRepository(db *gorm.DB) RingGroupRepository { return &ringGroupRepo{db: db} }

func (r *ringGroupRepo) List(ctx context.Context) ([]models.RingGroup, error) {
	var out []models.RingGroup
	err := r.db.WithContext(ctx).Order("name ASC, id ASC").Find(&out).Error
	return out, err
}

func (r *ringGroupRepo) Get(ctx context.Context, id uint) (*models.RingGroup, error) {
	var g models.RingGroup
	if err := r.db.WithContext(ctx).First(&g, id).Error; err != nil {
		return nil, err
	}
	return &g, nil
}

// ExtensionTaken reports a number already used by another ring group, a
// user or an IVR flow.
func (r *ringGroupRepo) ExtensionTaken(ctx context.Context, ext string, exceptID uint) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Raw(`
		SELECT (SELECT COUNT(*) FROM ring_groups WHERE extension = ? AND id <> ?)
		     + (SELECT COUNT(*) FROM users WHERE extension = ?)
		     + (SELECT COUNT(*) FROM ivr_flows WHERE extension = ?)`, ext, exceptID, ext, ext).Scan(&n).Error
	return n > 0, err
}

func (r *ringGroupRepo) Save(ctx context.Context, g *models.RingGroup) error {
	return r.db.WithContext(ctx).Save(g).Error
}

func (r *ringGroupRepo) Delete(ctx context.Context, id uint) error {
	return r.db.WithContext(ctx).Delete(&models.RingGroup{}, id).Error
}

type FollowMeRepository interface {
	Get(ctx context.Context, ext string) (*models.FollowMe, error)
	Upsert(ctx context.Context, f *models.FollowMe) error
}

type followMeRepo struct{ db *gorm.DB }

func NewFollowMeRepository(db *gorm.DB) FollowMeRepository { return &followMeRepo{db: db} }

// Get returns nil when ext has no follow-me yet.
func (r *followMeRepo) Get(ctx context.Context, ext string) (*models.FollowMe, error) {
	var f models.FollowMe
	err := r.db.WithContext(ctx).Where("extension = ?", ext).First(&f).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &f, err
}

func (r *followMeRepo) Upsert(ctx context.Context, f *models.FollowMe) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "extension"}},
		DoUpdates: clause.AssignmentColumns([]string{"enabled", "numbers", "ring_secs", "updated_at"}),
	}).Create(f).Error
}

type BlockedCallerRepository interface {
	List(ctx context.Context) ([]models.BlockedCaller, error)
	Create(ctx context.Context, b *models.BlockedCaller) error
	Delete(ctx context.Context, id uint) (bool, error)
	Exists(ctx context.Context, pattern string) (bool, error)
}

type blockedCallerRepo struct{ db *gorm.DB }

func NewBlockedCallerRepository(db *gorm.DB) BlockedCallerRepository {
	return &blockedCallerRepo{db: db}
}

func (r *blockedCallerRepo) List(ctx context.Context) ([]models.BlockedCaller, error) {
	var out []models.BlockedCaller
	err := r.db.WithContext(ctx).Order("created_at DESC, id DESC").Find(&out).Error
	return out, err
}

func (r *blockedCallerRepo) Create(ctx context.Context, b *models.BlockedCaller) error {
	return r.db.WithContext(ctx).Create(b).Error
}

func (r *blockedCallerRepo) Delete(ctx context.Context, id uint) (bool, error) {
	res := r.db.WithContext(ctx).Delete(&models.BlockedCaller{}, id)
	return res.RowsAffected > 0, res.Error
}

func (r *blockedCallerRepo) Exists(ctx context.Context, pattern string) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&models.BlockedCaller{}).Where("pattern = ?", pattern).Count(&n).Error
	return n > 0, err
}
