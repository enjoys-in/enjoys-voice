package esl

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
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeFS is the FreeSWITCH side of a socket, driven by the test.
type fakeFS struct {
	t  *testing.T
	nc net.Conn
	r  *bufio.Reader
}

func (f *fakeFS) write(s string) {
	f.t.Helper()
	if _, err := f.nc.Write([]byte(s)); err != nil {
		f.t.Fatal(err)
	}
}

// readCommand reads one client command block (up to the blank line).
func (f *fakeFS) readCommand() string {
	f.t.Helper()
	_ = f.nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	var lines []string
	for {
		l, err := f.r.ReadString('\n')
		if err != nil {
			f.t.Fatalf("fakeFS read: %v", err)
		}
		l = strings.TrimRight(l, "\n")
		if l == "" {
			return strings.Join(lines, "\n")
		}
		lines = append(lines, l)
	}
}

func (f *fakeFS) reply(text string) {
	f.write("Content-Type: command/reply\nReply-Text: " + text + "\n\n")
}

func (f *fakeFS) apiResponse(body string) {
	f.write(fmt.Sprintf("Content-Type: api/response\nContent-Length: %d\n\n%s", len(body), body))
}

func (f *fakeFS) jsonEvent(headers map[string]string) {
	b, _ := json.Marshal(headers)
	f.write(fmt.Sprintf("Content-Type: text/event-json\nContent-Length: %d\n\n%s", len(b), b))
}

func pipe(t *testing.T) (*Conn, *fakeFS) {
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	return newConn(a, quiet), &fakeFS{t: t, nc: b, r: bufio.NewReader(b)}
}

func header(block, name string) string {
	for _, l := range strings.Split(block, "\n") {
		if k, v, ok := strings.Cut(l, ": "); ok && k == name {
			return v
		}
	}
	return ""
}

func TestInboundAuth(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		fs := &fakeFS{t: t, nc: nc, r: bufio.NewReader(nc)}
		fs.write("Content-Type: auth/request\n\n")
		if cmd := fs.readCommand(); cmd != "auth ClueCon" {
			fs.reply("-ERR invalid")
			return
		}
		fs.reply("+OK accepted")
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, ln.Addr().String(), "ClueCon", quiet)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	c.Close()
}

func TestAPIAndReplyOrdering(t *testing.T) {
	c, fs := pipe(t)
	ctx := context.Background()

	// Interleave an API call and a command: replies of each kind must reach
	// the right caller even though they share the connection.
	apiRes := make(chan string, 1)
	go func() {
		out, err := c.API(ctx, "sofia status")
		if err != nil {
			t.Errorf("API: %v", err)
		}
		apiRes <- out
	}()
	if cmd := fs.readCommand(); cmd != "api sofia status" {
		t.Fatalf("got %q", cmd)
	}
	cmdRes := make(chan error, 1)
	go func() { cmdRes <- c.Subscribe(ctx, "HEARTBEAT") }()
	if cmd := fs.readCommand(); cmd != "event json HEARTBEAT" {
		t.Fatalf("got %q", cmd)
	}
	fs.reply("+OK event listener enabled json")
	fs.apiResponse("drachtio_mrf  profile  sip:mod_sofia@172.18.0.3:5090  RUNNING (0)\n")

	if err := <-cmdRes; err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if out := <-apiRes; !strings.Contains(out, "172.18.0.3:5090") {
		t.Fatalf("API output %q", out)
	}

	go func() { _, err := c.API(ctx, "bogus"); cmdRes <- err }()
	fs.readCommand()
	fs.apiResponse("-ERR bogus Command not found!\n")
	if err := <-cmdRes; err == nil {
		t.Fatal("expected -ERR to become an error")
	}
}

