package engine

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

func newTestEngine(drain time.Duration) *Engine {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e := New(config.EngineConfig{DrainTimeout: drain}, Deps{Log: log})
	e.srf = drachtio.New(drachtio.Config{Address: "127.0.0.1:0", Logger: log}) // never connected
	e.Route("INVITE", func(context.Context, *drachtio.Request, *drachtio.Response) {})
	return e
}

// startCall simulates a live call that ends when done is closed or the
// engine cancels calls.
func startCall(e *Engine, done <-chan struct{}) {
	e.calls.Add(1)
	e.active.Add(1)
	go func() {
		select {
		case <-done:
		case <-e.callCtx.Done():
		}
		e.active.Add(-1)
		e.calls.Done()
	}()
}

func TestDrainWaitsForCalls(t *testing.T) {
	e := newTestEngine(5 * time.Second)
	end := make(chan struct{})
	startCall(e, end)
	time.AfterFunc(100*time.Millisecond, func() { close(end) })

	start := time.Now()
	e.drain()
	if !e.draining.Load() {
		t.Fatal("not marked draining")
	}
	if e.callCtx.Err() != nil {
		t.Fatal("calls that end in time must not be cancelled")
	}
	if d := time.Since(start); d < 90*time.Millisecond || d > 2*time.Second {
		t.Fatalf("drain returned after %s", d)
	}
}

func TestDrainTimeoutCancelsCalls(t *testing.T) {
	e := newTestEngine(100 * time.Millisecond)
	startCall(e, make(chan struct{})) // never ends by itself
	e.drain()
	if e.callCtx.Err() == nil {
		t.Fatal("drain timeout must cancel remaining calls")
	}
	if e.active.Load() != 0 {
		t.Fatalf("calls still active: %d", e.active.Load())
	}
}

func TestHealth(t *testing.T) {
	e := newTestEngine(time.Second)
	get := func() (int, Health) {
		rec := httptest.NewRecorder()
		e.httpHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		var h Health
		_ = json.Unmarshal(rec.Body.Bytes(), &h)
		return rec.Code, h
	}
	if code, h := get(); code != http.StatusServiceUnavailable || h.Status != "degraded" {
		t.Fatalf("disconnected engine: %d %+v", code, h)
	}
	e.draining.Store(true)
	if code, h := get(); code != http.StatusServiceUnavailable || h.Status != "draining" {
		t.Fatalf("draining engine: %d %+v", code, h)
	}

	rec := httptest.NewRecorder()
	e.httpHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	var m Metrics
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || rec.Code != http.StatusOK || m.Goroutines == 0 {
		t.Fatalf("metrics: %d %s", rec.Code, rec.Body.String())
	}
}

func TestStartRunsAsALiveCall(t *testing.T) {
	e := newTestEngine(5 * time.Second)
	end := make(chan struct{})
	if !e.Start(func(ctx context.Context) {
		select {
		case <-end:
		case <-ctx.Done():
		}
	}) {
		t.Fatal("start refused")
	}
	if e.active.Load() != 1 {
		t.Fatalf("active %d", e.active.Load())
	}
	time.AfterFunc(100*time.Millisecond, func() { close(end) })
	e.drain()
	if e.active.Load() != 0 || e.callCtx.Err() != nil {
		t.Fatal("drain did not wait for the background call")
	}
	if e.Start(func(context.Context) {}) {
		t.Fatal("start accepted while draining")
	}
}
