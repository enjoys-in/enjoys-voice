package store

import (
	"context"
	"path"

	"gorm.io/gorm"
)

// Voicemails records voicemail rows; file is relative to the FreeSWITCH
// recordings directory (fsDir), matching the Node engine. Only the core
// columns are written so the insert works before and after the transcript
// columns were added.
type Voicemails struct {
	db    *gorm.DB
	fsDir string
}

func NewVoicemails(db *gorm.DB, fsDir string) *Voicemails {
	return &Voicemails{db: db, fsDir: fsDir}
}

func (v *Voicemails) Save(ctx context.Context, mailbox, from, file string, seconds int) error {
	return v.db.WithContext(ctx).Exec(`
		INSERT INTO voicemails (extension, "from", filename, duration, path, read, created_at)
		VALUES (?, ?, ?, ?, ?, false, NOW())`,
		mailbox, from, file, seconds, path.Join(v.fsDir, file)).Error
}
