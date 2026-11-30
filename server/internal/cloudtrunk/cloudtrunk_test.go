package cloudtrunk

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

type request struct {
	method, path string
	header       http.Header
	form         url.Values
	json         map[string]any
}

func fake(t *testing.T, status int, reply string) (*httptest.Server, *[]request) {
	var got []request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		req := request{method: r.Method, path: r.URL.Path, header: r.Header.Clone()}
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			_ = json.Unmarshal(b, &req.json)
		} else {
			req.form, _ = url.ParseQuery(string(b))
		}
		got = append(got, req)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func basic(h http.Header) (string, string) {
	r := &http.Request{Header: h}
	u, p, _ := r.BasicAuth()
	return u, p
}

func TestTwilio(t *testing.T) {
	srv, got := fake(t, http.StatusCreated, `{"sid":"CA1","status":"queued"}`)
	tw := NewTwilio("AC1", "secret", SIP{})
	tw.base = srv.URL
	ctx := context.Background()

	res, err := tw.Originate(ctx, Call{To: "+15551234567", From: "+15550000000", AnswerURL: "https://x/answer"})
	if err != nil || res.ID != "CA1" || res.Status != "queued" {
		t.Fatalf("%+v %v", res, err)
	}
	r := (*got)[0]
	if u, p := basic(r.header); u != "AC1" || p != "secret" || r.path != "/Accounts/AC1/Calls.json" || r.form.Get("Url") != "https://x/answer" {
		t.Fatalf("%+v", r)
	}
	if _, err := tw.StartStream(ctx, "CA1", Stream{WSURL: "wss://x/media", Track: Both, Parameters: map[string]string{"mode": "ai", "agentId": "4"}}); err != nil {
		t.Fatal(err)
	}
	r = (*got)[1]
	if r.path != "/Accounts/AC1/Calls/CA1/Streams.json" || r.form.Get("Track") != "both_tracks" ||
		r.form.Get("Parameter1.Name") != "agentId" || r.form.Get("Parameter2.Value") != "ai" {
		t.Fatalf("stream %+v", r.form)
	}
	if _, err := tw.StartStream(ctx, "CA1", Stream{WSURL: "wss://x", Bidirectional: true}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("two-way REST stream: %v", err)
	}
	if _, err := tw.Originate(ctx, Call{To: "+1", From: "+2"}); !errors.Is(err, ErrMissing) {
		t.Fatalf("no instructions: %v", err)
	}

	bad, _ := fake(t, http.StatusBadRequest, `{"code":21211,"message":"Invalid 'To' Phone Number"}`)
	tw.base = bad.URL
	var api *APIError
	if _, err := tw.SendSMS(ctx, "x", "+1", "hi"); !errors.As(err, &api) || api.Message != "Invalid 'To' Phone Number" {
		t.Fatalf("api error %v", err)
	}
}

func TestTelnyx(t *testing.T) {
	srv, got := fake(t, http.StatusOK, `{"data":{"call_control_id":"v3:abc","state":"bridging"}}`)
	tx := NewTelnyx("KEY1", "conn-1", SIP{})
	tx.base = srv.URL
	res, err := tx.Originate(context.Background(), Call{To: "+15551234567", From: "+15550000000", AnswerURL: "https://x/hook"})
	if err != nil || res.ID != "v3:abc" || res.Status != "bridging" {
		t.Fatalf("%+v %v", res, err)
	}
	r := (*got)[0]
	if r.header.Get("Authorization") != "Bearer KEY1" || r.path != "/calls" || r.json["connection_id"] != "conn-1" || r.json["webhook_url"] != "https://x/hook" {
		t.Fatalf("%+v", r)
	}
	_, _ = tx.StartStream(context.Background(), "v3:abc", Stream{WSURL: "wss://x", Bidirectional: true, ContentType: "PCMU"})
	r = (*got)[1]
	if r.path != "/calls/v3:abc/actions/streaming_start" || r.json["stream_bidirectional_mode"] != "rtp" || r.json["stream_bidirectional_codec"] != "PCMU" {
		t.Fatalf("stream %+v", r)
	}

	bad, _ := fake(t, http.StatusUnprocessableEntity, `{"errors":[{"detail":"Invalid connection id"}]}`)
	tx.base = bad.URL
	if _, err := tx.SendSMS(context.Background(), "+1", "+2", "hi"); err == nil || !strings.Contains(err.Error(), "Invalid connection id") {
		t.Fatalf("%v", err)
	}
}

