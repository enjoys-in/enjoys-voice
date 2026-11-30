// Package smsrelay sends SMS through a paired Android phone. The phone's relay
// app dials in over a WebSocket (it sits behind carrier NAT, so the server can't
// reach it), receives send jobs and reports each one's outcome.
package smsrelay

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

var (
	ErrOffline = errors.New("smsrelay: no device connected")
	ErrTimeout = errors.New("smsrelay: device did not confirm the send")
)

const (
	pingInterval = 30 * time.Second
	writeTimeout = 10 * time.Second
)

type job struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	To   string `json:"to"`
	Body string `json:"body"`
}

type result struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

// Hub holds the single active device connection. A newer connection replaces
// the old one, so reinstalling or restarting the app never leaves two senders.
type Hub struct {
	token   string
	timeout time.Duration
	seq     atomic.Uint64

	mu      sync.Mutex
	conn    *websocket.Conn
	pending map[string]chan error
}

// NewHub returns a hub that accepts devices presenting token. An empty token
// disables the relay entirely.
func NewHub(token string, sendTimeout time.Duration) *Hub {
	return &Hub{token: token, timeout: sendTimeout, pending: make(map[string]chan error)}
}

func (h *Hub) SMSEnabled() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conn != nil
}

// SendSMS hands the message to the device and blocks until the phone reports
// the radio send result, the timeout passes, or ctx ends.
func (h *Hub) SendSMS(ctx context.Context, to, body string) error {
	id := strconv.FormatUint(h.seq.Add(1), 36)
	done := make(chan error, 1)

	h.mu.Lock()
	c := h.conn
	if c == nil {
		h.mu.Unlock()
		return ErrOffline
	}
	h.pending[id] = done
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.pending, id)
		h.mu.Unlock()
	}()

	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	err := wsjson.Write(wctx, c, job{Type: "send", ID: id, To: to, Body: body})
	cancel()
	if err != nil {
		return err
	}

	t := time.NewTimer(h.timeout)
	defer t.Stop()
	select {
	case err := <-done:
		return err
	case <-t.C:
		return ErrTimeout
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Serve upgrades an authenticated device request and runs its read loop until
// the connection drops.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request) {
	if h.token == "" {
		http.Error(w, "sms relay disabled", http.StatusServiceUnavailable)
		return
	}
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(got), []byte(h.token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	c.SetReadLimit(4096)

	h.mu.Lock()
	if old := h.conn; old != nil {
		_ = old.Close(websocket.StatusPolicyViolation, "replaced by a newer device")
	}
	h.conn = c
	h.mu.Unlock()
	log.Printf("[smsrelay] device connected from %s", r.RemoteAddr)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go h.keepAlive(ctx, c)

	for {
		var m result
		if err := wsjson.Read(ctx, c, &m); err != nil {
			break
		}
		if m.Type == "result" {
			h.resolve(m)
		}
	}

	h.mu.Lock()
	if h.conn == c {
		h.conn = nil
		for id, ch := range h.pending {
			ch <- ErrOffline
			delete(h.pending, id)
		}
	}
	h.mu.Unlock()
	_ = c.CloseNow()
	log.Printf("[smsrelay] device disconnected")
}

func (h *Hub) resolve(m result) {
	h.mu.Lock()
	ch, ok := h.pending[m.ID]
	delete(h.pending, m.ID)
	h.mu.Unlock()
	if !ok {
		return
	}
	if m.OK {
		ch <- nil
	} else {
		ch <- errors.New("smsrelay: " + m.Error)
	}
}

// keepAlive pings the device so a silently dead link (phone lost signal) is
// dropped promptly instead of swallowing the next send.
func (h *Hub) keepAlive(ctx context.Context, c *websocket.Conn) {
	t := time.NewTicker(pingInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := c.Ping(pctx)
			cancel()
			if err != nil {
				_ = c.Close(websocket.StatusGoingAway, "ping timeout")
				return
			}
		}
	}
}
