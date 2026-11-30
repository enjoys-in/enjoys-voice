package store

import (
	"context"
	"time"

	"gorm.io/gorm"
)

type CallStart struct {
	ID        string
	From      string
	To        string
	FromName  string
	FromExt   string
	Direction string
	StartedAt time.Time
}

type Calls struct {
	db *gorm.DB
}

func NewCalls(db *gorm.DB) *Calls { return &Calls{db: db} }

func (c *Calls) Start(ctx context.Context, s CallStart, status string) error {
	return c.db.WithContext(ctx).Exec(`
		INSERT INTO call_records (call_id, "from", "to", from_name, from_ext, direction, status, duration, started_at, created_at, cost, billed_secs)
		VALUES (?, ?, ?, ?, NULLIF(?, ''), ?, ?, 0, ?, NOW(), 0, 0)
		ON CONFLICT (call_id) DO UPDATE SET status = EXCLUDED.status`,
		s.ID, s.From, s.To, s.FromName, s.FromExt, s.Direction, status, s.StartedAt).Error
}

func (c *Calls) SetStatus(ctx context.Context, callID, status string) error {
	return c.db.WithContext(ctx).Exec(`UPDATE call_records SET status = ? WHERE call_id = ?`, status, callID).Error
}

// Retarget records where the call actually went, e.g. "queue:sales".
func (c *Calls) Retarget(ctx context.Context, callID, to string) error {
	return c.db.WithContext(ctx).Exec(`UPDATE call_records SET "to" = ? WHERE call_id = ?`, to, callID).Error
}

// Bill records the price of an ended call.
func (c *Calls) Bill(ctx context.Context, callID string, cost float64, currency, prefix string, billedSecs int) error {
	return c.db.WithContext(ctx).Exec(`UPDATE call_records SET cost = ?, currency = ?, rate_prefix = ?, billed_secs = ? WHERE call_id = ?`,
		cost, currency, prefix, billedSecs, callID).Error
}

func (c *Calls) End(ctx context.Context, callID, status string, endedAt time.Time) error {
	return c.db.WithContext(ctx).Exec(`
		UPDATE call_records
		   SET status = ?, ended_at = ?, duration = GREATEST(0, EXTRACT(EPOCH FROM (? - started_at))::int)
		 WHERE call_id = ?`, status, endedAt, endedAt, callID).Error
}
