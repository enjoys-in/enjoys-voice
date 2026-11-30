package dialplan

import "testing"

func TestResolve(t *testing.T) {
	p := New([]string{"911", "112"}, nil)
	cases := []struct {
		dialed string
		want   Route
	}{
		{"911", Route{Type: Emergency, Target: "911", Normalized: "911"}},
		{"confSales1", Route{Type: Conference, Target: "sales1", Normalized: "conf-sales1"}},
		{"QUEUEsupport", Route{Type: Queue, Target: "support", Normalized: "queue-support"}},
		{"5000", Route{Type: IVR, Target: "5000", Normalized: "5000"}},
		{"18001234567", Route{Type: IVR, Target: "18001234567", Normalized: "18001234567"}},
		{"1001", Route{Type: Internal, Target: "1001", Normalized: "1001"}},
		{"1234567", Route{Type: Internal, Target: "1234567", Normalized: "1234567"}},
		{"98765 43210", Route{Type: External, Target: "+919876543210", Normalized: "+919876543210"}},
		{"(415) 555-0100", Route{Type: External, Target: "+14155550100", Normalized: "+14155550100"}},
		{"+447911123456", Route{Type: External, Target: "+447911123456", Normalized: "+447911123456"}},
		{"442071234567", Route{Type: External, Target: "+442071234567", Normalized: "+442071234567"}},
		{"alice", Route{Type: Internal, Target: "alice", Normalized: "alice"}},
	}
	for _, c := range cases {
		c.want.Original = c.dialed
		if got := p.Resolve(c.dialed); got != c.want {
			t.Errorf("%q: got %+v want %+v", c.dialed, got, c.want)
		}
	}
}

func TestPeers(t *testing.T) {
	peers := ParsePeers(" sip.Example.com|port=5080|transport=tcp|user=u|password=p ; bad=1 ; ;other.net|port=99999|transport=ws")
	if len(peers) != 2 {
		t.Fatalf("peers %+v", peers)
	}
	if want := (Peer{Host: "sip.example.com", Port: 5080, Transport: "tcp", Username: "u", Password: "p"}); peers[0] != want {
		t.Fatalf("got %+v", peers[0])
	}
	if peers[1] != (Peer{Host: "other.net"}) {
		t.Fatalf("invalid options must be dropped: %+v", peers[1])
	}

	p := New(nil, peers)
	r, ok := p.ResolvePeer("bob", "SIP.EXAMPLE.COM", "sip:bob@SIP.EXAMPLE.COM")
	if !ok || r.Type != SipURI || r.Target != "bob@sip.example.com" || r.Normalized != "sip:bob@sip.example.com" {
		t.Fatalf("got %+v %v", r, ok)
	}
	if _, ok := p.ResolvePeer("bob", "evil.com", ""); ok {
		t.Fatal("unknown host must not resolve")
	}
}
