package models

import "time"

// CallTranscript is one finalized utterance of a live call, written by the
// Node media runtime (transcribe / AI-agent streams) and read here.
type CallTranscript struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CallID    string    `gorm:"size:100;not null;index" json:"call_id"`
	Speaker   string    `gorm:"size:16;not null" json:"speaker"` // caller | agent
	Text      string    `gorm:"type:text;not null" json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

func (CallTranscript) TableName() string { return "call_transcripts" }
