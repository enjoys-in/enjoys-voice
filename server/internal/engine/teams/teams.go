// Package teams joins callers to Microsoft Teams meetings through the
// meeting's PSTN dial-in, as the Node engine does.
package teams

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

// DialInHeader carries the meeting's dial-in number.
const DialInHeader = "X-Teams-Number"

const (
	attemptLimit  = 5
	attemptWindow = time.Minute
	endTimeout    = 5 * time.Second
)

type Media interface {
	JoinTeams(ctx context.Context, call ivr.Call, dialIn, confID string, req *drachtio.Request, res *drachtio.Response) bool
}

type Calls interface {
	Retarget(ctx context.Context, callID, to string) error
	End(ctx context.Context, callID, status string, endedAt time.Time) error
}

type Route struct {
	Media         Media
	TrunkEnabled  bool
	DefaultDialIn string
	Calls         Calls
	Log           *slog.Logger

	mu       sync.Mutex
	attempts map[string]*window
}

type window struct {
	count   int
	resetAt time.Time
}

func (r *Route) Handle(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response) {
	confID := call.Route.Target
	log := r.Log.With("component", "teams", "call_id", call.ID, "from", call.Caller, "teams_conf", confID)
	dialIn := strings.TrimSpace(req.Header(DialInHeader))
	if dialIn == "" {
		dialIn = r.DefaultDialIn
	}
	switch {
	case !r.TrunkEnabled:
		r.reject(call, res, 503, "", "failed")
		return
	case dialIn == "":
		log.Warn("teams join without a dial-in number")
		r.reject(call, res, 400, "Missing dial-in number", "failed")
		return
	case !r.allow(call.Caller):
		log.Warn("teams join rate limited")
		r.reject(call, res, 429, "", "failed")
		return
	}

	if err := r.Calls.Retarget(ctx, call.ID, "teams:"+confID); err != nil {
		log.Warn("call log failed", "err", err)
	}
	ic := ivr.Call{ID: call.ID, Caller: call.Caller, CallerName: call.CallerName, Dialed: call.Dialed}
	if r.Media.JoinTeams(ctx, ic, dialIn, confID, req, res) {
		r.end(call.ID, "ended")
		return
	}
	r.end(call.ID, "failed")
}

// allow limits each caller to attemptLimit joins per attemptWindow.
func (r *Route) allow(caller string) bool {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.attempts == nil {
		r.attempts = map[string]*window{}
	}
	for k, w := range r.attempts {
		if now.After(w.resetAt) {
			delete(r.attempts, k)
		}
	}
	w := r.attempts[caller]
	if w == nil {
		r.attempts[caller] = &window{count: 1, resetAt: now.Add(attemptWindow)}
		return true
	}
	if w.count >= attemptLimit {
		return false
	}
	w.count++
	return true
}

func (r *Route) reject(call *dispatch.Call, res *drachtio.Response, status int, reason, callStatus string) {
	_ = res.Send(status, reason, nil)
	r.end(call.ID, callStatus)
}

func (r *Route) end(callID, status string) {
	ctx, cancel := context.WithTimeout(context.Background(), endTimeout)
	defer cancel()
	if err := r.Calls.End(ctx, callID, status, time.Now()); err != nil {
		r.Log.Warn("call log failed", "call_id", callID, "err", err)
	}
}