func TestExecuteWaitsForCompletion(t *testing.T) {
	c, fs := pipe(t)
	events := make(chan string, 4)
	c.OnEvent(func(e *Event) { events <- e.Name() })

	done := make(chan *Event, 1)
	go func() {
		ev, err := c.Execute(context.Background(), "chan-1", "playback", "/sounds/hello.wav")
		if err != nil {
			t.Errorf("Execute: %v", err)
		}
		done <- ev
	}()
	cmd := fs.readCommand()
	if !strings.HasPrefix(cmd, "sendmsg chan-1") || header(cmd, "call-command") != "execute" ||
		header(cmd, "execute-app-name") != "playback" || header(cmd, "execute-app-arg") != "/sounds/hello.wav" {
		t.Fatalf("bad sendmsg:\n%s", cmd)
	}
	id := header(cmd, "Event-UUID")
	fs.reply("+OK")

	// An unrelated completion must not resolve this Execute.
	fs.jsonEvent(map[string]string{"Event-Name": "CHANNEL_EXECUTE_COMPLETE", "Application-UUID": "other"})
	fs.jsonEvent(map[string]string{
		"Event-Name": "CHANNEL_EXECUTE_COMPLETE", "Unique-ID": "chan-1",
		"Application-UUID": id, "Application": "playback", "Application-Response": "FILE PLAYED",
	})
	select {
	case ev := <-done:
		if ev.Get("Application-Response") != "FILE PLAYED" {
			t.Fatalf("wrong completion event %v", ev.Headers)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Execute did not complete")
	}
	if <-events != "CHANNEL_EXECUTE_COMPLETE" {
		t.Fatal("events are still delivered to OnEvent")
	}
}

func TestExecuteMultilineArgUsesBody(t *testing.T) {
	c, fs := pipe(t)
	go func() { _ = c.ExecuteAsync(context.Background(), "u", "set", "a=line1\nline2") }()
	cmd := fs.readCommand()
	if header(cmd, "execute-app-arg") != "" || header(cmd, "content-length") != "13" {
		t.Fatalf("multi-line argument must travel as a body:\n%s", cmd)
	}
	body := make([]byte, 13)
	if _, err := io.ReadFull(fs.r, body); err != nil || string(body) != "a=line1\nline2" {
		t.Fatalf("body %q err %v", body, err)
	}
	fs.reply("+OK")
}

func TestOutboundServer(t *testing.T) {
	got := make(chan *Conn, 1)
	srv, err := Listen("127.0.0.1:0", quiet, func(c *Conn) { got <- c })
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	nc, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	fs := &fakeFS{t: t, nc: nc, r: bufio.NewReader(nc)}
	if cmd := fs.readCommand(); cmd != "connect" {
		t.Fatalf("expected connect, got %q", cmd)
	}
	// Channel data comes back URL-encoded in the reply headers.
	fs.write("Content-Type: command/reply\nReply-Text: +OK\nEvent-Name: CHANNEL_DATA\n" +
		"Unique-ID: 1f2e\nChannel-Unique-ID: 1f2e\n" +
		"variable_sip_user_agent: drachtio-fsmrf%3Aabc-123\n" +
		"variable_switch_r_sdp: v%3D0%0D%0Am%3Daudio%204000%20RTP%2FAVP%200%0D%0A\n\n")

	select {
	case c := <-got:
		cd := c.ChannelData()
		if cd.Variable("sip_user_agent") != "drachtio-fsmrf:abc-123" {
			t.Fatalf("user agent %q", cd.Variable("sip_user_agent"))
		}
		if !strings.Contains(cd.Variable("switch_r_sdp"), "m=audio 4000 RTP/AVP 0") {
			t.Fatalf("sdp %q", cd.Variable("switch_r_sdp"))
		}
		c.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("handler not called")
	}
}

func TestPlainEventParsing(t *testing.T) {
	body := "Event-Name: DTMF\nUnique-ID: u1\nDTMF-Digit: %23\nContent-Length: 2\n\nhi"
	ev, err := parseEventBody(ctEventPlain, body)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Name() != "DTMF" || ev.Get("DTMF-Digit") != "#" || ev.Body != "hi" {
		t.Fatalf("parsed %+v", ev)
	}
}

func TestCloseFailsWaiters(t *testing.T) {
	c, fs := pipe(t)
	errCh := make(chan error, 1)
	go func() { _, err := c.API(context.Background(), "status"); errCh <- err }()
	fs.readCommand()
	_ = fs.nc.Close()
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected error after close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiter not released on close")
	}
}
