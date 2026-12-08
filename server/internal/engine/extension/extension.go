// Package extension connects calls to internal extensions, as the Node
// engine does: schedule gate, Do Not Disturb, ringing the registered device
// and, when it cannot be reached, forwarding, voicemail or an announcement.
package extension

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/media"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/transfer"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

const teardownTimeout = 5 * time.Second

const (
	promptCompanyClosed   = "company_closed"
	promptUserOffSchedule = "user_unavailable_by_schedule"
)

var defaultPrompts = map[string]string{
	promptCompanyClosed:   "Our company is currently closed. Please call us during business hours.",
	promptUserOffSchedule: "The person you are trying to reach is currently unavailable. Please try again later.",
}

type reason int

const (
	offline reason = iota
	busy
	noAnswer
)

var reasonNames = map[reason]string{offline: events.ReasonOffline, busy: events.ReasonBusy, noAnswer: events.ReasonNoAnswer}

var announcements = map[reason]string{
	offline:  "The person you are trying to reach is not available right now. Please try again later.",
	busy:     "The person you are trying to reach is currently busy. Please try again later.",
	noAnswer: "The person you are trying to reach is not answering. Please try again later.",
}

type Media interface {
	VoicemailEnabled() bool
	Voicemail(ctx context.Context, call ivr.Call, mailbox string, req *drachtio.Request, res *drachtio.Response) bool
	Announce(ctx context.Context, call ivr.Call, prompt string, req *drachtio.Request, res *drachtio.Response)
	RingGroup(ctx context.Context, call ivr.Call, g store.RingGroup, fromTrunk bool, req *drachtio.Request, res *drachtio.Response) string
}

type Users interface {
	Exists(ctx context.Context, ext string) (bool, error)
}

type Registrations interface {
	Get(ctx context.Context, ext string) (*store.Registration, error)
}

type Profiles interface {
	DND(ctx context.Context, ext string) (bool, error)
	Voicemail(ctx context.Context, ext string) (bool, error)
	Forwarding(ctx context.Context, ext string) (store.Forwarding, error)
	Blocked(ctx context.Context, ext, number string) (bool, error)
	WithinHours(ctx context.Context, ext string, now time.Time) (bool, error)
	Prompt(ctx context.Context, key string) (string, error)
	FollowMe(ctx context.Context, ext string) ([]string, time.Duration, error)
}

type BusinessHours interface {
	Status(ctx context.Context, now time.Time) (ivr.BusinessHours, error)
}

// Mobiles rings a user's own phone number through the trunk; CallMobile
// reports false, leaving the caller untouched, when it cannot.
type Mobiles interface {
	Mobile(ctx context.Context, ext string) (string, error)
	CallMobile(ctx context.Context, call *dispatch.Call, req *drachtio.Request, number, failStatus string) bool
}

// Notifier tells a user's apps what is happening to their call.
type Notifier interface {
	Notify(ext, event string, data events.Data)
}

type Calls interface {
	SetStatus(ctx context.Context, callID, status string) error
	End(ctx context.Context, callID, status string, endedAt time.Time) error
}

type Deps struct {
	SIP           func() *drachtio.Client
	Media         Media
	Users         Users
	Registrations Registrations
	Profiles      Profiles
	Hours         BusinessHours
	Mobiles       Mobiles
	Events        Notifier
	Calls         Calls
	RingTimeout   time.Duration
	// BlockedRing is how long a blocked caller hears ringing before busy.
	BlockedRing time.Duration
	// Anchor puts internal calls' media on FreeSWITCH; nil rings the callee
	// directly (media flows between the two devices).
	Anchor Anchor
	// Transfers lets the parties of anchored calls transfer with SIP REFER;
	// nil turns it off.
	Transfers *transfer.Service
	// Push wakes the callee's mobile app; nil disables push. WakeWait is how
	// long an offline callee's woken app has to register.
	Push       Pusher
	PushAlways bool
	WakeWait   time.Duration
	Log        *slog.Logger
}

type Service struct {
	Deps
}

func New(d Deps) *Service {
	d.Log = d.Log.With("component", "extension")
	return &Service{Deps: d}
}

