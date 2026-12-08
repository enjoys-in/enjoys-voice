package drachtio

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"
)

func TestProxyRequest(t *testing.T) {
	s := newFakeServer(t)
	c := newTestClient(t, s)
	results := make(chan *ProxyResult, 1)
	c.Handle("INVITE", func(req *Request, _ *Response) {
		r, err := c.ProxyRequest(context.Background(), req, ProxyOptions{
			Destinations:       []string{"10.0.0.20", "sip:10.0.0.21:5080"},
			RemainInDialog:     true,
			ProvisionalTimeout: 2 * time.Second,
		})
		if err != nil {
			t.Errorf("ProxyRequest: %v", err)
			return
		}
		results <- r
	})
	connect(t, c, s, 1)
	s.sendNetwork("txn-p", "", inviteFromNetwork("call-p"))

	f := s.recvType("proxy")
	want := []string{"proxy", "txn-p", "remainInDialog", "fullResponse", "", "serial", "2000ms", "", "sip:10.0.0.20", "sip:10.0.0.21:5080"}
	if got := f.tokens[1:]; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("proxy leader\n got %v\nwant %v", got, want)
	}
	if !strings.HasPrefix(f.raw, "INVITE sip:10.0.0.20 SIP/2.0") {
		t.Fatalf("proxied request:\n%s", f.raw)
	}

	hdrs := []string{"From: <sip:alice@10.0.0.9>;tag=from1", "To: <sip:1000@10.0.0.1>", "Call-ID: call-p", "CSeq: 1 INVITE"}
	reply := func(addr, port, raw string) {
		s.send("response|" + f.id + "|OK|network|0|udp|" + addr + "|" + port + "|12:00|t|d|continue\r\n" + raw)
	}
	reply("10.0.0.20", "5060", sipMsg("SIP/2.0 486 Busy Here", hdrs, ""))
	reply("10.0.0.21", "5080", sipMsg("SIP/2.0 180 Ringing", hdrs, ""))
	reply("10.0.0.21", "5080", sipMsg("SIP/2.0 200 OK", hdrs, ""))
	s.send("response|" + f.id + "|OK|done")

	r := waitFor(t, results, "proxy result")
	if !r.Connected || r.FinalStatus != 200 || len(r.Attempts) != 2 ||
		len(r.Attempts[0].Responses) != 1 || len(r.Attempts[1].Responses) != 2 || r.Attempts[1].Port != 5080 {
		t.Fatalf("unexpected result %+v", r)
	}
}

func TestOutOfDialogRequest(t *testing.T) {
	s := newFakeServer(t)
	c := newTestClient(t, s)
	connect(t, c, s, 0)
	done := make(chan error, 1)
	go func() {
		res, err := c.Request(context.Background(), "sip:10.0.0.2", RequestOptions{Method: "options"})
		if err == nil && res.StatusCode != 200 {
			err = errors.New("unexpected status")
		}
		done <- err
	}()
	f := s.recvType("sip")
	if !strings.HasPrefix(f.raw, "OPTIONS sip:10.0.0.2 SIP/2.0") {
		t.Fatalf("request:\n%s", f.raw)
	}
	hdrs := []string{"From: <sip:a@10.0.0.1>;tag=f", "To: <sip:10.0.0.2>", "Call-ID: opt-1", "CSeq: 1 OPTIONS"}
	s.ack(f, "o1", "", sipMsg("OPTIONS sip:10.0.0.2 SIP/2.0", hdrs, ""))
	s.sendNetwork("o1", "", sipMsg("SIP/2.0 200 OK", hdrs, ""))
	if err := waitFor(t, done, "Request"); err != nil {
		t.Fatal(err)
	}
}

func subscribeFromNetwork(callID string) string {
	return sipMsg("SUBSCRIBE sip:1000@10.0.0.1 SIP/2.0", []string{
		"From: <sip:alice@10.0.0.9>;tag=sf1",
		"To: <sip:1000@10.0.0.1>",
		"Call-ID: " + callID,
		"CSeq: 1 SUBSCRIBE",
		"Contact: <sip:alice@10.0.0.9:5060>",
		"Event: presence",
		"Expires: 3600",
	}, "")
}

