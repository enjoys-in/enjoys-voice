package ivrcall

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

const (
	queueGreeting     = "Please hold while we connect you to an agent."
	queueTimedOut     = "All of our agents are busy. Please try again later. Goodbye."
	queueNoAgents     = "No agents are available right now. Please try again later. Goodbye."
	queuePosition     = "You are caller number %d in line."
	queueCallbackHint = "To hang up and be called back without losing your place in line, press 1."
	queueCallbackOK   = "Thank you. We will call you back at %s as soon as an agent is free. Goodbye."
	queuePoll         = 1500 * time.Millisecond
	maxOverflowHops   = 3
)

var (
	extensionNumber = regexp.MustCompile(`^\d{4,7}$`)
	phoneNumber     = regexp.MustCompile(`^\+?\d{7,15}$`)
)

type QueueConfig struct {
	MOH         string
	RingTimeout time.Duration
	MaxWait     time.Duration
	Domain      string
}

// QueueAgents assigns queue callers to agents (queues.Agents).
type QueueAgents interface {
	Queue(id string) (acd.Queue, bool)
	IDs() []string
	Availability(ctx context.Context, q acd.Queue) (online, available int, err error)
	Enqueue(ctx context.Context, q acd.Queue, c acd.Caller) error
	Touch(ctx context.Context, q acd.Queue, callID string)
	Claim(ctx context.Context, q acd.Queue, callID string) ([]acd.Target, error)
	Drop(ctx context.Context, callID string, exts ...string)
	NoAnswer(ctx context.Context, q acd.Queue, callID string, exts ...string)
	Connected(ctx context.Context, q acd.Queue, callID, ext string)
	Leave(ctx context.Context, q acd.Queue, callID string)
	Wait(ctx context.Context, q acd.Queue, callID string) (int, time.Duration, error)
	AwaitCallback(ctx context.Context, q acd.Queue, callID string) error
	DueCallbacks(ctx context.Context, q acd.Queue) ([]acd.Caller, error)
	TakeCallback(ctx context.Context, q acd.Queue, callID string) (bool, error)
	RetryCallback(ctx context.Context, q acd.Queue, callID string, at time.Time, tried bool)
}

// QueueHistory records each caller's visit to a queue (store.QueueCalls).
type QueueHistory interface {
	Enter(ctx context.Context, v store.QueueVisit) (int64, error)
	Answered(ctx context.Context, row int64, agent string, at time.Time) error
	Ended(ctx context.Context, row int64, outcome string, at time.Time) error
}

type QueueOutcome = ivr.QueueResult

const (
	QueueConnected   = ivr.QueueConnected
	QueueAbandoned   = ivr.QueueAbandoned
	QueueTimeout     = ivr.QueueTimeout
	QueueUnavailable = ivr.QueueUnavailable
	QueueCallback    = ivr.QueueCallback
	QueueOverflowed  = ivr.QueueOverflowed
	QueueFailed      = ivr.QueueFailed
)

// Queue answers a caller who dialled the queue and holds them until an
// agent answers; the queue's overflow takes them when nobody does. It
// returns when the call is over, with the agent who took it.
func (s *Service) Queue(ctx context.Context, call ivr.Call, q acd.Queue, req *drachtio.Request, res *drachtio.Response) (QueueOutcome, string) {
	log := s.log.With("call_id", call.ID, "from", call.Caller)
	m, callCtx, hangup, err := s.connect(ctx, call, req, res, log)
	if err != nil {
		return QueueFailed, ""
	}
	defer hangup()
	return m.queue(callCtx, q, ivr.QueueRequest{Queue: q.ID, OverflowTimeout: true, OverflowUnavailable: true})
}

// Queue runs an IVR queue node.
func (m *media) Queue(ctx context.Context, r ivr.QueueRequest) ivr.QueueResult {
	q, ok := m.queueFor(r.Queue)
	if !ok {
		m.log.Warn("ivr queue not found", "queue", r.Queue)
		if r.OverflowUnavailable {
			m.Play(ctx, ivr.SayPrefix+transferFailed)
		}
		return QueueUnavailable
	}
	if m.closed(ctx) {
		m.log.Info("ivr queue outside business hours", "queue", q.ID)
		if r.OverflowUnavailable {
			m.Play(ctx, ivr.SayPrefix+companyClosed)
		}
		return QueueUnavailable
	}
	out, _ := m.queue(ctx, q, r)
	return out
}

