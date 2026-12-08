package stt

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	dialWait  = 10 * time.Second
	sendWait  = 2 * time.Second
	finalWait = 3 * time.Second
	readLimit = 1 << 20
)

// wsSession is a recognition session over a WebSocket: audio goes out as
// binary messages and results come back as text, handed to onMessage.
type wsSession struct {
	conn   *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	// end sends the provider's end-of-audio message.
	end  func(ctx context.Context) error
	once sync.Once
}

func dial(ctx context.Context, url string, header http.Header) (*websocket.Conn, error) {
	dctx, cancel := context.WithTimeout(ctx, dialWait)
	defer cancel()
	conn, _, err := websocket.Dial(dctx, url, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(readLimit)
	return conn, nil
}

// newWSSession starts reading results; the session outlives ctx's deadline
// but not its cancellation.
func newWSSession(ctx context.Context, conn *websocket.Conn, onMessage func([]byte), end func(ctx context.Context) error) *wsSession {
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s := &wsSession{conn: conn, ctx: sctx, cancel: cancel, done: make(chan struct{}), end: end}
	stop := context.AfterFunc(ctx, cancel)
	go func() {
		defer close(s.done)
		defer stop()
		for {
			typ, b, err := conn.Read(sctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageText {
				onMessage(b)
			}
		}
	}()
	return s
}

func (s *wsSession) Send(pcm []byte) error {
	ctx, cancel := context.WithTimeout(s.ctx, sendWait)
	defer cancel()
	return s.conn.Write(ctx, websocket.MessageBinary, pcm)
}

func (s *wsSession) Close() error {
	s.once.Do(func() {
		ctx, cancel := context.WithTimeout(s.ctx, sendWait)
		_ = s.end(ctx)
		cancel()
		select {
		case <-s.done:
		case <-time.After(finalWait):
		}
		_ = s.conn.Close(websocket.StatusNormalClosure, "")
		s.cancel()
	})
	return nil
}

func (s *wsSession) writeText(ctx context.Context, b []byte) error {
	return s.conn.Write(ctx, websocket.MessageText, b)
}
