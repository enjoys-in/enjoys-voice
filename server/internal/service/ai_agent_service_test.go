package service

import (
	"context"
	"errors"
	"testing"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
)

type fakeAiAgents struct {
	repository.AiAgentRepository
	saved models.AiAgent
}

func (f *fakeAiAgents) Create(_ context.Context, a *models.AiAgent) error { f.saved = *a; return nil }
func (f *fakeAiAgents) Update(_ context.Context, a *models.AiAgent) error { f.saved = *a; return nil }

func (f *fakeAiAgents) Get(context.Context, uint) (*models.AiAgent, error) {
	a := f.saved
	return &a, nil
}

func TestAiAgentModes(t *testing.T) {
	svc := NewAiAgentService(&fakeAiAgents{})
	ctx := context.Background()
	s := func(v string) *string { return &v }

	v, err := svc.Create(ctx, "1001", &AiAgentInput{Name: s("Desk")})
	if err != nil || v.Mode != "pipeline" || v.RealtimeProvider != "gemini" {
		t.Fatalf("new agents start as pipeline: %+v %v", v, err)
	}
	if _, err := svc.Update(ctx, 1, &AiAgentInput{SttProvider: s("cartesia"), TtsProvider: s("cartesia")}); err != nil {
		t.Fatalf("cartesia pipeline: %v", err)
	}
	v, err = svc.Update(ctx, 1, &AiAgentInput{Mode: s(" Realtime "), RealtimeVoice: s("Kore"), SttProvider: s("nope")})
	if err != nil || v.Mode != "realtime" || v.RealtimeVoice != "Kore" || v.RealtimeModel != "" {
		t.Fatalf("realtime needs only its own provider: %+v %v", v, err)
	}

	for name, in := range map[string]*AiAgentInput{
		"unknown realtime provider": {RealtimeProvider: s("openai")},
		"pipeline with a bad stt":   {Mode: s("pipeline")},
		"unknown mode":              {Mode: s("hybrid")},
	} {
		if _, err := svc.Update(ctx, 1, in); !errors.Is(err, ErrAiAgentInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
