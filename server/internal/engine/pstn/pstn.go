// Package pstn places calls outside the platform: to phone numbers through
// the SIP trunk (with the Node engine's toll-fraud and prepaid checks, and
// rating when they end), to emergency numbers, and to approved SIP peers.
package pstn

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/billing"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/media"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

const teardownTimeout = 5 * time.Second

type Trunk struct {
	Name         string
	Host         string
	Port         int
	Transport    string
	Username     string
	Password     string
	CallerNumber string
	Prefix       string
}

func (t Trunk) Enabled() bool { return t.Host != "" }

// URI addresses number, sent as given, at the trunk.
func (t Trunk) URI(number string) string {
	uri := fmt.Sprintf("sip:%s%s@%s:%d", t.Prefix, number, t.Host, t.Port)
	if t.Transport != "" && t.Transport != "udp" {
		uri += ";transport=" + t.Transport
	}
	return uri
}

type Billing struct {
	Prepaid      bool
	BlockUnrated bool
}

type Registrations interface {
	Active(ctx context.Context, ext string) (bool, error)
}

type Subscribers interface {
	Get(ctx context.Context, ext string) (store.Subscriber, error)
}

type Rates interface {
	Book(ctx context.Context) *billing.Book
}

type Ledger interface {
	Debit(ctx context.Context, ext, callID string, amount float64, currency string) error
}

type Calls interface {
	SetStatus(ctx context.Context, callID, status string) error
	Bill(ctx context.Context, callID string, cost float64, currency, prefix string, billedSecs int) error
	End(ctx context.Context, callID, status string, endedAt time.Time) error
}

type Deps struct {
	SIP           func() *drachtio.Client
	Trunk         Trunk
	Plan          *dialplan.Plan
	Domain        string
	Billing       Billing
	Registrations Registrations
	Subscribers   Subscribers
	Rates         Rates
	Ledger        Ledger
	Calls         Calls
	Log           *slog.Logger
}

type Service struct {
	Deps
}

func New(d Deps) *Service {
	d.Log = d.Log.With("component", "pstn")
	return &Service{Deps: d}
}

// Handle places a user's call to a phone number through the trunk.
func (s *Service) Handle(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response) {
	number := call.Route.Target
	log := s.Log.With("call_id", call.ID, "from", call.Caller, "to", number)
	if !s.Trunk.Enabled() {
		log.Info("no trunk configured")
		s.reject(call, res, 480, "missed")
		return
	}
	payer, sponsored := sponsor(call)
	if !sponsored {
		if ok, _ := s.Registrations.Active(ctx, call.Caller); !ok {
			log.Warn("toll fraud blocked: caller not registered")
			s.reject(call, res, 403, "failed")
			return
		}
	}
	sub, err := s.Subscribers.Get(ctx, payer)
	if err != nil {
		log.Warn("subscriber lookup failed", "err", err)
	}
	book := s.Rates.Book(ctx)
	if s.Billing.BlockUnrated && book.Unrated(number, sub.PlanID) {
		log.Warn("unrated destination blocked")
		s.reject(call, res, 403, "failed")
		return
	}
	limit, err := s.allowance(number, sub, book, log)
	if err != nil {
		s.reject(call, res, 402, "failed")
		return
	}

	from := sub.CallerID
	switch {
	case call.Widget != nil:
		from = call.Widget.CallerID
	case call.Rule != nil:
		from = ""
	}
	connected, err := s.dialTrunk(ctx, call, req, number, from, "failed", log)
	if err != nil {
		return
	}
	talk := s.hold(ctx, call, connected, limit, log)
	s.bill(call.ID, payer, number, talk, sub.PlanID, book, log)
}

var errNoBalance = &drachtio.SipError{Status: 402, Reason: "Payment Required"}

// allowance is how long a prepaid payer can talk to number, 0 for no limit.
// It refuses a call the balance can't pay the first increment of.
func (s *Service) allowance(number string, sub store.Subscriber, book *billing.Book, log *slog.Logger) (time.Duration, error) {
	if !s.Billing.Prepaid {
		return 0, nil
	}
	if min, ok := book.MinCharge(number, sub.PlanID); ok && min.Cost > sub.Balance {
		log.Warn("insufficient balance", "balance", sub.Balance, "required", min.Cost, "currency", min.Currency)
		return 0, errNoBalance
	}
	secs, limited := book.Affordable(number, sub.Balance, sub.PlanID)
	if !limited {
		return 0, nil
	}
	if secs <= 0 {
		log.Warn("insufficient balance", "balance", sub.Balance)
		return 0, errNoBalance
	}
	return time.Duration(secs) * time.Second, nil
}

// sponsor is who pays for a call: the owner of the routing rule or widget
// key that sent it out (their own configuration, so no registration is
// needed), else the caller.
func sponsor(call *dispatch.Call) (payer string, sponsored bool) {
	switch {
	case call.Widget != nil:
		return call.Widget.Owner, true
	case call.Rule != nil:
		return call.Rule.OwnerExtension, true
	}
	return call.Caller, false
}

