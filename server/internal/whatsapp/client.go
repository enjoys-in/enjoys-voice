// Package whatsapp sends text messages through the Enjoys WA relay
// (POST /api/v1/send, see https://wa.enjoys.in/openapi.json).
package whatsapp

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

type Client struct {
	base string
	key  string
	http *http.Client
}

// NewClient builds a relay client; an empty apiKey yields one whose
// SMSEnabled reports false.
func NewClient(baseURL, apiKey string) *Client {
	return &Client{
		base: strings.TrimRight(baseURL, "/"),
		key:  apiKey,
		http: &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *Client) SMSEnabled() bool { return c != nil && c.key != "" && c.base != "" }

// relayNumber is the form the relay wants: digits with the country code and
// no "+" or leading zeros (+91 98765-43210 → 919876543210).
func relayNumber(e164 string) string {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, e164)
	return strings.TrimLeft(digits, "0")
}

type sendRequest struct {
	Type string `json:"type"`
	To   string `json:"to"`
	Text string `json:"text"`
}

type sendResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Result  struct {
		Code        string `json:"code"`
		FailedCount int    `json:"failedCount"`
		Results     []struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"results"`
	} `json:"result"`
}

// SendSMS sends body as a WhatsApp text to an E.164 number. The name matches
// the SMS senders so the relay slots into the same delivery chain.
func (c *Client) SendSMS(ctx context.Context, to, body string) error {
	if !c.SMSEnabled() {
		return errors.New("whatsapp: not configured")
	}
	payload, err := json.Marshal(sendRequest{Type: "phone", To: relayNumber(to), Text: body})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/send", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("x-api-key", c.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("whatsapp: %w", err)
	}
	defer resp.Body.Close()

	var out sendResponse
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !out.Success {
		msg := out.Message
		if msg == "" {
			msg = resp.Status
		}
		if out.Result.Code != "" {
			msg = out.Result.Code + ": " + msg
		}
		return fmt.Errorf("whatsapp %d: %s", resp.StatusCode, msg)
	}
	for _, r := range out.Result.Results {
		if !r.OK {
			return fmt.Errorf("whatsapp: not delivered: %s", r.Error)
		}
	}
	if out.Result.FailedCount > 0 {
		return errors.New("whatsapp: not delivered")
	}
	return nil
}
