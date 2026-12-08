package models

import "time"

// CallQueue is an ACD call queue. Slug is what callers dial (queue<slug>)
// and what IVR flows name; zero durations use the engine defaults.
type CallQueue struct {
	ID               uint              `gorm:"primaryKey" json:"id"`
	Slug             string            `gorm:"uniqueIndex;size:32;not null" json:"slug"`
	Name             string            `gorm:"size:100;not null" json:"name"`
	Strategy         string            `gorm:"size:16;not null;default:'longest-idle'" json:"strategy"`
	MOH              string            `gorm:"column:moh;size:255;not null;default:''" json:"moh"`
	RingTimeoutSecs  int               `gorm:"not null;default:0" json:"ringTimeoutSecs"`
	MaxWaitSecs      int               `gorm:"not null;default:0" json:"maxWaitSecs"`
	WrapUpSecs       int               `gorm:"not null;default:0" json:"wrapUpSecs"`
	AnnounceSecs     int               `gorm:"not null;default:0" json:"announceSecs"`
	OfferCallback    bool              `gorm:"not null;default:false" json:"offerCallback"`
	OverflowType     string            `gorm:"size:16;not null;default:''" json:"overflowType"`
	OverflowTarget   string            `gorm:"size:64;not null;default:''" json:"overflowTarget"`
	ServiceLevelSecs int               `gorm:"not null;default:0" json:"serviceLevelSecs"`
	Enabled          bool              `gorm:"not null;default:false" json:"enabled"`
	Members          []CallQueueMember `gorm:"foreignKey:QueueID;constraint:OnDelete:CASCADE" json:"members"`
	CreatedAt        time.Time         `json:"createdAt"`
	UpdatedAt        time.Time         `json:"updatedAt"`
}

func (CallQueue) TableName() string { return "call_queues" }

// CallQueueMember is an agent on a queue's roster; Position is the ring order
// and Skills a comma-separated list matched against callers' needs.
type CallQueueMember struct {
	ID        uint   `gorm:"primaryKey" json:"-"`
	QueueID   uint   `gorm:"uniqueIndex:idx_call_queue_member;not null" json:"-"`
	Extension string `gorm:"uniqueIndex:idx_call_queue_member;size:20;not null" json:"extension"`
	Position  int    `gorm:"not null;default:0" json:"position"`
	Skills    string `gorm:"size:400;not null;default:''" json:"skills"`
}

func (CallQueueMember) TableName() string { return "call_queue_members" }

// QueueCall is one caller's visit to a queue, written by the engine for
// historical stats. Outcome: waiting, answered, abandoned, timeout, overflow
// or callback (answered_at is set once the callback connects).
type QueueCall struct {
	ID         uint64     `gorm:"primaryKey"`
	QueueSlug  string     `gorm:"size:32;not null;index:idx_queue_calls_queue_time,priority:1"`
	CallID     string     `gorm:"size:100;not null;index"`
	Caller     string     `gorm:"size:50;not null;default:''"`
	Priority   int        `gorm:"not null;default:0"`
	Outcome    string     `gorm:"size:16;not null"`
	Agent      string     `gorm:"size:20;not null;default:'';index"`
	EnteredAt  time.Time  `gorm:"not null;index:idx_queue_calls_queue_time,priority:2"`
	AnsweredAt *time.Time `gorm:""`
	EndedAt    *time.Time `gorm:""`
	WaitSecs   int        `gorm:"not null;default:0"`
	TalkSecs   int        `gorm:"not null;default:0"`
}

func (QueueCall) TableName() string { return "queue_calls" }

// QueueStatsReport is the computed (not persisted) history view of the queues.
type QueueStatsReport struct {
	RangeDays int               `json:"rangeDays"`
	Queues    []QueueStatsRow   `json:"queues"`
	Agents    []QueueAgentStats `json:"agents"`
}

// QueueStatsRow: service level is answered within the queue's target over
// answered + abandoned + timed out; abandon rate is over every caller.
type QueueStatsRow struct {
	Queue            string  `json:"queue"`
	Name             string  `json:"name"`
	Offered          int64   `json:"offered"`
	Answered         int64   `json:"answered"`
	Abandoned        int64   `json:"abandoned"`
	TimedOut         int64   `json:"timedOut"`
	Overflowed       int64   `json:"overflowed"`
	Callbacks        int64   `json:"callbacks"`
	CallbacksDone    int64   `json:"callbacksDone"`
	AbandonRate      float64 `json:"abandonRate"`
	AvgAnswerSecs    float64 `json:"avgAnswerSecs"`
	AvgTalkSecs      float64 `json:"avgTalkSecs"`
	ServiceLevel     float64 `json:"serviceLevel"`
	ServiceLevelSecs int     `json:"serviceLevelSecs"`
}

type QueueAgentStats struct {
	Extension     string  `json:"extension"`
	Name          string  `json:"name"`
	Answered      int64   `json:"answered"`
	AvgTalkSecs   float64 `json:"avgTalkSecs"`
	TotalTalkSecs int64   `json:"totalTalkSecs"`
}
