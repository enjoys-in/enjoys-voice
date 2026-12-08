package repository

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

type PushTokenRepository interface {
	// Save binds a token to an extension; a device that logs in as another
	// user moves to them.
	Save(ctx context.Context, t *models.PushToken) error
	// Delete removes a token, only if it belongs to ext.
	Delete(ctx context.Context, ext, token string) error
}

type pushTokenRepo struct {
	db *gorm.DB
}

func NewPushTokenRepository(db *gorm.DB) PushTokenRepository {
	return &pushTokenRepo{db: db}
}

func (r *pushTokenRepo) Save(ctx context.Context, t *models.PushToken) error {
	t.UpdatedAt = time.Now()
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "token"}},
		DoUpdates: clause.AssignmentColumns([]string{"extension", "platform", "updated_at"}),
	}).Create(t).Error
}

func (r *pushTokenRepo) Delete(ctx context.Context, ext, token string) error {
	return r.db.WithContext(ctx).Where("token = ? AND extension = ?", token, ext).Delete(&models.PushToken{}).Error
}
