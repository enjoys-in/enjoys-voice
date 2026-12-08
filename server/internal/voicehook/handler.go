package voicehook

import (
	"context"
	_ "embed"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
)

const (
	formLimit = 64 << 10
	greeting  = "The person you are calling is not available. Please leave a message after the beep."
)

//go:embed bridge-test.html
var bridgeTestPage []byte

type Config struct {
	// Provider is twilio or plivo.
	Provider string
	// StreamURL is the engine media server's public WebSocket URL.
	StreamURL   string
	StreamToken string
	// PublicURL is the public base the provider calls, such as
	// https://voice.example.com; empty derives it from the request.
	PublicURL string
	// BasePath is where these routes are mounted, such as /api/g/media.
	BasePath string
	// AuthToken is the provider's auth token; when set every webhook must
	// carry a valid provider signature.
	AuthToken string
	// AccountID (the Twilio account SID) fetches protected recordings.
	AccountID string
	Policy
	VoicemailMax int
	VoicemailDir string
}

type Voicemails interface {
	Save(ctx context.Context, mailbox, from, file string, seconds int, transcribe bool) (int64, error)
}

type Notifier interface {
	Notify(ext, event string, data events.Data)
}

type Handler struct {
	cfg        Config
	dialect    Dialect
	lookup     Lookup
	voicemails Voicemails
	events     Notifier
	client     *http.Client
	log        *slog.Logger
	// hosts says which recording URLs may be fetched (replaced in tests).
	hosts func(*url.URL) bool
}

func New(cfg Config, lookup Lookup, vm Voicemails, ev Notifier, log *slog.Logger) *Handler {
	var d Dialect = TwiML{}
	if cfg.Provider == "plivo" {
		d = PlivoXML{}
	}
	h := &Handler{cfg: cfg, dialect: d, lookup: lookup, voicemails: vm, events: ev,
		client: &http.Client{Timeout: downloadWait}, log: log.With("component", "voicehook", "provider", cfg.Provider)}
	h.hosts = h.recordingHost
	return h
}

// Voice answers an incoming call → POST|GET /voice
func (h *Handler) Voice(c *gin.Context) {
	r, ok := h.accept(c)
	if !ok {
		return
	}
	called, caller := r.FormValue("To"), r.FormValue("From")
	d, err := Decide(r.Context(), h.lookup, h.cfg.Policy, called, caller)
	if err != nil {
		h.log.Error("call routing failed", "to", called, "err", err)
		d = Decision{Action: Reject, Reason: "error"}
	}
	h.log.Info("cloud call routed", "from", caller, "to", called, "action", d.Action, "owner", d.Owner, "reason", d.Reason)
	h.xml(c, h.answer(r, d, caller))
}

func (h *Handler) answer(r *http.Request, d Decision, caller string) string {
	switch d.Action {
	case Bridge:
		return h.dialect.Stream(h.cfg.StreamURL, h.streamParams(map[string]string{
			"mode": Bridge, "bridgeId": d.Target, "extension": d.Owner, "from": caller}))
	case AI:
		p := map[string]string{"mode": AI, "extension": d.Owner}
		if d.AgentID != "" {
			p["agentId"] = d.AgentID
		}
		return h.dialect.Stream(h.cfg.StreamURL, h.streamParams(p))
	case Forward:
		return h.dialect.Forward(d.Forward, caller)
	case Voicemail:
		q := url.Values{"mailbox": {d.Owner}, "from": {caller}}
		return h.dialect.Voicemail(greeting, h.cfg.VoicemailMax, h.base(r)+h.cfg.BasePath+"/voicemail-status?"+q.Encode())
	}
	return h.dialect.Reject()
}

func (h *Handler) streamParams(p map[string]string) map[string]string {
	if h.cfg.StreamToken != "" {
		p["token"] = h.cfg.StreamToken
	}
	return p
}

// VoicemailStatus stores a finished recording → POST /voicemail-status
func (h *Handler) VoicemailStatus(c *gin.Context) {
	r, ok := h.accept(c)
	if !ok {
		return
	}
	q := r.URL.Query()
	rec := recording{
		mailbox: q.Get("mailbox"),
		from:    first(q.Get("from"), r.PostFormValue("From"), "unknown"),
		url:     first(r.PostFormValue("RecordingUrl"), r.PostFormValue("RecordUrl")),
		seconds: atoi(r.PostFormValue("RecordingDuration")),
	}
	if rec.mailbox != "" && rec.url != "" {
		go h.store(rec)
	}
	h.xml(c, xmlHeader+"<Response/>")
}

// BridgeTest serves a page to listen and talk to a bridged call → GET /bridge
func (h *Handler) BridgeTest(c *gin.Context) {
	c.Data(http.StatusOK, "text/html; charset=utf-8", bridgeTestPage)
}

// accept parses the request and, when an auth token is set, checks the
// provider's signature.
func (h *Handler) accept(c *gin.Context) (*http.Request, bool) {
	r := c.Request
	r.Body = http.MaxBytesReader(c.Writer, r.Body, formLimit)
	if err := r.ParseForm(); err != nil {
		c.String(http.StatusBadRequest, "bad request")
		return nil, false
	}
	if h.cfg.AuthToken != "" && !verify(h.cfg.Provider, h.cfg.AuthToken, h.base(r)+r.URL.RequestURI(), r) {
		h.log.Warn("webhook signature invalid", "path", r.URL.Path, "ip", c.ClientIP())
		c.String(http.StatusForbidden, "invalid signature")
		return nil, false
	}
	return r, true
}

// base is the public scheme and host the provider called.
func (h *Handler) base(r *http.Request) string {
	if h.cfg.PublicURL != "" {
		return strings.TrimRight(h.cfg.PublicURL, "/")
	}
	scheme := r.Header.Get("X-Forwarded-Proto")
	if scheme == "" {
		scheme = "http"
		if r.TLS != nil {
			scheme = "https"
		}
	}
	return scheme + "://" + first(r.Header.Get("X-Forwarded-Host"), r.Host)
}

func (h *Handler) xml(c *gin.Context, doc string) {
	c.Data(http.StatusOK, "text/xml; charset=utf-8", []byte(doc))
}

func first(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}