// Handle connects a call routed to an internal extension.
func (s *Service) Handle(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response) {
	target := call.Route.Target
	log := s.Log.With("call_id", call.ID, "from", call.Caller, "to", target)

	if key := s.scheduleGate(ctx, target, log); key != "" {
		log.Info("extension closed by schedule", "prompt", key)
		s.Media.Announce(ctx, ivrCall(call), s.prompt(ctx, key), req, res)
		s.end(call.ID, "missed")
		return
	}

	reg, err := s.Registrations.Get(ctx, target)
	if err != nil {
		log.Warn("registration lookup failed", "err", err)
	}
	reg, left := s.wake(ctx, call, req, res, target, reg, log)
	if left {
		log.Info("caller cancelled while the callee's app was waking")
		s.end(call.ID, "missed")
		return
	}
	if reg != nil {
		if dnd, _ := s.Profiles.DND(ctx, target); dnd {
			s.doNotDisturb(ctx, call, req, res, target, log)
			return
		}
		s.ring(ctx, call, req, res, target, reg, log)
		return
	}

	if ok, _ := s.Users.Exists(ctx, target); !ok && (call.Widget == nil || call.Widget.RouteType != "extension") {
		log.Info("unknown extension")
		_ = res.Send(480, "", nil)
		s.end(call.ID, "missed")
		return
	}
	s.unreachable(ctx, call, req, res, target, offline, log)
}

// HandleVoicemail sends a call straight to the mailbox in its route.
func (s *Service) HandleVoicemail(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response) {
	if !s.Media.VoicemailEnabled() {
		_ = res.Send(480, "", nil)
		s.end(call.ID, "missed")
		return
	}
	s.end(call.ID, savedStatus(s.Media.Voicemail(ctx, ivrCall(call), call.Route.Target, req, res), "missed"))
}

// scheduleGate returns the announcement key when the company is closed or
// the callee is outside their own hours. Lookup errors never block calls.
func (s *Service) scheduleGate(ctx context.Context, ext string, log *slog.Logger) string {
	now := time.Now()
	if status, err := s.Hours.Status(ctx, now); err != nil {
		log.Warn("business hours lookup failed", "err", err)
	} else if status != ivr.Open {
		return promptCompanyClosed
	}
	if ok, err := s.Profiles.WithinHours(ctx, ext, now); err != nil {
		log.Warn("availability lookup failed", "err", err)
	} else if !ok {
		return promptUserOffSchedule
	}
	return ""
}

func (s *Service) ring(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response, target string, reg *store.Registration, log *slog.Logger) {
	if blocked, _ := s.Profiles.Blocked(ctx, target, call.Caller); blocked {
		s.blockedRing(ctx, call, req, res, log)
		return
	}

	log.Info("ringing extension", "contact", reg.Contact)
	s.notify(call, events.Ringing, events.Data{"target": target})
	uri := contactURI(reg.Contact)
	if s.Anchor != nil {
		ac, timedOut, err := s.Anchor.Connect(ctx, call, req, uri, s.RingTimeout)
		switch {
		case err == nil:
			log.Info("media anchored through FreeSWITCH")
			if l, ok := ac.(Transferable); ok && s.Transfers != nil {
				s.transferable(ctx, call, target, l, log)
				return
			}
			s.hold(ctx, call, target, ac.Done(), ac.Hangup, log)
			return
		case !errors.Is(err, ErrAnchorUnavailable):
			s.ringFailed(ctx, call, req, res, target, timedOut, err, log)
			return
		}
		log.Warn("media anchoring unavailable, ringing directly")
	}
	uas, uac, timedOut, err := s.bridge(ctx, call, req, target, uri, true, s.RingTimeout)
	if err == nil {
		s.connected(ctx, call, target, uas, uac, log)
		return
	}
	s.ringFailed(ctx, call, req, res, target, timedOut, err, log)
}

// ringFailed handles a callee that didn't take the call: caller cancel, no
// answer, busy / declined, unreachable, or an unexpected failure.
func (s *Service) ringFailed(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response, target string, timedOut bool, err error, log *slog.Logger) {
	status := sipStatus(err)
	switch {
	case req.IsCanceled():
		log.Info("caller cancelled")
		s.end(call.ID, "missed")
	case timedOut || status == 408:
		log.Info("no answer")
		s.forwardOr(ctx, call, req, res, target, noAnswer, log)
	case status == 486 || status == 603:
		log.Info("callee busy or declined", "status", status)
		s.declined(ctx, call, req, res, target, status, log)
	case status == 0 || status == 404 || status == 410 || status == 480 || status == 500 || status == 503:
		log.Info("callee unreachable", "status", status, "err", err)
		s.unreachable(ctx, call, req, res, target, offline, log)
	default:
		log.Warn("call to extension failed", "status", status, "err", err)
		s.notify(call, events.Failed, events.Data{"reason": events.ReasonError})
		if !res.Finished() {
			_ = res.Send(503, "", nil)
		}
		s.end(call.ID, "missed")
	}
}

