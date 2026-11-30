// Package mediastream receives the call audio FreeSWITCH's mod_audio_stream
// forks to the engine (16-bit PCM, 8 kHz mono, one WebSocket per channel)
// and hands each stream to the handler its mode names.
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

// Stream describes one forked channel, from the URL the engine gave
// FreeSWITCH: ws://host/<channel uuid>?mode=…&callId=…&token=….
type Stream struct {
	UUID   string
	CallID string
	Mode   string
	Params url.Values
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
	// Token, when set, must match the stream URL's token parameter.
	Token    string
	Handlers map[string]Handler
	// Fallback is the mode for streams that name none, or an unknown one.
	Fallback string
	Log      *slog.Logger
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if s.Token != "" && subtle.ConstantTimeCompare([]byte(q.Get("token")), []byte(s.Token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	st := Stream{UUID: path.Base(r.URL.Path), CallID: q.Get("callId"), Mode: q.Get("mode"), Params: q}
	if st.UUID == "" || st.UUID == "/" || st.UUID == "." {
		http.Error(w, "channel uuid required", http.StatusBadRequest)
		return
	}
	if st.CallID == "" {
		st.CallID = st.UUID
	}
	h, ok := s.Handlers[st.Mode]
	if !ok {
		st.Mode, h = s.Fallback, s.Handlers[s.Fallback]
	}
	if h == nil {
		http.Error(w, "no handler for stream", http.StatusNotFound)
		return
	}

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(frameLimit)
	log := s.Log.With("call_id", st.CallID, "channel", st.UUID, "mode", st.Mode)

	ctx := r.Context()
	c, err := h.Open(ctx, st)
	if err != nil {
		log.Warn("media stream refused", "err", err)
		_ = conn.Close(websocket.StatusTryAgainLater, "stream refused")
		return
	}
	defer c.Close()
	log.Info("media stream started")
	for {
		typ, b, err := conn.Read(ctx)
		if err != nil {
			break
		}
		if typ == websocket.MessageBinary {
			c.Audio(b)
		}
	}
	log.Info("media stream ended")
}
