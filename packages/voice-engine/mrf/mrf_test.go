package mrf

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/esl"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestParseSofiaStatus(t *testing.T) {
	status := `                     Name	   Type	                                      Data	State
=================================================================================================
            external	profile	                  sip:mod_sofia@10.0.0.5:5080	RUNNING (0)
        drachtio_mrf	profile	                sip:mod_sofia@172.18.0.3:5090	RUNNING (0)
        drachtio_mrf	profile	                sip:mod_sofia@172.18.0.3:5091	RUNNING (0) (TLS)
        drachtio_mrf	profile	                    sip:mod_sofia@[::1]:5090	RUNNING (0)
=================================================================================================`
	a, err := parseSofiaStatus(status, "drachtio_mrf")
	if err != nil {
		t.Fatal(err)
	}
	want := SIPAddresses{IPv4UDP: "172.18.0.3:5090", IPv4TLS: "172.18.0.3:5091", IPv6UDP: "[::1]:5090"}
	if a != want {
		t.Fatalf("got %+v, want %+v", a, want)
	}
	if _, err := parseSofiaStatus(status, "missing"); err == nil {
		t.Fatal("expected error for a missing profile")
	}
}

// fakeChannel is FreeSWITCH's side of one outbound event socket.
type fakeChannel struct {
	t  *testing.T
	nc net.Conn
	r  *bufio.Reader
}

func dialChannel(t *testing.T, addr, userAgent, uuid string) *fakeChannel {
	t.Helper()
	nc, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = nc.Close() })
	fc := &fakeChannel{t: t, nc: nc, r: bufio.NewReader(nc)}
	if cmd := fc.readCommand(); cmd != "connect" {
		t.Fatalf("expected connect, got %q", cmd)
	}
	fc.write(fmt.Sprintf("Content-Type: command/reply\nReply-Text: +OK\nEvent-Name: CHANNEL_DATA\n"+
		"Unique-ID: %s\nChannel-Unique-ID: %s\nvariable_sip_user_agent: %s\n"+
		"variable_local_media_ip: 172.18.0.3\nvariable_local_media_port: 30000\n\n", uuid, uuid, userAgent))
	return fc
}

func (fc *fakeChannel) write(s string) {
	if _, err := fc.nc.Write([]byte(s)); err != nil {
		fc.t.Fatal(err)
	}
}

func (fc *fakeChannel) readCommand() string {
	fc.t.Helper()
	_ = fc.nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	var lines []string
	for {
		l, err := fc.r.ReadString('\n')
		if err != nil {
			fc.t.Fatalf("read: %v", err)
		}
		if l = strings.TrimRight(l, "\n"); l == "" {
			return strings.Join(lines, "\n")
		}
		lines = append(lines, l)
	}
}

func (fc *fakeChannel) event(h map[string]string) {
	b, _ := json.Marshal(h)
	fc.write(fmt.Sprintf("Content-Type: text/event-json\nContent-Length: %d\n\n%s", len(b), b))
}

func newTestMediaServer(t *testing.T) *MediaServer {
	t.Helper()
	cfg := Config{ConnectTimeout: 2 * time.Second, Logger: quiet}
	cfg.setDefaults()
	ms := &MediaServer{cfg: cfg, log: quiet, pending: make(map[string]chan *esl.Conn), stop: make(chan struct{})}
	srv, err := esl.Listen("127.0.0.1:0", quiet, ms.onOutbound)
	if err != nil {
		t.Fatal(err)
	}
	ms.server = srv
	go srv.Serve()
	t.Cleanup(func() { _ = srv.Close() })
	return ms
}

func TestOutboundMatchingAndEndpointEvents(t *testing.T) {
	ms := newTestMediaServer(t)
	ch := ms.expect("ep-1")
	fc := dialChannel(t, ms.server.Addr().String(), userAgentPrefix+"ep-1", "chan-1")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := ms.awaitConn(ctx, ch)
	if err != nil {
		t.Fatalf("connection not matched: %v", err)
	}

	type made struct {
		ep  *Endpoint
		err error
	}
	epCh := make(chan made, 1)
	go func() {
		ep, err := newEndpoint(ctx, conn, nil, ms, nil)
		epCh <- made{ep, err}
	}()
	sub := fc.readCommand()
	if !strings.HasPrefix(sub, "event json CHANNEL_EXECUTE") || !strings.HasSuffix(sub, "CUSTOM conference::maintenance") {
		t.Fatalf("bad subscription %q", sub)
	}
	fc.write("Content-Type: command/reply\nReply-Text: +OK\n\n")
	if f := fc.readCommand(); f != "filter Unique-ID chan-1" {
		t.Fatalf("bad filter %q", f)
	}
	fc.write("Content-Type: command/reply\nReply-Text: +OK\n\n")
	m := <-epCh
	if m.err != nil {
		t.Fatal(m.err)
	}
	ep := m.ep
	if ep.UUID != "chan-1" || ep.Local().IP != "172.18.0.3" || ep.Local().Port != "30000" {
		t.Fatalf("endpoint %+v local %+v", ep, ep.Local())
	}

	digits := make(chan string, 3)
	ep.OnDTMF(func(d DTMF) { digits <- d.Digit })
	destroyed := make(chan string, 1)
	ep.OnDestroy(func(reason string) { destroyed <- reason })

	for _, d := range []string{"1", "2", "#"} {
		fc.event(map[string]string{"Event-Name": "DTMF", "Unique-ID": "chan-1", "DTMF-Digit": d})
	}
	var got []string
	for range 3 {
		select {
		case d := <-digits:
			got = append(got, d)
		case <-time.After(5 * time.Second):
			t.Fatal("missing DTMF")
		}
	}
	if strings.Join(got, "") != "12#" {
		t.Fatalf("DTMF order %v", got)
	}

	fc.event(map[string]string{"Event-Name": "CHANNEL_CALLSTATE", "Unique-ID": "chan-1",
		"Channel-Call-State": "HANGUP", "Hangup-Cause": "NORMAL_CLEARING"})
	select {
	case r := <-destroyed:
		if r != "NORMAL_CLEARING" {
			t.Fatalf("reason %q", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OnDestroy not called")
	}
	select {
	case <-ep.Done():
	case <-time.After(time.Second):
		t.Fatal("Done not closed")
	}
	if ep.Connected() {
		t.Fatal("still connected after hangup")
	}
	if _, err := ep.Execute(ctx, "playback", "x.wav"); err != ErrEndpointGone {
		t.Fatalf("expected ErrEndpointGone, got %v", err)
	}
}

func TestUnknownOutboundConnectionIsHungUp(t *testing.T) {
	ms := newTestMediaServer(t)
	fc := dialChannel(t, ms.server.Addr().String(), "some-other-ua", "chan-x")
	cmd := fc.readCommand()
	if !strings.HasPrefix(cmd, "sendmsg chan-x") || !strings.Contains(cmd, "execute-app-name: hangup") ||
		!strings.Contains(cmd, "execute-app-arg: NO_ROUTE_DESTINATION") {
		t.Fatalf("expected hangup, got:\n%s", cmd)
	}
}

func TestAwaitConnTimesOut(t *testing.T) {
	ms := newTestMediaServer(t)
	ms.cfg.ConnectTimeout = 50 * time.Millisecond
	ch := ms.expect("never")
	if _, err := ms.awaitConn(context.Background(), ch); err != ErrConnectionTimeout {
		t.Fatalf("expected ErrConnectionTimeout, got %v", err)
	}
}
