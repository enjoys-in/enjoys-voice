package esl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/internal/uid"
)

var (
	// ErrClosed is returned once the connection has ended.
	ErrClosed = errors.New("esl: connection closed")
	// ErrRejected is returned when FreeSWITCH's ACL rejects the connection.
	ErrRejected = errors.New("esl: connection rejected by FreeSWITCH ACL")
)

// readerSize keeps per-connection buffering small; larger messages are still
// read correctly (lines grow as needed, bodies are read exactly).
const readerSize = 4 << 10

// Conn is one event socket connection.
type Conn struct {
	nc  net.Conn
	r   *bufio.Reader
	log *slog.Logger

	wmu sync.Mutex // serialises writes and keeps reply order aligned

	mu          sync.Mutex
	replies     []chan *Event // awaiting command/reply, in send order
	apis        []chan *Event // awaiting api/response, in send order
	execs       map[string]chan *Event
	onEvent     func(*Event)
	onClose     func(error)
	channelData *Event
	authReq     chan struct{}
	closed      bool
	err         error
	done        chan struct{}
}

func newConn(nc net.Conn, log *slog.Logger) *Conn {
	if log == nil {
		log = slog.Default()
	}
	c := &Conn{
		nc:      nc,
		r:       bufio.NewReaderSize(nc, readerSize),
		log:     log,
		authReq: make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
	go c.readLoop()
	return c
}

// Dial opens an inbound connection to FreeSWITCH and authenticates.
func Dial(ctx context.Context, addr, password string, log *slog.Logger) (*Conn, error) {
	var d net.Dialer
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("esl: dial %s: %w", addr, err)
	}
	c := newConn(nc, log)
	select {
	case <-c.authReq:
	case <-c.done:
		return nil, c.Err()
	case <-ctx.Done():
		c.Close()
		return nil, ctx.Err()
	}
	reply, err := c.SendCommand(ctx, "auth "+password)
	if err != nil {
		c.Close()
		return nil, err
	}
	if !reply.ReplyOK() {
		c.Close()
		return nil, fmt.Errorf("esl: authentication failed: %s", reply.Get("Reply-Text"))
	}
	return c, nil
}

// OnEvent sets the callback for FreeSWITCH events. It runs on the
// connection's reader goroutine, so it must not block.
func (c *Conn) OnEvent(fn func(*Event)) {
	c.mu.Lock()
	c.onEvent = fn
	c.mu.Unlock()
}

// OnClose sets a callback run once when the connection ends (instead of a
// goroutine waiting on Done). It must not block.
func (c *Conn) OnClose(fn func(error)) {
	c.mu.Lock()
	closed, err := c.closed, c.err
	if !closed {
		c.onClose = fn
	}
	c.mu.Unlock()
	if closed {
		fn(err)
	}
}

// ChannelData returns the channel data of an outbound connection.
func (c *Conn) ChannelData() *Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.channelData
}

// Done is closed when the connection ends.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err returns why the connection ended.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// RemoteAddr is the peer address.
func (c *Conn) RemoteAddr() net.Addr { return c.nc.RemoteAddr() }

// Close closes the connection.
func (c *Conn) Close() { c.shutdown(ErrClosed) }

// ---------------------------------------------------------------------------
// Commands

// Header is one command header.
type Header struct{ Name, Value string }

// SendCommand sends a command and returns its command/reply.
func (c *Conn) SendCommand(ctx context.Context, cmd string, headers ...Header) (*Event, error) {
	return c.roundTrip(ctx, &c.replies, cmd, headers, "")
}

// API runs a synchronous API command and returns its output. Output that
// starts with "-ERR" is returned as an error.
func (c *Conn) API(ctx context.Context, cmd string) (string, error) {
	ev, err := c.roundTrip(ctx, &c.apis, "api "+cmd, nil, "")
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(ev.Body, "-ERR") {
		return ev.Body, fmt.Errorf("esl: %s", strings.TrimSpace(ev.Body))
	}
	return ev.Body, nil
}

// Subscribe enables delivery of the named events in JSON format.
func (c *Conn) Subscribe(ctx context.Context, events ...string) error {
	return c.expectOK(ctx, "event json "+strings.Join(events, " "))
}

// Filter restricts delivered events to those whose header equals value.
func (c *Conn) Filter(ctx context.Context, header, value string) error {
	return c.expectOK(ctx, "filter "+header+" "+value)
}

// Execute runs a dialplan application on a channel and waits for it to
// finish, returning its CHANNEL_EXECUTE_COMPLETE event. The connection must
// be subscribed to CHANNEL_EXECUTE_COMPLETE.
func (c *Conn) Execute(ctx context.Context, uuid, app, arg string) (*Event, error) {
	id := uid.New()
	ch := make(chan *Event, 1)
	c.mu.Lock()
	if c.execs == nil {
		c.execs = make(map[string]chan *Event)
	}
	c.execs[id] = ch
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.execs, id)
		c.mu.Unlock()
	}

	if err := c.sendmsg(ctx, uuid, app, arg, id); err != nil {
		forget()
		return nil, err
	}
	select {
	case ev := <-ch:
		return ev, nil
	case <-c.done:
		forget()
		return nil, c.Err()
	case <-ctx.Done():
		forget()
		return nil, ctx.Err()
	}
}