func TestSubscribeUAS(t *testing.T) {
	s := newFakeServer(t)
	c := newTestClient(t, s)
	dialogs := make(chan *Dialog, 1)
	unsubscribed := make(chan struct{}, 1)
	c.Handle("SUBSCRIBE", func(req *Request, _ *Response) {
		d, err := c.CreateUAS(context.Background(), req, UASOptions{
			Headers: Headers{"Expires": "3600"},
			Setup:   func(d *Dialog) { d.OnUnsubscribe(func(*Request) { unsubscribed <- struct{}{} }) },
		})
		if err != nil {
			t.Errorf("CreateUAS: %v", err)
			return
		}
		dialogs <- d
	})
	connect(t, c, s, 1)
	s.sendNetwork("s1", "", subscribeFromNetwork("sub-1"))

	f := s.recvType("sip")
	if !strings.HasPrefix(f.raw, "SIP/2.0 202 Accepted") || strings.Contains(f.raw, "application/sdp") {
		t.Fatalf("expected 202 without SDP:\n%s", f.raw)
	}
	s.ack(f, "s1", "sdlg", sipMsg("SIP/2.0 202 Accepted", []string{
		"From: <sip:alice@10.0.0.9>;tag=sf1", "To: <sip:1000@10.0.0.1>;tag=st1", "Call-ID: sub-1",
		"CSeq: 1 SUBSCRIBE", "Contact: <sip:10.0.0.1:5060>", "Expires: 3600",
	}, ""))
	d := waitFor(t, dialogs, "dialog")
	if d.Method != "SUBSCRIBE" || d.SubscriptionCount() != 1 || d.Event() != "presence" {
		t.Fatalf("dialog %+v subs=%d", d, d.SubscriptionCount())
	}

	// Unsubscribe from the subscriber: 202, OnUnsubscribe.
	inDialog := []string{"From: <sip:alice@10.0.0.9>;tag=sf1", "To: <sip:1000@10.0.0.1>;tag=st1", "Call-ID: sub-1", "Event: presence"}
	s.sendNetwork("s2", "sdlg", sipMsg("SUBSCRIBE sip:10.0.0.1:5060 SIP/2.0", append(inDialog, "CSeq: 2 SUBSCRIBE", "Expires: 0"), ""))
	if r := s.recvType("sip"); !strings.HasPrefix(r.raw, "SIP/2.0 202") {
		t.Fatalf("expected 202 to unsubscribe:\n%s", r.raw)
	}
	waitFor(t, unsubscribed, "OnUnsubscribe")

	// Our final NOTIFY (via Destroy) ends the dialog (RFC 6665 §4.2.2).
	destroyed := make(chan error, 1)
	go func() { destroyed <- d.Destroy(context.Background(), nil) }()
	n := s.recvType("sip")
	if tok(n.tokens, 3) != "sdlg" || !strings.HasPrefix(n.raw, "NOTIFY ") ||
		!strings.Contains(n.raw, "Subscription-State: terminated") || !strings.Contains(n.raw, "Event: presence") {
		t.Fatalf("bad final NOTIFY %v:\n%s", n.tokens, n.raw)
	}
	s.ack(n, "s3", "sdlg", sipMsg("NOTIFY sip:alice@10.0.0.9:5060 SIP/2.0", append(inDialog, "CSeq: 1 NOTIFY"), ""))
	s.sendNetwork("s3", "sdlg", sipMsg("SIP/2.0 200 OK", append(inDialog, "CSeq: 1 NOTIFY"), ""))
	if err := waitFor(t, destroyed, "Destroy"); err != nil {
		t.Fatal(err)
	}
	if c.DialogCount() != 0 {
		t.Fatal("dialog not removed")
	}
}

func TestSubscribeUACEndsOnTerminatedNotify(t *testing.T) {
	s := newFakeServer(t)
	c := newTestClient(t, s)
	connect(t, c, s, 0)
	type result struct {
		d   *Dialog
		err error
	}
	done := make(chan result, 1)
	ended := make(chan string, 1)
	go func() {
		d, err := c.CreateUAC(context.Background(), "sip:bob@10.0.0.2", UACOptions{
			Method:  "SUBSCRIBE",
			Headers: Headers{"Event": "dialog;id=9", "Expires": "600", "Accept": "application/dialog-info+xml"},
			Setup:   func(d *Dialog) { d.OnDestroy(func(_ *Request, reason string) { ended <- reason }) },
		})
		done <- result{d, err}
	}()
	f := s.recvType("sip")
	if !strings.HasPrefix(f.raw, "SUBSCRIBE sip:bob@10.0.0.2 SIP/2.0") || strings.Contains(f.raw, "application/sdp") {
		t.Fatalf("bad SUBSCRIBE:\n%s", f.raw)
	}
	hdrs := []string{"From: <sip:me@10.0.0.1>;tag=mf", "To: <sip:bob@10.0.0.2>", "Call-ID: sub-u", "CSeq: 1 SUBSCRIBE", "Contact: <sip:me@10.0.0.1:5060>", "Event: dialog;id=9"}
	s.ack(f, "u1", "", sipMsg("SUBSCRIBE sip:bob@10.0.0.2 SIP/2.0", hdrs, ""))
	ok := []string{"From: <sip:me@10.0.0.1>;tag=mf", "To: <sip:bob@10.0.0.2>;tag=bt", "Call-ID: sub-u", "CSeq: 1 SUBSCRIBE", "Contact: <sip:bob@10.0.0.2:5060>", "Expires: 600"}
	s.sendNetwork("u1", "udlg", sipMsg("SIP/2.0 202 Accepted", ok, ""))

	r := waitFor(t, done, "CreateUAC")
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.d.Method != "SUBSCRIBE" || r.d.SubscriptionCount() != 1 {
		t.Fatalf("dialog %+v", r.d)
	}

	// A NOTIFY for the subscription keeps it; a terminated one ends the dialog.
	notify := func(txn, state string, cseq string) {
		s.sendNetwork(txn, "udlg", sipMsg("NOTIFY sip:me@10.0.0.1:5060 SIP/2.0", []string{
			"From: <sip:bob@10.0.0.2>;tag=bt", "To: <sip:me@10.0.0.1>;tag=mf", "Call-ID: sub-u",
			"CSeq: " + cseq + " NOTIFY", "Event: dialog;id=9", "Subscription-State: " + state,
		}, ""))
		if resp := s.recvType("sip"); !strings.HasPrefix(resp.raw, "SIP/2.0 200") {
			t.Fatalf("NOTIFY not answered 200:\n%s", resp.raw)
		}
	}
	notify("n1", "active;expires=600", "1")
	if r.d.SubscriptionCount() != 1 {
		t.Fatal("active NOTIFY must not end the subscription")
	}
	notify("n2", "terminated;reason=timeout", "2")
	waitFor(t, ended, "OnDestroy")
	select {
	case <-r.d.Done():
	case <-time.After(time.Second):
		t.Fatal("dialog not done")
	}
}

