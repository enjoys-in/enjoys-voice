package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const geminiURL = "https://generativelanguage.googleapis.com/v1beta/models"

type geminiPart struct {
	Text string `json:"text"`
}

type geminiTurn struct {
	Role  string       `json:"role"`
	Parts []geminiPart `json:"parts"`
}

// Gemini uses the Gemini generateContent API; the key travels in a header so
// it never appears in a URL.
type Gemini struct {
	key     string
	opts    Options
	client  *http.Client
	url     string
	history []geminiTurn
}

func (g *Gemini) Respond(ctx context.Context, userText string) (string, error) {
	model := g.opts.Model
	if model == "" {
		model = "gemini-2.0-flash"
	}
	g.history = trim(append(g.history, geminiTurn{"user", []geminiPart{{userText}}}), 0, maxTurns-1)
	body := map[string]any{
		"contents":         g.history,
		"generationConfig": map[string]any{"temperature": g.opts.Temperature},
	}
	if g.opts.SystemPrompt != "" {
		body["systemInstruction"] = map[string]any{"parts": []geminiPart{{g.opts.SystemPrompt}}}
	}
	var out struct {
		Candidates []struct {
			Content struct {
				Parts []geminiPart `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	endpoint := g.url + "/" + url.PathEscape(model) + ":generateContent"
	if err := post(ctx, g.client, endpoint, http.Header{"x-goog-api-key": {g.key}}, body, &out); err != nil {
		g.history = g.history[:len(g.history)-1]
		return "", fmt.Errorf("gemini: %w", err)
	}
	if len(out.Candidates) == 0 {
		return "", nil
	}
	var b strings.Builder
	for _, p := range out.Candidates[0].Content.Parts {
		b.WriteString(p.Text)
	}
	reply := strings.TrimSpace(b.String())
	if reply != "" {
		g.history = append(g.history, geminiTurn{"model", []geminiPart{{reply}}})
	}
	return reply, nil
}
