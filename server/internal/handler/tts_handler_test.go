package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/tts"
	"github.com/enjoys-in/enjoys-voice/api/internal/middleware"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
)

type fakeTts struct{ err error }

func (f *fakeTts) Render(context.Context, string, string, string, bool) (string, error) {
	return "tts/x.wav", f.err
}
func (f *fakeTts) Preview(context.Context, string, string, string, string) ([]byte, error) {
	return tts.WAV(make([]byte, 4), 16000), f.err
}
func (f *fakeTts) Providers() []service.TtsProvider {
	return []service.TtsProvider{{ID: "kokoro", Configured: true}}
}
func (f *fakeTts) Voices(context.Context, string) ([]tts.Voice, error) {
	return []tts.Voice{{ID: "af_heart", Name: "Heart"}}, f.err
}
func (f *fakeTts) PrewarmGraph(models.JSONB, ivr.Voice)        {}
func (f *fakeTts) StartJanitor(context.Context, time.Duration) {}

// counter is the part of the cache a rate limit uses.
type counter struct {
	mu sync.Mutex
	n  map[string]int64
}

func (c *counter) Get(context.Context, string) (string, error)              { return "", nil }
func (c *counter) Set(context.Context, string, string, time.Duration) error { return nil }
func (c *counter) Del(context.Context, ...string) error                     { return nil }
func (c *counter) Exists(context.Context, string) (bool, error)             { return false, nil }
func (c *counter) IncrBy(_ context.Context, k string, d int64, _ time.Duration) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n[k] += d
	return c.n[k], nil
}

func TestTtsPreview(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &fakeTts{}
	h := NewTtsHandler(svc, middleware.RateLimitBy(&counter{n: map[string]int64{}}, "tts-preview", 2, time.Minute, middleware.ByExtension))
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("extension", c.GetHeader("X-Ext")) })
	r.GET("/tts/voices", h.Voices)
	r.POST("/tts/preview", h.PreviewLimit, h.Preview)
	preview := func(ext, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/tts/preview", strings.NewReader(body))
		req.Header.Set("X-Ext", ext)
		r.ServeHTTP(w, req)
		return w
	}

	w := preview("1001", `{"text":"Hi","provider":"kokoro"}`)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "audio/wav" || !strings.HasPrefix(w.Body.String(), "RIFF") {
		t.Fatalf("preview %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if w := preview("1001", `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("missing text: %d", w.Code)
	}
	if w := preview("1001", `{"text":"Hi"}`); w.Code != http.StatusTooManyRequests {
		t.Fatalf("third preview in a minute: %d", w.Code)
	}
	if w := preview("1002", `{"text":"Hi"}`); w.Code != http.StatusOK {
		t.Fatalf("the limit is per extension: %d", w.Code)
	}

	for err, code := range map[error]int{
		fmt.Errorf("cartesia: %w", tts.ErrNotConfigured):      http.StatusServiceUnavailable,
		fmt.Errorf("%w (max 300)", service.ErrTtsTextTooLong): http.StatusBadRequest,
		fmt.Errorf("%w %q", tts.ErrUnknownProvider, "polly"):  http.StatusBadRequest,
		fmt.Errorf("cartesia tts: HTTP 500"):                  http.StatusBadGateway,
	} {
		svc.err = err
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/tts/voices?provider=x", nil))
		if w.Code != code {
			t.Errorf("%v: %d, want %d", err, w.Code, code)
		}
	}
}
