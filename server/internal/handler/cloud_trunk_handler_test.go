package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/enjoys-in/enjoys-voice/api/internal/cloudtrunk"
)

type fakeTrunk struct {
	err  error
	call cloudtrunk.Call
}

func (f *fakeTrunk) Name() string { return "twilio" }
func (f *fakeTrunk) SIP() cloudtrunk.SIP {
	return cloudtrunk.SIP{Host: "x.pstn.twilio.com", Port: 5060, Transport: "udp", Password: "hidden", CallerID: "+15550000000"}
}
func (f *fakeTrunk) Originate(_ context.Context, c cloudtrunk.Call) (cloudtrunk.Result, error) {
	f.call = c
	return cloudtrunk.Result{ID: "CA1", Status: "queued"}, f.err
}
func (f *fakeTrunk) SendSMS(context.Context, string, string, string) (cloudtrunk.Result, error) {
	return cloudtrunk.Result{}, f.err
}
func (f *fakeTrunk) StartStream(context.Context, string, cloudtrunk.Stream) (cloudtrunk.Result, error) {
	return cloudtrunk.Result{ID: "MZ1"}, f.err
}

func TestCloudTrunkHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tw := &fakeTrunk{}
	h := NewCloudTrunkHandler(map[string]cloudtrunk.Provider{"twilio": tw})
	r := gin.New()
	r.GET("/cloud-trunks", h.List)
	r.POST("/cloud-trunks/:provider/originate", h.Originate)
	r.POST("/cloud-trunks/:provider/stream", h.Stream)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}

	w := do(http.MethodGet, "/cloud-trunks", "")
	var list struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list.Data) != 4 || list.Data[0]["enabled"] != true || list.Data[1]["enabled"] != false {
		t.Fatalf("list %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), "hidden") {
		t.Fatal("the SIP password must never be returned")
	}

	if w := do(http.MethodPost, "/cloud-trunks/telnyx/originate", `{"to":"+1"}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled provider: %d", w.Code)
	}
	if w := do(http.MethodPost, "/cloud-trunks/twilio/originate", `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("missing to: %d", w.Code)
	}
	if w := do(http.MethodPost, "/cloud-trunks/twilio/originate", `{"to":"+15551234567","answerUrl":"https://x"}`); w.Code != http.StatusCreated || tw.call.From != "+15550000000" {
		t.Fatalf("originate %d, from %q", w.Code, tw.call.From)
	}
	if w := do(http.MethodPost, "/cloud-trunks/twilio/stream", `{"callId":"CA1","wsUrl":"ws://insecure"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("insecure stream url: %d", w.Code)
	}
	tw.err = &cloudtrunk.APIError{Provider: "twilio", Status: 400, Message: "bad number"}
	if w := do(http.MethodPost, "/cloud-trunks/twilio/originate", `{"to":"x","answerUrl":"https://x"}`); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "bad number") {
		t.Fatalf("provider refusal: %d %s", w.Code, w.Body.String())
	}
}