// queue holds the caller in q, sending them to the queue's overflow for the
// outcomes r allows.
func (m *media) queue(ctx context.Context, q acd.Queue, r ivr.QueueRequest) (QueueOutcome, string) {
	agents := m.svc.agents
	if agents == nil {
		return QueueFailed, ""
	}
	online, _, err := agents.Availability(ctx, q)
	if err != nil {
		m.log.Warn("queue availability lookup failed", "queue", q.ID, "err", err)
	} else if online == 0 {
		m.log.Info("queue has no agents online", "queue", q.ID)
		if r.OverflowUnavailable {
			return m.overflow(ctx, q, r, QueueUnavailable, queueNoAgents)
		}
		return QueueUnavailable, ""
	}
	out, agent := m.holdForAgent(ctx, q, r)
	if out == QueueTimeout && r.OverflowTimeout {
		return m.overflow(ctx, q, r, QueueTimeout, queueTimedOut)
	}
	return out, agent
}

// overflow sends the caller where the queue says once nobody can take
// them, or says goodbye.
func (m *media) overflow(ctx context.Context, q acd.Queue, r ivr.QueueRequest, why QueueOutcome, goodbye string) (QueueOutcome, string) {
	o := q.Overflow
	if o.Type == "" || m.overflows >= maxOverflowHops || m.HungUp() {
		if !m.HungUp() {
			m.Play(ctx, ivr.SayPrefix+goodbye)
		}
		return why, ""
	}
	m.overflows++
	log := m.log.With("queue", q.ID, "overflow", o.Type, "target", o.Target, "reason", why)
	log.Info("queue overflow")
	switch o.Type {
	case acd.OverflowExtension:
		if m.transferToExtension(ctx, ivr.TransferTarget{Extension: o.Target}) {
			return QueueOverflowed, o.Target
		}
		return why, ""
	case acd.OverflowVoicemail:
		if m.record(ctx, o.Target, ivr.VoicemailOptions{}) {
			return QueueOverflowed, ""
		}
	case acd.OverflowQueue:
		if next, ok := m.queueFor(o.Target); ok {
			return m.queue(ctx, next, ivr.QueueRequest{Queue: next.ID, Priority: r.Priority, OverflowTimeout: true, OverflowUnavailable: true})
		}
	case acd.OverflowIVR:
		if m.runFlow(ctx, o.Target, log) {
			return QueueOverflowed, ""
		}
	}
	if !m.HungUp() {
		m.Play(ctx, ivr.SayPrefix+goodbye)
	}
	return why, ""
}

// runFlow hands the caller to the IVR flow dialled as ext.
func (m *media) runFlow(ctx context.Context, ext string, log *slog.Logger) bool {
	flow, err := m.svc.flows.Load(ctx, ext)
	if err != nil || flow == nil || !flow.Enabled || len(flow.Nodes) == 0 {
		log.Warn("ivr flow unavailable", "flow_ext", ext, "err", err)
		return false
	}
	result := m.svc.runner.Run(ctx, flow, m.call, m, m.svc.services)
	log.Info("ivr flow ended", "flow_ext", ext, "result", result)
	return true
}

type queueTimes struct {
	moh  string
	ring time.Duration
	wait time.Duration
}

func (m *media) timesFor(q acd.Queue, r ivr.QueueRequest) queueTimes {
	cfg := m.svc.cfg.Queue
	t := queueTimes{moh: q.MOH, ring: q.RingTimeout, wait: q.MaxWait}
	if t.moh == "" {
		t.moh = cfg.MOH
	}
	if t.ring <= 0 {
		t.ring = cfg.RingTimeout
	}
	if r.MaxWait > 0 {
		t.wait = r.MaxWait
	}
	if t.wait <= 0 {
		t.wait = cfg.MaxWait
	}
	return t
}

