package store

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

// Forwarding targets of an extension; empty means not set.
type Forwarding struct {
	Busy        string
	NoAnswer    string
	Unavailable string
}

// Profiles reads the per-user call settings the API manages.
type Profiles struct {
	db *gorm.DB
}

func NewProfiles(db *gorm.DB) *Profiles { return &Profiles{db: db} }

func (p *Profiles) DND(ctx context.Context, ext string) (bool, error) {
	var dnd bool
	err := p.db.WithContext(ctx).Raw(`SELECT COALESCE(dnd, false) FROM user_settings WHERE extension = ? LIMIT 1`, ext).Scan(&dnd).Error
	return dnd, err
}

func (p *Profiles) Forwarding(ctx context.Context, ext string) (Forwarding, error) {
	var rows []models.ForwardingRule
	var f Forwarding
	if err := p.db.WithContext(ctx).Where("extension = ?", ext).Find(&rows).Error; err != nil {
		return f, err
	}
	for _, r := range rows {
		switch r.Type {
		case "busy":
			f.Busy = r.Target
		case "noAnswer":
			f.NoAnswer = r.Target
		case "unavailable":
			f.Unavailable = r.Target
		}
	}
	return f, nil
}

// Voicemail reports whether ext takes voicemail: their own setting, or the
// workspace default when they have no settings yet.
func (p *Profiles) Voicemail(ctx context.Context, ext string) (bool, error) {
	var on bool
	err := p.db.WithContext(ctx).Raw(`SELECT COALESCE(
		(SELECT voicemail_enabled FROM user_settings WHERE extension = ? LIMIT 1),
		(SELECT default_voicemail FROM system_settings WHERE id = ?),
		false)`, ext, models.SystemSettingsID).Scan(&on).Error
	return on, err
}

// Blocked reports whether ext has blocked calls from number.
func (p *Profiles) Blocked(ctx context.Context, ext, number string) (bool, error) {
	var n int64
	err := p.db.WithContext(ctx).Raw(`SELECT COUNT(*) FROM blocked_numbers WHERE extension = ? AND number = ?`, ext, number).Scan(&n).Error
	return n > 0, err
}

// WithinHours applies the user's availability windows; a user without
// windows is always available.
func (p *Profiles) WithinHours(ctx context.Context, ext string, now time.Time) (bool, error) {
	var windows []models.UserAvailabilityWindow
	if err := p.db.WithContext(ctx).Where("extension = ?", ext).Find(&windows).Error; err != nil {
		return true, err
	}
	return withinWindows(windows, now), nil
}

func withinWindows(windows []models.UserAvailabilityWindow, now time.Time) bool {
	if len(windows) == 0 {
		return true
	}
	for _, w := range windows {
		if !w.Enabled {
			continue
		}
		loc, err := time.LoadLocation(w.Timezone)
		if err != nil {
			loc = time.UTC
		}
		t := now.In(loc)
		minute := int16(t.Hour()*60 + t.Minute())
		if int16(t.Weekday()) == w.DayOfWeek && minute >= w.StartMinute && minute < w.EndMinute {
			return true
		}
	}
	return false
}

// Prompt is the admin's override text for an announcement key, "" if none.
func (p *Profiles) Prompt(ctx context.Context, key string) (string, error) {
	var text string
	err := p.db.WithContext(ctx).Raw(`SELECT text FROM routing_prompts WHERE prompt_key = ? LIMIT 1`, key).Scan(&text).Error
	return text, err
}
