package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

type SipCredentialRepository interface {
	Get(ctx context.Context, ext string) (*models.SipCredential, error)
	CreateIfMissing(ctx context.Context, cred *models.SipCredential) error
	Replace(ctx context.Context, cred *models.SipCredential) error
}

type sipCredentialRepo struct {
	db *gorm.DB
}

func NewSipCredentialRepository(db *gorm.DB) SipCredentialRepository {
	return &sipCredentialRepo{db: db}
}

// Get returns nil, nil when the extension has no credential yet.
func (r *sipCredentialRepo) Get(ctx context.Context, ext string) (*models.SipCredential, error) {
	var c models.SipCredential
	err := r.db.WithContext(ctx).Where("extension = ?", ext).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *sipCredentialRepo) CreateIfMissing(ctx context.Context, cred *models.SipCredential) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(cred).Error
}

func (r *sipCredentialRepo) Replace(ctx context.Context, cred *models.SipCredential) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "extension"}},
		DoUpdates: clause.AssignmentColumns([]string{"secret_enc", "updated_at"}),
	}).Create(cred).Error
}
