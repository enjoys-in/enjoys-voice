// Package drachtio is a Go client for drachtio-server, a port of the Node.js
// drachtio-srf library.
//
// drachtio-server (C++, sofia-sip) runs the SIP stack: transports,
// transactions, retransmissions and dialog bookkeeping. This package speaks
// its TCP control protocol and provides the application layer on top:
// request routing, responses, UAC/UAS/B2BUA dialogs and digest
// authentication. SIP messages are modelled with github.com/emiago/sipgo/sip.
package drachtio

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/uid"

	"github.com/emiago/sipgo/sip"
)

// Handler processes an incoming out-of-dialog request. It must eventually
// answer through req.Res (except for ACK). Handlers run on their own goroutine.
type Handler func(req *Request, res *Response)

// Config configures a Client.
type Config struct {
	// Address of drachtio-server's control port, e.g. "127.0.0.1:9022".
	Address string
	// Secret shared with drachtio-server (<admin secret="...">).
	Secret string
	// Tags identify this application to drachtio-server for request routing.
	Tags []string
	// TLS, if set, secures the control connection (Connect dials with it,
	// Listen serves with it).
	TLS *tls.Config

	// EnablePing sends periodic keep-alive pings (server v0.8.2+).
	EnablePing bool
	// PingInterval between pings. Default 15s.
	PingInterval time.Duration
	// DialTimeout for each connection attempt. Default 5s.
	DialTimeout time.Duration
	// RequestTimeout bounds waiting for drachtio to acknowledge a message
	// when the caller's context has no deadline. Default 10s.
	RequestTimeout time.Duration
	// ReconnectMin / ReconnectMax bound the reconnect back-off. Defaults 500ms / 30s.
	ReconnectMin time.Duration
	ReconnectMax time.Duration

	// Logger defaults to slog.Default().
	Logger *slog.Logger
}

