// Package confcontrol serves the engine's internal endpoint that applies
// conference controls on FreeSWITCH (mute, deafen, remove, lock, record) for
// the signaling server, which has no media-server connection of its own.
package confcontrol

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/middleware"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

// Pattern is where the endpoint is served on the engine's HTTP server.
const Pattern = "POST /internal/conference"

const (
	maxBody    = 2 << 10
	apiTimeout = 5 * time.Second
)

var (
	roomID   = regexp.MustCompile(`^[a-z0-9]{3,32}$`)
	memberID = regexp.MustCompile(`^\d{1,10}$`)
	phone    = regexp.MustCompile(`^\+?\d{3,15}$`)
	payer    = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,20}$`)
	failed   = regexp.MustCompile(`(?i)^-ERR|not found|no active conferences`)
)

// memberActions take a FreeSWITCH member id.
var memberActions = map[string]bool{"mute": true, "unmute": true, "deaf": true, "undeaf": true, "hup": true}

// Dialer calls a phone number into a room (ivrcall.Service).
type Dialer interface {
	DialOut(ctx context.Context, room, number, payer string) error
}

type Handler struct {
	// Key is INTERNAL_API_KEY; without it the endpoint is disabled.
	Key   string
	Media func() *mrf.MediaServer
	// Dialer is nil when rooms can't call phone numbers (no trunk).
	Dialer Dialer
	// RecordingsDir is where FreeSWITCH writes room recordings.
	RecordingsDir string
	Log           *slog.Logger
	now           func() time.Time
}

// Request is one control. Action is mute, unmute, deaf, undeaf or hup (with
// Member, the FreeSWITCH member id), hup_all, lock, unlock, record_start or
// record_stop (with File, as returned by record_start), or dial (with
// Number, billed to By).
type Request struct {
	Room   string `json:"room"`
	Action string `json:"action"`
	Member string `json:"member,omitempty"`
	File   string `json:"file,omitempty"`
	Number string `json:"number,omitempty"`
	By     string `json:"by,omitempty"`
}

type Response struct {
	OK    bool   `json:"ok"`
	Reply string `json:"reply,omitempty"`
	File  string `json:"file,omitempty"`
	Error string `json:"error,omitempty"`
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.Key == "" {
		write(w, http.StatusServiceUnavailable, Response{Error: "conference control not configured"})
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(middleware.InternalKeyHeader)), []byte(h.Key)) != 1 {
		write(w, http.StatusUnauthorized, Response{Error: "unauthorized"})
		return
	}
	var in Request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&in); err != nil {
		write(w, http.StatusBadRequest, Response{Error: "invalid body"})
		return
	}
	if in.Action == "dial" {
		h.dial(w, r.Context(), in)
		return
	}
	args, file, err := h.command(in)
	if err != nil {
		write(w, http.StatusBadRequest, Response{Error: err.Error()})
		return
	}
	ms := h.Media()
	if ms == nil || !ms.Connected() {
		write(w, http.StatusServiceUnavailable, Response{Error: "media server unavailable"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	reply, err := ms.API(ctx, "conference conf-"+in.Room+" "+args)
	reply = strings.TrimSpace(reply)
	if err != nil || failed.MatchString(reply) {
		if err != nil {
			reply = err.Error()
		}
		h.Log.Warn("conference control failed", "component", "confcontrol", "room", in.Room, "action", in.Action, "reply", reply)
		write(w, http.StatusOK, Response{Reply: reply, Error: "conference command failed"})
		return
	}
	write(w, http.StatusOK, Response{OK: true, Reply: reply, File: file})
}

// command builds the FreeSWITCH arguments for a control, rejecting
// anything that is not one of the known actions on a well-formed room.
func (h *Handler) command(in Request) (args, file string, err error) {
	if !roomID.MatchString(in.Room) {
		return "", "", fmt.Errorf("invalid room")
	}
	switch {
	case memberActions[in.Action]:
		if !memberID.MatchString(in.Member) {
			return "", "", fmt.Errorf("invalid member")
		}
		return in.Action + " " + in.Member, "", nil
	case in.Action == "hup_all":
		return "hup all", "", nil
	case in.Action == "lock", in.Action == "unlock":
		return in.Action, "", nil
	case in.Action == "record_start":
		now := time.Now
		if h.now != nil {
			now = h.now
		}
		file = path.Join(h.roomDir(in.Room), fmt.Sprintf("%d.wav", now().UnixMilli()))
		return "recording start " + file, file, nil
	case in.Action == "record_stop":
		if path.Dir(in.File) != h.roomDir(in.Room) || !strings.HasSuffix(in.File, ".wav") {
			return "", "", fmt.Errorf("invalid recording file")
		}
		return "recording stop " + in.File, in.File, nil
	}
	return "", "", fmt.Errorf("unknown action")
}

func (h *Handler) dial(w http.ResponseWriter, ctx context.Context, in Request) {
	if !roomID.MatchString(in.Room) || !phone.MatchString(in.Number) || !payer.MatchString(in.By) {
		write(w, http.StatusBadRequest, Response{Error: "invalid dial-out"})
		return
	}
	if h.Dialer == nil {
		write(w, http.StatusServiceUnavailable, Response{Error: "dial-out unavailable"})
		return
	}
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	if err := h.Dialer.DialOut(ctx, in.Room, in.Number, in.By); err != nil {
		h.Log.Warn("conference dial-out failed", "component", "confcontrol", "room", in.Room, "err", err)
		write(w, http.StatusOK, Response{Error: err.Error()})
		return
	}
	write(w, http.StatusOK, Response{OK: true})
}

func (h *Handler) roomDir(room string) string {
	return path.Join(h.RecordingsDir, "conference", room)
}

func write(w http.ResponseWriter, code int, v Response) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
