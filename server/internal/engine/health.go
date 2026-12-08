package engine

import (
	"encoding/json"
	"net/http"
	"runtime"
	"time"
)

// Health is the /healthz body.
type Health struct {
	Status     string `json:"status"` // ok, draining or degraded
	Drachtio   bool   `json:"drachtio"`
	FreeSwitch bool   `json:"freeswitch"`
}

// Metrics is the /metrics body.
type Metrics struct {
	ActiveCalls   int64   `json:"active_calls"`
	Dialogs       int     `json:"dialogs"`
	Goroutines    int     `json:"goroutines"`
	HeapBytes     uint64  `json:"heap_bytes"`
	UptimeSeconds float64 `json:"uptime_seconds"`
	FreeSwitch    any     `json:"freeswitch,omitempty"`
}

func (e *Engine) httpHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", e.serveHealth)
	mux.HandleFunc("GET /metrics", e.serveMetrics)
	for pattern, h := range e.http {
		mux.HandleFunc(pattern, h)
	}
	return mux
}

// serveHealth answers 200 only when the engine can take calls, so a load
// balancer or orchestrator stops sending work to a draining or cut-off instance.
func (e *Engine) serveHealth(w http.ResponseWriter, _ *http.Request) {
	ms := e.media.Load()
	h := Health{
		Drachtio:   e.srf != nil && e.srf.Connected(),
		FreeSwitch: ms != nil && ms.Connected(),
	}
	code := http.StatusOK
	switch {
	case e.draining.Load():
		h.Status, code = "draining", http.StatusServiceUnavailable
	case !h.Drachtio || !h.FreeSwitch:
		h.Status, code = "degraded", http.StatusServiceUnavailable
	default:
		h.Status = "ok"
	}
	writeJSON(w, code, h)
}

func (e *Engine) serveMetrics(w http.ResponseWriter, _ *http.Request) {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	m := Metrics{
		ActiveCalls:   e.active.Load(),
		Goroutines:    runtime.NumGoroutine(),
		HeapBytes:     mem.HeapAlloc,
		UptimeSeconds: time.Since(e.started).Seconds(),
	}
	if e.srf != nil {
		m.Dialogs = e.srf.DialogCount()
	}
	if ms := e.media.Load(); ms != nil {
		m.FreeSwitch = ms.Stats()
	}
	writeJSON(w, http.StatusOK, m)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
