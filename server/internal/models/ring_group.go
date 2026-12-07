package models

import "time"

// RingGroup is a dialable number that rings several phones: all at once
// (simultaneous) or one after another (sequential). Members are extensions
// or phone numbers, comma separated in ring order. When nobody answers the
// call goes to NoAnswerType / NoAnswerTarget (extension, voicemail, queue,
// ivr), or ends with an announcement.
type RingGroup struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	Extension      string    `gorm:"uniqueIndex;size:20;not null" json:"extension"`
	Name           string    `gorm:"size:100;not null" json:"name"`
	Strategy       string    `gorm:"size:16;not null;default:'simultaneous'" json:"strategy"`
	Members        string    `gorm:"size:1000;not null;default:''" json:"-"`
	RingSecs       int       `gorm:"not null;default:0" json:"ringSecs"`
	NoAnswerType   string    `gorm:"size:16;not null;default:''" json:"noAnswerType"`
	NoAnswerTarget string    `gorm:"size:64;not null;default:''" json:"noAnswerTarget"`
	Enabled        bool      `gorm:"not null;default:false" json:"enabled"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

func (RingGroup) TableName() string { return "ring_groups" }

// FollowMe is a user's ordered list of numbers to try, one after another,
// when they don't answer or are offline, before their voicemail.
type FollowMe struct {
	ID        uint      `gorm:"primaryKey" json:"-"`
	Extension string    `gorm:"uniqueIndex;size:20;not null" json:"extension"`
	Enabled   bool      `gorm:"not null;default:false" json:"enabled"`
	Numbers   string    `gorm:"size:500;not null;default:''" json:"-"`
	RingSecs  int       `gorm:"not null;default:0" json:"ringSecs"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (FollowMe) TableName() string { return "follow_me" }

// BlockedCaller is a company-wide block: a number or a prefix ending in "*".
type BlockedCaller struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Pattern   string    `gorm:"uniqueIndex;size:32;not null" json:"pattern"`
	Note      string    `gorm:"size:200;not null;default:''" json:"note"`
	CreatedBy string    `gorm:"size:20;not null;default:''" json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
}

func (BlockedCaller) TableName() string { return "blocked_callers" }
