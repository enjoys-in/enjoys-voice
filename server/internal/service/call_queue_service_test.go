package service

import (
	"errors"
	"testing"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

func TestValidateQueue(t *testing.T) {
	good := func() *models.CallQueue {
		return &models.CallQueue{Slug: "support", Name: "Support", Strategy: "ring-all", ServiceLevelSecs: 20,
			Members: []models.CallQueueMember{{Extension: "1001", Skills: "spanish,billing"}}}
	}
	if err := validateQueue(good()); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(*models.CallQueue){
		"slug with dash":     func(q *models.CallQueue) { q.Slug = "sup-port" },
		"unknown strategy":   func(q *models.CallQueue) { q.Strategy = "random" },
		"moh with newline":   func(q *models.CallQueue) { q.MOH = "local_stream://moh\nevent" },
		"moh traversal":      func(q *models.CallQueue) { q.MOH = "/sounds/../etc/passwd" },
		"short ring":         func(q *models.CallQueue) { q.RingTimeoutSecs = 2 },
		"duplicate agent":    func(q *models.CallQueue) { q.Members = append(q.Members, models.CallQueueMember{Extension: "1001"}) },
		"bad skill":          func(q *models.CallQueue) { q.Members[0].Skills = "sp anish" },
		"overflow to itself": func(q *models.CallQueue) { q.OverflowType, q.OverflowTarget = "queue", "support" },
		"overflow no target": func(q *models.CallQueue) { q.OverflowType = "voicemail" },
	}
	for name, mutate := range bad {
		q := good()
		mutate(q)
		if err := validateQueue(q); !errors.Is(err, ErrQueueInvalid) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	q := good()
	q.OverflowTarget = "ignored"
	if err := validateQueue(q); err != nil || q.OverflowTarget != "" {
		t.Fatalf("no overflow clears the target: %v %q", err, q.OverflowTarget)
	}
}
