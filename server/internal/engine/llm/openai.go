package llm

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

const openAIURL = "https://api.openai.com/v1/chat/completions"

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// OpenAI uses the Chat Completions API.
type OpenAI struct {
	key     string
	opts    Options
	client  *http.Client
	url     string
	history []chatMessage
	keep    int
}

func newOpenAI(key string, o Options) *OpenAI {
	c := &OpenAI{key: key, opts: o, client: client, url: openAIURL}
	if o.Model == "" {
		c.opts.Model = "gpt-4o-mini"
	}
	if o.SystemPrompt != "" {
		c.history, c.keep = []chatMessage{{"system", o.SystemPrompt}}, 1
	}
	return c
}

func (c *OpenAI) Respond(ctx context.Context, userText string) (string, error) {
	c.history = trim(append(c.history, chatMessage{"user", userText}), c.keep, maxTurns-1)
	var out struct {
		Choices []struct {
			Message chatMessage `json:"message"`
		} `json:"choices"`
	}
	body := map[string]any{"model": c.opts.Model, "temperature": c.opts.Temperature, "messages": c.history}
	if err := post(ctx, c.client, c.url, http.Header{"Authorization": {"Bearer " + c.key}}, body, &out); err != nil {
		c.history = c.history[:len(c.history)-1]
		return "", fmt.Errorf("openai: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", nil
	}
	reply := strings.TrimSpace(out.Choices[0].Message.Content)
	if reply != "" {
		c.history = append(c.history, chatMessage{"assistant", reply})
	}
	return reply, nil
}