// holdForAgent plays hold music and rings agents until one answers, the
// caller hangs up or asks for a callback, or the maximum wait passes.
func (m *media) holdForAgent(ctx context.Context, q acd.Queue, r ivr.QueueRequest) (QueueOutcome, string) {
	agents := m.svc.agents
	if agents == nil {
		return QueueFailed, ""
	}
	log := m.log.With("queue", q.ID)
	times := m.timesFor(q, r)
	entered := time.Now()
	row := m.enterHistory(ctx, q, r.Priority, entered)
	caller := acd.Caller{ID: m.call.ID, From: m.call.Caller, FromName: m.call.CallerName, Priority: r.Priority, Skills: r.Skills, Row: row}
	if err := agents.Enqueue(ctx, q, caller); err != nil {
		log.Warn("queue enqueue failed", "err", err)
	}
	outcome, keep := "abandoned", false
	defer func() {
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
		defer cancel()
		if !keep {
			agents.Leave(lctx, q, m.call.ID)
		}
		m.endHistory(lctx, row, outcome)
	}()

	callback := q.OfferCallback && m.callbackNumber() != ""
	keys := make(chan string, 1)
	remove := m.ep.OnDTMF(func(d mrf.DTMF) {
		if d.Digit == "1" {
			select {
			case keys <- d.Digit:
			default:
			}
		}
	})
	defer remove()
	m.setTerminators(ctx, "none")

	m.Play(ctx, ivr.SayPrefix+queueGreeting)
	if callback && q.Announce <= 0 {
		m.Play(ctx, ivr.SayPrefix+queueCallbackHint)
	}
	m.startMOH(ctx, times.moh)
	log.Info("caller waiting in queue")

	deadline := entered.Add(times.wait)
	nextAnnounce := time.Now()
	for ctx.Err() == nil && time.Now().Before(deadline) {
		agents.Touch(ctx, q, m.call.ID)
		targets, err := agents.Claim(ctx, q, m.call.ID)
		if err != nil {
			log.Warn("queue agent claim failed", "err", err)
		}
		if len(targets) > 0 {
			if ext, ok := m.offer(ctx, q, targets, times.ring, row); ok {
				outcome = "answered"
				return QueueConnected, ext
			}
			if ctx.Err() == nil {
				m.startMOH(ctx, times.moh)
			}
			continue
		}
		if q.Announce > 0 && !time.Now().Before(nextAnnounce) {
			m.announce(ctx, q, callback, times.moh)
			nextAnnounce = time.Now().Add(q.Announce)
		}
		t := time.NewTimer(queuePoll)
		select {
		case <-ctx.Done():
		case <-keys:
			if callback && m.requestCallback(ctx, q, times.moh) {
				t.Stop()
				keep, outcome = true, "callback"
				log.Info("caller asked for a callback")
				return QueueCallback, ""
			}
		case <-t.C:
		}
		t.Stop()
	}
	if ctx.Err() != nil || m.HungUp() {
		log.Info("caller left the queue")
		return QueueAbandoned, ""
	}
	log.Info("queue wait timed out")
	m.stopMOH(ctx)
	outcome = "timeout"
	if r.OverflowTimeout && q.Overflow.Type != "" && m.overflows < maxOverflowHops {
		outcome = "overflow"
	}
	return QueueTimeout, ""
}

// offer rings the claimed agents (all at once for ring-all) and bridges the
// first to answer to the caller, holding until either side hangs up.
func (m *media) offer(ctx context.Context, q acd.Queue, targets []acd.Target, ring time.Duration, row int64) (string, bool) {
	agents := m.svc.agents
	log := m.log.With("queue", q.ID)
	headers := drachtio.Headers{"X-Queue": q.Name}
	win, a := m.ringFirst(ctx, targets, ring, headers, log)
	if a != nil {
		a.user = win.Ext
	}
	exts := make([]string, 0, len(targets))
	for _, t := range targets {
		if t.Ext != win.Ext || a == nil {
			exts = append(exts, t.Ext)
		}
	}
	if a == nil {
		if ctx.Err() == nil {
			agents.NoAnswer(ctx, q, m.call.ID, exts...)
		}
		return "", false
	}
	agents.Drop(ctx, m.call.ID, exts...)
	log = log.With("agent", win.Ext)
	ok := m.connectCaller(ctx, a, log, func() {
		agents.Connected(ctx, q, m.call.ID, win.Ext)
		m.answeredHistory(ctx, row, win.Ext)
	})
	if !ok && ctx.Err() == nil {
		agents.NoAnswer(ctx, q, m.call.ID, win.Ext)
	}
	return win.Ext, ok
}

