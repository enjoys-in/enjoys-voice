package queues

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivrcall"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

const endTimeout = 5 * time.Second

var defaultPrompts = map[string]string{
	"company_closed":   "Our company is currently closed. Please call us during business hours.",
	"no_agents_online": "No agents are currently online. Please call back during working hours.",
}

type Media interface {
	Announce(ctx context.Context, call ivr.Call, prompt string, req *drachtio.Request, res *drachtio.Response)
	Queue(ctx context.Context, call ivr.Call, q acd.Queue, req *drachtio.Request, res *drachtio.Response) (ivrcall.QueueOutcome, string)
}

type BusinessHours interface {
	Status(ctx context.Context, now time.Time) (ivr.BusinessHours, error)
}

type Prompts interface {
	Prompt(ctx context.Context, key string) (string, error)
}

type Calls interface {
	SetStatus(ctx context.Context, callID, status string) error
	Retarget(ctx context.Context, callID, to string) error
	End(ctx context.Context, callID, status string, endedAt time.Time) error
}

// Route sends calls dialled as queue<id> into that queue.
type Route struct {
	Agents  *Agents
	Media   Media
	Hours   BusinessHours
	Prompts Prompts
	Calls   Calls
	Log     *slog.Logger
}

func (r *Route) Handle(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response) {
	log := r.Log.With("component", "queues", "call_id", call.ID, "from", call.Caller, "queue", call.Route.Target)
	q, ok := r.Agents.Queue(call.Route.Target)
	if !ok {
		log.Info("queue not found")
		_ = res.Send(404, "Queue Not Found", nil)
		r.end(call.ID, "failed")
		return
	}
	ic := ivr.Call{ID: call.ID, Caller: call.Caller, CallerName: call.CallerName, Dialed: call.Dialed}
	r.retarget(ctx, call.ID, "queue:"+q.ID, log)

	if status, err := r.Hours.Status(ctx, time.Now()); err == nil && status != ivr.Open {
		log.Info("queue closed: outside business hours")
		r.Media.Announce(ctx, ic, r.prompt(ctx, "company_closed"), req, res)
		r.end(call.ID, "missed")
		return
	}
	online, _, err := r.Agents.Availability(ctx, q)
	if err != nil {
		log.Warn("queue availability lookup failed", "err", err)
	} else if online == 0 && q.Overflow.Type == "" {
		log.Info("queue has no agents online")
		r.Media.Announce(ctx, ic, r.prompt(ctx, "no_agents_online"), req, res)
		r.end(call.ID, "missed")
		return
	}

	if err := r.Calls.SetStatus(ctx, call.ID, "answered"); err != nil {
		log.Warn("call log failed", "err", err)
	}
	outcome, agent := r.Media.Queue(ctx, ic, q, req, res)
	switch outcome {
	case ivrcall.QueueConnected:
		r.retarget(ctx, call.ID, "agent:"+agent, log)
		r.end(call.ID, "ended")
	case ivrcall.QueueOverflowed, ivrcall.QueueCallback:
		r.end(call.ID, "ended")
	case ivrcall.QueueFailed:
		r.end(call.ID, "failed")
	default:
		r.end(call.ID, "missed")
	}
}

func (r *Route) prompt(ctx context.Context, key string) string {
	text, err := r.Prompts.Prompt(ctx, key)
	if text = strings.TrimSpace(text); err != nil || text == "" {
		text = defaultPrompts[key]
	}
	if strings.HasPrefix(text, ivr.SayPrefix) {
		return text
	}
	return ivr.SayPrefix + text
}

func (r *Route) retarget(ctx context.Context, callID, to string, log *slog.Logger) {
	if err := r.Calls.Retarget(ctx, callID, to); err != nil {
		log.Warn("call log failed", "err", err)
	}
}

func (r *Route) end(callID, status string) {
	ctx, cancel := context.WithTimeout(context.Background(), endTimeout)
	defer cancel()
	if err := r.Calls.End(ctx, callID, status, time.Now()); err != nil {
		r.Log.Warn("call log failed", "call_id", callID, "err", err)
	}
}
