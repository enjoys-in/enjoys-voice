package mediastream

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sync"

	"github.com/coder/websocket"
)

// The browser bridge lets a user answer a phone call in the browser without
// SIP: the call's audio goes to their page as 16-bit PCM, 8 kHz mono, and
// their microphone audio goes back the same way. Text messages control it:
//
//	to the browser:   {"type":"linked","from":…,"callId":…}   a call is waiting
//	                  {"type":"stop"}                          the caller hung up
//	from the browser: {"type":"hangup"}

var errOneWay = errors.New("the browser bridge needs a two-way stream")

// Identity tells which user a browser request is signed in as.
type Identity func(r *http.Request) (extension string, ok bool)

type Bridge struct {
	Identify Identity
	// AllowedOrigins are the pages that may connect; empty allows localhost.
	AllowedOrigins []string
	Log            *slog.Logger

	mu    sync.Mutex
	pairs map[string]*pairing
}

// pairing joins a call and a browser on the same key, the user's extension.
type pairing struct {
	call    *bridgedCall
	browser *websocket.Conn
}

type bridgedCall struct {
	out    Output
	from   string
	callID string
}

func (b *Bridge) pair(key string) *pairing {
	if b.pairs == nil {
		b.pairs = map[string]*pairing{}
	}
	p := b.pairs[key]
	if p == nil {
		p = &pairing{}
		b.pairs[key] = p
	}
	return p
}

// side returns the key's call and browser, either possibly nil.
func (b *Bridge) side(key string) (*bridgedCall, *websocket.Conn) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p := b.pairs[key]; p != nil {
		return p.call, p.browser
	}
	return nil, nil
}

func (b *Bridge) forget(key string) {
	if p := b.pairs[key]; p != nil && p.call == nil && p.browser == nil {
		delete(b.pairs, key)
	}
}

// Open takes a call's stream; its bridgeId parameter names the user.
func (b *Bridge) Open(_ context.Context, s Stream) (Consumer, error) {
	if s.Out == nil {
		return nil, errOneWay
	}
	key := first(s.Params.Get("bridgeId"), s.CallID)
	call := &bridgedCall{out: s.Out, from: s.Params.Get("from"), callID: s.CallID}
	b.mu.Lock()
	p := b.pair(key)
	p.call = call
	browser := p.browser
	b.mu.Unlock()
	if browser != nil {
		sendControl(browser, linked(call))
	}
	return &bridgeSide{b: b, key: key, call: call}, nil
}

type bridgeSide struct {
	b    *Bridge
	key  string
	call *bridgedCall
}

func (c *bridgeSide) Audio(pcm []byte) {
	if call, browser := c.b.side(c.key); call == c.call && browser != nil {
		ctx, cancel := context.WithTimeout(context.Background(), sendWait)
		_ = browser.Write(ctx, websocket.MessageBinary, pcm)
		cancel()
	}
}

func (c *bridgeSide) Close() {
	c.b.mu.Lock()
	p := c.b.pairs[c.key]
	var browser *websocket.Conn
	if p != nil && p.call == c.call {
		p.call, browser = nil, p.browser
		c.b.forget(c.key)
	}
	c.b.mu.Unlock()
	if browser != nil {
		sendControl(browser, map[string]string{"type": "stop"})
	}
}

// ServeHTTP connects a signed-in user's browser to calls for their
// extension.
func (b *Bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !b.originAllowed(r.Header.Get("Origin")) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	ext, ok := b.Identify(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if id := r.URL.Query().Get("id"); id != "" && id != ext {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(frameLimit)

	b.mu.Lock()
	p := b.pair(ext)
	old := p.browser
	p.browser = conn
	call := p.call
	b.mu.Unlock()
	if old != nil {
		_ = old.Close(websocket.StatusPolicyViolation, "replaced by a newer connection")
	}
	if call != nil {
		sendControl(conn, linked(call))
	}
	log := b.Log.With("extension", ext)
	log.Info("bridge browser connected")
	defer func() {
		b.mu.Lock()
		if p := b.pairs[ext]; p != nil && p.browser == conn {
			p.browser = nil
			b.forget(ext)
		}
		b.mu.Unlock()
		log.Info("bridge browser disconnected")
	}()

	ctx := r.Context()
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		call, _ := b.side(ext)
		if call == nil {
			continue
		}
		if typ == websocket.MessageBinary {
			_ = call.out.Play(data)
			continue
		}
		var m struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &m) == nil && m.Type == "hangup" {
			call.out.Hangup()
		}
	}
}

// originAllowed blocks other sites' pages, which would carry the user's
// cookie; requests without an Origin are not from a browser page.
func (b *Bridge) originAllowed(origin string) bool {
	if origin == "" {
		return true
	}
	if len(b.AllowedOrigins) > 0 {
		return slices.Contains(b.AllowedOrigins, origin)
	}
	u, err := url.Parse(origin)
	return err == nil && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")
}

func linked(c *bridgedCall) map[string]string {
	return map[string]string{"type": "linked", "from": c.from, "callId": c.callID}
}

func sendControl(conn *websocket.Conn, v any) {
	b, _ := json.Marshal(v)
	ctx, cancel := context.WithTimeout(context.Background(), sendWait)
	defer cancel()
	_ = conn.Write(ctx, websocket.MessageText, b)
}
