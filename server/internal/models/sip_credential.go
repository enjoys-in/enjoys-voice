package models

import "time"

type SipCredential struct {
	Extension string    `gorm:"primaryKey;size:20"`
	SecretEnc string    `gorm:"column:secret_enc;not null"`
	CreatedAt time.Time `gorm:"not null"`
	UpdatedAt time.Time `gorm:"not null"`
}

func (SipCredential) TableName() string { return "sip_credentials" }
