package pstn

import "testing"

func TestTrunkURI(t *testing.T) {
	tr := Trunk{Host: "sip.carrier.net", Port: 5060, Prefix: "00"}
	if got := tr.URI("+919876543210"); got != "sip:00+919876543210@sip.carrier.net:5060" {
		t.Fatalf("got %s", got)
	}
	tr.Transport = "tcp"
	if got := tr.URI("+14155550100"); got != "sip:00+14155550100@sip.carrier.net:5060;transport=tcp" {
		t.Fatalf("got %s", got)
	}
	if got := (Trunk{Host: "h", Port: 5060}).URI("911"); got != "sip:911@h:5060" {
		t.Fatalf("emergency numbers go out as dialled: %s", got)
	}
}

func TestSanitize(t *testing.T) {
	ids := map[string]string{"+1 (415) 555-0100": "+14155550100", "12345": "", "+1+2345678": "", "evil>;x=1": ""}
	for in, want := range ids {
		if got := sanitizeCallerID(in); got != want {
			t.Errorf("caller id %q: got %q", in, got)
		}
	}
	if got := sanitizeUser("bob<sip:x>@evil"); got != "bobsipxevil" {
		t.Errorf("user: %q", got)
	}
}
