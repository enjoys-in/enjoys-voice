package drachtio

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func newTestClient(t *testing.T, s *fakeServer) *Client {
	t.Helper()
	c := New(Config{
		Address:        s.addr(),
		Secret:         "secret",
		RequestTimeout: 3 * time.Second,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// connect runs Client.Connect against the fake server's handshake.
func connect(t *testing.T, c *Client, s *fakeServer, routes int) []string {
	t.Helper()
	errCh := make(chan error, 1)
	go func() { errCh <- c.Connect(context.Background()) }()
	got := s.handshake(routes)
	if err := waitFor(t, errCh, "connect"); err != nil {
		t.Fatalf("connect: %v", err)
	}
	return got
}

func TestFraming(t *testing.T) {
	// Lengths are byte lengths, so multi-byte UTF-8 must round-trip.
	payloads := []string{"ping", "sip|x|y\r\nINVITE sip:ü@h SIP/2.0\r\n\r\n", strings.Repeat("a", 70000)}
	var buf strings.Builder
	for i, p := range payloads {
		buf.Write(encodeFrame("id"+string(rune('0'+i)), p))
	}
	fr := newFrameReader(strings.NewReader(buf.String()))
	for i, p := range payloads {
		got, err := fr.next()
		if err != nil {
			t.Fatal(err)
		}
		if want := "id" + string(rune('0'+i)) + "|" + p; got != want {
			t.Fatalf("frame %d mismatch", i)
		}
	}
	if _, err := fr.next(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF, got %v", err)
	}
}

func TestFramingRejectsBadLength(t *testing.T) {
	fr := newFrameReader(strings.NewReader("abc#hello"))
	if _, err := fr.next(); err == nil {
		t.Fatal("expected error for non-numeric length")
	}
}

func TestVersionAtLeast(t *testing.T) {
	cases := map[string]bool{"v0.8.2": true, "v0.8.10": true, "v1.0.0": true, "v0.8.1": false, "v0.7.9": false, "garbage": false}
	for v, want := range cases {
		if got := versionAtLeast(v, 0, 8, 2); got != want {
			t.Errorf("versionAtLeast(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestConnectAuthenticatesAndRoutes(t *testing.T) {
	s := newFakeServer(t)
	c := newTestClient(t, s)
	c.Handle("invite", func(*Request, *Response) {})
	c.Handle("OPTIONS", func(*Request, *Response) {})
	routes := connect(t, c, s, 2)
	if strings.Join(sortedStrings(routes), ",") != "invite,options" {
		t.Fatalf("routes = %v", routes)
	}
	// A handler added after connecting is routed immediately.
	c.Handle("MESSAGE", func(*Request, *Response) {})
	if r := s.recv(); tok(r.tokens, 1) != "route" || tok(r.tokens, 2) != "message" {
		t.Fatalf("expected route|message, got %v", r.tokens)
	}
}

func TestUASDialogLifecycle(t *testing.T) {
	s := newFakeServer(t)
	c := newTestClient(t, s)

	dialogs := make(chan *Dialog, 1)
	acks := make(chan *Request, 1)
	byes := make(chan string, 1)
	c.Handle("INVITE", func(req *Request, res *Response) {
		d, err := c.CreateUAS(context.Background(), req, UASOptions{
			LocalSDP: testSDP,
			Setup: func(d *Dialog) {
				d.OnAck(func(r *Request) { acks <- r })
				d.OnDestroy(func(_ *Request, reason string) { byes <- reason })
			},
		})
		if err != nil {
			t.Errorf("CreateUAS: %v", err)
			return
		}
		dialogs <- d
	})
	connect(t, c, s, 1)

	s.sendNetwork("txn-1", "", inviteFromNetwork("call-1"))

	// The client answers 200 on the INVITE's transaction.
	f := s.recvType("sip")
	if tok(f.tokens, 2) != "txn-1" {
		t.Fatalf("200 sent on wrong transaction: %v", f.tokens)
	}
	for _, want := range []string{"SIP/2.0 200 OK", "Call-ID: call-1", "CSeq: 1 INVITE", "Content-Type: application/sdp", "m=audio 4000"} {
		if !strings.Contains(f.raw, want) {
			t.Fatalf("200 OK missing %q:\n%s", want, f.raw)
		}
	}
	if strings.Contains(f.raw, "Via:") {
		t.Fatal("application must not add Via; drachtio-server does")
	}

	sent := sipMsg("SIP/2.0 200 OK", []string{
		"Via: SIP/2.0/UDP 10.0.0.9:5060;branch=z9hG4bKa1",
		`From: "Alice" <sip:alice@10.0.0.9>;tag=from1`,
		"To: <sip:1000@10.0.0.1>;tag=to1",
		"Call-ID: call-1",
		"CSeq: 1 INVITE",
		"Contact: <sip:10.0.0.1:5060>",
		"Content-Type: application/sdp",
	}, testSDP)
	s.ack(f, "txn-1", "dlg-1", sent)

	// The ACK can race ahead of Dialog registration; the reservation must
	// hold it for the dialog rather than rejecting it.
	s.sendNetwork("txn-2", "dlg-1", sipMsg("ACK sip:10.0.0.1:5060 SIP/2.0", []string{
		`From: "Alice" <sip:alice@10.0.0.9>;tag=from1`,
		"To: <sip:1000@10.0.0.1>;tag=to1",
		"Call-ID: call-1",
		"CSeq: 1 ACK",
	}, ""))

	d := waitFor(t, dialogs, "dialog")
	if d.ID != "dlg-1" || d.LocalTag != "to1" || d.RemoteTag != "from1" || d.Type != DialogUAS {
		t.Fatalf("unexpected dialog %+v", d)
	}
	if d.Remote().URI != "sip:alice@10.0.0.9:5060" {
		t.Fatalf("remote target = %q", d.Remote().URI)
	}
	waitFor(t, acks, "ACK")

	// Remote BYE: answered 200, OnDestroy fires, Done closes.
	s.sendNetwork("txn-3", "dlg-1", sipMsg("BYE sip:10.0.0.1:5060 SIP/2.0", []string{
		`From: "Alice" <sip:alice@10.0.0.9>;tag=from1`,
		"To: <sip:1000@10.0.0.1>;tag=to1",
		"Call-ID: call-1",
		"CSeq: 2 BYE",
	}, ""))
	if r := s.recvType("sip"); tok(r.tokens, 2) != "txn-3" || !strings.HasPrefix(r.raw, "SIP/2.0 200 OK") {
		t.Fatalf("expected 200 to BYE, got %v %q", r.tokens, r.raw)
	}
	if reason := waitFor(t, byes, "OnDestroy"); reason != "normal release" {
		t.Fatalf("reason = %q", reason)
	}
	select {
	case <-d.Done():
	case <-time.After(time.Second):
		t.Fatal("Done not closed")
	}
	if c.DialogCount() != 0 {
		t.Fatal("dialog not removed")
	}
}

func TestIncomingCancel(t *testing.T) {
	s := newFakeServer(t)
	c := newTestClient(t, s)
	canceled := make(chan string, 1)
	c.Handle("INVITE", func(req *Request, _ *Response) {
		select {
		case <-req.Canceled():
			canceled <- req.CancelRequest().CallID().Value()
		case <-time.After(5 * time.Second):
		}
	})
	connect(t, c, s, 1)
	s.sendNetwork("txn-1", "", inviteFromNetwork("call-c"))
	s.sendNetwork("txn-2", "", sipMsg("CANCEL sip:1000@10.0.0.1 SIP/2.0", []string{
		`From: "Alice" <sip:alice@10.0.0.9>;tag=from1`,
		"To: <sip:1000@10.0.0.1>",
		"Call-ID: call-c",
		"CSeq: 1 CANCEL",
	}, ""))
	if got := waitFor(t, canceled, "cancel"); got != "call-c" {
		t.Fatalf("cancel for %q", got)
	}
}

func TestDefaultResponses(t *testing.T) {
	s := newFakeServer(t)
	c := newTestClient(t, s)
	c.Handle("INVITE", func(*Request, *Response) {})
	connect(t, c, s, 1)

	// Out-of-dialog method nobody handles: 405 with Allow (RFC 3261 §8.2.1).
	s.sendNetwork("txn-o", "", sipMsg("OPTIONS sip:10.0.0.1 SIP/2.0", []string{
		"From: <sip:a@10.0.0.9>;tag=x", "To: <sip:10.0.0.1>", "Call-ID: o1", "CSeq: 1 OPTIONS",
	}, ""))
	r := s.recvType("sip")
	if !strings.HasPrefix(r.raw, "SIP/2.0 405") || !strings.Contains(r.raw, "Allow: ACK, BYE, CANCEL, INVITE") {
		t.Fatalf("expected 405 with Allow, got:\n%s", r.raw)
	}

	// In-dialog request for an unknown dialog: 481 (RFC 3261 §12.2.2).
	s.sendNetwork("txn-i", "nope", sipMsg("INFO sip:10.0.0.1 SIP/2.0", []string{
		"From: <sip:a@10.0.0.9>;tag=x", "To: <sip:10.0.0.1>;tag=y", "Call-ID: i1", "CSeq: 5 INFO",
	}, ""))
	if r := s.recvType("sip"); !strings.HasPrefix(r.raw, "SIP/2.0 481") {
		t.Fatalf("expected 481, got:\n%s", r.raw)
	}
}

func TestUACWithDigestAndPrack(t *testing.T) {
	s := newFakeServer(t)
	c := newTestClient(t, s)
	connect(t, c, s, 0)

	type result struct {
		d   *Dialog
		err error
	}
	done := make(chan result, 1)
	provisional := make(chan int, 2)
	go func() {
		d, err := c.CreateUAC(context.Background(), "sip:1000@10.0.0.2", UACOptions{
			LocalSDP:      testSDP,
			CallingNumber: "alice",
			Auth:          &Auth{Username: "u", Password: "p"},
			OnProvisional: func(r *ReceivedResponse) { provisional <- r.StatusCode },
		})
		done <- result{d, err}
	}()

	inv := s.recvType("sip")
	if !strings.HasPrefix(inv.raw, "INVITE sip:1000@10.0.0.2 SIP/2.0") ||
		!strings.Contains(inv.raw, "From: <sip:alice@localhost>") ||
		!strings.Contains(inv.raw, "Content-Type: application/sdp") {
		t.Fatalf("unexpected INVITE:\n%s", inv.raw)
	}
	hdrs := []string{
		"Via: SIP/2.0/UDP 10.0.0.1:5060;branch=z9hG4bKb1",
		"From: <sip:alice@10.0.0.1>;tag=f1",
		"To: <sip:1000@10.0.0.2>",
		"Call-ID: c-uac",
		"CSeq: 1 INVITE",
		"Contact: <sip:alice@10.0.0.1:5060>",
	}
	s.ack(inv, "u1", "", sipMsg("INVITE sip:1000@10.0.0.2 SIP/2.0", hdrs, testSDP))

	// 401: the client must re-send with credentials, same Call-ID and From
	// tag, CSeq + 1 (RFC 3261 §22.2).
	s.sendNetwork("u1", "", sipMsg("SIP/2.0 401 Unauthorized", append(hdrs[:4:4],
		"CSeq: 1 INVITE",
		`WWW-Authenticate: Digest realm="r", nonce="n1", qop="auth", algorithm=MD5`,
	), ""))
	retry := s.recvType("sip")
	for _, want := range []string{"CSeq: 2 INVITE", "Call-ID: c-uac", "tag=f1", `username="u"`, `realm="r"`, `nonce="n1"`, `uri="sip:1000@10.0.0.2"`, "qop=auth", "nc=00000001"} {
		if !strings.Contains(retry.raw, want) {
			t.Fatalf("authenticated INVITE missing %q:\n%s", want, retry.raw)
		}
	}
	hdrs2 := append(append([]string{}, hdrs[:4]...), "CSeq: 2 INVITE", hdrs[5])
	s.ack(retry, "u2", "", sipMsg("INVITE sip:1000@10.0.0.2 SIP/2.0", hdrs2, testSDP))

	// Reliable 183 (RFC 3262): client must PRACK with the right RAck.
	early := append(append([]string{}, hdrs2[:2]...), "To: <sip:1000@10.0.0.2>;tag=t2", "Call-ID: c-uac", "CSeq: 2 INVITE",
		"Contact: <sip:1000@10.0.0.2:5060>", "Require: 100rel", "RSeq: 7")
	s.sendNetwork("u2", "early-1", sipMsg("SIP/2.0 183 Session Progress", early, ""))
	prack := s.recvType("sip")
	if tok(prack.tokens, 3) != "early-1" || !strings.HasPrefix(prack.raw, "PRACK ") || !strings.Contains(prack.raw, "RAck: 7 2 INVITE") {
		t.Fatalf("bad PRACK %v:\n%s", prack.tokens, prack.raw)
	}
	if st := waitFor(t, provisional, "183"); st != 183 {
		t.Fatalf("provisional %d", st)
	}

	ok := append(append([]string{}, hdrs2[:2]...), "To: <sip:1000@10.0.0.2>;tag=t2", "Call-ID: c-uac", "CSeq: 2 INVITE",
		"Contact: <sip:1000@10.0.0.2:5060>", "Content-Type: application/sdp")
	s.sendNetwork("u2", "dlg-u", sipMsg("SIP/2.0 200 OK", ok, testSDP))
	ack := s.recvType("sip")
	if tok(ack.tokens, 3) != "dlg-u" || !strings.HasPrefix(ack.raw, "ACK ") {
		t.Fatalf("bad ACK %v:\n%s", ack.tokens, ack.raw)
	}

	r := waitFor(t, done, "CreateUAC")
	if r.err != nil {
		t.Fatalf("CreateUAC: %v", r.err)
	}
	if r.d.ID != "dlg-u" || r.d.RemoteTag != "t2" || r.d.LocalTag != "f1" || r.d.Remote().URI != "sip:1000@10.0.0.2:5060" {
		t.Fatalf("unexpected dialog %+v remote=%+v", r.d, r.d.Remote())
	}

	// Destroy sends BYE in the dialog and waits for its response.
	destroyed := make(chan error, 1)
	go func() { destroyed <- r.d.Destroy(context.Background(), nil) }()
	bye := s.recvType("sip")
	if tok(bye.tokens, 3) != "dlg-u" || !strings.HasPrefix(bye.raw, "BYE ") {
		t.Fatalf("bad BYE %v:\n%s", bye.tokens, bye.raw)
	}
	s.ack(bye, "b1", "dlg-u", sipMsg("BYE sip:1000@10.0.0.2:5060 SIP/2.0", ok[:4], ""))
	s.sendNetwork("b1", "dlg-u", sipMsg("SIP/2.0 200 OK", append(ok[:4:4], "CSeq: 3 BYE"), ""))
	if err := waitFor(t, destroyed, "Destroy"); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
}

func TestUACFailureIsSipError(t *testing.T) {
	s := newFakeServer(t)
	c := newTestClient(t, s)
	connect(t, c, s, 0)
	errCh := make(chan error, 1)
	go func() {
		_, err := c.CreateUAC(context.Background(), "10.0.0.2", UACOptions{LocalSDP: testSDP, CalledNumber: "1000"})
		errCh <- err
	}()
	inv := s.recvType("sip")
	if !strings.HasPrefix(inv.raw, "INVITE sip:1000@10.0.0.2 SIP/2.0") {
		t.Fatalf("bare host not normalised:\n%s", inv.raw)
	}
	hdrs := []string{"From: <sip:a@10.0.0.1>;tag=f", "To: <sip:1000@10.0.0.2>", "Call-ID: c-busy", "CSeq: 1 INVITE"}
	s.ack(inv, "x1", "", sipMsg("INVITE sip:1000@10.0.0.2 SIP/2.0", hdrs, testSDP))
	s.sendNetwork("x1", "", sipMsg("SIP/2.0 486 Busy Here", hdrs, ""))
	var se *SipError
	if err := waitFor(t, errCh, "CreateUAC"); !errors.As(err, &se) || se.Status != 486 {
		t.Fatalf("expected SipError 486, got %v", err)
	}
}

func TestUACContextCancelSendsCancel(t *testing.T) {
	s := newFakeServer(t)
	c := newTestClient(t, s)
	connect(t, c, s, 0)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := c.CreateUAC(ctx, "sip:1000@10.0.0.2", UACOptions{LocalSDP: testSDP})
		errCh <- err
	}()
	inv := s.recvType("sip")
	hdrs := []string{"From: <sip:a@10.0.0.1>;tag=f", "To: <sip:1000@10.0.0.2>", "Call-ID: c-cancel", "CSeq: 1 INVITE"}
	s.ack(inv, "k1", "", sipMsg("INVITE sip:1000@10.0.0.2 SIP/2.0", hdrs, testSDP))
	s.sendNetwork("k1", "", sipMsg("SIP/2.0 180 Ringing", hdrs, ""))
	cancel()

	cn := s.recvType("sip")
	if tok(cn.tokens, 2) != "k1" || !strings.HasPrefix(cn.raw, "CANCEL ") {
		t.Fatalf("expected CANCEL on txn k1, got %v:\n%s", cn.tokens, cn.raw)
	}
	s.sendNetwork("k1", "", sipMsg("SIP/2.0 487 Request Terminated", hdrs, ""))
	if err := waitFor(t, errCh, "CreateUAC"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestReconnect(t *testing.T) {
	s := newFakeServer(t)
	c := New(Config{
		Address:        s.addr(),
		Secret:         "secret",
		ReconnectMin:   20 * time.Millisecond,
		RequestTimeout: 3 * time.Second,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { _ = c.Close() })
	c.Handle("INVITE", func(*Request, *Response) {})
	connect(t, c, s, 1)

	_ = s.conn.Close() // drop the connection
	if routes := s.handshake(1); routes[0] != "invite" {
		t.Fatalf("routes not re-registered: %v", routes)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.WaitReady(ctx); err != nil {
		t.Fatalf("not ready after reconnect: %v", err)
	}
}

func sortedStrings(s []string) []string {
	out := append([]string(nil), s...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func TestUnhandleRemovesRoute(t *testing.T) {
	s := newFakeServer(t)
	c := newTestClient(t, s)
	c.Handle("INVITE", func(*Request, *Response) {})
	connect(t, c, s, 1)
	c.Unhandle("INVITE")
	if r := s.recv(); tok(r.tokens, 1) != "remove_route" || tok(r.tokens, 2) != "invite" {
		t.Fatalf("expected remove_route|invite, got %v", r.tokens)
	}
	// Requests that still arrive are answered as unhandled.
	s.sendNetwork("t1", "", inviteFromNetwork("call-u"))
	if r := s.recvType("sip"); !strings.HasPrefix(r.raw, "SIP/2.0 405") {
		t.Fatalf("expected 405 after Unhandle, got:\n%s", r.raw)
	}
}
