package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type captured struct {
	path   string
	header http.Header
	body   map[string]any
}

func fakeModel(t *testing.T, status int, reply string) (*httptest.Server, *[]captured) {
	var got []captured
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		got = append(got, captured{r.URL.Path, r.Header.Clone(), body})
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func TestOpenAI(t *testing.T) {
	srv, got := fakeModel(t, http.StatusOK, `{"choices":[{"message":{"role":"assistant","content":"  Sure, I can help.  "}}]}`)
	r, _ := New(Keys{OpenAI: "sk-test"}, Options{Provider: "openai", Model: "gpt-4o-mini", SystemPrompt: "Be brief.", Temperature: 0.3})
	o := r.(*OpenAI)
	o.url, o.client = srv.URL, srv.Client()

	reply, err := o.Respond(context.Background(), "Can you help?")
	if err != nil || reply != "Sure, I can help." {
		t.Fatalf("%q %v", reply, err)
	}
	_, _ = o.Respond(context.Background(), "Thanks")
	c := (*got)[1]
	if c.header.Get("Authorization") != "Bearer sk-test" || c.body["model"] != "gpt-4o-mini" || c.body["temperature"] != 0.3 {
		t.Fatalf("request %+v", c)
	}
	msgs := c.body["messages"].([]any)
	roles := []string{}
	for _, m := range msgs {
		roles = append(roles, m.(map[string]any)["role"].(string))
	}
	if strings.Join(roles, ",") != "system,user,assistant,user" {
		t.Fatalf("history %v", roles)
	}
}

func TestOpenAIFailureLeavesHistory(t *testing.T) {
	srv, _ := fakeModel(t, http.StatusTooManyRequests, `{"error":"rate limited"}`)
	r, _ := New(Keys{OpenAI: "k"}, Options{})
	o := r.(*OpenAI)
	o.url, o.client = srv.URL, srv.Client()
	if _, err := o.Respond(context.Background(), "hi"); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("err %v", err)
	}
	if len(o.history) != 0 || o.opts.Model != "gpt-4o-mini" {
		t.Fatalf("history %v model %q", o.history, o.opts.Model)
	}
}

func TestHistoryIsCapped(t *testing.T) {
	srv, _ := fakeModel(t, http.StatusOK, `{"choices":[{"message":{"content":"ok"}}]}`)
	r, _ := New(Keys{OpenAI: "k"}, Options{SystemPrompt: "sys"})
	o := r.(*OpenAI)
	o.url, o.client = srv.URL, srv.Client()
	for range maxTurns {
		_, _ = o.Respond(context.Background(), "again")
	}
	if len(o.history) > maxTurns+1 || o.history[0].Content != "sys" {
		t.Fatalf("history %d, first %q", len(o.history), o.history[0].Content)
	}
}

func TestGemini(t *testing.T) {
	srv, got := fakeModel(t, http.StatusOK, `{"candidates":[{"content":{"parts":[{"text":"Hello "},{"text":"there."}]}}]}`)
	r, _ := New(Keys{Gemini: "g-key"}, Options{Provider: "gemini", Model: "gemini-2.0-flash", SystemPrompt: "Be kind.", Temperature: 0.5})
	g := r.(*Gemini)
	g.url, g.client = srv.URL, srv.Client()

	reply, err := g.Respond(context.Background(), "Hi")
	if err != nil || reply != "Hello there." {
		t.Fatalf("%q %v", reply, err)
	}
	_, _ = g.Respond(context.Background(), "Bye")
	c := (*got)[1]
	if c.path != "/gemini-2.0-flash:generateContent" || c.header.Get("x-goog-api-key") != "g-key" {
		t.Fatalf("request %s %v", c.path, c.header)
	}
	if strings.Contains(c.path, "g-key") {
		t.Fatal("the key must not be in the URL")
	}
	if c.body["systemInstruction"].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"] != "Be kind." {
		t.Fatalf("system %v", c.body["systemInstruction"])
	}
	if n := len(c.body["contents"].([]any)); n != 3 {
		t.Fatalf("contents %d", n)
	}
}

func TestNew(t *testing.T) {
	if _, err := New(Keys{}, Options{Provider: "gemini"}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("gemini without key: %v", err)
	}
	if _, err := New(Keys{OpenAI: "k"}, Options{Provider: "claude"}); err == nil {
		t.Fatal("unknown provider")
	}
}
