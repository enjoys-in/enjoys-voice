package drachtio

import (
	"context"
	"log/slog"
	"net"
	"sync"

	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/internal/uid"
)

// replyFunc receives drachtio's "response" reply to a message we sent. On
// connection loss it is called with err set and nil tokens.
type replyFunc func(tokens []string, raw string, err error)

// conn is one authenticated TCP connection to drachtio-server, holding the
// state drachtio-srf keeps per server socket.
type conn struct {
	nc  net.Conn
	log *slog.Logger

	wmu sync.Mutex // serialises frame writes

	mu   sync.Mutex
	info ServerInfo
	// pending: replies awaited, by msgId.
	pending map[string]replyFunc
	// pendingSip: requests we sent awaiting a final response, by stack txn id.
	pendingSip map[string]*SentRequest
	// pendingInvites: received INVITEs not yet given a final response, by Call-ID.
	pendingInvites map[string]*Request
	// pendingAck: 2xx / reliable 1xx we sent awaiting ACK / PRACK, by dialog id.
	pendingAck map[string]func(*Request)
	// pings: outstanding ping msgIds.
	pings  map[string]struct{}
	closed bool
	done   chan struct{}
}

func newConn(nc net.Conn, log *slog.Logger) *conn {
	return &conn{
		nc:             nc,
		log:            log,
		pending:        make(map[string]replyFunc),
		pendingSip:     make(map[string]*SentRequest),
		pendingInvites: make(map[string]*Request),
		pendingAck:     make(map[string]func(*Request)),
		pings:          make(map[string]struct{}),
		done:           make(chan struct{}),
	}
}

// send writes one frame. If fn is non-nil it is registered (before the write,
// so a fast reply cannot be missed) to receive drachtio's reply.
func (cn *conn) send(payload string, fn replyFunc) (string, error) {
	id := uid.New()
	cn.mu.Lock()
	if cn.closed {
		cn.mu.Unlock()
		return "", ErrNotConnected
	}
	if fn != nil {
		cn.pending[id] = fn
	}
	cn.mu.Unlock()

	cn.wmu.Lock()
	_, err := cn.nc.Write(encodeFrame(id, payload))
	cn.wmu.Unlock()
	if err != nil {
		cn.mu.Lock()
		delete(cn.pending, id)
		cn.mu.Unlock()
		return "", err
	}
	return id, nil
}

type reply struct {
	tokens []string
	raw    string
	err    error
}

// call sends a frame and waits for drachtio's reply.
func (cn *conn) call(ctx context.Context, payload string) (reply, error) {
	ch := make(chan reply, 1)
	if _, err := cn.send(payload, func(t []string, raw string, err error) {
		ch <- reply{tokens: t, raw: raw, err: err}
	}); err != nil {
		return reply{}, err
	}
	select {
	case r := <-ch:
		return r, r.err
	case <-ctx.Done():
		return reply{}, ctx.Err()
	}
}

// takeReply removes and returns the handler for a reply. Proxy replies marked
// "continue" keep their handler for the replies that follow.
func (cn *conn) takeReply(msgID string, keep bool) (replyFunc, bool) {
	cn.mu.Lock()
	defer cn.mu.Unlock()
	if _, ok := cn.pings[msgID]; ok {
		delete(cn.pings, msgID)
		return nil, false
	}
	fn, ok := cn.pending[msgID]
	if ok && !keep {
		delete(cn.pending, msgID)
	}
	return fn, ok
}

// shutdown closes the socket and fails everything still waiting on it.
func (cn *conn) shutdown(err error) {
	cn.mu.Lock()
	if cn.closed {
		cn.mu.Unlock()
		return
	}
	cn.closed = true
	pending := cn.pending
	sent := cn.pendingSip
	cn.pending = map[string]replyFunc{}
	cn.pendingSip = map[string]*SentRequest{}
	cn.pendingInvites = map[string]*Request{}
	cn.pendingAck = map[string]func(*Request){}
	cn.mu.Unlock()

	_ = cn.nc.Close()
	for _, fn := range pending {
		fn(nil, "", ErrNotConnected)
	}
	for _, sr := range sent {
		sr.responses.close()
	}
	close(cn.done)
	cn.log.Debug("drachtio connection closed", "err", err)
}

func (cn *conn) isClosed() bool {
	cn.mu.Lock()
	defer cn.mu.Unlock()
	return cn.closed
}
