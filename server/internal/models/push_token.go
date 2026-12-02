package models

import "time"

// Push platforms. FCM tokens wake Android and iOS apps; ios_voip is an APNs
// PushKit token, stored for a future APNs sender.
const (
	PushAndroid = "android"
	PushIOS     = "ios"
	PushIOSVoIP = "ios_voip"
)

// PushToken is a device that can be woken for an incoming call to Extension.
type PushToken struct {
	Token     string    `gorm:"primaryKey;size:512" json:"token"`
	Extension string    `gorm:"size:20;not null;index" json:"extension"`
	Platform  string    `gorm:"size:16;not null" json:"platform"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (PushToken) TableName() string { return "push_tokens" }