// ExecuteAsync queues an application on a channel without waiting for it to
// finish (it returns once FreeSWITCH has accepted the command).
func (c *Conn) ExecuteAsync(ctx context.Context, uuid, app, arg string) error {
	return c.sendmsg(ctx, uuid, app, arg, uid.New())
}

func (c *Conn) sendmsg(ctx context.Context, uuid, app, arg, eventUUID string) error {
	headers := []Header{
		{"call-command", "execute"},
		{"execute-app-name", app},
		{"Event-UUID", eventUUID},
	}
	body := ""
	if strings.ContainsAny(arg, "\r\n") {
		// A header cannot carry newlines; send the argument as the body.
		headers = append(headers, Header{"content-type", "text/plain"})
		body = arg
	} else if arg != "" {
		headers = append(headers, Header{"execute-app-arg", arg})
	}
	reply, err := c.roundTrip(ctx, &c.replies, "sendmsg "+uuid, headers, body)
	if err != nil {
		return err
	}
	if !reply.ReplyOK() {
		return fmt.Errorf("esl: %s %s: %s", app, arg, reply.Get("Reply-Text"))
	}
	return nil
}

func (c *Conn) expectOK(ctx context.Context, cmd string) error {
	reply, err := c.SendCommand(ctx, cmd)
	if err != nil {
		return err
	}
	if !reply.ReplyOK() {
		return fmt.Errorf("esl: %s: %s", cmd, reply.Get("Reply-Text"))
	}
	return nil
}

// roundTrip writes a command and waits for the next reply of its kind.
// The waiter is queued under the write lock so queue order matches wire order.
func (c *Conn) roundTrip(ctx context.Context, q *[]chan *Event, cmd string, headers []Header, body string) (*Event, error) {
	var b strings.Builder
	b.WriteString(cmd)
	b.WriteByte('\n')
	for _, h := range headers {
		b.WriteString(h.Name)
		b.WriteString(": ")
		b.WriteString(h.Value)
		b.WriteByte('\n')
	}
	if body != "" {
		fmt.Fprintf(&b, "content-length: %d\n\n%s", len(body), body)
	} else {
		b.WriteByte('\n')
	}

	ch := make(chan *Event, 1)
	c.wmu.Lock()
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		c.wmu.Unlock()
		return nil, ErrClosed
	}
	*q = append(*q, ch)
	c.mu.Unlock()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.nc.SetWriteDeadline(dl)
	} else {
		_ = c.nc.SetWriteDeadline(time.Time{})
	}
	_, err := c.nc.Write([]byte(b.String()))
	c.wmu.Unlock()
	if err != nil {
		c.shutdown(err)
		return nil, err
	}

	select {
	case ev := <-ch:
		return ev, nil
	case <-c.done:
		return nil, c.Err()
	case <-ctx.Done():
		// The waiter stays queued (buffered) so later replies stay aligned.
		return nil, ctx.Err()
	}
}

// ---------------------------------------------------------------------------
// Reading

func (c *Conn) readLoop() {
	for {
		msg, err := readMessage(c.r)
		if err != nil {
			c.shutdown(err)
			return
		}
		switch ct := msg.Get("Content-Type"); ct {
		case ctAuthRequest:
			select {
			case c.authReq <- struct{}{}:
			default:
			}
		case ctCommandReply:
			c.popInto(&c.replies, msg)
		case ctAPIResponse:
			c.popInto(&c.apis, msg)
		case ctEventJSON, ctEventPlain:
			ev, err := parseEventBody(ct, msg.Body)
			if err != nil {
				c.log.Warn("esl: dropping unparseable event", "err", err)
				continue
			}
			c.dispatch(ev)
		case ctDisconnectNotice:
			c.log.Debug("esl: disconnect notice", "remote", c.nc.RemoteAddr())
		case ctRudeRejection:
			c.shutdown(ErrRejected)
			return
		}
	}
}

func (c *Conn) popInto(q *[]chan *Event, msg *Event) {
	c.mu.Lock()
	if len(*q) == 0 {
		c.mu.Unlock()
		return
	}
	ch := (*q)[0]
	(*q)[0] = nil
	*q = (*q)[1:]
	c.mu.Unlock()
	ch <- msg
}

func (c *Conn) dispatch(ev *Event) {
	c.mu.Lock()
	var waiter chan *Event
	if ev.Name() == "CHANNEL_EXECUTE_COMPLETE" && c.execs != nil {
		id := ev.Get("Application-UUID")
		if id == "" {
			id = ev.Get("Event-UUID")
		}
		if waiter = c.execs[id]; waiter != nil {
			delete(c.execs, id)
		}
	}
	fn := c.onEvent
	c.mu.Unlock()
	if waiter != nil {
		waiter <- ev
	}
	if fn != nil {
		fn(ev)
	}
}

func (c *Conn) shutdown(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.err = err
	c.replies, c.apis, c.execs = nil, nil, nil
	onClose := c.onClose
	c.onClose, c.onEvent = nil, nil
	c.mu.Unlock()
	_ = c.nc.Close()
	close(c.done)
	if onClose != nil {
		onClose(err)
	}
}
