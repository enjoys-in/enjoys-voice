package callback

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
)

type media struct{ destination, customer, callerID string }

func (m *media) Callback(_ context.Context, _ ivr.Call, destination, customer, callerID string) error {
	m.destination, m.customer, m.callerID = destination, customer, callerID
	return nil
}

type calls struct{ started, ended string }

func (c *calls) Start(_ context.Context, s store.CallStart, _ string) error {
	c.started = s.From + "->" + s.To + "/" + s.FromExt + "/" + s.Direction
	return nil
}
func (c *calls) End(_ context.Context, _, status string, _ time.Time) error {
	c.ended = status
	return nil
}

func handler(m *media, c *calls, accept bool) *Handler {
	return &Handler{
		Key: "k", TrunkEnabled: true, Media: m, Calls: c,
		Start: func(fn func(context.Context)) bool {
			if accept {
				fn(context.Background())
			}
			return accept
		},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func post(h *Handler, key, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/internal/callback", strings.NewReader(body))
	if key != "" {
		r.Header.Set("X-Internal-Key", key)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

const valid = `{"destination":"+1 (415) 555-0100","customerNumber":"+919876543210","callerId":"+15550001111","owner":"1001","keyId":7}`

func TestCallbackAccepted(t *testing.T) {
	m, c := &media{}, &calls{}
	w := post(handler(m, c, true), "k", valid)
	var out map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != http.StatusAccepted || out["callId"] == "" || out["status"] != "originating" {
		t.Fatalf("response %d %s", w.Code, w.Body)
	}
	if m.destination != "+14155550100" || m.customer != "+919876543210" || m.callerID != "+15550001111" {
		t.Fatalf("media %+v", m)
	}
	if c.started != "+14155550100->+919876543210/1001/outbound" || c.ended != "ended" {
		t.Fatalf("calls %+v", c)
	}
}

func TestCallbackRefusals(t *testing.T) {
	cases := []struct {
		name string
		h    *Handler
		key  string
		body string
		code int
	}{
		{"wrong key", handler(&media{}, &calls{}, true), "nope", valid, http.StatusUnauthorized},
		{"no key header", handler(&media{}, &calls{}, true), "", valid, http.StatusUnauthorized},
		{"bad body", handler(&media{}, &calls{}, true), "k", "{", http.StatusBadRequest},
		{"bad number", handler(&media{}, &calls{}, true), "k", `{"destination":"+14155550100","customerNumber":"12"}`, http.StatusBadRequest},
		{"draining", handler(&media{}, &calls{}, false), "k", valid, http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		if w := post(tc.h, tc.key, tc.body); w.Code != tc.code {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body)
		}
	}

	off := handler(&media{}, &calls{}, true)
	off.Key = ""
	if w := post(off, "", valid); w.Code != http.StatusServiceUnavailable {
		t.Errorf("not configured: %d", w.Code)
	}
	noTrunk := handler(&media{}, &calls{}, true)
	noTrunk.TrunkEnabled = false
	if w := post(noTrunk, "k", valid); w.Code != http.StatusServiceUnavailable {
		t.Errorf("no trunk: %d", w.Code)
	}
}
