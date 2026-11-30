package drachtio

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/internal/uid"
)

// fakeServer speaks drachtio-server's side of the wire protocol for tests.
type fakeServer struct {
	t    *testing.T
	ln   net.Listener
	conn net.Conn
	fr   *frameReader
}

// frame is one message received from the client.
type frame struct {
	id     string
	tokens []string // tokens[0] is the msgId
	raw    string
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return &fakeServer{t: t, ln: ln}
}

func (s *fakeServer) addr() string { return s.ln.Addr().String() }

func (s *fakeServer) accept() {
	s.t.Helper()
	conn, err := s.ln.Accept()
	if err != nil {
		s.t.Fatal(err)
	}
	s.conn = conn
	s.fr = newFrameReader(conn)
	s.t.Cleanup(func() { _ = conn.Close() })
}

func (s *fakeServer) recv() frame {
	s.t.Helper()
	_ = s.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	body, err := s.fr.next()
	if err != nil {
		s.t.Fatalf("fake server: read: %v", err)
	}
	t, raw := splitMessage(body)
	return frame{id: t[0], tokens: t, raw: raw}
}

// recvType reads frames until one of the given type (skipping e.g. routes).
func (s *fakeServer) recvType(kind string) frame {
	s.t.Helper()
	for {
		f := s.recv()
		if tok(f.tokens, 1) == kind {
			return f
		}
	}
}

func (s *fakeServer) send(payload string) {
	s.t.Helper()
	if _, err := s.conn.Write(encodeFrame(uid.New(), payload)); err != nil {
		s.t.Fatalf("fake server: write: %v", err)
	}
}

// handshake completes authentication and returns the routes registered.
func (s *fakeServer) handshake(routes int) []string {
	s.t.Helper()
	s.accept()
	auth := s.recv()
	if tok(auth.tokens, 1) != "authenticate" || tok(auth.tokens, 2) != "secret" {
		s.t.Fatalf("expected authenticate|secret, got %v", auth.tokens)
	}
	s.send(fmt.Sprintf("response|%s|OK|udp/10.0.0.1:5060|v0.9.2|", auth.id))
	var got []string
	for i := 0; i < routes; i++ {
		r := s.recv()
		if tok(r.tokens, 1) != "route" {
			s.t.Fatalf("expected route, got %v", r.tokens)
		}
		got = append(got, tok(r.tokens, 2))
	}
	return got
}

// sendNetwork delivers a SIP message from the network.
func (s *fakeServer) sendNetwork(txn, dialog, raw string) {
	s.send(fmt.Sprintf("sip|network|%d|udp|10.0.0.9|5060|12:00:00.000|%s|%s\r\n%s", len(raw), txn, dialog, raw))
}

// ack acknowledges a client frame as sent, echoing the full message.
func (s *fakeServer) ack(f frame, txn, dialog, sent string) {
	s.send(fmt.Sprintf("response|%s|OK|application|%d|udp|10.0.0.9|5060|12:00:00.000|%s|%s\r\n%s",
		f.id, len(sent), txn, dialog, sent))
}

// sipMsg joins header lines into a SIP message with a correct Content-Length.
func sipMsg(start string, headers []string, body string) string {
	var b strings.Builder
	b.WriteString(start + "\r\n")
	for _, h := range headers {
		b.WriteString(h + "\r\n")
	}
	fmt.Fprintf(&b, "Content-Length: %d\r\n\r\n%s", len(body), body)
	return b.String()
}

const testSDP = "v=0\r\no=- 1 1 IN IP4 10.0.0.9\r\ns=-\r\nc=IN IP4 10.0.0.9\r\nt=0 0\r\nm=audio 4000 RTP/AVP 0\r\na=sendrecv\r\n"

func inviteFromNetwork(callID string) string {
	return sipMsg("INVITE sip:1000@10.0.0.1 SIP/2.0", []string{
		"Via: SIP/2.0/UDP 10.0.0.9:5060;branch=z9hG4bKa1",
		`From: "Alice" <sip:alice@10.0.0.9>;tag=from1`,
		"To: <sip:1000@10.0.0.1>",
		"Call-ID: " + callID,
		"CSeq: 1 INVITE",
		"Contact: <sip:alice@10.0.0.9:5060>",
		"Content-Type: application/sdp",
	}, testSDP)
}

func waitFor[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}
