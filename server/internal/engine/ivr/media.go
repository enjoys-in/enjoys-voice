package ivr

import (
	"context"
	"log/slog"
	"time"
)

type Result string

const (
	Completed   Result = "completed"
	Voicemail   Result = "voicemail"
	Transferred Result = "transferred"
	Announced   Result = "announced"
	Hangup      Result = "hangup"
	Failed      Result = "error"
)

const (
	SayPrefix     = "say:"
	SayOncePrefix = "say-once:"
)

type Call struct {
	ID         string
	Caller     string
	CallerName string
	Dialed     string
}

type CollectOptions struct {
	Valid string
	Tries int
	Wait  time.Duration
	Label string
}

type DigitsOptions struct {
	MaxDigits  int
	Terminator string
	FirstDigit time.Duration
	InterDigit time.Duration
	Label      string
}

type VoicemailOptions struct {
	Greeting   string
	MaxSeconds int
}

// TransferTarget is a department (call queue) or an extension. Attended
// transfers tell the person answering who is calling and connect only once
// they accept.
type TransferTarget struct {
	Department  string
	Extension   string
	RingSeconds int
	Attended    bool
	ExternalSIP bool
}

// Media is everything a flow does on the call; play prompts are file paths,
// "say:" text or "say-once:" (per-call) text.
type Media interface {
	Play(ctx context.Context, prompt string)
	// PlayMessage plays a flow message. With bargeIn a key press stops it and
	// is returned; without it keys are ignored until the message ends.
	PlayMessage(ctx context.Context, prompt string, bargeIn bool) string
	Collect(ctx context.Context, prompt string, o CollectOptions) string
	CollectDigits(ctx context.Context, prompt string, o DigitsOptions) string
	Voicemail(ctx context.Context, mailbox string, o VoicemailOptions)
	Transfer(ctx context.Context, t TransferTarget) bool
	AIAgent(ctx context.Context, agentID string) bool
	// JoinConference keeps the caller in a conference room until they hang
	// up, reporting whether they got in.
	JoinConference(ctx context.Context, room string) bool
	HungUp() bool
}

type ConnectorResult struct {
	OK   bool
	Data any
}

type WebhookRequest struct {
	Body      map[string]any
	TimeoutMs int
}

type WebhookResponse struct {
	Status int
	Data   any
}

type Connectors interface {
	Run(ctx context.Context, connectorID, kind string, payload any, callID string) ConnectorResult
}

type FlowLoader interface {
	Load(ctx context.Context, extension string) (*Flow, error)
}

type BusinessHours string

const (
	Open    BusinessHours = "open"
	Closed  BusinessHours = "closed"
	Holiday BusinessHours = "holiday"
)

type Schedule interface {
	Status(ctx context.Context, now time.Time) (BusinessHours, error)
}

type MeetingLookup interface {
	Lookup(ctx context.Context, url, method string) (string, error)
}

// Services are the non-media integrations; nil fields disable the nodes that need them.
// Conferences admits phone callers to rooms by id and PIN. Admission is
// ok, invalid, locked, full or blocked (too many wrong entries).
type Conferences interface {
	AdmitGuest(ctx context.Context, room, pin, caller string) (string, error)
	GuestBlocked(ctx context.Context, caller string) (bool, error)
}

type Services struct {
	Connectors  Connectors
	Conferences Conferences
	Flows       FlowLoader
	Schedule    Schedule
	Meetings    MeetingLookup
	SoundsPath  string
	Log         *slog.Logger
}
