package ivr

import (
	"encoding/json"
	"regexp"
	"strings"
)

var (
	varName      = regexp.MustCompile(`^[A-Za-z_]\w{0,63}$`)
	placeholder  = regexp.MustCompile(`\$\{(\w+)\}`)
	safeFilePath = regexp.MustCompile(`^[A-Za-z0-9._-]+(?:/[A-Za-z0-9._-]+)*$`)
	reservedVars = map[string]bool{"caller_id": true, "caller_number": true, "dialed_number": true, "destination_number": true}
)

type State struct {
	Call     Call
	Media    Media
	Services Services
	Vars     map[string]string

	flow *Flow
}

func newState(flow *Flow, call Call, media Media, svc Services) *State {
	return &State{
		Call:     call,
		Media:    media,
		Services: svc,
		flow:     flow,
		Vars: map[string]string{
			"caller_id":          call.Caller,
			"caller_number":      call.Caller,
			"dialed_number":      call.Dialed,
			"destination_number": call.Dialed,
			"last_digit":         "",
			"digits":             "",
		},
	}
}

func (s *State) Flow() *Flow { return s.flow }

func (s *State) Next(nodeID, handle string) string { return s.flow.Next(nodeID, handle) }

func (s *State) RecordInput(input string) {
	if input == "" {
		return
	}
	s.Vars["last_digit"] = input[len(input)-1:]
	s.Vars["digits"] += input
}

func (s *State) SetVar(name, value string) bool {
	if !varName.MatchString(name) || reservedVars[name] {
		return false
	}
	s.Vars[name] = value
	return true
}

func (s *State) Render(template string) string { return substitute(template, s.Vars, nil) }

func (s *State) RenderJSON(template string) string {
	escaped := make(map[string]string, len(s.Vars))
	for k, v := range s.Vars {
		b, _ := json.Marshal(v)
		escaped[k] = string(b[1 : len(b)-1])
	}
	return substitute(template, escaped, nil)
}

// Prompt renders a prompt to a playable string, or "" when there is nothing
// to play. TTS text with variables becomes "say-once:" so per-call values
// are not cached long-term.
func (s *State) Prompt(p *Prompt) string {
	if p == nil {
		return ""
	}
	if p.Mode == "audio" {
		return audioPath(s.Services.SoundsPath, p.AudioFile)
	}
	text := strings.TrimSpace(p.Text)
	if text == "" {
		return ""
	}
	voice := Voice{Provider: p.Provider, ID: p.Voice}.Or(s.flow.Voice)
	if strings.Contains(text, "${") {
		empty := ""
		rendered := strings.TrimSpace(substitute(text, s.Vars, &empty))
		if rendered == "" {
			return ""
		}
		return Say(rendered, true, voice)
	}
	return Say(text, false, voice)
}

func (s *State) PromptOr(p *Prompt, fallback string) string {
	if v := s.Prompt(p); v != "" {
		return v
	}
	return s.Voiced(fallback)
}

// Voiced speaks a built-in prompt in the flow's voice, so a flow sounds the
// same in its default prompts as in its own.
func (s *State) Voiced(prompt string) string {
	if text, once, v, ok := ParseSay(prompt); ok && v == (Voice{}) {
		return Say(text, once, s.flow.Voice)
	}
	return prompt
}

func audioPath(base, file string) string {
	raw := strings.TrimSpace(file)
	if raw == "" {
		return ""
	}
	base = strings.TrimRight(base, "/")
	if sys, ok := strings.CutPrefix(raw, "system:"); ok {
		if !safeFile(sys) {
			return ""
		}
		return base + "/" + sys
	}
	if !safeFile(raw) {
		return ""
	}
	return base + "/ivr/" + raw
}

func safeFile(f string) bool {
	return f != "" && !strings.Contains(f, "..") && safeFilePath.MatchString(f)
}

func substitute(template string, vars map[string]string, fallback *string) string {
	return placeholder.ReplaceAllStringFunc(template, func(m string) string {
		name := m[2 : len(m)-1]
		if v, ok := vars[name]; ok {
			return v
		}
		if fallback != nil {
			return *fallback
		}
		return m
	})
}
