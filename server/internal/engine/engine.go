// Package engine is the Go call engine: it connects to drachtio-server and
// FreeSWITCH and runs the call-handling features registered on it. It runs as
// its own process (cmd/engine), separate from the HTTP API, so it can be
// scaled and deployed independently; several instances share drachtio, which
// spreads new calls across them.
package engine

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

// Deps are the shared resources the engine's features use.
type Deps struct {
	DB    *gorm.DB
	Cache cache.Cache
	Log   *slog.Logger
}

// Handler handles one incoming request. ctx is cancelled if the engine has
// to stop before the call ends (after the drain timeout).
type Handler func(ctx context.Context, req *drachtio.Request, res *drachtio.Response)

// Engine owns the drachtio and FreeSWITCH connections and the call lifecycle.
type Engine struct {
	cfg  config.EngineConfig
	deps Deps
	log  *slog.Logger

	routes    map[string]Handler
	http      map[string]http.HandlerFunc
	listeners []*http.Server
	srf       *drachtio.Client
	media     atomic.Pointer[mrf.MediaServer]

	draining atomic.Bool
	active   atomic.Int64
	calls    sync.WaitGroup
	started  time.Time

	// callCtx is cancelled when shutdown gives up waiting for live calls.
	callCtx    context.Context
	cancelCall context.CancelFunc
}

// New creates an engine. Register routes with Route, then call Run.
func New(cfg config.EngineConfig, deps Deps) *Engine {
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	callCtx, cancel := context.WithCancel(context.Background())
	return &Engine{
		cfg:        cfg,
		deps:       deps,
		log:        deps.Log.With("component", "engine"),
		routes:     make(map[string]Handler),
		http:       make(map[string]http.HandlerFunc),
		callCtx:    callCtx,
		cancelCall: cancel,
	}
}

// Route registers the handler for a SIP method. Only routed methods are sent
// to this engine by drachtio, so an engine with no routes takes no traffic.
func (e *Engine) Route(method string, h Handler) { e.routes[method] = h }

// HandleHTTP adds an endpoint (a net/http pattern such as "POST /internal/x")
// to the engine's HTTP server. Register before Run.
func (e *Engine) HandleHTTP(pattern string, h http.HandlerFunc) { e.http[pattern] = h }

// Listen serves h on its own address while the engine runs, such as the
// media stream server FreeSWITCH connects to. Register before Run.
func (e *Engine) Listen(addr string, h http.Handler) {
	e.listeners = append(e.listeners, &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second})
}

// Start runs fn in the background as a live call: draining waits for it and
// fn's context is cancelled when draining gives up. It reports false, without
// running fn, once the engine is draining.
func (e *Engine) Start(fn func(ctx context.Context)) bool {
	if e.draining.Load() {
		return false
	}
	e.calls.Add(1)
	e.active.Add(1)
	go func() {
		defer func() {
			e.active.Add(-1)
			e.calls.Done()
		}()
		fn(e.callCtx)
	}()
	return true
}

// Media returns the FreeSWITCH media server (nil before Run connects).
func (e *Engine) Media() *mrf.MediaServer { return e.media.Load() }

// SIP returns the drachtio client.
func (e *Engine) SIP() *drachtio.Client { return e.srf }

// Run connects, serves calls until ctx is cancelled, then drains and stops.
func (e *Engine) Run(ctx context.Context) error {
	e.started = time.Now()
	e.srf = drachtio.New(drachtio.Config{
		Address: e.cfg.DrachtioAddress,
		Secret:  e.cfg.DrachtioSecret,
		Logger:  e.deps.Log,
	})
	for method, h := range e.routes {
		e.srf.Handle(method, e.track(h))
	}
	if err := e.srf.Connect(ctx); err != nil {
		return err
	}
	defer e.srf.Close()

	ms, err := mrf.Connect(ctx, e.srf, mrf.Config{
		Address:           e.cfg.FreeSwitchAddress,
		Secret:            e.cfg.FreeSwitchSecret,
		ListenAddress:     e.cfg.ESLListenAddress,
		AdvertisedAddress: e.cfg.ESLAdvertisedAddress,
		Logger:            e.deps.Log,
	})
	if err != nil {
		return err
	}
	defer ms.Close()
	e.media.Store(ms)

	srv := &http.Server{Addr: e.cfg.HTTPAddr, Handler: e.httpHandler(), ReadHeaderTimeout: 5 * time.Second}
	httpErr := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			httpErr <- err
		}
	}()
	for _, l := range e.listeners {
		go func() {
			if err := l.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				e.log.Error("listener failed", "addr", l.Addr, "err", err)
			}
		}()
	}
	e.log.Info("engine running", "http", e.cfg.HTTPAddr, "routes", len(e.routes),
		"freeswitch_sip", ms.SIP().IPv4UDP, "esl_advertised", e.cfg.ESLAdvertisedAddress)

	select {
	case <-ctx.Done():
	case err := <-httpErr:
		e.log.Error("health server failed", "err", err)
	}
	e.drain()

	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	for _, l := range e.listeners {
		_ = l.Shutdown(sctx)
	}
	e.log.Info("engine stopped")
	return nil
}

// track wraps a handler with call accounting and drain behaviour.
func (e *Engine) track(h Handler) drachtio.Handler {
	return func(req *drachtio.Request, res *drachtio.Response) {
		if e.draining.Load() {
			// Shutting down: let the caller retry elsewhere (RFC 3261 §21.5.4).
			_ = res.Send(503, "", &drachtio.SendOptions{Headers: drachtio.Headers{"Retry-After": "5"}})
			return
		}
		e.calls.Add(1)
		e.active.Add(1)
		defer func() {
			e.active.Add(-1)
			e.calls.Done()
		}()
		h(e.callCtx, req, res)
	}
}

// drain stops taking new calls and waits for live ones, up to DrainTimeout.
func (e *Engine) drain() {
	e.draining.Store(true)
	for method := range e.routes {
		e.srf.Unhandle(method) // drachtio sends new calls to other instances
	}
	n := e.active.Load()
	if n > 0 {
		e.log.Info("draining live calls", "calls", n, "timeout", e.cfg.DrainTimeout)
	}
	done := make(chan struct{})
	go func() {
		e.calls.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(e.cfg.DrainTimeout):
		e.log.Warn("drain timeout: ending remaining calls", "calls", e.active.Load())
		e.cancelCall()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
}
