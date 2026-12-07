package whatsapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSendSMS(t *testing.T) {
	var got sendRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/send" || r.Header.Get("x-api-key") != "k" {
			t.Errorf("path=%s key=%q", r.URL.Path, r.Header.Get("x-api-key"))
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"success":true,"message":"ok","result":{"type":"phone","total":1,"sentCount":1,"failedCount":0,"results":[{"to":"919876543210","ok":true}]}}`))
	}))
	defer srv.Close()

	if err := NewClient(srv.URL+"/", "k").SendSMS(context.Background(), "+919876543210", "hi"); err != nil {
		t.Fatal(err)
	}
	if got.Type != "phone" || got.To != "919876543210" || got.Text != "hi" {
		t.Fatalf("sent %+v", got)
	}
}

func TestSendSMSErrors(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
		want   string
	}{
		"no device": {409, `{"success":false,"message":"No connected device","result":{"code":"DEVICE_NOT_READY"}}`, "DEVICE_NOT_READY"},
		"not ok":    {202, `{"success":true,"result":{"failedCount":1,"results":[{"ok":false,"error":"not on whatsapp"}]}}`, "not on whatsapp"},
		"no body":   {502, ``, "502"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			err := NewClient(srv.URL, "k").SendSMS(context.Background(), "+919876543210", "hi")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestRelayNumber(t *testing.T) {
	for in, want := range map[string]string{
		"+919876543210":    "919876543210",
		"00919876543210":   "919876543210",
		"+91 98765-43210":  "919876543210",
		"+1 (415) 5550100": "14155550100",
	} {
		if got := relayNumber(in); got != want {
			t.Errorf("relayNumber(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDisabledWithoutKey(t *testing.T) {
	if NewClient("https://wa.enjoys.in", "").SMSEnabled() {
		t.Fatal("client without a key must be disabled")
	}
}
