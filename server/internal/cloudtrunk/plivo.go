package cloudtrunk

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

const plivoAPI = "https://api.plivo.com/v1/Account"

// Plivo uses the Voice and Messaging REST APIs.
type Plivo struct {
	AuthID    string
	AuthToken string
	Sip       SIP
	base      string
	client    *http.Client
}

func NewPlivo(authID, authToken string, sip SIP) *Plivo {
	return &Plivo{AuthID: authID, AuthToken: authToken, Sip: sip, base: plivoAPI, client: client}
}

func (p *Plivo) Name() string { return "plivo" }
func (p *Plivo) SIP() SIP     { return p.Sip }

func (p *Plivo) post(ctx context.Context, path string, body any, out any) error {
	r, err := jsonBody(body)
	if err != nil {
		return err
	}
	c := *p.client
	c.Transport = basicAuth{p.AuthID, p.AuthToken, c.Transport}
	h := http.Header{"Content-Type": {"application/json"}}
	return call(ctx, &c, "plivo", http.MethodPost, p.base+"/"+url.PathEscape(p.AuthID)+path, h, r, out,
		func(m map[string]any) string { return str(m, "error") })
}

type plivoReply struct {
	APIID       string   `json:"api_id"`
	Message     string   `json:"message"`
	RequestUUID string   `json:"request_uuid"`
	MessageUUID []string `json:"message_uuid"`
	StreamID    string   `json:"stream_id"`
}

func (p *Plivo) Originate(ctx context.Context, c Call) (Result, error) {
	if c.From == "" {
		return Result{}, fmt.Errorf("plivo: from: %w", ErrMissing)
	}
	if c.AnswerURL == "" {
		return Result{}, fmt.Errorf("plivo: answer URL: %w", ErrMissing)
	}
	var out plivoReply
	err := p.post(ctx, "/Call/", map[string]string{"from": c.From, "to": c.To, "answer_url": c.AnswerURL, "answer_method": "POST"}, &out)
	if err != nil {
		return Result{}, err
	}
	return Result{ID: first(out.RequestUUID, out.APIID), Status: first(out.Message, "queued")}, nil
}

func (p *Plivo) SendSMS(ctx context.Context, to, from, text string) (Result, error) {
	if from == "" {
		return Result{}, fmt.Errorf("plivo: from: %w", ErrMissing)
	}
	var out plivoReply
	if err := p.post(ctx, "/Message/", map[string]string{"src": from, "dst": to, "text": text}, &out); err != nil {
		return Result{}, err
	}
	id := out.APIID
	if len(out.MessageUUID) > 0 {
		id = out.MessageUUID[0]
	}
	return Result{ID: id, Status: first(out.Message, "queued")}, nil
}

func (p *Plivo) StartStream(ctx context.Context, callID string, s Stream) (Result, error) {
	track := s.Track
	if track == "" || s.Bidirectional {
		track = Inbound
	}
	body := map[string]any{"service_url": s.WSURL, "bidirectional": s.Bidirectional, "audio_track": track, "keep_call_alive": true}
	if s.ContentType != "" {
		body["content_type"] = s.ContentType
	}
	if len(s.Parameters) > 0 {
		keys := make([]string, 0, len(s.Parameters))
		for k := range s.Parameters {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		pairs := make([]string, len(keys))
		for i, k := range keys {
			pairs[i] = k + "=" + s.Parameters[k]
		}
		body["extra_headers"] = strings.Join(pairs, ",")
	}
	var out plivoReply
	if err := p.post(ctx, "/Call/"+url.PathEscape(callID)+"/Stream/", body, &out); err != nil {
		return Result{}, err
	}
	return Result{ID: first(out.StreamID, callID), Status: first(out.Message, "streaming")}, nil
}
