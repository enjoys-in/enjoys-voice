// Package mrf is a media resource framework over FreeSWITCH, a port of the
// Node.js drachtio-fsmrf library.
//
// Media endpoints are FreeSWITCH channels created by sending an INVITE through
// drachtio-server to FreeSWITCH's drachtio_mrf profile. The INVITE carries
// "User-Agent: drachtio-fsmrf:<id>" and "X-esl-outbound: <host:port>"; the
// FreeSWITCH dialplan then runs `socket ${sip_h_X-esl-outbound} async full`,
// which opens an outbound event socket back to us. That connection, matched by
// <id>, is the control channel of the new Endpoint.
package mrf

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/drachtio"
	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/esl"
)

// userAgentPrefix tags INVITEs so outbound connections can be matched.
const userAgentPrefix = "drachtio-fsmrf:"

var (
	// ErrNotReady is returned before the media server's SIP address is known.
	ErrNotReady = errors.New("mrf: media server not ready")
	// ErrConnectionTimeout is returned when FreeSWITCH answers the INVITE but
	// never opens the outbound event socket.
	ErrConnectionTimeout = errors.New("mrf: timed out waiting for FreeSWITCH event socket connection")
	// ErrSecureMedia is returned by CreateEndpoint for SRTP offers, which need
	// ConnectCaller so the caller can complete the key exchange.
	ErrSecureMedia = errors.New("mrf: secure (SAVP) offer requires ConnectCaller")
)

// Config configures a MediaServer.
type Config struct {
	// Address of FreeSWITCH's event socket, e.g. "127.0.0.1:8021".
	Address string
	// Secret is the event socket password. Default "ClueCon".
	Secret string
	// ListenAddress for outbound event socket connections, e.g. ":8085".
	ListenAddress string
	// AdvertisedAddress is the host:port FreeSWITCH dials back to (put in
	// X-esl-outbound). Default: the listener's address.
	AdvertisedAddress string
	// Profile is the sofia profile endpoints are created on. Default "drachtio_mrf".
	Profile string
	// CustomEvents are CUSTOM event subclasses every endpoint subscribes to.
	CustomEvents []string
	// ConnectTimeout bounds the wait for the outbound connection after
	// FreeSWITCH answers. Default 4s (as drachtio-fsmrf).
	ConnectTimeout time.Duration
	// ReconnectMax caps the inbound reconnect back-off. Default 30s.
	ReconnectMax time.Duration
	Logger       *slog.Logger
}