// ringFirst rings every target at once and keeps the first to answer.
func (m *media) ringFirst(ctx context.Context, targets []acd.Target, timeout time.Duration, headers drachtio.Headers, log *slog.Logger) (acd.Target, *answered) {
	if len(targets) == 1 {
		t := targets[0]
		log.Info("ringing queue agent", "agent", t.Ext, "contact", t.Contact)
		return t, m.ring(ctx, t.Contact, timeout, headers, log.With("agent", t.Ext))
	}
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type rang struct {
		t acd.Target
		a *answered
	}
	results := make(chan rang, len(targets))
	log.Info("ringing queue agents", "agents", len(targets))
	for _, t := range targets {
		go func() { results <- rang{t, m.ring(rctx, t.Contact, timeout, headers, log.With("agent", t.Ext))} }()
	}
	var win rang
	for range targets {
		r := <-results
		switch {
		case r.a == nil:
		case win.a == nil:
			win = r
			cancel()
		default:
			r.a.hangup(ctx)
		}
	}
	return win.t, win.a
}

// announce tells the caller their place in line and the expected wait.
func (m *media) announce(ctx context.Context, q acd.Queue, callback bool, moh string) {
	pos, ewt, err := m.svc.agents.Wait(ctx, q, m.call.ID)
	if err != nil || pos == 0 {
		return
	}
	text := fmt.Sprintf(queuePosition, pos)
	if ewt > 0 {
		text += " " + waitPhrase(ewt)
	}
	if callback {
		text += " " + queueCallbackHint
	}
	m.stopMOH(ctx)
	m.Play(ctx, ivr.SayOncePrefix+text)
	m.startMOH(ctx, moh)
}

func waitPhrase(d time.Duration) string {
	if d < time.Minute {
		return "Your expected wait is less than a minute."
	}
	n := int(math.Round(d.Minutes()))
	if n <= 1 {
		return "Your expected wait is about one minute."
	}
	return fmt.Sprintf("Your expected wait is about %d minutes.", n)
}

// callbackNumber is where a callback reaches the caller: their extension,
// or their phone number when a trunk can dial it.
func (m *media) callbackNumber() string {
	n := cleanNumber(m.call.Caller)
	switch {
	case extensionNumber.MatchString(n):
		return n
	case phoneNumber.MatchString(n) && m.svc.trunk != nil:
		return n
	}
	return ""
}

func (m *media) requestCallback(ctx context.Context, q acd.Queue, moh string) bool {
	m.stopMOH(ctx)
	if err := m.svc.agents.AwaitCallback(ctx, q, m.call.ID); err != nil {
		m.log.Warn("queue callback not saved", "queue", q.ID, "err", err)
		m.startMOH(ctx, moh)
		return false
	}
	m.Play(ctx, ivr.SayOncePrefix+fmt.Sprintf(queueCallbackOK, spellDigits(m.callbackNumber())))
	return true
}

func (m *media) startMOH(ctx context.Context, moh string) {
	if moh == "" {
		moh = m.svc.cfg.Queue.MOH
	}
	if err := m.ep.ExecuteAsync(ctx, "playback", moh); err != nil && !m.HungUp() {
		m.log.Warn("hold music failed", "err", err)
	}
}

func (m *media) stopMOH(ctx context.Context) {
	_, _ = m.ep.API(ctx, "uuid_break", m.ep.UUID, "all")
}

func (m *media) enterHistory(ctx context.Context, q acd.Queue, priority int, at time.Time) int64 {
	if m.svc.history == nil {
		return 0
	}
	row, err := m.svc.history.Enter(ctx, store.QueueVisit{Queue: q.ID, CallID: m.call.ID, Caller: m.call.Caller, Priority: priority, EnteredAt: at})
	if err != nil {
		m.log.Warn("queue history not written", "queue", q.ID, "err", err)
	}
	return row
}

func (m *media) answeredHistory(ctx context.Context, row int64, agent string) {
	if m.svc.history == nil || row == 0 {
		return
	}
	if err := m.svc.history.Answered(ctx, row, agent, time.Now()); err != nil {
		m.log.Warn("queue history not written", "err", err)
	}
}

func (m *media) endHistory(ctx context.Context, row int64, outcome string) {
	if m.svc.history == nil || row == 0 {
		return
	}
	if err := m.svc.history.Ended(ctx, row, outcome, time.Now()); err != nil {
		m.log.Warn("queue history not written", "err", err)
	}
}

func cleanNumber(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c >= '0' && c <= '9') || (c == '+' && len(out) == 0) {
			out = append(out, c)
		}
	}
	return string(out)
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