// forwardOr forwards on no answer when the callee set a target for it, else
// runs the unreachable chain.
func (s *Service) forwardOr(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response, target string, why reason, log *slog.Logger) {
	fwd, err := s.Profiles.Forwarding(ctx, target)
	if err != nil {
		log.Warn("forwarding lookup failed", "err", err)
	}
	if fwd.NoAnswer != "" {
		s.forward(ctx, call, req, res, fwd.NoAnswer, log)
		return
	}
	s.notify(call, events.NoAnswer, nil)
	s.unreachable(ctx, call, req, res, target, why, log)
}

// declined handles a callee who turned the call down or is busy: their
// busy-forward target, else voicemail when they take it, else the busy
// announcement. Their mobile isn't rung, since they just declined. A 603 is
// logged as "declined" (busy stays "missed") so it shows in their history.
func (s *Service) declined(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response, target string, sipStatus int, log *slog.Logger) {
	logged := "missed"
	if sipStatus == 603 {
		logged = "declined"
	}
	fwd, err := s.Profiles.Forwarding(ctx, target)
	if err != nil {
		log.Warn("forwarding lookup failed", "err", err)
	}
	if fwd.Busy != "" {
		s.forward(ctx, call, req, res, fwd.Busy, log)
		return
	}
	if s.takesVoicemail(ctx, target, log) {
		log.Info("callee declined: voicemail")
		s.notify(call, events.Declined, events.Data{"reason": events.ReasonVoicemail})
		s.end(call.ID, savedStatus(s.Media.Voicemail(ctx, ivrCall(call), target, req, res), logged))
		return
	}
	s.notify(call, events.Declined, events.Data{"reason": events.ReasonBusy})
	s.Media.Announce(ctx, ivrCall(call), ivr.SayPrefix+announcements[busy], req, res)
	s.end(call.ID, logged)
}

// takesVoicemail is the engine's voicemail switch combined with the
// callee's own setting (or the workspace default). It decides voicemail when
// the callee declines, is offline or is on Do Not Disturb.
func (s *Service) takesVoicemail(ctx context.Context, ext string, log *slog.Logger) bool {
	if !s.Media.VoicemailEnabled() {
		return false
	}
	on, err := s.Profiles.Voicemail(ctx, ext)
	if err != nil {
		log.Warn("voicemail setting lookup failed", "err", err)
	}
	return on
}

// blockedRing lets a blocked caller hear ringing for a while, then busy, so
// they can't tell they were blocked. The callee's device never rings.
func (s *Service) blockedRing(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response, log *slog.Logger) {
	log.Info("caller blocked by callee: ringing, then busy", "for", s.BlockedRing)
	_ = res.Send(180, "", nil)
	if ringOut(ctx, s.BlockedRing, req.Canceled()) && !res.Finished() {
		_ = res.Send(486, "Busy Here", nil)
		s.notify(call, events.Declined, events.Data{"reason": events.ReasonBusy})
	}
	s.end(call.ID, "missed")
}

// ringOut waits d unless the caller hangs up first; true when it ran out.
func ringOut(ctx context.Context, d time.Duration, canceled <-chan struct{}) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-canceled:
		return false
	case <-ctx.Done():
		return false
	}
}

// unreachable is the fallback when the callee's device cannot take the
// call: their mobile, forward-on-unavailable, then voicemail (only when
// offline), then a spoken announcement.
func (s *Service) unreachable(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response, target string, why reason, log *slog.Logger) {
	if s.followMe(ctx, call, req, res, target, log) {
		return
	}
	if s.callMobile(ctx, call, req, target, "unreachable") {
		return
	}
	if fwd, err := s.Profiles.Forwarding(ctx, target); err == nil && fwd.Unavailable != "" {
		s.forward(ctx, call, req, res, fwd.Unavailable, log)
		return
	}
	missed := "missed"
	if why == offline {
		missed = "unreachable"
		if s.takesVoicemail(ctx, target, log) {
			log.Info("callee offline: voicemail")
			s.notify(call, events.Unavailable, events.Data{"target": target, "reason": events.ReasonVoicemail})
			s.end(call.ID, savedStatus(s.Media.Voicemail(ctx, ivrCall(call), target, req, res), missed))
			return
		}
	}
	s.notify(call, events.Unavailable, events.Data{"target": target, "reason": reasonNames[why]})
	s.Media.Announce(ctx, ivrCall(call), ivr.SayPrefix+announcements[why], req, res)
	s.end(call.ID, missed)
}