func (c *Config) setDefaults() {
	if c.PingInterval <= 0 {
		c.PingInterval = 15 * time.Second
	}
	if c.DialTimeout <= 0 {
		c.DialTimeout = 5 * time.Second
	}
	if c.RequestTimeout <= 0 {
		c.RequestTimeout = 10 * time.Second
	}
	if c.ReconnectMin <= 0 {
		c.ReconnectMin = 500 * time.Millisecond
	}
	if c.ReconnectMax <= 0 {
		c.ReconnectMax = 30 * time.Second
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
}

// ServerInfo describes the drachtio-server we authenticated with.
type ServerInfo struct {
	HostPort       string // SIP address(es) the server listens on
	Version        string
	LocalHostPorts string
}

// CDR is a call detail record event (cdr:attempt, cdr:start, cdr:stop).
type CDR struct {
	Kind    string // "attempt", "start" or "stop"
	Source  string // "network" or "application"
	Time    string
	Extra   string // role (start) or termination reason (stop)
	Message sip.Message
}

// Client is a connection to drachtio-server. It reconnects automatically;
// dialogs survive a reconnect because drachtio-server keeps them.
type Client struct {
	cfg Config
	log *slog.Logger

	mu          sync.Mutex
	handlers    map[string]Handler
	cdrHandlers map[string]func(CDR)
	dialogs     map[string]*Dialog
	reserved    map[string][]*Request // dialog id -> requests buffered during creation
	cur         *conn                 // outbound mode: the connection we dialled
	inbound     map[*conn]struct{}    // listen mode: connections drachtio opened
	listener    net.Listener
	ready       chan struct{} // closed while a connection is up
	closed      bool
	stop        chan struct{}
	onConnect   func(ServerInfo)
	onDisconn   func(error)

	wg sync.WaitGroup
}

// New creates a client. Register handlers, then call Connect.
func New(cfg Config) *Client {
	cfg.setDefaults()
	return &Client{
		cfg:         cfg,
		log:         cfg.Logger.With("component", "drachtio"),
		handlers:    make(map[string]Handler),
		cdrHandlers: make(map[string]func(CDR)),
		dialogs:     make(map[string]*Dialog),
		reserved:    make(map[string][]*Request),
		inbound:     make(map[*conn]struct{}),
		ready:       make(chan struct{}),
		stop:        make(chan struct{}),
	}
}

// Handle routes incoming requests of a method (INVITE, REGISTER, OPTIONS,
// MESSAGE, SUBSCRIBE, ...) to h. In-dialog requests go to their Dialog.
func (c *Client) Handle(method string, h Handler) {
	method = strings.ToUpper(method)
	c.mu.Lock()
	c.handlers[method] = h
	cn := c.cur
	c.mu.Unlock()
	if cn != nil {
		c.route(cn, method)
	}
}

// Unhandle stops routing a method to this application (drachtio
// "remove_route"). drachtio sends new requests of that method to other
// connected applications; in-progress dialogs are unaffected. Use it to drain
// an instance before shutdown.
func (c *Client) Unhandle(method string) {
	method = strings.ToUpper(method)
	c.mu.Lock()
	delete(c.handlers, method)
	cn := c.cur
	c.mu.Unlock()
	if cn == nil {
		return
	}
	if _, err := cn.send("remove_route|"+strings.ToLower(method), nil); err != nil {
		c.log.Warn("failed to remove route", "verb", method, "err", err)
	}
}

// OnCDR subscribes to call detail records ("attempt", "start" or "stop").
func (c *Client) OnCDR(kind string, fn func(CDR)) {
	verb := "cdr:" + strings.ToLower(kind)
	c.mu.Lock()
	c.cdrHandlers[verb] = fn
	cn := c.cur
	c.mu.Unlock()
	if cn != nil {
		c.route(cn, verb)
	}
}

// OnConnect is called after every successful (re)connection.
func (c *Client) OnConnect(fn func(ServerInfo)) {
	c.mu.Lock()
	c.onConnect = fn
	c.mu.Unlock()
}

// OnDisconnect is called whenever the connection drops.
func (c *Client) OnDisconnect(fn func(error)) {
	c.mu.Lock()
	c.onDisconn = fn
	c.mu.Unlock()
}

// Connect makes the first connection (returning its error) and then keeps the
// connection up in the background until Close.
func (c *Client) Connect(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	c.mu.Unlock()
	cn, err := c.dial(ctx)
	if err != nil {
		return err
	}
	c.wg.Add(1)
	go c.maintain(cn)
	return nil
}

// Connected reports whether a connection to drachtio-server is up.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cur != nil || len(c.inbound) > 0
}

// WaitReady blocks until a connection is up.
func (c *Client) WaitReady(ctx context.Context) error {
	c.mu.Lock()
	ready := c.ready
	c.mu.Unlock()
	select {
	case <-ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.stop:
		return ErrClosed
	}
}

// Close disconnects and stops reconnecting.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	close(c.stop)
	conns := c.allConnsLocked()
	ln := c.listener
	c.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	for _, cn := range conns {
		cn.shutdown(ErrClosed)
	}
	c.wg.Wait()
	return nil
}

func (c *Client) allConnsLocked() []*conn {
	var out []*conn
	if c.cur != nil {
		out = append(out, c.cur)
	}
	for cn := range c.inbound {
		out = append(out, cn)
	}
	return out
}

// ---------------------------------------------------------------------------
// Connection lifecycle

func (c *Client) dial(ctx context.Context) (*conn, error) {
	d := net.Dialer{Timeout: c.cfg.DialTimeout, KeepAlive: 30 * time.Second}
	var (
		nc  net.Conn
		err error
	)
	if c.cfg.TLS != nil {
		td := tls.Dialer{NetDialer: &d, Config: c.cfg.TLS}
		nc, err = td.DialContext(ctx, "tcp", c.cfg.Address)
	} else {
		nc, err = d.DialContext(ctx, "tcp", c.cfg.Address)
	}
	if err != nil {
		return nil, fmt.Errorf("drachtio: dial %s: %w", c.cfg.Address, err)
	}
	cn, info, err := c.authenticate(ctx, nc)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	c.cur = cn
	close(c.ready)
	verbs := make([]string, 0, len(c.handlers)+len(c.cdrHandlers))
	for m := range c.handlers {
		verbs = append(verbs, m)
	}
	for v := range c.cdrHandlers {
		verbs = append(verbs, v)
	}
	onConnect := c.onConnect
	c.mu.Unlock()

	for _, v := range verbs {
		c.route(cn, v)
	}
	if c.cfg.EnablePing && versionAtLeast(info.Version, 0, 8, 2) {
		go c.pingLoop(cn)
	}
	c.log.Info("connected to drachtio-server", "address", c.cfg.Address, "hostport", info.HostPort, "version", info.Version)
	if onConnect != nil {
		go onConnect(info)
	}
	return cn, nil
}