// HandleEmergency sends an emergency call to the trunk, without checks.
func (s *Service) HandleEmergency(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response) {
	log := s.Log.With("call_id", call.ID, "from", call.Caller, "to", call.Route.Target)
	log.Warn("emergency call")
	if !s.Trunk.Enabled() {
		s.reject(call, res, 503, "failed")
		return
	}
	connected, err := s.dialTrunk(ctx, call, req, call.Route.Target, "", "failed", log)
	if err == nil {
		s.hold(ctx, call, connected, 0, log)
	}
}

// CallMobile rings a user's own phone number through the trunk when their
// extension cannot be reached. It reports false, leaving the caller
// untouched, when there is no trunk or number; otherwise the call is
// finished, answered or not.
func (s *Service) CallMobile(ctx context.Context, call *dispatch.Call, req *drachtio.Request, number, failStatus string) bool {
	if !s.Trunk.Enabled() || number == "" {
		return false
	}
	log := s.Log.With("call_id", call.ID, "from", call.Caller, "mobile", number)
	log.Info("calling mobile")
	if connected, err := s.dialTrunk(ctx, call, req, dialplan.NormalizeE164(number), "", failStatus, log); err == nil {
		s.hold(ctx, call, connected, 0, log)
	}
	return true
}

// HandlePeer places a user's call to an approved external SIP domain.
func (s *Service) HandlePeer(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response) {
	log := s.Log.With("call_id", call.ID, "from", call.Caller, "to", call.Route.Target)
	if ok, _ := s.Registrations.Active(ctx, call.Caller); !ok {
		log.Warn("sip peer call blocked: caller not registered")
		s.reject(call, res, 403, "failed")
		return
	}
	user, host, _ := strings.Cut(call.Route.Target, "@")
	if host == "" {
		user, host = "", user
	}
	peer, ok := s.Plan.Peer(host)
	if !ok {
		log.Warn("sip peer not allowed")
		s.reject(call, res, 403, "failed")
		return
	}

	uri := "sip:"
	if u := sanitizeUser(user); u != "" {
		uri += u + "@"
	}
	uri += peer.Host
	if peer.Port > 0 {
		uri += ":" + strconv.Itoa(peer.Port)
	}
	if peer.Transport != "" {
		uri += ";transport=" + peer.Transport
	}
	sub, _ := s.Subscribers.Get(ctx, call.Caller)
	fromUser := sanitizeUser(firstNonEmpty(peer.FromUser, sub.CallerID, call.Caller))
	if fromUser == "" {
		fromUser = "anonymous"
	}
	opts := drachtio.B2BUAOptions{
		Headers:              drachtio.Headers{"From": fmt.Sprintf("<sip:%s@%s>", fromUser, firstNonEmpty(peer.FromHost, s.Domain))},
		ProxyResponseHeaders: []string{"Allow", "Supported"},
	}
	if peer.Proxy != "" {
		opts.Proxy = peer.Proxy
		if !strings.HasPrefix(opts.Proxy, "sip:") {
			opts.Proxy = "sip:" + opts.Proxy
		}
	}
	if peer.Username != "" {
		opts.Auth = &drachtio.Auth{Username: peer.Username, Password: peer.Password}
	}
	log.Info("calling sip peer", "uri", uri)
	connected, err := s.dial(ctx, call, req, uri, opts, "failed", log)
	if err == nil {
		s.hold(ctx, call, connected, 0, log)
	}
}

// Originate places an outbound call to number through the trunk offering
// localSDP (e.g. a FreeSWITCH endpoint's), returning the answered dialog.
func (s *Service) Originate(ctx context.Context, number, localSDP, callerID string) (*drachtio.Dialog, error) {
	srf := s.SIP()
	if srf == nil || !s.Trunk.Enabled() {
		return nil, errors.New("pstn: trunk not available")
	}
	from := sanitizeCallerID(callerID)
	if from == "" {
		from = s.Trunk.CallerNumber
	}
	opts := drachtio.UACOptions{
		LocalSDP: localSDP,
		Headers:  drachtio.Headers{"From": fmt.Sprintf("<sip:%s@%s>", from, s.Trunk.Host)},
	}
	if s.Trunk.Username != "" {
		opts.Auth = &drachtio.Auth{Username: s.Trunk.Username, Password: s.Trunk.Password}
	}
	return srf.CreateUAC(ctx, s.Trunk.URI(dialplan.NormalizeE164(number)), opts)
}

type legs struct {
	uas, uac *drachtio.Dialog
	at       time.Time
}

