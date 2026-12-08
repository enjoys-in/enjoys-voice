// Package callback serves the engine's internal endpoint that places a widget
// callback: two phone numbers dialled through the trunk and bridged. The
// public API checks the widget key and its daily cap, then calls this.
package callback

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/middleware"
	"github.com/enjoys-in/enjoys-voice/api/internal/uid"
)

// Pattern is where the endpoint is served on the engine's HTTP server.
const Pattern = "POST /internal/callback"

const (
	maxBody    = 4 << 10
	endTimeout = 5 * time.Second
)

var phoneNumber = regexp.MustCompile(`^\+?\d{6,15}$`)

type Media interface {
	Callback(ctx context.Context, call ivr.Call, destination, customer, callerID string) error
}

type Calls interface {
	Start(ctx context.Context, s store.CallStart, status string) error
	End(ctx context.Context, callID, status string, endedAt time.Time) error
}

type Handler struct {
	// Key is INTERNAL_API_KEY; without it the endpoint is disabled.
	Key          string
	TrunkEnabled bool
	Media        Media
	Calls        Calls
	// Start runs the call in the background as a live engine call.
	Start func(func(ctx context.Context)) bool
	Log   *slog.Logger
}

type request struct {
	Destination    string `json:"destination"`
	CustomerNumber string `json:"customerNumber"`
	CallerID       string `json:"callerId"`
	Owner          string `json:"owner"`
	KeyID          int64  `json:"keyId"`
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.Key == "" {
		writeError(w, http.StatusServiceUnavailable, "callback not configured")
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(middleware.InternalKeyHeader)), []byte(h.Key)) != 1 {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var in request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	destination, customer := cleanNumber(in.Destination), cleanNumber(in.CustomerNumber)
	if !phoneNumber.MatchString(destination) || !phoneNumber.MatchString(customer) {
		writeError(w, http.StatusBadRequest, "destination and customerNumber must be phone numbers")
		return
	}
	if !h.TrunkEnabled {
		writeError(w, http.StatusServiceUnavailable, "outbound trunk not available")
		return
	}

	call := ivr.Call{ID: uid.New(), Caller: destination, CallerName: "Callback", Dialed: customer}
	log := h.Log.With("component", "callback", "call_id", call.ID, "key", in.KeyID, "owner", in.Owner)
	start := store.CallStart{ID: call.ID, From: destination, To: customer, FromName: "Callback", FromExt: in.Owner, Direction: "outbound", StartedAt: time.Now()}
	if err := h.Calls.Start(r.Context(), start, "ringing"); err != nil {
		log.Warn("call log failed", "err", err)
	}
	started := h.Start(func(ctx context.Context) {
		status := "ended"
		if err := h.Media.Callback(ctx, call, destination, customer, in.CallerID); err != nil {
			log.Info("callback failed", "err", err)
			status = "failed"
		}
		h.end(call.ID, status)
	})
	if !started {
		h.end(call.ID, "failed")
		writeError(w, http.StatusServiceUnavailable, "engine is shutting down")
		return
	}
	log.Info("callback originating", "destination", destination, "customer", customer)
	writeJSON(w, http.StatusAccepted, map[string]string{"callId": call.ID, "status": "originating"})
}

func (h *Handler) end(callID, status string) {
	ctx, cancel := context.WithTimeout(context.Background(), endTimeout)
	defer cancel()
	if err := h.Calls.End(ctx, callID, status, time.Now()); err != nil {
		h.Log.Warn("call log failed", "call_id", callID, "err", err)
	}
}

func cleanNumber(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '+' || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, s)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
