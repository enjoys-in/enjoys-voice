package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// CallRecord is a call_records row as webhooks report it.
type CallRecord struct {
	ID        string
	From      string
	To        string
	FromName  string
	Direction string
	Status    string
	StartedAt time.Time
	EndedAt   *time.Time
	Duration  int
	FromExt   string
	ToExt     string
	Cost      float64
	Currency  string
}

// Webhook is an enabled webhook with its signing secret.
type Webhook struct {
	ID     uint
	Owner  string
	URL    string
	Secret string
	// Events are the subscribed event names; none means every event.
	Events []string
}

type Webhooks struct {
	db *gorm.DB
}

func NewWebhooks(db *gorm.DB) *Webhooks { return &Webhooks{db: db} }

// Call returns a call's record, or nil when there is none.
func (w *Webhooks) Call(ctx context.Context, callID string) (*CallRecord, error) {
	var r CallRecord
	err := w.db.WithContext(ctx).Raw(`
		SELECT call_id, "from", "to", COALESCE(from_name, ''), COALESCE(direction, ''), status, started_at, ended_at,
		       COALESCE(duration, 0), COALESCE(from_ext, ''), COALESCE(to_ext, ''), COALESCE(cost, 0), COALESCE(currency, '')
		  FROM call_records WHERE call_id = ? LIMIT 1`, callID).Row().
		Scan(&r.ID, &r.From, &r.To, &r.FromName, &r.Direction, &r.Status, &r.StartedAt, &r.EndedAt,
			&r.Duration, &r.FromExt, &r.ToExt, &r.Cost, &r.Currency)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// Extensions resolves call parties (an extension, username or mobile
// number) to the local users' extensions; outside numbers resolve to none.
func (w *Webhooks) Extensions(ctx context.Context, parties ...string) ([]string, error) {
	var exts []string
	err := w.db.WithContext(ctx).Raw(`
		SELECT DISTINCT extension FROM users
		 WHERE extension IN ? OR username IN ? OR mobile IN ?`, parties, parties, parties).Scan(&exts).Error
	return exts, err
}

// Enabled returns the owners' enabled webhooks.
func (w *Webhooks) Enabled(ctx context.Context, owners []string) ([]Webhook, error) {
	var rows []struct {
		ID             uint
		OwnerExtension string
		URL            string
		Secret         string
		Events         string
	}
	err := w.db.WithContext(ctx).Raw(`
		SELECT id, owner_extension, url, COALESCE(secret, '') AS secret, COALESCE(events, '') AS events
		  FROM webhooks WHERE enabled AND owner_extension IN ?`, owners).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]Webhook, 0, len(rows))
	for _, r := range rows {
		h := Webhook{ID: r.ID, Owner: r.OwnerExtension, URL: r.URL, Secret: r.Secret}
		for _, e := range strings.Split(r.Events, ",") {
			if e = strings.TrimSpace(e); e != "" {
				h.Events = append(h.Events, e)
			}
		}
		out = append(out, h)
	}
	return out, nil
}
