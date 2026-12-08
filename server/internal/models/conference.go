package models

import "time"

// ScheduledConference books a conference room ahead: callers dial Room
// (with PIN from a phone) from shortly before StartsAt until EndsAt, and the
// room opens with its host and invitees.
type ScheduledConference struct {
	ID            uint      `gorm:"primaryKey" json:"id"`
	Room          string    `gorm:"uniqueIndex;size:6;not null" json:"room"`
	Name          string    `gorm:"size:100;not null" json:"name"`
	HostExtension string    `gorm:"size:20;not null" json:"hostExtension"`
	PIN           string    `gorm:"size:6;not null" json:"pin"`
	Invitees      string    `gorm:"size:1000;not null;default:''" json:"-"`
	StartsAt      time.Time `gorm:"not null;index" json:"startsAt"`
	EndsAt        time.Time `gorm:"not null;index" json:"endsAt"`
	MaxMembers    int       `gorm:"not null;default:0" json:"maxMembers"`
	Announce      bool      `gorm:"not null;default:false" json:"announce"`
	WaitHost      bool      `gorm:"not null;default:false" json:"waitHost"`
	Quiet         bool      `gorm:"not null;default:false" json:"quiet"`
	CreatedBy     string    `gorm:"size:20;not null;default:''" json:"createdBy"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

func (ScheduledConference) TableName() string { return "scheduled_conferences" }

// ConferenceRecording is one recording of a room; File is where
// FreeSWITCH wrote it.
type ConferenceRecording struct {
	ID        uint       `gorm:"primaryKey" json:"id"`
	Room      string     `gorm:"index;size:32;not null" json:"room"`
	RoomName  string     `gorm:"size:100;not null;default:''" json:"roomName"`
	File      string     `gorm:"uniqueIndex;size:300;not null" json:"-"`
	StartedBy string     `gorm:"size:20;not null;default:''" json:"startedBy"`
	StartedAt time.Time  `gorm:"not null;index" json:"startedAt"`
	EndedAt   *time.Time `json:"endedAt"`
}

func (ConferenceRecording) TableName() string { return "conference_recordings" }
