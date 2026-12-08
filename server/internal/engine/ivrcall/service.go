// Package ivrcall answers calls to IVR flow extensions and runs the flow on
// a FreeSWITCH endpoint.
package ivrcall

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/agent"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	callmedia "github.com/enjoys-in/enjoys-voice/api/internal/engine/media"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/prompt"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/transfer"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

const teardownTimeout = 5 * time.Second

type VoicemailConfig struct {
	Enabled    bool
	FSDir      string
	HostDir    string
	MaxSeconds int
}

type StreamConfig struct {
	Enabled bool
	Address string
	Token   string
	// Fork streams every IVR call in ForkMode (transcribe or log).
	Fork     bool
	ForkMode string
}

type Config struct {
	TTSEngine  string
	TTSVoice   string
	Voicemail  VoicemailConfig
	AIStream   StreamConfig
	Queue      QueueConfig
	Teams      TeamsConfig
	Conference ConferenceConfig
}

type Service struct {
	cfg           Config
	media         func() *mrf.MediaServer
	flows         *store.Flows
	calls         Calls
	voicemails    *store.Voicemails
	transcriber   Transcriber
	ai            AIAgents
	prompts       *prompt.Cache
	runner        *ivr.Runner
	services      ivr.Services
	events        Notifier
	sip           func() *drachtio.Client
	agents        QueueAgents
	history       QueueHistory
	registrations Registrations
	trunk         Trunk
	rooms         ConferenceRooms
	groups        RingGroups
	transfers     *transfer.Service
	log           *slog.Logger
}

// RingGroups reads ring groups by number.
type RingGroups interface {
	Get(ctx context.Context, ext string) (*store.RingGroup, error)
}

// SetTransfers lets parties of calls the IVR connects transfer each other
// with SIP REFER.
func (s *Service) SetTransfers(t *transfer.Service) { s.transfers = t }

// AIAgents answers callers with AI voice agents.
type AIAgents interface {
	Run(ctx context.Context, c agent.Call) error
}

// Transcriber turns a saved voicemail into text in the background.
type Transcriber interface {
	Queue(voicemailID int64)
}

// Notifier tells a user's apps about a new voicemail.
type Notifier interface {
	Notify(ext, event string, data events.Data)
}

// Calls updates the call record of a call the IVR handles.
type Calls interface {
	SetStatus(ctx context.Context, callID, status string) error
	End(ctx context.Context, callID, status string, endedAt time.Time) error
}

type Deps struct {
	Media         func() *mrf.MediaServer
	Flows         *store.Flows
	Calls         Calls
	Voicemails    *store.Voicemails
	Transcriber   Transcriber
	AI            AIAgents
	Prompts       *prompt.Cache
	Services      ivr.Services
	Events        Notifier
	SIP           func() *drachtio.Client
	Agents        QueueAgents
	History       QueueHistory
	Registrations Registrations
	Trunk         Trunk
	Rooms         ConferenceRooms
	Groups        RingGroups
	Log           *slog.Logger
}

func New(cfg Config, d Deps) *Service {
	d.Services.Flows = d.Flows
	d.Services.Log = d.Log
	return &Service{
		cfg:           cfg,
		media:         d.Media,
		flows:         d.Flows,
		calls:         d.Calls,
		voicemails:    d.Voicemails,
		transcriber:   d.Transcriber,
		ai:            d.AI,
		prompts:       d.Prompts,
		runner:        ivr.NewRunner(),
		services:      d.Services,
		events:        d.Events,
		sip:           d.SIP,
		agents:        d.Agents,
		history:       d.History,
		registrations: d.Registrations,
		trunk:         d.Trunk,
		rooms:         d.Rooms,
		groups:        d.Groups,
		log:           d.Log.With("component", "ivr"),
	}
}

var errNoMedia = errors.New("media server unavailable")

// Answer runs the IVR flow whose entry is extension for a call already
// logged as ringing.
func (s *Service) Answer(ctx context.Context, call ivr.Call, extension string, req *drachtio.Request, res *drachtio.Response) {
	log := s.log.With("call_id", call.ID, "from", call.Caller, "to", call.Dialed, "flow_ext", extension)

	flow, err := s.flows.Load(ctx, extension)
	if err != nil || flow == nil || !flow.Enabled || len(flow.Nodes) == 0 {
		log.Info("no ivr flow for extension", "err", err)
		_ = res.Send(404, "", nil)
		s.finish(call.ID, "missed")
		return
	}
	m, callCtx, hangup, err := s.connect(ctx, call, req, res, log)
	if err != nil {
		s.finish(call.ID, "failed")
		return
	}
	defer hangup()

	if err := s.calls.SetStatus(ctx, call.ID, "answered"); err != nil {
		log.Warn("call log failed", "err", err)
	}
	if st := s.cfg.AIStream; st.Enabled && st.Fork {
		if err := m.stream(callCtx, st.ForkMode, nil); err != nil {
			log.Warn("ivr audio stream failed", "mode", st.ForkMode, "err", err)
		}
	}
	log.Info("ivr flow started", "flow", flow.Name, "nodes", len(flow.Nodes))
	result := s.runner.Run(callCtx, flow, call, m, s.services)
	log.Info("ivr flow ended", "result", result)
	s.finish(call.ID, statusFor(result))
}

