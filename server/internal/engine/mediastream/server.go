// Package mediastream receives call audio forked to the engine and hands
// each stream to the handler its mode names. FreeSWITCH's mod_audio_stream
// sends raw 16-bit PCM, 8 kHz mono, one way; Twilio and Plivo send JSON
// messages with mu-law audio and take audio back on the same socket.
package mediastream

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"net/url"
	"path"

	"github.com/coder/websocket"
)

const frameLimit = 64 << 10

// Stream providers.
const (
	FreeSwitch = "freeswitch"
	Twilio     = "twilio"
	Plivo      = "plivo"
)

// Stream describes one call's audio stream. FreeSWITCH streams come from the
// URL the engine gave it: ws://host/<channel uuid>?mode=…&callId=…&token=….
type Stream struct {
	Provider string
	UUID     string
	CallID   string
	Mode     string
	Params   url.Values
	// Out plays audio back to the caller; nil on a one-way stream.
	Out Output
}

// Output sends audio back on a two-way stream.
type Output interface {
	// Play queues 16-bit PCM, 8 kHz mono, for the caller to hear.
	Play(pcm []byte) error
	// Clear drops audio not yet played, when the caller talks over it.
	Clear() error
	// Hangup ends the stream, which ends a call held by it.
	Hangup()
}

// Consumer receives one stream's audio until it ends.
type Consumer interface {
	Audio(pcm []byte)
	Close()
}

// Handler takes on a stream, or refuses it.
type Handler interface {
	Open(ctx context.Context, s Stream) (Consumer, error)
}

type Server struct {
	// Token, when set, must match the stream's token: the URL's token
	// parameter, or for Twilio a token custom parameter.
	Token    string
	Handlers map[string]Handler
	// Fallback is the mode for streams that name none, or an unknown one.
	Fallback string
	// Provider is assumed for streams whose URL names none.
	Provider string
	Log      *slog.Logger
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	provider := q.Get("provider")
	if provider == "" {
		provider = s.Provider
	}
	tokenOK := s.tokenOK(q.Get("token"))
	if !tokenOK && provider != Twilio {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if provider == FreeSwitch {
		s.serveFreeSwitch(w, r, q)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(frameLimit)
	s.serveJSON(r.Context(), conn, provider, q, tokenOK)
}

func (s *Server) tokenOK(got string) bool {
	return s.Token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(s.Token)) == 1
}

func (s *Server) serveFreeSwitch(w http.ResponseWriter, r *http.Request, q url.Values) {
	st := Stream{Provider: FreeSwitch, UUID: path.Base(r.URL.Path), CallID: q.Get("callId"), Mode: q.Get("mode"), Params: q}
	if st.UUID == "" || st.UUID == "/" || st.UUID == "." {
		http.Error(w, "channel uuid required", http.StatusBadRequest)
		return
	}
	if st.CallID == "" {
		st.CallID = st.UUID
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(frameLimit)

	ctx := r.Context()
	c := s.open(ctx, conn, &st)
	if c == nil {
		return
	}
	defer c.Close()
	for {
		typ, b, err := conn.Read(ctx)
		if err != nil {
			break
		}
		if typ == websocket.MessageBinary {
			c.Audio(b)
		}
	}
	s.Log.Info("media stream ended", "call_id", st.CallID, "mode", st.Mode)
}

// open finds the stream's handler and opens it, closing the socket when the
// stream is refused.
func (s *Server) open(ctx context.Context, conn *websocket.Conn, st *Stream) Consumer {
	h, ok := s.Handlers[st.Mode]
	if !ok {
		st.Mode, h = s.Fallback, s.Handlers[s.Fallback]
	}
	log := s.Log.With("call_id", st.CallID, "stream", st.UUID, "provider", st.Provider, "mode", st.Mode)
	if h == nil {
		log.Warn("media stream refused: no handler")
		_ = conn.Close(websocket.StatusPolicyViolation, "no handler for stream")
		return nil
	}
	c, err := h.Open(ctx, *st)
	if err != nil {
		log.Warn("media stream refused", "err", err)
		_ = conn.Close(websocket.StatusTryAgainLater, "stream refused")
		return nil
	}
	log.Info("media stream started")
	return c
}
