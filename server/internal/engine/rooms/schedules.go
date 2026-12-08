package rooms

import (
	"context"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

// EarlyJoin is how long before its start a booked room opens.
const EarlyJoin = 10 * time.Minute

// DBSchedules reads booked rooms from scheduled_conferences.
type DBSchedules struct {
	DB  *gorm.DB
	now func() time.Time
}

func (d DBSchedules) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

func (d DBSchedules) Active(ctx context.Context, id string) (*Schedule, error) {
	now := d.clock()
	var rows []models.ScheduledConference
	if err := d.DB.WithContext(ctx).Where("room = ? AND starts_at <= ? AND ends_at > ?", id, now.Add(EarlyJoin), now).
		Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	b := rows[0]
	exts := []string{b.HostExtension}
	for _, e := range strings.Split(b.Invitees, ",") {
		if e = strings.TrimSpace(e); e != "" {
			exts = append(exts, e)
		}
	}
	var users []struct{ Extension, Name string }
	if err := d.DB.WithContext(ctx).Table("users").Select("extension, name").Where("extension IN ?", exts).Scan(&users).Error; err != nil {
		return nil, err
	}
	names := make(map[string]string, len(users))
	for _, u := range users {
		names[u.Extension] = u.Name
	}
	sc := &Schedule{ID: b.Room, Name: b.Name, Host: b.HostExtension, HostName: names[b.HostExtension], PIN: b.PIN, EndsAt: b.EndsAt,
		Options: Options{MaxMembers: b.MaxMembers, Announce: b.Announce, WaitHost: b.WaitHost, Quiet: b.Quiet}}
	for _, e := range exts[1:] {
		sc.Invitees = append(sc.Invitees, Inviter{Extension: e, Name: names[e]})
	}
	return sc, nil
}

func (d DBSchedules) Reserved(ctx context.Context, id string) (bool, error) {
	var n int64
	err := d.DB.WithContext(ctx).Model(&models.ScheduledConference{}).Where("room = ? AND ends_at > ?", id, d.clock()).Count(&n).Error
	return n > 0, err
}
