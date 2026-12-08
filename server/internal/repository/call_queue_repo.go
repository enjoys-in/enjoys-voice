package repository

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

// CallQueueRepository stores call queues with their rosters, and reads the
// engine's per-visit queue history for stats.
type CallQueueRepository interface {
	List(ctx context.Context) ([]models.CallQueue, error)
	Get(ctx context.Context, id uint) (*models.CallQueue, error)
	SlugTaken(ctx context.Context, slug string, exceptID uint) (bool, error)
	Count(ctx context.Context) (int64, error)
	Create(ctx context.Context, q *models.CallQueue) error
	Update(ctx context.Context, q *models.CallQueue) error
	Delete(ctx context.Context, id uint) error
	Stats(ctx context.Context, since time.Time) ([]models.QueueStatsRow, error)
	AgentStats(ctx context.Context, since time.Time) ([]models.QueueAgentStats, error)
}

type callQueueRepo struct {
	db *gorm.DB
}

func NewCallQueueRepository(db *gorm.DB) CallQueueRepository {
	return &callQueueRepo{db: db}
}

func withMembers(db *gorm.DB) *gorm.DB {
	return db.Preload("Members", func(db *gorm.DB) *gorm.DB { return db.Order("position ASC, id ASC") })
}

func (r *callQueueRepo) List(ctx context.Context) ([]models.CallQueue, error) {
	var out []models.CallQueue
	err := withMembers(r.db.WithContext(ctx)).Order("name ASC, id ASC").Find(&out).Error
	return out, err
}

func (r *callQueueRepo) Get(ctx context.Context, id uint) (*models.CallQueue, error) {
	var q models.CallQueue
	if err := withMembers(r.db.WithContext(ctx)).First(&q, id).Error; err != nil {
		return nil, err
	}
	return &q, nil
}

func (r *callQueueRepo) SlugTaken(ctx context.Context, slug string, exceptID uint) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&models.CallQueue{}).Where("slug = ? AND id <> ?", slug, exceptID).Count(&n).Error
	return n > 0, err
}

func (r *callQueueRepo) Count(ctx context.Context) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&models.CallQueue{}).Count(&n).Error
	return n, err
}

func (r *callQueueRepo) Create(ctx context.Context, q *models.CallQueue) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		members := q.Members
		q.Members = nil
		if err := tx.Omit("Members").Create(q).Error; err != nil {
			return err
		}
		q.Members = members
		return insertMembers(tx, q)
	})
}

// Update saves the queue's settings and replaces its roster.
func (r *callQueueRepo) Update(ctx context.Context, q *models.CallQueue) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Members").Save(q).Error; err != nil {
			return err
		}
		if err := tx.Where("queue_id = ?", q.ID).Delete(&models.CallQueueMember{}).Error; err != nil {
			return err
		}
		return insertMembers(tx, q)
	})
}

func insertMembers(tx *gorm.DB, q *models.CallQueue) error {
	if len(q.Members) == 0 {
		return nil
	}
	for i := range q.Members {
		q.Members[i].ID = 0
		q.Members[i].QueueID = q.ID
		q.Members[i].Position = i
	}
	return tx.Create(&q.Members).Error
}

func (r *callQueueRepo) Delete(ctx context.Context, id uint) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("queue_id = ?", id).Delete(&models.CallQueueMember{}).Error; err != nil {
			return err
		}
		return tx.Delete(&models.CallQueue{}, id).Error
	})
}

func (r *callQueueRepo) Stats(ctx context.Context, since time.Time) ([]models.QueueStatsRow, error) {
	var rows []models.QueueStatsRow
	err := r.db.WithContext(ctx).Raw(`
		SELECT c.queue_slug AS queue,
		       COALESCE(MAX(q.name), c.queue_slug) AS name,
		       COUNT(*) AS offered,
		       COUNT(*) FILTER (WHERE c.outcome = 'answered') AS answered,
		       COUNT(*) FILTER (WHERE c.outcome = 'abandoned') AS abandoned,
		       COUNT(*) FILTER (WHERE c.outcome = 'timeout') AS timed_out,
		       COUNT(*) FILTER (WHERE c.outcome = 'overflow') AS overflowed,
		       COUNT(*) FILTER (WHERE c.outcome = 'callback') AS callbacks,
		       COUNT(*) FILTER (WHERE c.outcome = 'callback' AND c.answered_at IS NOT NULL) AS callbacks_done,
		       COALESCE(AVG(c.wait_secs) FILTER (WHERE c.outcome = 'answered'), 0) AS avg_answer_secs,
		       COALESCE(AVG(c.talk_secs) FILTER (WHERE c.answered_at IS NOT NULL), 0) AS avg_talk_secs,
		       COALESCE(MAX(NULLIF(q.service_level_secs, 0)), 20) AS service_level_secs,
		       COALESCE(
		         COUNT(*) FILTER (WHERE c.outcome = 'answered' AND c.wait_secs <= COALESCE(NULLIF(q.service_level_secs, 0), 20))::float8
		         / NULLIF(COUNT(*) FILTER (WHERE c.outcome IN ('answered', 'abandoned', 'timeout')), 0), 0) AS service_level,
		       COALESCE(COUNT(*) FILTER (WHERE c.outcome = 'abandoned')::float8 / NULLIF(COUNT(*), 0), 0) AS abandon_rate
		  FROM queue_calls c
		  LEFT JOIN call_queues q ON q.slug = c.queue_slug
		 WHERE c.entered_at >= ? AND c.outcome <> 'waiting'
		 GROUP BY c.queue_slug
		 ORDER BY offered DESC, c.queue_slug`, since).Scan(&rows).Error
	return rows, err
}

func (r *callQueueRepo) AgentStats(ctx context.Context, since time.Time) ([]models.QueueAgentStats, error) {
	var rows []models.QueueAgentStats
	err := r.db.WithContext(ctx).Raw(`
		SELECT c.agent AS extension,
		       COALESCE(MAX(u.name), '') AS name,
		       COUNT(*) AS answered,
		       COALESCE(AVG(c.talk_secs), 0) AS avg_talk_secs,
		       COALESCE(SUM(c.talk_secs), 0) AS total_talk_secs
		  FROM queue_calls c
		  LEFT JOIN users u ON u.extension = c.agent
		 WHERE c.entered_at >= ? AND c.agent <> '' AND c.answered_at IS NOT NULL
		 GROUP BY c.agent
		 ORDER BY answered DESC, c.agent`, since).Scan(&rows).Error
	return rows, err
}
