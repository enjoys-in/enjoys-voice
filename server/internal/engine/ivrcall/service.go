// Package ivrcall answers calls to IVR flow extensions and runs the flow on
// a FreeSWITCH endpoint.
package ivrcall

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/prompt"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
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
}

type Config struct {
	TTSEngine string
	TTSVoice  string
	Voicemail VoicemailConfig
	AIStream  StreamConfig
}

type Service struct {
	cfg        Config
	media      func() *mrf.MediaServer
	flows      *store.Flows
	calls      *store.Calls
	voicemails *store.Voicemails
	prompts    *prompt.Cache
	runner     *ivr.Runner
	services   ivr.Services
	log        *slog.Logger
}

type Deps struct {
	Media      func() *mrf.MediaServer
	Flows      *store.Flows
	Calls      *store.Calls
	Voicemails *store.Voicemails
	Prompts    *prompt.Cache
	Services   ivr.Services
	Log        *slog.Logger
}

func New(cfg Config, d Deps) *Service {
	d.Services.Flows = d.Flows
	d.Services.Log = d.Log
	return &Service{
		cfg:        cfg,
		media:      d.Media,
		flows:      d.Flows,
		calls:      d.Calls,
		voicemails: d.Voicemails,
		prompts:    d.Prompts,
		runner:     ivr.NewRunner(),
		services:   d.Services,
		log:        d.Log.With("component", "ivr"),
	}
}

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
	ms := s.media()
	if ms == nil || !ms.Connected() {
		log.Warn("media server unavailable")
		_ = res.Send(503, "", nil)
		s.finish(call.ID, "failed")
		return
	}

	ep, dlg, err := ms.ConnectCaller(ctx, req, mrf.ConnectOptions{})
	if err != nil {
		log.Warn("connect caller failed", "err", err)
		if !res.Finished() {
			_ = res.Send(480, "", nil)
		}
		s.finish(call.ID, "failed")
		return
	}

	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var hungUp atomic.Bool
	hangup := func() {
		hungUp.Store(true)
		cancel()
	}
	dlg.OnDestroy(func(*drachtio.Request, string) { hangup() })
	ep.OnDestroy(func(string) { hangup() })

	s.prepareVoice(callCtx, ep, log)
	if err := s.calls.SetStatus(ctx, call.ID, "answered"); err != nil {
		log.Warn("call log failed", "err", err)
	}
	log.Info("ivr flow started", "flow", flow.Name, "nodes", len(flow.Nodes))

	m := &media{svc: s, ep: ep, ms: ms, call: call, hungUp: &hungUp, log: log}
	result := s.runner.Run(callCtx, flow, call, m, s.services)
	log.Info("ivr flow ended", "result", result)

	s.finish(call.ID, statusFor(result))
	tctx, tcancel := context.WithTimeout(context.Background(), teardownTimeout)
	defer tcancel()
	_ = dlg.Destroy(tctx, nil)
	_ = ep.Destroy(tctx)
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