func (c *Config) setDefaults() {
	if c.Secret == "" {
		c.Secret = "ClueCon"
	}
	if c.Profile == "" {
		c.Profile = "drachtio_mrf"
	}
	if c.ConnectTimeout <= 0 {
		c.ConnectTimeout = 4 * time.Second
	}
	if c.ReconnectMax <= 0 {
		c.ReconnectMax = 30 * time.Second
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
}

// SIPAddresses are the drachtio_mrf profile's SIP listen addresses.
type SIPAddresses struct {
	IPv4UDP, IPv4TLS, IPv6UDP, IPv6TLS string
}

// Stats is the latest FreeSWITCH HEARTBEAT information.
type Stats struct {
	MaxSessions     int
	CurrentSessions int
	SessionsPerSec  int
	CPUIdle         float64
	Hostname        string
	Version         string
}

// MediaServer is a connected FreeSWITCH instance.
type MediaServer struct {
	cfg        Config
	srf        *drachtio.Client
	log        *slog.Logger
	server     *esl.Server
	advertised string

	mu      sync.Mutex
	inbound *esl.Conn
	sip     SIPAddresses
	stats   Stats
	pending map[string]chan *esl.Conn // endpoint id -> its outbound connection
	closed  bool
	stop    chan struct{}
	wg      sync.WaitGroup
}

// Connect connects to FreeSWITCH, starts the outbound listener and discovers
// the media profile's SIP address. It keeps the inbound connection up until Close.
func Connect(ctx context.Context, srf *drachtio.Client, cfg Config) (*MediaServer, error) {
	cfg.setDefaults()
	ms := &MediaServer{
		cfg:     cfg,
		srf:     srf,
		log:     cfg.Logger.With("component", "mrf", "freeswitch", cfg.Address),
		pending: make(map[string]chan *esl.Conn),
		stop:    make(chan struct{}),
	}

	srv, err := esl.Listen(cfg.ListenAddress, ms.log, ms.onOutbound)
	if err != nil {
		return nil, fmt.Errorf("mrf: listen for outbound connections: %w", err)
	}
	ms.server = srv
	ms.advertised = cfg.AdvertisedAddress
	if ms.advertised == "" {
		ms.advertised = srv.Addr().String()
	}
	ms.wg.Add(1)
	go func() {
		defer ms.wg.Done()
		if err := srv.Serve(); err != nil {
			ms.log.Error("outbound listener stopped", "err", err)
		}
	}()

	conn, err := ms.dialInbound(ctx)
	if err != nil {
		_ = srv.Close()
		ms.wg.Wait()
		return nil, err
	}
	ms.wg.Add(1)
	go ms.maintain(conn)
	return ms, nil
}

// dialInbound connects, subscribes to heartbeats and refreshes SIP addresses.
func (ms *MediaServer) dialInbound(ctx context.Context) (*esl.Conn, error) {
	conn, err := esl.Dial(ctx, ms.cfg.Address, ms.cfg.Secret, ms.log)
	if err != nil {
		return nil, err
	}
	conn.OnEvent(ms.onInboundEvent)
	if err := conn.Subscribe(ctx, "HEARTBEAT"); err != nil {
		conn.Close()
		return nil, err
	}
	status, err := conn.API(ctx, "sofia status")
	if err != nil {
		conn.Close()
		return nil, err
	}
	addrs, err := parseSofiaStatus(status, ms.cfg.Profile)
	if err != nil {
		conn.Close()
		return nil, err
	}
	ms.mu.Lock()
	ms.inbound = conn
	ms.sip = addrs
	ms.mu.Unlock()
	ms.log.Info("connected to FreeSWITCH", "sip", addrs.IPv4UDP, "advertised", ms.advertised)
	return conn, nil
}

// maintain redials the inbound connection when it drops.
func (ms *MediaServer) maintain(conn *esl.Conn) {
	defer ms.wg.Done()
	for {
		select {
		case <-ms.stop:
			conn.Close()
			return
		case <-conn.Done():
		}
		ms.mu.Lock()
		ms.inbound = nil
		ms.mu.Unlock()
		ms.log.Warn("lost connection to FreeSWITCH, reconnecting", "err", conn.Err())

		delay := 250 * time.Millisecond
		for {
			select {
			case <-ms.stop:
				return
			case <-time.After(delay):
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			next, err := ms.dialInbound(ctx)
			cancel()
			if err == nil {
				conn = next
				break
			}
			delay = min(delay*2, ms.cfg.ReconnectMax)
		}
	}
}

// Close disconnects from FreeSWITCH. Existing endpoints are not hung up.
func (ms *MediaServer) Close() error {
	ms.mu.Lock()
	if ms.closed {
		ms.mu.Unlock()
		return nil
	}
	ms.closed = true
	close(ms.stop)
	ms.mu.Unlock()
	err := ms.server.Close()
	ms.wg.Wait()
	return err
}

// Connected reports whether the inbound connection is up.
func (ms *MediaServer) Connected() bool {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	return ms.inbound != nil
}

// SIP returns the media profile's SIP addresses.
func (ms *MediaServer) SIP() SIPAddresses {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	return ms.sip
}

// Stats returns the latest heartbeat statistics.
func (ms *MediaServer) Stats() Stats {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	return ms.stats
}

// API runs a FreeSWITCH API command on the inbound connection.
func (ms *MediaServer) API(ctx context.Context, cmd string) (string, error) {
	ms.mu.Lock()
	conn := ms.inbound
	ms.mu.Unlock()
	if conn == nil {
		return "", ErrNotReady
	}
	return conn.API(ctx, cmd)
}

func (ms *MediaServer) onInboundEvent(ev *esl.Event) {
	if ev.Name() != "HEARTBEAT" {
		return
	}
	atoi := func(h string) int { n, _ := strconv.Atoi(ev.Get(h)); return n }
	idle, _ := strconv.ParseFloat(ev.Get("Idle-CPU"), 64)
	ms.mu.Lock()
	ms.stats = Stats{
		MaxSessions:     atoi("Max-Sessions"),
		CurrentSessions: atoi("Session-Count"),
		SessionsPerSec:  atoi("Session-Per-Sec"),
		CPUIdle:         idle,
		Hostname:        ev.Get("FreeSWITCH-Hostname"),
		Version:         ev.Get("FreeSWITCH-Version"),
	}
	ms.mu.Unlock()
}

// ---------------------------------------------------------------------------
// Matching outbound connections to endpoints being created

// expect registers an endpoint id awaiting its outbound connection. The
// channel is buffered, so the connection may arrive before or after the
// INVITE's 200 OK (the ordering fix in this repo's fsmrf patch).
func (ms *MediaServer) expect(id string) chan *esl.Conn {
	ch := make(chan *esl.Conn, 1)
	ms.mu.Lock()
	ms.pending[id] = ch
	ms.mu.Unlock()
	return ch
}

func (ms *MediaServer) forget(id string) {
	ms.mu.Lock()
	delete(ms.pending, id)
	ms.mu.Unlock()
}

// onOutbound receives each outbound connection from FreeSWITCH.
func (ms *MediaServer) onOutbound(conn *esl.Conn) {
	data := conn.ChannelData()
	id, ok := strings.CutPrefix(data.Variable("sip_user_agent"), userAgentPrefix)
	ms.mu.Lock()
	ch := ms.pending[id]
	delete(ms.pending, id)
	ms.mu.Unlock()
	if !ok || ch == nil {
		ms.log.Warn("unexpected outbound connection, hanging up",
			"user_agent", data.Variable("sip_user_agent"), "uuid", data.UniqueID())
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = conn.ExecuteAsync(ctx, data.UniqueID(), "hangup", "NO_ROUTE_DESTINATION")
		conn.Close()
		return
	}
	ch <- conn
}

// awaitConn waits for an endpoint's outbound connection.
func (ms *MediaServer) awaitConn(ctx context.Context, ch chan *esl.Conn) (*esl.Conn, error) {
	timer := time.NewTimer(ms.cfg.ConnectTimeout)
	defer timer.Stop()
	select {
	case conn := <-ch:
		return conn, nil
	case <-timer.C:
		return nil, ErrConnectionTimeout
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ---------------------------------------------------------------------------
// sofia status

// parseSofiaStatus finds the profile's SIP addresses in `sofia status` output,
// whose rows look like:
//
//	drachtio_mrf  profile  sip:mod_sofia@172.18.0.3:5090  RUNNING (0)
//	drachtio_mrf  profile  sip:mod_sofia@172.18.0.3:5091  RUNNING (0) (TLS)
func parseSofiaStatus(status, profile string) (SIPAddresses, error) {
	row := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(profile) + `\s.*sip:mod_sofia@(\S+)`)
	var a SIPAddresses
	for _, line := range strings.Split(status, "\n") {
		m := row.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		hostport := m[1]
		host, _, err := net.SplitHostPort(hostport)
		if err != nil {
			continue
		}
		tls := strings.Contains(line, "(TLS)")
		ipv6 := strings.Contains(host, ":")
		switch {
		case !ipv6 && !tls && a.IPv4UDP == "":
			a.IPv4UDP = hostport
		case !ipv6 && tls && a.IPv4TLS == "":
			a.IPv4TLS = hostport
		case ipv6 && !tls && a.IPv6UDP == "":
			a.IPv6UDP = hostport
		case ipv6 && tls && a.IPv6TLS == "":
			a.IPv6TLS = hostport
		}
	}
	if a.IPv4UDP == "" && a.IPv6UDP == "" {
		return a, fmt.Errorf("mrf: no %s sip profile in sofia status", profile)
	}
	return a, nil
}
