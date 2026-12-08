package ivr

import (
	"context"
	"regexp"
	"time"
)

const maxCollectDigits = 32

func startNode(ctx context.Context, n *Node, s *State) Outcome {
	d := decode[struct {
		Greeting *Prompt `json:"greeting"`
	}](n)
	if p := s.Prompt(d.Greeting); p != "" {
		s.Media.Play(ctx, p)
	}
	return next(s.Next(n.ID, ""))
}

func playNode(ctx context.Context, n *Node, s *State) Outcome {
	d := decode[struct {
		Prompt  *Prompt `json:"prompt"`
		BargeIn bool    `json:"bargeIn"`
	}](n)
	if p := s.Prompt(d.Prompt); p != "" {
		s.RecordInput(s.Media.PlayMessage(ctx, p, d.BargeIn))
	}
	return next(s.Next(n.ID, ""))
}

type menuOption struct {
	ID    string `json:"id"`
	Digit string `json:"digit"`
}

func menuNode(ctx context.Context, n *Node, s *State) Outcome {
	d := decode[struct {
		Prompt        *Prompt      `json:"prompt"`
		ValidDigits   string       `json:"validDigits"`
		Tries         int          `json:"tries"`
		TimeoutMs     int          `json:"timeoutMs"`
		InvalidPrompt *Prompt      `json:"invalidPrompt"`
		Options       []menuOption `json:"options"`
	}](n)
	valid := d.ValidDigits
	if valid == "" {
		for _, o := range d.Options {
			valid += o.Digit
		}
	}

	digit := s.Media.Collect(ctx, s.PromptOr(d.Prompt, SayPrefix+"Please make a selection."), CollectOptions{
		Valid: valid,
		Tries: orDefault(d.Tries, 2),
		Wait:  ms(d.TimeoutMs, 7000),
		Label: "menu",
	})
	if s.Media.HungUp() {
		return end(Hangup)
	}
	if digit != "" {
		s.RecordInput(digit)
		for _, o := range d.Options {
			if o.Digit == digit {
				if target := s.Next(n.ID, o.ID); target != "" {
					return next(target)
				}
			}
		}
	}
	if p := s.Prompt(d.InvalidPrompt); p != "" {
		s.Media.Play(ctx, p)
	}
	return next(s.Next(n.ID, ""))
}

func collectNode(ctx context.Context, n *Node, s *State) Outcome {
	d := decode[struct {
		Prompt        *Prompt `json:"prompt"`
		Variable      string  `json:"variable"`
		MinDigits     int     `json:"minDigits"`
		MaxDigits     int     `json:"maxDigits"`
		Terminator    *string `json:"terminator"`
		TimeoutMs     int     `json:"timeoutMs"`
		InterDigitMs  int     `json:"interDigitMs"`
		Tries         int     `json:"tries"`
		Pattern       string  `json:"pattern"`
		InvalidPrompt *Prompt `json:"invalidPrompt"`
	}](n)
	maxDigits := clamp(orDefault(d.MaxDigits, 10), 1, maxCollectDigits)
	minDigits := clamp(orDefault(d.MinDigits, 1), 1, maxDigits)
	tries := clamp(orDefault(d.Tries, 2), 1, 5)
	terminator := "#"
	if d.Terminator != nil {
		terminator = *d.Terminator
	}
	var pattern *regexp.Regexp
	if d.Pattern != "" {
		pattern, _ = regexp.Compile(d.Pattern)
	}
	label := "collect " + d.Variable
	if d.Variable == "" {
		label = "collect " + n.ID
	}
	prompt := s.PromptOr(d.Prompt, SayPrefix+"Please enter your number, followed by the pound key.")
	invalid := s.Prompt(d.InvalidPrompt)

	for attempt := 1; attempt <= tries; attempt++ {
		digits := s.Media.CollectDigits(ctx, prompt, DigitsOptions{
			MaxDigits:  maxDigits,
			Terminator: terminator,
			FirstDigit: ms(d.TimeoutMs, 8000),
			InterDigit: ms(d.InterDigitMs, 3000),
			Label:      label,
		})
		if s.Media.HungUp() {
			return end(Hangup)
		}
		if len(digits) >= minDigits && (pattern == nil || pattern.MatchString(digits)) {
			s.RecordInput(digits)
			if d.Variable != "" {
				s.SetVar(d.Variable, digits)
			}
			return next(s.Next(n.ID, "success"))
		}
		if invalid != "" && attempt < tries {
			s.Media.Play(ctx, invalid)
		}
	}
	return next(s.Next(n.ID, "invalid"))
}

// Locator is a Schedule that knows the business timezone.
type Locator interface {
	Location(ctx context.Context) *time.Location
}

func conditionNode(ctx context.Context, n *Node, s *State) Outcome {
	now := time.Now()
	if l, ok := s.Services.Schedule.(Locator); ok {
		now = now.In(l.Location(ctx))
	}
	hours := func() BusinessHours {
		if s.Services.Schedule == nil {
			return Open
		}
		st, err := s.Services.Schedule.Status(ctx, now)
		if err != nil {
			s.Services.Log.Warn("ivr business hours unavailable", "call_id", s.Call.ID, "err", err)
			return Open
		}
		return st
	}
	truthy := evaluate(decode[conditionData](n), s, now, hours)
	branch := "false"
	if truthy {
		branch = "true"
	}
	outs := s.flow.OutEdges(n.ID)
	for _, e := range outs {
		if e.SourceHandle == branch {
			return next(e.Target)
		}
	}
	// Unlabelled handles: the first edge is true, the second false.
	i := 1
	if truthy {
		i = 0
	}
	switch {
	case i < len(outs):
		return next(outs[i].Target)
	case len(outs) > 0:
		return next(outs[0].Target)
	}
	return next("")
}

func setVariableNode(_ context.Context, n *Node, s *State) Outcome {
	d := decode[struct {
		Assignments []struct {
			Variable string `json:"variable"`
			Value    string `json:"value"`
		} `json:"assignments"`
	}](n)
	for _, a := range d.Assignments {
		s.SetVar(a.Variable, s.Render(a.Value))
	}
	return next(s.Next(n.ID, ""))
}

func hangupNode(context.Context, *Node, *State) Outcome { return end(Hangup) }

func orDefault(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

func ms(v, def int) time.Duration {
	return time.Duration(orDefault(v, def)) * time.Millisecond
}

func clamp(v, lo, hi int) int {
	return min(max(v, lo), hi)
}
