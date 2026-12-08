// Package events publishes per-user call events for the apps. The Node
// signaling server subscribes and delivers them over its WebSocket in the
// same shape as events raised by the Node SIP stack.
package events

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// Channel must match CALL_EVENTS_CHANNEL in src/services/events.
const Channel = "voice:call-events"

const publishTimeout = time.Second

// Event names and reasons, as in the Node engine's CallNotifyEvent and
// CallNotifyReason.
const (
	Ringing     = "ringing"
	Answered    = "answered"
	Declined    = "declined"
	NoAnswer    = "no_answer"
	Forwarding  = "forwarding"
	Unavailable = "unavailable"
	Failed      = "failed"
	Voicemail   = "voicemail"
	Parked      = "parked"

	ReasonBlocked       = "blocked"
	ReasonBusy          = "busy"
	ReasonNoAnswer      = "no_answer"
	ReasonOffline       = "offline"
	ReasonVoicemail     = "voicemail"
	ReasonDND           = "dnd"
	ReasonError         = "error"
	ReasonForwardFailed = "forward_failed"
)

type Data map[string]any

type message struct {
	Ext   string `json:"ext"`
	Event string `json:"event"`
	Data  Data   `json:"data,omitempty"`
}

type Publisher struct {
	client *redis.Client
	log    *slog.Logger
}

func NewPublisher(client *redis.Client, log *slog.Logger) *Publisher {
	return &Publisher{client: client, log: log.With("component", "events")}
}

// Notify sends event to the apps of the user on ext. Delivery is best
// effort: a user who is not connected, or a failed publish, is not an error
// for the call.
func (p *Publisher) Notify(ext, event string, data Data) {
	if ext == "" {
		return
	}
	b, err := json.Marshal(message{Ext: ext, Event: event, Data: data})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), publishTimeout)
	defer cancel()
	if err := p.client.Publish(ctx, Channel, b).Err(); err != nil {
		p.log.Warn("call event not published", "ext", ext, "event", event, "err", err)
	}
}
