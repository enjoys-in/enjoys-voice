package repository

import (
	"context"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"gorm.io/gorm"
)

type transcriptRepo struct {
	db *gorm.DB
}

func NewTranscriptRepository(db *gorm.DB) TranscriptRepository {
	return &transcriptRepo{db: db}
}

func (r *transcriptRepo) ListByCallID(ctx context.Context, callID string) ([]models.CallTranscript, error) {
	var lines []models.CallTranscript
	err := r.db.WithContext(ctx).Where("call_id = ?", callID).Order("created_at ASC, id ASC").Find(&lines).Error
	return lines, err
}
