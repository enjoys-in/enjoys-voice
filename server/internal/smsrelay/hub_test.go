package smsrelay

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func dial(t *testing.T, srv *httptest.Server, token string) (*websocket.Conn, error) {
	t.Helper()
	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	c, _, err := websocket.Dial(context.Background(), url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	return c, err
}

func waitConnected(t *testing.T, h *Hub, want bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for h.SMSEnabled() != want {
		if time.Now().After(deadline) {
			t.Fatalf("SMSEnabled never became %v", want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestHubRoundTrip(t *testing.T) {
	h := NewHub("secret", 2*time.Second)
	srv := httptest.NewServer(http.HandlerFunc(h.Serve))
	defer srv.Close()

	if _, err := dial(t, srv, "wrong"); err == nil {
		t.Fatal("bad token should be rejected")
	}
	if err := h.SendSMS(context.Background(), "+919876543210", "hi"); !errors.Is(err, ErrOffline) {
		t.Fatalf("got %v, want ErrOffline", err)
	}

	c, err := dial(t, srv, "secret")
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	waitConnected(t, h, true)

	go func() {
		for {
			var j job
			if err := wsjson.Read(context.Background(), c, &j); err != nil {
				return
			}
			_ = wsjson.Write(context.Background(), c, result{
				Type: "result", ID: j.ID, OK: j.To == "+919876543210", Error: "radio off",
			})
		}
	}()

	if err := h.SendSMS(context.Background(), "+919876543210", "123456"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if err := h.SendSMS(context.Background(), "+919999999999", "123456"); err == nil {
		t.Fatal("device failure should surface as an error")
	}

	_ = c.Close(websocket.StatusNormalClosure, "")
	waitConnected(t, h, false)
}
