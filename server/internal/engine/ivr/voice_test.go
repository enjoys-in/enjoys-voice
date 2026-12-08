package ivr

import "testing"

func TestSayRoundTrip(t *testing.T) {
	cases := []struct {
		text string
		once bool
		v    Voice
		want string
	}{
		{"Hello", false, Voice{}, "say:Hello"},
		{"Code 42", true, Voice{}, "say-once:Code 42"},
		{"Hi: there", false, Voice{Provider: "cartesia", ID: "db6b0ed5-d5d3"}, "say@cartesia/db6b0ed5-d5d3:Hi: there"},
		{"Hi", true, Voice{ID: "af_bella"}, "say-once@/af_bella:Hi"},
		{"Hi", false, Voice{Provider: "kokoro", ID: "bad/voice"}, "say:Hi"},
	}
	for _, c := range cases {
		got := Say(c.text, c.once, c.v)
		if got != c.want {
			t.Errorf("Say(%q) = %q, want %q", c.text, got, c.want)
		}
		text, once, v, ok := ParseSay(got)
		if !ok || text != c.text || once != c.once || (c.v.valid() && v != c.v) {
			t.Errorf("ParseSay(%q) = %q %v %+v %v", got, text, once, v, ok)
		}
	}
	for _, p := range []string{"/snd/ivr/welcome.wav", "tone_stream://%(500,0,800)", "sayx:Hi", ""} {
		if _, _, _, ok := ParseSay(p); ok {
			t.Errorf("ParseSay(%q) should not be speech", p)
		}
	}
}

func TestVoiceOr(t *testing.T) {
	flow := Voice{Provider: "cartesia", ID: "v1"}
	for in, want := range map[Voice]Voice{
		{}:                                   flow,
		{ID: "v2"}:                           {Provider: "cartesia", ID: "v2"},
		{Provider: "kokoro"}:                 {Provider: "kokoro"},
		{Provider: "kokoro", ID: "af_bella"}: {Provider: "kokoro", ID: "af_bella"},
	} {
		if got := in.Or(flow); got != want {
			t.Errorf("%+v.Or(flow) = %+v, want %+v", in, got, want)
		}
	}
}

func TestPromptSpeaksInFlowVoice(t *testing.T) {
	flow := &Flow{Voice: Voice{Provider: "cartesia", ID: "v1"}}
	s := newState(flow, Call{Caller: "100"}, nil, Services{})

	if got := s.Prompt(&Prompt{Mode: "tts", Text: "Welcome"}); got != "say@cartesia/v1:Welcome" {
		t.Errorf("flow voice: %q", got)
	}
	if got := s.Prompt(&Prompt{Mode: "tts", Text: "Hi ${caller_id}", Provider: "kokoro"}); got != "say-once@kokoro/:Hi 100" {
		t.Errorf("prompt override: %q", got)
	}
	if got := s.PromptOr(nil, SayPrefix+"Please make a selection."); got != "say@cartesia/v1:Please make a selection." {
		t.Errorf("built-in prompt: %q", got)
	}
	if got := s.Voiced("/snd/ivr/x.wav"); got != "/snd/ivr/x.wav" {
		t.Errorf("file prompt changed: %q", got)
	}

	plain := newState(&Flow{}, Call{}, nil, Services{})
	if got := plain.Prompt(&Prompt{Mode: "tts", Text: "Welcome"}); got != "say:Welcome" {
		t.Errorf("no voice: %q", got)
	}
}
