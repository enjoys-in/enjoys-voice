package push

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type tokens struct {
	list    []Token
	removed []string
}

func (t *tokens) ForExtension(context.Context, string) ([]Token, error) { return t.list, nil }
func (t *tokens) Remove(_ context.Context, token string) error {
	t.removed = append(t.removed, token)
	return nil
}

func TestIncomingCall(t *testing.T) {
	var mu sync.Mutex
	var bodies []message
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m message
		_ = json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		bodies = append(bodies, m)
		mu.Unlock()
		switch m.Message.Token {
		case "gone":
			w.WriteHeader(http.StatusNotFound)
		case "stale":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"details":[{"errorCode":"UNREGISTERED"}]}}`)
		case "broken":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_, _ = io.WriteString(w, `{"name":"projects/p/messages/1"}`)
		}
	}))
	defer srv.Close()

	store := &tokens{list: []Token{
		{"phone", Android}, {"ipad", IOS}, {"voip", IOSVoIP}, {"gone", Android}, {"stale", IOS}, {"broken", Android},
	}}
	f := &FCM{client: srv.Client(), endpoint: srv.URL, tokens: store, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	sent, err := f.IncomingCall(context.Background(), "1002", IncomingCall{CallID: "c1", From: "1001", FromName: "Alice", To: "1002"})
	if err != nil || sent != 2 {
		t.Fatalf("sent %d %v", sent, err)
	}
	if strings.Join(store.removed, ",") != "gone,stale" {
		t.Fatalf("removed %v", store.removed)
	}
	if len(bodies) != 5 {
		t.Fatalf("ios_voip must not be sent to FCM: %d requests", len(bodies))
	}
	m := bodies[0].Message
	want := map[string]string{"type": "incoming_call", "callId": "c1", "from": "1001", "fromName": "Alice", "to": "1002"}
	for k, v := range want {
		if m.Data[k] != v {
			t.Errorf("data[%s] = %q", k, m.Data[k])
		}
	}
	if m.Android.Priority != "HIGH" || m.APNS.Headers["apns-priority"] != "10" || m.APNS.Payload.APS.ContentAvailable != 1 {
		t.Fatalf("delivery options %+v", m)
	}
}
