package store

import (
	"context"

	"gorm.io/gorm"
)

// Transcripts records live call transcript lines.
type Transcripts struct {
	db *gorm.DB
}

func NewTranscripts(db *gorm.DB) *Transcripts { return &Transcripts{db: db} }

func (t *Transcripts) Add(ctx context.Context, callID, speaker, text string) error {
	return t.db.WithContext(ctx).Exec(`INSERT INTO call_transcripts (call_id, speaker, text, created_at) VALUES (?, ?, ?, NOW())`,
		callID, speaker, text).Error
}
