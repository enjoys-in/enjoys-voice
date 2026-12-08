package media

import (
	"context"
	"errors"
	"testing"

	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

func TestRelayOffer(t *testing.T) {
	answer := func(a string, err error) OfferFunc {
		return func(context.Context, string) (string, error) { return a, err }
	}
	cases := []struct {
		name   string
		offer  string
		send   OfferFunc
		status int
		body   string
	}{
		{"hold is passed to the other side", "v=0 a=sendonly", answer("v=0 a=recvonly", nil), 200, "v=0 a=recvonly"},
		{"offerless re-INVITE keeps our SDP", "", answer("", errors.New("unused")), 200, "current"},
		{"other side renegotiating: retry", "v=0", answer("", &drachtio.SipError{Status: 491}), 491, ""},
		{"other side rejects", "v=0", answer("", &drachtio.SipError{Status: 488}), 488, ""},
		{"other side gone", "v=0", answer("", errors.New("dialog ended")), 488, ""},
		{"empty answer", "v=0", answer("", nil), 488, ""},
	}
	for _, tc := range cases {
		status, body := RelayOffer(context.Background(), tc.offer, "current", tc.send)
		if status != tc.status || body != tc.body {
			t.Errorf("%s: got %d %q", tc.name, status, body)
		}
	}
}
