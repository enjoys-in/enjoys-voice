package sdp

import (
	"strings"
	"testing"
)

const offer = "v=0\r\no=- 100 2 IN IP4 10.0.0.1\r\ns=-\r\nc=IN IP4 10.0.0.1\r\nt=0 0\r\na=sendrecv\r\n" +
	"m=audio 4000 RTP/AVP 0 8 101 111\r\na=rtpmap:101 telephone-event/8000\r\na=rtpmap:111 opus/48000/2\r\n"

func TestOrigin(t *testing.T) {
	id, ver, ok := Origin(offer)
	if !ok || id != "100" || ver != "2" {
		t.Fatalf("Origin = %q %q %v", id, ver, ok)
	}
	if RedactOrigin(offer) == offer || !strings.Contains(RedactOrigin(offer), "o=REDACTED\r\n") {
		t.Fatal("origin not redacted")
	}
}

func TestSetMediaDirection(t *testing.T) {
	got := SetMediaDirection(offer, SendOnly)
	if strings.Contains(got, "a=sendrecv") {
		t.Fatal("session-level direction must be removed")
	}
	if !strings.HasSuffix(got, "a=rtpmap:111 opus/48000/2\r\na=sendonly\r\n") {
		t.Fatalf("media direction not appended:\n%s", got)
	}
	// Idempotent, and replaces rather than duplicates.
	if again := SetMediaDirection(got, SendOnly); again != got {
		t.Fatalf("not idempotent:\n%s", again)
	}
	if back := SetMediaDirection(got, SendRecv); strings.Count(back, "a=sendrecv") != 1 || strings.Contains(back, "sendonly") {
		t.Fatalf("bad replacement:\n%s", back)
	}
}

func TestSetSessionDirection(t *testing.T) {
	got := SetSessionDirection(offer, RecvOnly)
	if !strings.Contains(got, "t=0 0\r\na=recvonly\r\nm=audio") || strings.Contains(got, "sendrecv") {
		t.Fatalf("bad session direction:\n%s", got)
	}
}

func TestHasSecureAudio(t *testing.T) {
	if HasSecureAudio(offer) {
		t.Fatal("RTP/AVP is not secure")
	}
	for _, proto := range []string{"RTP/SAVP", "RTP/SAVPF", "UDP/TLS/RTP/SAVPF"} {
		if !HasSecureAudio(strings.Replace(offer, "RTP/AVP", proto, 1)) {
			t.Fatalf("%s should be secure", proto)
		}
	}
}

func TestPreferCodecs(t *testing.T) {
	got := PreferCodecs(offer, []string{"opus", "pcma"})
	if !strings.Contains(got, "m=audio 4000 RTP/AVP 111 8 0 101\r\n") {
		t.Fatalf("bad order:\n%s", got)
	}
	if PreferCodecs(offer, nil) != offer {
		t.Fatal("no codecs must be a no-op")
	}
}

func TestBlackHoleAnswer(t *testing.T) {
	offer := "v=0\r\no=- 1 1 IN IP4 10.0.0.1\r\ns=-\r\nc=IN IP4 10.0.0.1\r\nt=0 0\r\n" +
		"m=audio 4000 RTP/AVP 0\r\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:KEY\r\na=sendrecv\r\n" +
		"m=audio 4002 RTP/SAVP 0\r\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:KEY2\r\n"
	got := BlackHoleAnswer(offer)
	if strings.Contains(got, "inline:KEY\r\n") {
		t.Fatalf("SDES key on RTP/AVP must be declined:\n%s", got)
	}
	if !strings.Contains(got, "inline:KEY2") {
		t.Fatalf("SAVP stream keeps its crypto line:\n%s", got)
	}
	if !strings.Contains(got, "t=0 0\r\na=recvonly\r\nm=audio") {
		t.Fatalf("answer must be recvonly:\n%s", got)
	}
}