func (s *Service) VoicemailEnabled() bool { return s.cfg.Voicemail.Enabled }

// Voicemail answers the caller and records a message for mailbox,
// reporting whether one was saved.
func (s *Service) Voicemail(ctx context.Context, call ivr.Call, mailbox string, req *drachtio.Request, res *drachtio.Response) bool {
	log := s.log.With("call_id", call.ID, "from", call.Caller, "mailbox", mailbox)
	m, callCtx, hangup, err := s.connect(ctx, call, req, res, log)
	if err != nil {
		return false
	}
	defer hangup()
	return m.record(callCtx, mailbox, ivr.VoicemailOptions{})
}

// Announce answers the caller, plays prompt and hangs up.
func (s *Service) Announce(ctx context.Context, call ivr.Call, prompt string, req *drachtio.Request, res *drachtio.Response) {
	log := s.log.With("call_id", call.ID, "from", call.Caller, "to", call.Dialed)
	m, callCtx, hangup, err := s.connect(ctx, call, req, res, log)
	if err != nil {
		return
	}
	defer hangup()
	m.Play(callCtx, prompt)
}

// connect answers the caller onto a new FreeSWITCH endpoint. When it fails
// the caller has been sent a final response. The returned context ends when
// either side hangs up; hangup tears the call down.
func (s *Service) connect(ctx context.Context, call ivr.Call, req *drachtio.Request, res *drachtio.Response, log *slog.Logger) (*media, context.Context, func(), error) {
	ms := s.media()
	if ms == nil || !ms.Connected() {
		log.Warn("media server unavailable")
		_ = res.Send(503, "", nil)
		return nil, nil, nil, errNoMedia
	}
	ep, dlg, err := ms.ConnectCaller(ctx, req, mrf.ConnectOptions{})
	if err != nil {
		log.Warn("connect caller failed", "err", err)
		if !res.Finished() {
			_ = res.Send(480, "", nil)
		}
		return nil, nil, nil, err
	}
	callmedia.RelayReinvites(dlg, callmedia.EndpointOffer(ep), log)
	m, callCtx, hangup := s.attach(ctx, call, dlg, ep, ms, log)
	return m, callCtx, hangup, nil
}

// attach runs IVR media on a caller already connected to ep. The returned
// context ends when either side hangs up; hangup tears the call down.
func (s *Service) attach(ctx context.Context, call ivr.Call, dlg *drachtio.Dialog, ep *mrf.Endpoint, ms *mrf.MediaServer, log *slog.Logger) (*media, context.Context, func()) {
	callCtx, cancel := context.WithCancel(ctx)
	hungUp := new(atomic.Bool)
	onHangup := func() {
		hungUp.Store(true)
		cancel()
	}
	dlg.OnDestroy(func(*drachtio.Request, string) { onHangup() })
	ep.OnDestroy(func(string) { onHangup() })
	s.prepareVoice(callCtx, ep, log)

	hangup := func() {
		cancel()
		tctx, tcancel := context.WithTimeout(context.Background(), teardownTimeout)
		defer tcancel()
		_ = dlg.Destroy(tctx, nil)
		_ = ep.Destroy(tctx)
	}
	select {
	case <-dlg.Done():
		onHangup()
	case <-ep.Done():
		onHangup()
	default:
	}
	go func() {
		select {
		case <-dlg.Done():
			onHangup()
		case <-ep.Done():
			onHangup()
		case <-callCtx.Done():
		}
	}()
	return &media{svc: s, ep: ep, dlg: dlg, ms: ms, call: call, hungUp: hungUp, log: log}, callCtx, hangup
}

func (s *Service) prepareVoice(ctx context.Context, ep *mrf.Endpoint, log *slog.Logger) {
	if err := ep.Set(ctx, map[string]string{"tts_engine": s.cfg.TTSEngine, "tts_voice": s.cfg.TTSVoice}); err != nil {
		log.Warn("set tts voice failed", "err", err)
	}
	// A short lead-in so the first word is not clipped while RTP starts.
	_, _ = ep.PlayFile(ctx, "silence_stream://500")
}

func (s *Service) finish(callID, status string) {
	ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
	defer cancel()
	if err := s.calls.End(ctx, callID, status, time.Now()); err != nil {
		s.log.Warn("call log failed", "call_id", callID, "err", err)
	}
}

func statusFor(r ivr.Result) string {
	switch r {
	case ivr.Voicemail:
		return "voicemail"
	case ivr.Announced:
		return "missed"
	default:
		return "answered"
	}
}
