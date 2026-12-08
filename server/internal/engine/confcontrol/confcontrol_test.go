package confcontrol

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

func TestCommand(t *testing.T) {
	h := &Handler{RecordingsDir: "/rec", now: func() time.Time { return time.UnixMilli(1700000000000) }}
	cases := []struct {
		in   Request
		args string
		file string
	}{
		{Request{Room: "123456", Action: "mute", Member: "12"}, "mute 12", ""},
		{Request{Room: "123456", Action: "undeaf", Member: "7"}, "undeaf 7", ""},
		{Request{Room: "123456", Action: "hup", Member: "7"}, "hup 7", ""},
		{Request{Room: "123456", Action: "hup_all"}, "hup all", ""},
		{Request{Room: "sales1", Action: "lock"}, "lock", ""},
		{Request{Room: "123456", Action: "record_start"}, "recording start /rec/conference/123456/1700000000000.wav", "/rec/conference/123456/1700000000000.wav"},
		{Request{Room: "123456", Action: "record_stop", File: "/rec/conference/123456/1.wav"}, "recording stop /rec/conference/123456/1.wav", "/rec/conference/123456/1.wav"},
	}
	for _, c := range cases {
		args, file, err := h.command(c.in)
		if err != nil || args != c.args || file != c.file {
			t.Errorf("%+v: %q %q %v", c.in, args, file, err)
		}
	}

	bad := []Request{
		{Room: "123456", Action: "mute"},
		{Room: "123456", Action: "mute", Member: "12; hup all"},
		{Room: "../x", Action: "lock"},
		{Room: "123456\nbgapi", Action: "lock"},
		{Room: "123456", Action: "dial", Member: "1"},
		{Room: "123456", Action: "record_stop", File: "/etc/passwd"},
		{Room: "123456", Action: "record_stop", File: "/rec/conference/999999/1.wav"},
		{Room: "123456", Action: "record_stop", File: "/rec/conference/123456/../../x.wav"},
	}
	for _, in := range bad {
		if args, _, err := h.command(in); err == nil {
			t.Errorf("%+v accepted as %q", in, args)
		}
	}
}

func TestHTTPGuards(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	noMedia := func() *mrf.MediaServer { return nil }
	cases := []struct {
		h    *Handler
		key  string
		body string
		code int
	}{
		{&Handler{Media: noMedia, Log: log}, "k", `{}`, http.StatusServiceUnavailable},
		{&Handler{Key: "k", Media: noMedia, Log: log}, "x", `{"room":"123456","action":"lock"}`, http.StatusUnauthorized},
		{&Handler{Key: "k", Media: noMedia, Log: log}, "k", `{"room":"123456","action":"dial"}`, http.StatusBadRequest},
		{&Handler{Key: "k", Media: noMedia, Log: log}, "k", `{"room":"123456","action":"lock"}`, http.StatusServiceUnavailable},
	}
	for i, c := range cases {
		r := httptest.NewRequest(http.MethodPost, "/internal/conference", strings.NewReader(c.body))
		r.Header.Set("X-Internal-Key", c.key)
		w := httptest.NewRecorder()
		c.h.ServeHTTP(w, r)
		if w.Code != c.code {
			t.Errorf("case %d: %d %s", i, w.Code, w.Body)
		}
	}
}

type fakeDialer struct{ got string }

func (f *fakeDialer) DialOut(_ context.Context, room, number, payer string) error {
	f.got = room + " " + number + " " + payer
	return nil
}

func TestDial(t *testing.T) {
	d := &fakeDialer{}
	h := &Handler{Key: "k", Dialer: d, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	post := func(body string) int {
		req := httptest.NewRequest(http.MethodPost, "/internal/conference", strings.NewReader(body))
		req.Header.Set("X-Internal-Key", "k")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	if code := post(`{"room":"123456","action":"dial","number":"+15550001111","by":"1001"}`); code != http.StatusOK || d.got != "123456 +15550001111 1001" {
		t.Fatalf("dial: %d %q", code, d.got)
	}
	for _, bad := range []string{
		`{"room":"123456","action":"dial","number":"555; hup","by":"1001"}`,
		`{"room":"123456","action":"dial","number":"+15550001111","by":""}`,
	} {
		if code := post(bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, code)
		}
	}
}
