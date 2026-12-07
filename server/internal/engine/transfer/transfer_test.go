package transfer

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

func TestParseReferTo(t *testing.T) {
	got, err := parseReferTo(`"Bob" <sip:1003@voice.test;transport=ws?Replaces=abc%40host%3Bto-tag%3D11%3Bfrom-tag%3D22&X=1>;method=INVITE`)
	if err != nil || got.user != "1003" || got.replaces == nil {
		t.Fatalf("got %+v err %v", got, err)
	}
	if r := *got.replaces; r.callID != "abc@host" || r.toTag != "11" || r.fromTag != "22" {
		t.Fatalf("replaces %+v", r)
	}
	if got, err := parseReferTo("sip:%2B14155550100@voice.test"); err != nil || got.user != "+14155550100" || got.replaces != nil {
		t.Fatalf("blind: %+v %v", got, err)
	}
	for _, bad := range []string{"", "<http://x>", "sip:@host", "<sip:1003@h?Replaces=abc%3Bto-tag%3D1>"} {
		if _, err := parseReferTo(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestReplacesMatches(t *testing.T) {
	d := &drachtio.Dialog{CallID: "c1", LocalTag: "a", RemoteTag: "b"}
	for _, r := range []replaces{{"c1", "a", "b"}, {"c1", "b", "a"}} {
		if !r.matches(d) {
			t.Errorf("%+v should match", r)
		}
	}
	for _, r := range []replaces{{"c2", "a", "b"}, {"c1", "a", "a"}} {
		if r.matches(d) {
			t.Errorf("%+v matched", r)
		}
	}
}

func TestFailure(t *testing.T) {
	if s, r := failure(&drachtio.SipError{Status: 486, Reason: "Busy Here"}); s != 486 || r != "Busy Here" {
		t.Fatal(s, r)
	}
	if s, _ := failure(context.Canceled); s != 503 {
		t.Fatal(s)
	}
}

func TestParkSlots(t *testing.T) {
	p := dialplan.New(nil, nil).WithPark(700, 3)
	cases := map[string]dialplan.Route{
		"700":  {Type: dialplan.Park, Target: ""},
		"703":  {Type: dialplan.Park, Target: "703"},
		"704":  {Type: dialplan.Internal, Target: "704"},
		"0701": {Type: dialplan.Internal, Target: "0701"},
	}
	for n, want := range cases {
		if got := p.Resolve(n); got.Type != want.Type || got.Target != want.Target {
			t.Errorf("%s: got %+v", n, got)
		}
	}
}

func TestParkClaim(t *testing.T) {
	addr := os.Getenv("ACD_TEST_VALKEY")
	if addr == "" {
		t.Skip("set ACD_TEST_VALKEY=host:port to run against Valkey")
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	ctx := context.Background()
	lot := 9000 + int(time.Now().UnixNano()%900)
	s := New(Deps{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	p := s.EnablePark(rdb, lot, 2, time.Minute, "")
	leg := func(uuid string) *Leg { return &Leg{EP: &mrf.Endpoint{UUID: uuid}} }
	first, second := strconv.Itoa(lot+1), strconv.Itoa(lot+2)
	t.Cleanup(func() { rdb.Del(ctx, ParkKey+first, ParkKey+second) })

	if got, err := p.claim(ctx, leg("u1"), "1001", ""); err != nil || got != first {
		t.Fatalf("first: %q %v", got, err)
	}
	if got, err := p.claim(ctx, leg("u2"), "1001", ""); err != nil || got != second {
		t.Fatalf("second: %q %v", got, err)
	}
	if _, err := p.claim(ctx, leg("u3"), "1001", ""); err == nil {
		t.Fatal("full lot accepted a call")
	}
	if _, err := p.claim(ctx, leg("u3"), "1001", first); err == nil {
		t.Fatal("taken slot accepted a call")
	}
	if p.take(first, "u2") {
		t.Fatal("took another call's slot")
	}
	if !p.take(first, "u1") || p.take(first, "u1") {
		t.Fatal("take not once")
	}
}
