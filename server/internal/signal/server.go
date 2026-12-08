// Package signal is the browser signaling WebSocket, the Go port of Node's
// src/websocket/signaling.server.ts: presence, call signals, lookups, in-call
// recordings, and live feeds relayed from Valkey (call events, transcripts,
// metrics, audit, queues, conferences). The wire protocol is Node's, so the
// web app only needs its SIGNAL_URL pointed here.
package signal

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
	"github.com/enjoys-in/enjoys-voice/api/internal/token"
)

// maxMessageBytes bounds one inbound message; recordings arrive base64 in one.
const maxMessageBytes = 64 << 20

// Config is the signaling server's settings.
type Config struct {
	// SipWsURL is sent in `registered` so SIP.js knows where to connect.
	SipWsURL string
	// AllowedOrigins restricts browser origins; empty allows localhost only.
	AllowedOrigins []string
	// AdminExtensions may watch any call's live transcript.
	AdminExtensions []string
	// RecordingsDir is where in-call recordings uploaded over the socket go.
	RecordingsDir string
}

// ConfigFromEnv reads ALLOWED_ORIGINS and CALL_RECORDING_HOST_DIR, matching
// the Node server's variables.
func ConfigFromEnv(sipWsURL string, admins []string) Config {
	var origins []string
	for _, o := range strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			origins = append(origins, o)
		}
	}
	dir := os.Getenv("CALL_RECORDING_HOST_DIR")
	if dir == "" {
		dir = "./recordings/calls"
	}
	return Config{SipWsURL: sipWsURL, AllowedOrigins: origins, AdminExtensions: admins, RecordingsDir: dir}
}

// Users is the user directory.
type Users interface {
	GetAll(ctx context.Context) ([]models.User, error)
	GetByExtension(ctx context.Context, ext string) (*models.User, error)
	GetByMobile(ctx context.Context, mobile string) (*models.User, error)
}

// Registrations reports whether an extension has a live SIP registration.
type Registrations interface {
	Get(ctx context.Context, ext string) (*store.Registration, error)
}

// Calls looks up a call by its SIP Call-ID.
type Calls interface {
	GetByCallID(ctx context.Context, callID string) (*models.CallRecord, error)
}

// Audit lists recent audit entries.
type Audit interface {
	Query(ctx context.Context, q repository.AuditQuery) ([]models.AuditLog, error)
}

type Deps struct {
	Tokens        *token.Manager
	Users         Users
	Registrations Registrations
	Calls         Calls
	Audit         Audit
	// Rooms and ConfMedia run conferences; nil Rooms reports them unavailable.
	Rooms     Rooms
	ConfMedia ConferenceMedia
	// Recordings lists room recordings; optional.
	Recordings ConferenceRecordings
	// Queues serves call-queue dashboards; nil reports them unavailable.
	Queues Queues
	// PubSub receives the feeds this server relays to browsers.
	PubSub *redis.Client
	Log    *slog.Logger
}

type Server struct {
	cfg  Config
	deps Deps
	hub  *hub
	log  *slog.Logger
	feed *feeds
	conf *conferences
}

func New(cfg Config, deps Deps) *Server {
	log := deps.Log
	if log == nil {
		log = slog.Default()
	}
	log = log.With("component", "signal")
	return &Server{cfg: cfg, deps: deps, hub: newHub(), log: log, feed: newFeeds(), conf: newConferences()}
}

// Handle upgrades an authenticated browser to the signaling socket. Identity
// comes only from the access-token cookie the API set at login.
func (s *Server) Handle(c *gin.Context) {
	if !s.allowedOrigin(c.GetHeader("Origin")) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	claims := s.claims(c)
	conn, err := websocket.Accept(c.Writer, c.Request, &websocket.AcceptOptions{
		// Origin was checked above against our own policy.
		InsecureSkipVerify: true,
	})
	if err != nil {
		s.log.Debug("upgrade failed", "err", err)
		return
	}
	conn.SetReadLimit(maxMessageBytes)
	if claims == nil {
		_ = writeJSON(c.Request.Context(), conn, msg{"type": "error", "message": "Unauthorized"})
		conn.Close(4401, "Unauthorized")
		return
	}
	s.serve(c.Request.Context(), conn, claims)
}

func (s *Server) claims(c *gin.Context) *token.Claims {
	raw, err := c.Cookie("token")
	if err != nil || raw == "" {
		return nil
	}
	claims, err := s.deps.Tokens.Parse(raw)
	if err != nil || claims.Type != token.TypeAccess {
		return nil
	}
	return claims
}

// allowedOrigin blocks cross-site WebSocket hijacking: browsers attach the
// auth cookie to upgrades from any page, and CORS doesn't cover WebSockets.
// No Origin means a non-browser client, which this attack can't come from.
func (s *Server) allowedOrigin(origin string) bool {
	if origin == "" {
		return true
	}
	if len(s.cfg.AllowedOrigins) > 0 {
		return slices.Contains(s.cfg.AllowedOrigins, origin)
	}
	u, err := url.Parse(origin)
	return err == nil && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")
}

func (s *Server) serve(ctx context.Context, conn *websocket.Conn, claims *token.Claims) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cl := newClient(conn, claims.Extension, claims.UserID, cancel)
	if u, err := s.deps.Users.GetByExtension(ctx, cl.ext); err == nil && u != nil {
		cl.username, cl.name = u.Username, u.Name
	}
	go cl.writeLoop(ctx)

	s.hub.add(cl)
	s.sendRegistered(cl)
	s.broadcastPresence(ctx)
	s.onConnect(ctx, cl)
	defer func() {
		s.hub.remove(cl)
		s.feed.drop(cl)
		s.broadcastPresence(context.Background())
	}()

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		s.dispatch(ctx, cl, data)
	}
}

func (s *Server) sendRegistered(cl *client) {
	cl.send(msg{
		"type":     "registered",
		"user":     msg{"extension": cl.ext, "name": orDefault(cl.name, cl.ext), "username": orDefault(cl.username, cl.ext)},
		"sipWsUrl": s.cfg.SipWsURL,
	})
}

// onConnect delivers per-user state waiting for a new connection.
func (s *Server) onConnect(ctx context.Context, cl *client) {
	s.deliverPendingInvites(ctx, cl)
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func writeJSON(ctx context.Context, conn *websocket.Conn, v msg) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	b, err := marshal(v)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, b)
}
