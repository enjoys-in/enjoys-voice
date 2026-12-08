package ivr

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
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

var voiceToken = regexp.MustCompile(`^[A-Za-z0-9_.+-]{0,64}$`)

// Voice picks the TTS engine for spoken prompts; empty fields fall back to
// the flow's choice, then the workspace default.
type Voice struct {
	Provider string `json:"provider,omitempty"`
	ID       string `json:"voice,omitempty"`
}

// Or fills what v leaves empty from base. A provider brings its own voice;
// a voice alone keeps base's provider.
func (v Voice) Or(base Voice) Voice {
	switch {
	case v.Provider != "":
		return v
	case v.ID != "":
		return Voice{Provider: base.Provider, ID: v.ID}
	}
	return base
}

func (v Voice) valid() bool {
	return voiceToken.MatchString(v.Provider) && voiceToken.MatchString(v.ID)
}

// Say is a spoken prompt: "say:text", or "say-once:text" for per-call text
// that is not cached long-term. A chosen voice rides in the prefix as
// "say@provider/voice:text"; an invalid one is dropped.
func Say(text string, once bool, v Voice) string {
	prefix := "say"
	if once {
		prefix = "say-once"
	}
	if v != (Voice{}) && v.valid() {
		prefix += "@" + v.Provider + "/" + v.ID
	}
	return prefix + ":" + text
}

// ParseSay splits a spoken prompt made by Say; ok is false for anything
// else, such as a file path.
func ParseSay(prompt string) (text string, once bool, v Voice, ok bool) {
	head, text, found := strings.Cut(prompt, ":")
	if !found {
		return "", false, Voice{}, false
	}
	kind, spec, voiced := strings.Cut(head, "@")
	switch kind {
	case "say":
	case "say-once":
		once = true
	default:
		return "", false, Voice{}, false
	}
	if voiced {
		v.Provider, v.ID, _ = strings.Cut(spec, "/")
		if !v.valid() {
			v = Voice{}
		}
	}
	return text, once, v, true
}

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

// TransferTarget is a department (call queue), an extension, a phone
// number or a mailbox. Attended transfers tell the person answering who is
// calling and connect only once they accept. Calls to phone numbers go
// through the trunk billed to BillTo, the flow's owner.
type TransferTarget struct {
	Department  string
	Extension   string
	Number      string
	Mailbox     string
	BillTo      string
	RingSeconds int
	Attended    bool
	ExternalSIP bool
}

// QueueRequest puts the caller in a call queue. The Overflow flags let the
// queue's own overflow handle an outcome the flow has no branch for.
type QueueRequest struct {
	Queue               string
	Priority            int
	Skills              []string
	MaxWait             time.Duration
	OverflowTimeout     bool
	OverflowUnavailable bool
}

type QueueResult string

const (
	QueueConnected   QueueResult = "connected"
	QueueTimeout     QueueResult = "timeout"
	QueueUnavailable QueueResult = "unavailable"
	QueueCallback    QueueResult = "callback"
	QueueAbandoned   QueueResult = "abandoned"
	QueueOverflowed  QueueResult = "overflow"
	QueueFailed      QueueResult = "failed"
)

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
	// Queue holds the caller in a call queue until an agent answers or the
	// wait ends.
	Queue(ctx context.Context, r QueueRequest) QueueResult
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