func TestSubscribeUACDestroyUnsubscribes(t *testing.T) {
	s := newFakeServer(t)
	c := newTestClient(t, s)
	connect(t, c, s, 0)
	done := make(chan *Dialog, 1)
	go func() {
		d, _ := c.CreateUAC(context.Background(), "sip:bob@10.0.0.2", UACOptions{Method: "SUBSCRIBE", Headers: Headers{"Event": "presence"}})
		done <- d
	}()
	f := s.recvType("sip")
	hdrs := []string{"From: <sip:me@10.0.0.1>;tag=mf", "To: <sip:bob@10.0.0.2>", "Call-ID: sub-d", "CSeq: 1 SUBSCRIBE", "Contact: <sip:me@10.0.0.1:5060>", "Event: presence"}
	s.ack(f, "d1", "", sipMsg("SUBSCRIBE sip:bob@10.0.0.2 SIP/2.0", hdrs, ""))
	s.sendNetwork("d1", "ddlg", sipMsg("SIP/2.0 200 OK", []string{"From: <sip:me@10.0.0.1>;tag=mf", "To: <sip:bob@10.0.0.2>;tag=bt", "Call-ID: sub-d", "CSeq: 1 SUBSCRIBE", "Contact: <sip:bob@10.0.0.2>"}, ""))
	d := waitFor(t, done, "dialog")

	errCh := make(chan error, 1)
	go func() { errCh <- d.Destroy(context.Background(), nil) }()
	u := s.recvType("sip")
	if !strings.HasPrefix(u.raw, "SUBSCRIBE ") || !strings.Contains(u.raw, "Expires: 0") || !strings.Contains(u.raw, "Event: presence") {
		t.Fatalf("subscriber must unsubscribe with Expires: 0:\n%s", u.raw)
	}
	s.ack(u, "d2", "ddlg", u.raw)
	s.sendNetwork("d2", "ddlg", sipMsg("SIP/2.0 202 Accepted", hdrs[:4], ""))
	if err := waitFor(t, errCh, "Destroy"); err != nil {
		t.Fatal(err)
	}
}

// TestListenMode: drachtio-server dials the application; the application
// authenticates, does not register routes, and handles requests.
func TestListenMode(t *testing.T) {
	c := New(Config{Secret: "secret", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	t.Cleanup(func() { _ = c.Close() })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	invites := make(chan *Request, 1)
	c.Handle("INVITE", func(req *Request, res *Response) {
		_ = res.Send(486, "", nil)
		invites <- req
	})
	go c.Serve(ln)

	nc, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeServer{t: t, conn: nc, fr: newFrameReader(nc)}
	t.Cleanup(func() { _ = nc.Close() })
	auth := s.recv()
	if tok(auth.tokens, 1) != "authenticate" {
		t.Fatalf("expected authenticate, got %v", auth.tokens)
	}
	s.send("response|" + auth.id + "|OK|udp/10.0.0.1:5060|v0.9.2|")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.WaitReady(ctx); err != nil {
		t.Fatalf("not ready: %v", err)
	}
	s.sendNetwork("l1", "", inviteFromNetwork("call-l"))
	// The first frame after authentication must be the response: listen mode
	// registers no routes.
	if r := s.recv(); tok(r.tokens, 1) != "sip" || !strings.HasPrefix(r.raw, "SIP/2.0 486") {
		t.Fatalf("expected 486 response, got %v:\n%s", r.tokens, r.raw)
	}
	req := waitFor(t, invites, "INVITE")

	c.EndSession(req)
	_ = nc.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := s.fr.next(); err == nil {
		t.Fatal("EndSession should close the connection")
	}
}

func TestTLSConnect(t *testing.T) {
	cert := selfSignedCert(t)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	s := &fakeServer{t: t, ln: ln}
	c := New(Config{
		Address: ln.Addr().String(),
		Secret:  "secret",
		TLS:     &tls.Config{InsecureSkipVerify: true}, // test certificate
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { _ = c.Close() })
	connect(t, c, s, 0)
}

func selfSignedCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "drachtio-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}
