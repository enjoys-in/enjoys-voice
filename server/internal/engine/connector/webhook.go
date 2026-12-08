package connector

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
)

type webhookConfig struct {
	URL     string            `json:"url"`
	Method  string            `json:"method"`
	Headers map[string]string `json:"headers"`
	Secret  string            `json:"secret"`
}

// Webhook calls a connector's endpoint. Body methods send JSON, signed as
// X-Webhook-Signature: sha256=<hex> when a secret is set; GET, HEAD and
// DELETE send the payload's scalar fields as query parameters.
type Webhook struct {
	client  *http.Client
	timeout time.Duration
}

func NewWebhook(p Policy) *Webhook {
	return &Webhook{client: newClient(p), timeout: p.Timeout}
}

func (w *Webhook) Kind() string { return "webhook" }

func (w *Webhook) Send(ctx context.Context, raw json.RawMessage, payload any) (any, error) {
	req, ok := payload.(ivr.WebhookRequest)
	if !ok {
		return nil, errors.New("webhook: unexpected payload")
	}
	var cfg webhookConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("webhook: bad config: %w", err)
	}
	u, err := parseURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	method := strings.ToUpper(cfg.Method)
	if method == "" {
		method = http.MethodPost
	}

	var body io.Reader
	var encoded []byte
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodDelete:
		q := u.Query()
		for k, v := range req.Body {
			switch v.(type) {
			case map[string]any, []any, nil:
			default:
				q.Set(k, fmt.Sprint(v))
			}
		}
		u.RawQuery = q.Encode()
	default:
		if encoded, err = json.Marshal(req.Body); err != nil {
			return nil, err
		}
		body = bytes.NewReader(encoded)
	}

	ctx, cancel := context.WithTimeout(ctx, timeoutFor(time.Duration(req.TimeoutMs)*time.Millisecond, w.timeout))
	defer cancel()
	hr, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	hr.Header.Set("User-Agent", "EnjoysVoice-IVR/1")
	hr.Header.Set("Accept", "application/json")
	for k, v := range cfg.Headers {
		hr.Header.Set(k, v)
	}
	if encoded != nil {
		hr.Header.Set("Content-Type", "application/json")
		if cfg.Secret != "" {
			mac := hmac.New(sha256.New, []byte(cfg.Secret))
			mac.Write(encoded)
			hr.Header.Set("X-Webhook-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		}
	}

	res, err := w.client.Do(hr)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	text, err := readLimited(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return ivr.WebhookResponse{Status: res.StatusCode, Data: parseBody(text)}, nil
}

func parseBody(b []byte) any {
	var v any
	if json.Unmarshal(b, &v) == nil {
		return v
	}
	return string(b)
}
