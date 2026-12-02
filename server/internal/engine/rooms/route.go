package rooms

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

// DisplayNameHeader is the name the app shows for its user in the room.
const DisplayNameHeader = "X-Display-Name"

const endTimeout = 5 * time.Second

var refusals = map[Admission]struct {
	status int
	reason string
}{
	NotFound:   {404, "No Such Conference"},
	NotInvited: {403, "Not Invited"},
	Locked:     {403, "Conference Locked"},
	Full:       {486, "Conference Full"},
}

type Media interface {
	Conference(ctx context.Context, call ivr.Call, room, member, name string, req *drachtio.Request, res *drachtio.Response) bool
}

type Calls interface {
	Retarget(ctx context.Context, callID, to string) error
	End(ctx context.Context, callID, status string, endedAt time.Time) error
}

// Route puts a user who dials conf<room> into that room, if they are its
// host or were invited.
type Route struct {
	Store *Store
	Media Media
	Calls Calls
	Log   *slog.Logger
}

func (r *Route) Handle(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response) {
	room := call.Route.Target
	log := r.Log.With("component", "conference", "call_id", call.ID, "from", call.Caller, "room", room)

	admission, err := r.Store.Admit(ctx, room, call.Caller)
	if err != nil {
		log.Error("conference admission failed", "err", err)
		_ = res.Send(503, "", nil)
		r.end(call.ID, "failed")
		return
	}
	if refusal, refused := refusals[admission]; refused {
		log.Warn("conference refused", "reason", admission)
		_ = res.Send(refusal.status, refusal.reason, nil)
		r.end(call.ID, "failed")
		return
	}
	if err := r.Store.Ringing(ctx, room, call.Caller); err != nil {
		log.Warn("conference ringing not recorded", "err", err)
	}
	if err := r.Calls.Retarget(ctx, call.ID, "conf:"+room); err != nil {
		log.Warn("call log failed", "err", err)
	}

	name := strings.TrimSpace(req.Header(DisplayNameHeader))
	if name == "" {
		name = call.CallerName
	}
	ic := ivr.Call{ID: call.ID, Caller: call.Caller, CallerName: name, Dialed: call.Dialed}
	if r.Media.Conference(ctx, ic, room, call.Caller, name, req, res) {
		r.end(call.ID, "ended")
		return
	}
	r.end(call.ID, "failed")
}

func (r *Route) end(callID, status string) {
	ctx, cancel := context.WithTimeout(context.Background(), endTimeout)
	defer cancel()
	if err := r.Calls.End(ctx, callID, status, time.Now()); err != nil {
		r.Log.Warn("call log failed", "call_id", callID, "err", err)
	}
}
