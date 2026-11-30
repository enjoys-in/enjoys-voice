package store

import (
	"context"
	"path"

	"gorm.io/gorm"
)

// Transcript states of a voicemail; an empty state means none was asked for.
const (
	TranscriptPending = "pending"
	TranscriptDone    = "done"
	TranscriptFailed  = "failed"
)

// Voicemails records voicemail rows; file is relative to the FreeSWITCH
// recordings directory (fsDir), matching the Node engine.
type Voicemails struct {
	db    *gorm.DB
	fsDir string
}

func NewVoicemails(db *gorm.DB, fsDir string) *Voicemails {
	return &Voicemails{db: db, fsDir: fsDir}
}

// Save records a voicemail, marking it pending transcription when asked,
// and returns its id.
func (v *Voicemails) Save(ctx context.Context, mailbox, from, file string, seconds int, transcribe bool) (int64, error) {
	status := ""
	if transcribe {
		status = TranscriptPending
	}
	var id int64
	err := v.db.WithContext(ctx).Raw(`
		INSERT INTO voicemails (extension, "from", filename, duration, path, read, created_at, transcript_status)
		VALUES (?, ?, ?, ?, ?, false, NOW(), ?) RETURNING id`,
		mailbox, from, file, seconds, path.Join(v.fsDir, file), status).Scan(&id).Error
	return id, err
}

// PendingTranscripts lists voicemails still waiting for a transcript, oldest
// first.
func (v *Voicemails) PendingTranscripts(ctx context.Context, limit int) ([]int64, error) {
	var ids []int64
	err := v.db.WithContext(ctx).Raw(`
		SELECT id FROM voicemails WHERE transcript_status = ? ORDER BY created_at LIMIT ?`,
		TranscriptPending, limit).Scan(&ids).Error
	return ids, err
}

// PendingTranscript returns the mailbox and file of a voicemail still waiting
// for its transcript; ok is false once it is transcribed or deleted.
func (v *Voicemails) PendingTranscript(ctx context.Context, id int64) (mailbox, file string, ok bool, err error) {
	var row struct {
		Extension string
		Filename  string
	}
	res := v.db.WithContext(ctx).Raw(`
		SELECT extension, filename FROM voicemails WHERE id = ? AND transcript_status = ?`,
		id, TranscriptPending).Scan(&row)
	if res.Error != nil {
		return "", "", false, res.Error
	}
	return row.Extension, row.Filename, res.RowsAffected > 0, nil
}

// SetTranscript stores a voicemail's transcript and its state.
func (v *Voicemails) SetTranscript(ctx context.Context, id int64, status, text string) error {
	return v.db.WithContext(ctx).Exec(`UPDATE voicemails SET transcript = ?, transcript_status = ? WHERE id = ?`,
		text, status, id).Error
}
