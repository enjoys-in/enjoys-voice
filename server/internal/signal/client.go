package signal

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// msg is one JSON message on the wire.
type msg map[string]any

func marshal(v any) ([]byte, error) { return json.Marshal(v) }

// outboundQueue bounds what a slow browser can fall behind by; past it the
// connection is dropped rather than stalling every sender.
const outboundQueue = 256

const writeTimeout = 10 * time.Second

// client is one browser connection. A user may have several (tabs, devices).
type client struct {
	conn     *websocket.Conn
	ext      string
	userID   uint
	username string
	name     string
	out      chan []byte
	close    context.CancelFunc

	mu          sync.Mutex
	metrics     bool
	audit       bool
	queues      bool
	transcripts map[string]bool
}

func newClient(conn *websocket.Conn, ext string, userID uint, closeFn context.CancelFunc) *client {
	return &client{conn: conn, ext: ext, userID: userID, out: make(chan []byte, outboundQueue), close: closeFn, transcripts: map[string]bool{}}
}

// send queues a message; a client too far behind is disconnected.
func (c *client) send(v any) {
	b, err := marshal(v)
	if err != nil {
		return
	}
	c.sendRaw(b)
}

func (c *client) sendRaw(b []byte) {
	select {
	case c.out <- b:
	default:
		c.close()
	}
}

func (c *client) writeLoop(ctx context.Context) {
	defer c.conn.CloseNow()
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-c.out:
			wctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := c.conn.Write(wctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				c.close()
				return
			}
		}
	}
}

// hub tracks connected clients by extension.
type hub struct {
	mu    sync.RWMutex
	byExt map[string]map[*client]struct{}
}

func newHub() *hub { return &hub{byExt: map[string]map[*client]struct{}{}} }

func (h *hub) add(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	set := h.byExt[c.ext]
	if set == nil {
		set = map[*client]struct{}{}
		h.byExt[c.ext] = set
	}
	set[c] = struct{}{}
}

func (h *hub) remove(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if set := h.byExt[c.ext]; set != nil {
		delete(set, c)
		if len(set) == 0 {
			delete(h.byExt, c.ext)
		}
	}
}

func (h *hub) online(ext string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.byExt[ext]) > 0
}

// to returns the extension's connections.
func (h *hub) to(ext string) []*client {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*client, 0, len(h.byExt[ext]))
	for c := range h.byExt[ext] {
		out = append(out, c)
	}
	return out
}

func (h *hub) all() []*client {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []*client
	for _, set := range h.byExt {
		for c := range set {
			out = append(out, c)
		}
	}
	return out
}

// deliver sends a message to every connection of an extension; false when
// the user isn't connected here.
func (h *hub) deliver(ext string, v any) bool {
	clients := h.to(ext)
	if len(clients) == 0 {
		return false
	}
	b, err := marshal(v)
	if err != nil {
		return false
	}
	for _, c := range clients {
		c.sendRaw(b)
	}
	return true
}