// authenticate starts reading a fresh connection and authenticates on it.
// The application authenticates in both modes, including when drachtio
// opened the connection (listen mode).
func (c *Client) authenticate(ctx context.Context, nc net.Conn) (*conn, ServerInfo, error) {
	if tcp, ok := nc.(*net.TCPConn); ok {
		_ = tcp.SetNoDelay(true)
	}
	cn := newConn(nc, c.log)
	go c.readLoop(cn)

	actx, cancel := c.withTimeout(ctx)
	defer cancel()
	r, err := cn.call(actx, "authenticate|"+c.cfg.Secret+"|"+strings.Join(c.cfg.Tags, ","))
	if err != nil {
		cn.shutdown(err)
		return nil, ServerInfo{}, fmt.Errorf("drachtio: authenticate: %w", err)
	}
	if tok(r.tokens, 3) != "OK" {
		cn.shutdown(errors.New("authentication rejected"))
		return nil, ServerInfo{}, errors.New("drachtio: authentication rejected by server")
	}
	info := ServerInfo{
		HostPort:       tok(r.tokens, 4),
		Version:        tok(r.tokens, 5),
		LocalHostPorts: tok(r.tokens, 6),
	}
	cn.mu.Lock()
	cn.info = info
	cn.mu.Unlock()
	return cn, info, nil
}

// maintain waits for the connection to drop and reconnects with back-off.
func (c *Client) maintain(cn *conn) {
	defer c.wg.Done()
	for {
		<-cn.done
		c.mu.Lock()
		if c.cur == cn {
			c.cur = nil
			c.ready = make(chan struct{})
		}
		closed, onDisconn := c.closed, c.onDisconn
		c.mu.Unlock()
		if closed {
			return
		}
		if onDisconn != nil {
			go onDisconn(ErrNotConnected)
		}
		c.log.Warn("lost connection to drachtio-server, reconnecting", "address", c.cfg.Address)

		delay := c.cfg.ReconnectMin
		for {
			select {
			case <-c.stop:
				return
			case <-time.After(delay):
			}
			next, err := c.dial(context.Background())
			if err == nil {
				cn = next
				break
			}
			c.log.Debug("reconnect failed", "err", err, "retry_in", delay)
			delay = min(delay*2, c.cfg.ReconnectMax)
		}
	}
}

func (c *Client) readLoop(cn *conn) {
	fr := newFrameReader(cn.nc)
	for {
		msg, err := fr.next()
		if err != nil {
			cn.shutdown(err)
			return
		}
		c.safely(func() { c.onFrame(cn, msg) })
	}
}

func (c *Client) pingLoop(cn *conn) {
	t := time.NewTicker(c.cfg.PingInterval)
	defer t.Stop()
	for {
		select {
		case <-cn.done:
			return
		case <-t.C:
			cn.mu.Lock()
			id := uid.New()
			cn.pings[id] = struct{}{}
			cn.mu.Unlock()
			cn.wmu.Lock()
			_, err := cn.nc.Write(encodeFrame(id, "ping"))
			cn.wmu.Unlock()
			if err != nil {
				return
			}
		}
	}
}

// route registers interest in a verb. drachtio-server matches verbs
// case-sensitively against the lower-case names drachtio-srf sends.
func (c *Client) route(cn *conn, verb string) {
	verb = strings.ToLower(verb)
	_, err := cn.send("route|"+verb, func(t []string, _ string, err error) {
		switch {
		case err != nil:
		case tok(t, 3) == "OK":
			c.log.Debug("route registered", "verb", verb)
		default:
			c.log.Warn("drachtio rejected route", "verb", verb, "reply", strings.Join(t[3:], "|"))
		}
	})
	if err != nil {
		c.log.Warn("failed to register route", "verb", verb, "err", err)
	}
}

