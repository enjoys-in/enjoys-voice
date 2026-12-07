package store

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

// Queues reads the enabled call queues for the engine.
type Queues struct {
	db *gorm.DB
}

func NewQueues(db *gorm.DB) *Queues { return &Queues{db: db} }

func (s *Queues) Queues(ctx context.Context) ([]acd.Queue, error) {
	var rows []models.CallQueue
	err := s.db.WithContext(ctx).
		Preload("Members", func(db *gorm.DB) *gorm.DB { return db.Order("position ASC, id ASC") }).
		Where("enabled = TRUE").Order("name ASC, id ASC").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]acd.Queue, 0, len(rows))
	for _, r := range rows {
		out = append(out, toQueue(r))
	}
	return out, nil
}

func secs(n int) time.Duration { return time.Duration(n) * time.Second }

func toQueue(r models.CallQueue) acd.Queue {
	q := acd.Queue{
		ID: r.Slug, Name: r.Name, Strategy: acd.Strategy(r.Strategy), MOH: r.MOH,
		RingTimeout: secs(r.RingTimeoutSecs), MaxWait: secs(r.MaxWaitSecs), WrapUp: secs(r.WrapUpSecs),
		Announce: secs(r.AnnounceSecs), OfferCallback: r.OfferCallback,
		Overflow: acd.Overflow{Type: r.OverflowType, Target: r.OverflowTarget},
		Agents:   make([]string, 0, len(r.Members)),
		Skills:   make(map[string][]string, len(r.Members)),
	}
	for _, m := range r.Members {
		q.Agents = append(q.Agents, m.Extension)
		if sk := acd.ParseSkills(m.Skills); len(sk) > 0 {
			q.Skills[m.Extension] = sk
		}
	}
	return q
}

// QueueVisit opens a queue_calls row.
type QueueVisit struct {
	Queue     string
	CallID    string
	Caller    string
	Priority  int
	EnteredAt time.Time
}

// QueueCalls writes each caller's visit to a queue, for history.
type QueueCalls struct {
	db *gorm.DB
}

func NewQueueCalls(db *gorm.DB) *QueueCalls { return &QueueCalls{db: db} }

func (s *QueueCalls) Enter(ctx context.Context, v QueueVisit) (int64, error) {
	var id int64
	err := s.db.WithContext(ctx).Raw(`
		INSERT INTO queue_calls (queue_slug, call_id, caller, priority, outcome, agent, entered_at, wait_secs, talk_secs)
		VALUES (?, ?, ?, ?, 'waiting', '', ?, 0, 0) RETURNING id`,
		v.Queue, v.CallID, v.Caller, v.Priority, v.EnteredAt).Scan(&id).Error
	return id, err
}

// Answered records the agent who took the call. A callback keeps its
// outcome and its wait until the caller hung up.
func (s *QueueCalls) Answered(ctx context.Context, row int64, agent string, at time.Time) error {
	return s.db.WithContext(ctx).Exec(`
		UPDATE queue_calls
		   SET agent = ?, answered_at = ?,
		       wait_secs = CASE WHEN outcome = 'callback' THEN wait_secs ELSE GREATEST(0, EXTRACT(EPOCH FROM (?::timestamptz - entered_at))::int) END,
		       outcome = CASE WHEN outcome = 'callback' THEN outcome ELSE 'answered' END
		 WHERE id = ?`, agent, at, at, row).Error
}

// Ended closes the visit. An answered call or a callback keeps its outcome.
func (s *QueueCalls) Ended(ctx context.Context, row int64, outcome string, at time.Time) error {
	return s.db.WithContext(ctx).Exec(`
		UPDATE queue_calls
		   SET ended_at = ?,
		       wait_secs = CASE WHEN answered_at IS NULL AND outcome <> 'callback' THEN GREATEST(0, EXTRACT(EPOCH FROM (?::timestamptz - entered_at))::int) ELSE wait_secs END,
		       talk_secs = CASE WHEN answered_at IS NOT NULL THEN GREATEST(0, EXTRACT(EPOCH FROM (?::timestamptz - answered_at))::int) ELSE 0 END,
		       outcome = CASE WHEN answered_at IS NOT NULL OR outcome = 'callback' THEN outcome ELSE ? END
		 WHERE id = ?`, at, at, at, outcome, row).Error
}