func (s *Service) doNotDisturb(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response, target string, log *slog.Logger) {
	s.notify(call, events.Unavailable, events.Data{"target": target, "reason": events.ReasonDND})
	if s.takesVoicemail(ctx, target, log) {
		log.Info("callee on do not disturb: voicemail")
		s.end(call.ID, savedStatus(s.Media.Voicemail(ctx, ivrCall(call), target, req, res), "missed"))
		return
	}
	log.Info("callee on do not disturb")
	_ = res.Send(480, "Do Not Disturb", &drachtio.SendOptions{Headers: drachtio.Headers{"Reason": `SIP;cause=480;text="Do Not Disturb"`}})
	s.end(call.ID, "missed")
}

func (s *Service) forward(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response, to string, log *slog.Logger) {
	log = log.With("forward_to", to)
	reg, err := s.Registrations.Get(ctx, to)
	if err != nil || reg == nil {
		log.Info("forward target not registered", "err", err)
		if s.callMobile(ctx, call, req, to, "failed") {
			return
		}
		s.notify(call, events.Unavailable, nil)
		_ = res.Send(480, "", nil)
		s.end(call.ID, "missed")
		return
	}
	log.Info("forwarding call")
	s.notify(call, events.Forwarding, events.Data{"target": to})
	uas, uac, _, err := s.bridge(ctx, call, req, to, contactURI(reg.Contact), false, 0)
	if err != nil {
		log.Info("forward failed", "err", err)
		s.notify(call, events.Failed, events.Data{"reason": events.ReasonForwardFailed})
		if !res.Finished() {
			_ = res.Send(503, "", nil)
		}
		if req.IsCanceled() {
			s.end(call.ID, "missed")
		} else {
			s.end(call.ID, "failed")
		}
		return
	}
	s.connected(ctx, call, to, uas, uac, log)
}

// bridge rings uri as the B leg of call. With noPassFailure a B-leg failure
// is not relayed, so the caller can be offered a fallback. A positive
// timeout cancels the B leg if it has not answered by then.
func (s *Service) bridge(ctx context.Context, call *dispatch.Call, req *drachtio.Request, to, uri string, noPassFailure bool, timeout time.Duration) (uas, uac *drachtio.Dialog, timedOut bool, err error) {
	srf := s.SIP()
	if srf == nil {
		return nil, nil, false, errors.New("sip client not connected")
	}
	ringCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var expired atomic.Bool
	opts := drachtio.B2BUAOptions{
		CallingNumber:        call.Caller,
		CallingName:          call.CallerName,
		CalledNumber:         to,
		ProxyResponseHeaders: []string{"Allow", "Supported"},
		NoPassFailure:        noPassFailure,
	}
	if timeout > 0 {
		timer := time.AfterFunc(timeout, func() {
			expired.Store(true)
			cancel()
		})
		defer timer.Stop()
		opts.OnFinalizedUAC = func(*drachtio.Dialog) { timer.Stop() }
	}
	uas, uac, err = srf.CreateB2BUA(ringCtx, req, uri, opts)
	return uas, uac, expired.Load(), err
}

// connected holds a direct (B2BUA) call until either leg hangs up or the
// engine stops.
func (s *Service) connected(ctx context.Context, call *dispatch.Call, target string, uas, uac *drachtio.Dialog, log *slog.Logger) {
	media.RelayReinvites(uas, media.DialogOffer(uac), log)
	media.RelayReinvites(uac, media.DialogOffer(uas), log)
	done := make(chan struct{})
	go func() {
		select {
		case <-uas.Done():
		case <-uac.Done():
		case <-ctx.Done():
		}
		close(done)
	}()
	s.hold(ctx, call, target, done, func(tctx context.Context) {
		_ = uas.Destroy(tctx, nil)
		_ = uac.Destroy(tctx, nil)
	}, log)
}