// current returns a live connection: the dialled one, or in listen mode any
// connection drachtio has opened (drachtio-srf uses its first socket too).
func (c *Client) current() (*conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ErrClosed
	}
	if c.cur != nil {
		return c.cur, nil
	}
	for cn := range c.inbound {
		return cn, nil
	}
	return nil, ErrNotConnected
}

// connFor prefers cn while it is alive, else the current connection.
func (c *Client) connFor(cn *conn) (*conn, error) {
	if cn != nil && !cn.isClosed() {
		return cn, nil
	}
	return c.current()
}

func (c *Client) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, c.cfg.RequestTimeout)
}

// safely runs fn, logging rather than crashing on a panic in user code.
func (c *Client) safely(fn func()) {
	defer func() {
		if r := recover(); r != nil {
			c.log.Error("panic in drachtio handler", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	fn()
}

func (c *Client) goSafely(fn func()) { go c.safely(fn) }

var versionRe = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)`)

func versionAtLeast(v string, major, minor, patch int) bool {
	m := versionRe.FindStringSubmatch(v)
	if m == nil {
		return false
	}
	got := [3]int{}
	for i := range got {
		got[i], _ = strconv.Atoi(m[i+1])
	}
	want := [3]int{major, minor, patch}
	for i := range got {
		if got[i] != want[i] {
			return got[i] > want[i]
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Dialog registry

// Dialog reservations close a race that Node's single-threaded event loop
// never sees: once a 2xx to INVITE is on the wire, the far end may send ACK,
// BYE or a re-INVITE before the goroutine building the Dialog registers it.
// The reader goroutine reserves the dialog id at the moment the 2xx is seen;
// requests for a reserved id are buffered and handed to the Dialog, in order,
// when it is registered (or answered by default if creation is abandoned).

func (c *Client) reserveDialog(id string) {
	if id == "" {
		return
	}
	c.mu.Lock()
	if _, exists := c.dialogs[id]; !exists {
		if _, reserved := c.reserved[id]; !reserved {
			c.reserved[id] = []*Request{}
		}
	}
	c.mu.Unlock()
}

// bufferIfReserved queues req for a dialog under construction.
func (c *Client) bufferIfReserved(req *Request) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	buf, ok := c.reserved[req.Meta.DialogID]
	if ok {
		c.reserved[req.Meta.DialogID] = append(buf, req)
	}
	return ok
}

// releaseReservation abandons a reservation; buffered requests get the
// default treatment for an unknown dialog.
func (c *Client) releaseReservation(id string) {
	c.mu.Lock()
	buf := c.reserved[id]
	delete(c.reserved, id)
	c.mu.Unlock()
	for _, req := range buf {
		c.answerUnknownDialog(req)
	}
}

func (c *Client) addDialog(d *Dialog) {
	c.mu.Lock()
	c.dialogs[d.ID] = d
	buf := c.reserved[d.ID]
	delete(c.reserved, d.ID)
	c.mu.Unlock()
	for _, req := range buf {
		d.deliver(req)
	}
}

func (c *Client) removeDialog(d *Dialog) {
	c.mu.Lock()
	if c.dialogs[d.ID] == d {
		delete(c.dialogs, d.ID)
	}
	c.mu.Unlock()
}

// FindDialog returns an active dialog by drachtio dialog id.
func (c *Client) FindDialog(id string) *Dialog {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dialogs[id]
}

// FindDialogByCallIDAndFromTag returns an active dialog using drachtio's
// dialog-id convention "<call-id>;from-tag=<tag>".
func (c *Client) FindDialogByCallIDAndFromTag(callID, tag string) *Dialog {
	return c.FindDialog(callID + ";from-tag=" + tag)
}

// DialogCount returns the number of active dialogs.
func (c *Client) DialogCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.dialogs)
}
