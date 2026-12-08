package ivr

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
)

func emailNode(ctx context.Context, n *Node, s *State) Outcome {
	d := decode[struct {
		ConnectorID flexString `json:"connectorId"`
		To          string     `json:"to"`
		Subject     string     `json:"subject"`
		Body        string     `json:"body"`
	}](n)
	if s.Services.Connectors != nil {
		s.Services.Connectors.Run(ctx, string(d.ConnectorID), "email", map[string]string{
			"to":      s.Render(d.To),
			"subject": s.Render(d.Subject),
			"body":    s.Render(d.Body),
		}, s.Call.ID)
	}
	return next(s.Next(n.ID, ""))
}

type assignment struct {
	Variable string `json:"variable"`
	Path     string `json:"path"`
}

func webhookNode(ctx context.Context, n *Node, s *State) Outcome {
	d := decode[struct {
		ConnectorID flexString   `json:"connectorId"`
		Body        string       `json:"body"`
		TimeoutMs   int          `json:"timeoutMs"`
		Assign      []assignment `json:"assign"`
	}](n)
	failure := next(s.Next(n.ID, "failure"))
	if s.Services.Connectors == nil {
		return failure
	}
	body := webhookBody(d.Body, s)
	if body == nil {
		s.Services.Log.Warn("ivr webhook body is not a JSON object", "call_id", s.Call.ID, "node", n.ID)
		return failure
	}

	res := s.Services.Connectors.Run(ctx, string(d.ConnectorID), "webhook",
		WebhookRequest{Body: body, TimeoutMs: d.TimeoutMs}, s.Call.ID)
	resp, ok := res.Data.(WebhookResponse)
	if !res.OK || !ok {
		return failure
	}
	s.SetVar("http_status", strconv.Itoa(resp.Status))
	for _, a := range d.Assign {
		s.SetVar(a.Variable, varString(jsonPath(resp.Data, a.Path)))
	}
	return next(s.Next(n.ID, "success"))
}

func webhookBody(template string, s *State) map[string]any {
	if strings.TrimSpace(template) == "" {
		body := map[string]any{"event": "ivr.webhook", "call_id": s.Call.ID, "flow": s.flow.Name}
		for k, v := range s.Vars {
			body[k] = v
		}
		return body
	}
	var body map[string]any
	if json.Unmarshal([]byte(s.RenderJSON(template)), &body) != nil {
		return nil
	}
	return body
}

func jsonPath(v any, path string) any {
	for _, key := range strings.Split(path, ".") {
		if key == "" {
			continue
		}
		switch cur := v.(type) {
		case map[string]any:
			v = cur[key]
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(cur) {
				return nil
			}
			v = cur[i]
		default:
			return nil
		}
	}
	return v
}

func varString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	default:
		b, _ := json.Marshal(t)
		return string(b)
	}
}
