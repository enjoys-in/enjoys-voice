package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Meetings resolves a meeting ID to a SIP target through a flow-configured
// API that answers {"success": true, "result": "<target>"}.
type Meetings struct {
	client  *http.Client
	timeout time.Duration
}

func NewMeetings(p Policy) *Meetings {
	return &Meetings{client: newClient(p), timeout: p.Timeout}
}

func (m *Meetings) Lookup(ctx context.Context, rawURL, method string) (string, error) {
	u, err := parseURL(rawURL)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, timeoutFor(0, m.timeout))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, strings.ToUpper(method), u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	res, err := m.client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return "", fmt.Errorf("HTTP %d", res.StatusCode)
	}
	b, err := readLimited(res.Body)
	if err != nil {
		return "", err
	}
	var out struct {
		Success bool `json:"success"`
		Result  any  `json:"result"`
	}
	if err := json.Unmarshal(b, &out); err != nil || !out.Success || out.Result == nil {
		return "", nil
	}
	return fmt.Sprint(out.Result), nil
}