func TestPlivo(t *testing.T) {
	srv, got := fake(t, http.StatusAccepted, `{"api_id":"a1","message":"call fired","request_uuid":"req-1","stream_id":"st-9"}`)
	pl := NewPlivo("MA1", "tok", SIP{})
	pl.base = srv.URL
	res, err := pl.Originate(context.Background(), Call{To: "+15551234567", From: "+15550000000", AnswerURL: "https://x/answer"})
	if err != nil || res.ID != "req-1" || res.Status != "call fired" {
		t.Fatalf("%+v %v", res, err)
	}
	r := (*got)[0]
	if u, p := basic(r.header); u != "MA1" || p != "tok" || r.path != "/MA1/Call/" || r.json["answer_method"] != "POST" {
		t.Fatalf("%+v", r)
	}
	res, _ = pl.StartStream(context.Background(), "uuid-1", Stream{WSURL: "wss://x", Parameters: map[string]string{"mode": "ai", "agentId": "4"}})
	r = (*got)[1]
	if res.ID != "st-9" || r.path != "/MA1/Call/uuid-1/Stream/" || r.json["extra_headers"] != "agentId=4,mode=ai" || r.json["audio_track"] != "inbound" {
		t.Fatalf("stream %+v %+v", res, r.json)
	}
}

func TestVonage(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	pemKey := strings.ReplaceAll(string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), "\n", `\n`)
	v, err := NewVonage("app-1", pemKey, "k", "s", SIP{})
	if err != nil {
		t.Fatal(err)
	}
	srv, got := fake(t, http.StatusCreated, `{"uuid":"call-uuid","status":"started"}`)
	v.voiceURL = srv.URL + "/v1/calls"

	res, err := v.Originate(context.Background(), Call{To: "+15551234567", From: "+15550000000", Instructions: `[{"action":"talk","text":"Hi"}]`})
	if err != nil || res.ID != "call-uuid" {
		t.Fatalf("%+v %v", res, err)
	}
	r := (*got)[0]
	tok := strings.TrimPrefix(r.header.Get("Authorization"), "Bearer ")
	claims := jwt.MapClaims{}
	if _, err := jwt.ParseWithClaims(tok, claims, func(*jwt.Token) (any, error) { return &key.PublicKey, nil },
		jwt.WithValidMethods([]string{"RS256"})); err != nil || claims["application_id"] != "app-1" || claims["jti"] == "" {
		t.Fatalf("jwt %v %v", claims, err)
	}
	if to := r.json["to"].([]any)[0].(map[string]any); to["number"] != "15551234567" || r.json["ncco"] == nil {
		t.Fatalf("body %+v", r.json)
	}
	if _, err := v.StartStream(context.Background(), "call-uuid", Stream{WSURL: "wss://x"}); err != nil {
		t.Fatal(err)
	}
	r = (*got)[1]
	if r.method != http.MethodPut || r.path != "/v1/calls/call-uuid" || r.json["action"] != "transfer" {
		t.Fatalf("stream %+v", r)
	}
	if _, err := v.Originate(context.Background(), Call{To: "1", From: "2", Instructions: "not json"}); err == nil {
		t.Fatal("NCCO must be a JSON array")
	}

	sms, _ := fake(t, http.StatusOK, `{"messages":[{"status":"0","message-id":"m-1"}]}`)
	v.smsURL = sms.URL
	if res, err := v.SendSMS(context.Background(), "+15551234567", "Enjoys", "hi"); err != nil || res.ID != "m-1" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := NewVonage("a", "not a key", "", "", SIP{}); err == nil {
		t.Fatal("a bad private key must fail at start")
	}
}
