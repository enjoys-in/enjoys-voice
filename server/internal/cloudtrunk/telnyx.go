package cloudtrunk

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

const telnyxAPI = "https://api.telnyx.com/v2"

// Telnyx uses Call Control and the Messaging API.
type Telnyx struct {
	APIKey       string
	ConnectionID string
	Sip          SIP
	base         string
	client       *http.Client
}

func NewTelnyx(apiKey, connectionID string, sip SIP) *Telnyx {
	return &Telnyx{APIKey: apiKey, ConnectionID: connectionID, Sip: sip, base: telnyxAPI, client: client}
}

func (t *Telnyx) Name() string { return "telnyx" }
func (t *Telnyx) SIP() SIP     { return t.Sip }

func (t *Telnyx) post(ctx context.Context, path string, body any, out any) error {
	r, err := jsonBody(body)
	if err != nil {
		return err
	}
	h := http.Header{"Authorization": {"Bearer " + t.APIKey}, "Content-Type": {"application/json"}}
	return call(ctx, t.client, "telnyx", http.MethodPost, t.base+path, h, r, out, func(m map[string]any) string {
		if errs, ok := m["errors"].([]any); ok && len(errs) > 0 {
			if e, ok := errs[0].(map[string]any); ok {
				return str(e, "detail")
			}
		}
		return ""
	})
}

func (t *Telnyx) Originate(ctx context.Context, c Call) (Result, error) {
	if c.From == "" {
		return Result{}, fmt.Errorf("telnyx: from: %w", ErrMissing)
	}
	if t.ConnectionID == "" {
		return Result{}, fmt.Errorf("telnyx: connection id: %w", ErrMissing)
	}
	body := map[string]any{"connection_id": t.ConnectionID, "to": c.To, "from": c.From}
	if c.AnswerURL != "" {
		body["webhook_url"] = c.AnswerURL
	}
	var out struct {
		Data struct {
			CallControlID string `json:"call_control_id"`
			CallSessionID string `json:"call_session_id"`
			State         string `json:"state"`
		} `json:"data"`
	}
	if err := t.post(ctx, "/calls", body, &out); err != nil {
		return Result{}, err
	}
	id := out.Data.CallControlID
	if id == "" {
		id = out.Data.CallSessionID
	}
	return Result{ID: id, Status: first(out.Data.State, "initiated")}, nil
}

func (t *Telnyx) SendSMS(ctx context.Context, to, from, text string) (Result, error) {
	if from == "" {
		return Result{}, fmt.Errorf("telnyx: from: %w", ErrMissing)
	}
	var out struct {
		Data struct {
			ID string `json:"id"`
			To []struct {
				Status string `json:"status"`
			} `json:"to"`
		} `json:"data"`
	}
	if err := t.post(ctx, "/messages", map[string]string{"from": from, "to": to, "text": text}, &out); err != nil {
		return Result{}, err
	}
	status := "queued"
	if len(out.Data.To) > 0 && out.Data.To[0].Status != "" {
		status = out.Data.To[0].Status
	}
	return Result{ID: out.Data.ID, Status: status}, nil
}

func (t *Telnyx) StartStream(ctx context.Context, callID string, s Stream) (Result, error) {
	body := map[string]any{"stream_url": s.WSURL, "stream_track": trackOf(s.Track)}
	if s.Bidirectional {
		body["stream_bidirectional_mode"] = "rtp"
		if s.ContentType != "" {
			body["stream_bidirectional_codec"] = s.ContentType
		}
	}
	var out struct {
		Data struct {
			Result string `json:"result"`
		} `json:"data"`
	}
	if err := t.post(ctx, "/calls/"+url.PathEscape(callID)+"/actions/streaming_start", body, &out); err != nil {
		return Result{}, err
	}
	return Result{ID: callID, Status: first(out.Data.Result, "streaming")}, nil
}

func first(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}
