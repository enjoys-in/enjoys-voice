// Package cloudtrunk drives cloud PSTN providers (Twilio, Telnyx, Plivo,
// Vonage) through their REST APIs: placing calls, sending texts and
// starting media streams on live calls.
package cloudtrunk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	httpTimeout = 15 * time.Second
	bodyLimit   = 1 << 20
)

// Tracks a media stream can carry.
const (
	Inbound  = "inbound"
	Outbound = "outbound"
	Both     = "both"
)

type Call struct {
	To   string
	From string
	// AnswerURL serves the call's instructions; Instructions are inline
	// instead (TwiML for Twilio, an NCCO JSON array for Vonage).
	AnswerURL    string
	Instructions string
}

type Stream struct {
	WSURL         string
	Track         string
	Name          string
	Bidirectional bool
	ContentType   string
	Parameters    map[string]string
}

type Result struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// SIP is where the provider terminates calls the engine sends it.
type SIP struct {
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Transport string `json:"transport"`
	Username  string `json:"-"`
	Password  string `json:"-"`
	CallerID  string `json:"callerId,omitempty"`
}

type Provider interface {
	Name() string
	SIP() SIP
	Originate(ctx context.Context, c Call) (Result, error)
	SendSMS(ctx context.Context, to, from, text string) (Result, error)
	StartStream(ctx context.Context, callID string, s Stream) (Result, error)
}

var (
	ErrUnsupported = errors.New("not supported by this provider")
	ErrMissing     = errors.New("missing")
)

// APIError is a provider's refusal.
type APIError struct {
	Provider string
	Status   int
	Message  string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s API %d: %s", e.Provider, e.Status, e.Message)
}

var client = &http.Client{Timeout: httpTimeout}

// call sends a request and decodes a JSON reply into out; message pulls
// the provider's error text from a failed reply.
func call(ctx context.Context, c *http.Client, provider, method, url string, header http.Header, body io.Reader, out any, message func(map[string]any) string) error {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, bodyLimit))
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		msg := ""
		if m != nil && message != nil {
			msg = message(m)
		}
		if msg == "" {
			msg = strings.TrimSpace(string(raw[:min(len(raw), 200)]))
		}
		return &APIError{Provider: provider, Status: res.StatusCode, Message: msg}
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func jsonBody(v any) (io.Reader, error) {
	b, err := json.Marshal(v)
	return bytes.NewReader(b), err
}

func str(m map[string]any, keys ...string) string {
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = mm[k]
	}
	switch v := cur.(type) {
	case string:
		return v
	case []any:
		if len(v) > 0 {
			if s, ok := v[0].(string); ok {
				return s
			}
		}
	}
	return ""
}

func trackOf(t string) string {
	switch t {
	case Outbound:
		return "outbound_track"
	case Both:
		return "both_tracks"
	}
	return "inbound_track"
}