// hold marks a call answered, waits until done closes (or the engine stops),
// then hangs it up and logs it as ended.
func (s *Service) hold(ctx context.Context, call *dispatch.Call, target string, done <-chan struct{}, hangup func(context.Context), log *slog.Logger) {
	log.Info("call connected")
	s.notify(call, events.Answered, events.Data{"target": target})
	if err := s.Calls.SetStatus(ctx, call.ID, "answered"); err != nil {
		log.Warn("call log failed", "err", err)
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
	tctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
	defer cancel()
	hangup(tctx)
	log.Info("call ended")
	s.end(call.ID, "ended")
}

// Transferable is an anchored call whose legs can be handed to transfer.
type Transferable interface {
	Legs() (caller, callee *transfer.Leg)
}

// transferable holds an anchored call whose parties may transfer each
// other; callers from outside (trunk, widget) may not.
func (s *Service) transferable(ctx context.Context, call *dispatch.Call, target string, l Transferable, log *slog.Logger) {
	caller, callee := l.Legs()
	caller.Number, caller.Name = call.Caller, call.CallerName
	if !call.FromTrunk && call.Widget == nil {
		caller.User = call.Caller
	}
	callee.User, callee.Number = target, target
	log.Info("call connected")
	s.notify(call, events.Answered, events.Data{"target": target})
	if err := s.Calls.SetStatus(ctx, call.ID, "answered"); err != nil {
		log.Warn("call log failed", "err", err)
	}
	status := s.Transfers.Bridge(call.ID, caller, callee).Run(ctx)
	log.Info("call ended", "status", status)
	s.end(call.ID, status)
}

// followMe rings the callee's follow-me numbers one after another, then
// their voicemail when they take it. False leaves the caller untouched.
func (s *Service) followMe(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response, target string, log *slog.Logger) bool {
	numbers, ring, err := s.Profiles.FollowMe(ctx, target)
	if err != nil {
		log.Warn("follow-me lookup failed", "err", err)
	}
	if len(numbers) == 0 {
		return false
	}
	g := store.RingGroup{Extension: target, Sequential: true, Members: numbers, Ring: ring}
	if s.takesVoicemail(ctx, target, log) {
		g.NoAnswer = store.Destination{Type: "voicemail", Target: target}
	}
	status := s.Media.RingGroup(ctx, ivrCall(call), g, call.FromTrunk, req, res)
	if status == "" {
		return false
	}
	log.Info("follow-me ended", "status", status)
	s.end(call.ID, status)
	return true
}

// callMobile tries the user's own phone. Calls that came in from the trunk
// are never sent back out to it.
func (s *Service) callMobile(ctx context.Context, call *dispatch.Call, req *drachtio.Request, ext, failStatus string) bool {
	if s.Mobiles == nil || call.FromTrunk {
		return false
	}
	mobile, err := s.Mobiles.Mobile(ctx, ext)
	if err != nil || mobile == "" {
		return false
	}
	return s.Mobiles.CallMobile(ctx, call, req, mobile, failStatus)
}

// notify sends a call event to the caller's apps.
func (s *Service) notify(call *dispatch.Call, event string, data events.Data) {
	if s.Events == nil {
		return
	}
	if data == nil {
		data = events.Data{}
	}
	data["callId"] = call.ID
	s.Events.Notify(call.Caller, event, data)
}

func (s *Service) prompt(ctx context.Context, key string) string {
	text, err := s.Profiles.Prompt(ctx, key)
	if text = strings.TrimSpace(text); err != nil || text == "" {
		text = defaultPrompts[key]
	}
	if strings.HasPrefix(text, ivr.SayPrefix) {
		return text
	}
	return ivr.SayPrefix + text
}

func (s *Service) end(callID, status string) {
	ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
	defer cancel()
	if err := s.Calls.End(ctx, callID, status, time.Now()); err != nil {
		s.Log.Warn("call log failed", "call_id", callID, "err", err)
	}
}

func ivrCall(c *dispatch.Call) ivr.Call {
	return ivr.Call{ID: c.ID, Caller: c.Caller, CallerName: c.CallerName, Dialed: c.Dialed}
}

func savedStatus(saved bool, otherwise string) string {
	if saved {
		return "voicemail"
	}
	return otherwise
}

func sipStatus(err error) int {
	var se *drachtio.SipError
	if errors.As(err, &se) {
		return se.Status
	}
	return 0
}

// contactURI is the URI of a Contact header value: inside angle brackets,
// else up to the header parameters.
func contactURI(contact string) string {
	if i := strings.IndexByte(contact, '<'); i >= 0 {
		if j := strings.IndexByte(contact[i:], '>'); j > 0 {
			return contact[i+1 : i+j]
		}
	}
	uri, _, _ := strings.Cut(strings.TrimSpace(contact), ";")
	return uri
}