func (s *Service) dialTrunk(ctx context.Context, call *dispatch.Call, req *drachtio.Request, number, callerID, failStatus string, log *slog.Logger) (legs, error) {
	from := sanitizeCallerID(callerID)
	if from == "" {
		from = s.Trunk.CallerNumber
	}
	opts := drachtio.B2BUAOptions{
		Headers:              drachtio.Headers{"From": fmt.Sprintf("<sip:%s@%s>", from, s.Trunk.Host)},
		ProxyResponseHeaders: []string{"Allow", "Supported"},
	}
	if s.Trunk.Username != "" {
		opts.Auth = &drachtio.Auth{Username: s.Trunk.Username, Password: s.Trunk.Password}
	}
	log.Info("calling via trunk", "trunk", s.Trunk.Name)
	return s.dial(ctx, call, req, s.Trunk.URI(number), opts, failStatus, log)
}

// dial connects the caller to uri. On failure the caller has been sent the
// far end's final response and the call record is ended with failStatus.
func (s *Service) dial(ctx context.Context, call *dispatch.Call, req *drachtio.Request, uri string, opts drachtio.B2BUAOptions, failStatus string, log *slog.Logger) (legs, error) {
	srf := s.SIP()
	if srf == nil {
		_ = req.Res.Send(503, "", nil)
		s.end(call.ID, failStatus)
		return legs{}, errors.New("sip client not connected")
	}
	uas, uac, err := srf.CreateB2BUA(ctx, req, uri, opts)
	if err != nil {
		log.Info("outbound call failed", "err", err)
		if !req.Res.Finished() {
			_ = req.Res.Send(503, "", nil)
		}
		status := failStatus
		if req.IsCanceled() {
			status = "missed"
		}
		s.end(call.ID, status)
		return legs{}, err
	}
	log.Info("call connected")
	media.RelayReinvites(uas, media.DialogOffer(uac), log)
	media.RelayReinvites(uac, media.DialogOffer(uas), log)
	if err := s.Calls.SetStatus(ctx, call.ID, "answered"); err != nil {
		log.Warn("call log failed", "err", err)
	}
	return legs{uas: uas, uac: uac, at: time.Now()}, nil
}

// hold waits for either side to hang up, ends the call and returns the
// talk time.
// A limit above zero hangs up when the payer's balance runs out.
func (s *Service) hold(ctx context.Context, call *dispatch.Call, l legs, limit time.Duration, log *slog.Logger) time.Duration {
	var cutoff <-chan time.Time
	if limit > 0 {
		t := time.NewTimer(limit)
		defer t.Stop()
		cutoff = t.C
	}
	select {
	case <-l.uas.Done():
	case <-l.uac.Done():
	case <-ctx.Done():
	case <-cutoff:
		log.Info("prepaid balance used up, hanging up", "after", limit)
	}
	talk := time.Since(l.at)
	tctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
	defer cancel()
	_ = l.uas.Destroy(tctx, nil)
	_ = l.uac.Destroy(tctx, nil)
	log.Info("call ended", "talk", talk.Round(time.Second))
	s.end(call.ID, "ended")
	return talk
}

// bill prices the talk time and, with prepaid on, debits the payer.
func (s *Service) bill(callID, payer, number string, talk time.Duration, planID *uint, book *billing.Book, log *slog.Logger) {
	charge, ok := book.Rate(number, int(talk.Round(time.Second).Seconds()), planID)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
	defer cancel()
	if err := s.Calls.Bill(ctx, callID, charge.Cost, charge.Currency, charge.Prefix, charge.BilledSecs); err != nil {
		log.Error("call rating not saved", "err", err)
	}
	if s.Billing.Prepaid && charge.Cost > 0 {
		if err := s.Ledger.Debit(ctx, payer, callID, charge.Cost, charge.Currency); err != nil {
			log.Error("balance debit failed", "payer", payer, "amount", charge.Cost, "err", err)
			return
		}
	}
	log.Info("call billed", "payer", payer, "cost", charge.Cost, "currency", charge.Currency, "billed_secs", charge.BilledSecs)
}

func (s *Service) reject(call *dispatch.Call, res *drachtio.Response, status int, callStatus string) {
	_ = res.Send(status, "", nil)
	s.end(call.ID, callStatus)
}

func (s *Service) end(callID, status string) {
	ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
	defer cancel()
	if err := s.Calls.End(ctx, callID, status, time.Now()); err != nil {
		s.Log.Warn("call log failed", "call_id", callID, "err", err)
	}
}

// sanitizeCallerID keeps a caller ID that is a plain phone number.
func sanitizeCallerID(v string) string {
	d := strings.Map(func(r rune) rune {
		if r == '+' || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, v)
	digits := strings.TrimPrefix(d, "+")
	if len(digits) < 6 || len(digits) > 15 || strings.Contains(digits, "+") {
		return ""
	}
	return d
}

// sanitizeUser keeps only characters safe in a SIP user part.
func sanitizeUser(v string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("+._-", r) {
			return r
		}
		return -1
	}, v)
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}
