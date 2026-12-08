package ivr

import (
	"context"
	"strings"
	"time"
)

func businessHoursNode(ctx context.Context, n *Node, s *State) Outcome {
	status := Open
	if s.Services.Schedule != nil {
		st, err := s.Services.Schedule.Status(ctx, time.Now())
		if err != nil {
			s.Services.Log.Warn("ivr business hours lookup failed, treating as open", "call_id", s.Call.ID, "err", err)
		} else if st != "" {
			status = st
		}
	}
	s.SetVar("business_hours", string(status))

	target := s.Next(n.ID, string(status))
	if target == "" && status == Holiday {
		target = s.Next(n.ID, string(Closed))
	}
	return next(target)
}

func gotoFlowNode(ctx context.Context, n *Node, s *State) Outcome {
	d := decode[struct {
		Extension string `json:"extension"`
	}](n)
	ext := strings.TrimSpace(d.Extension)
	if ext == "" || s.Services.Flows == nil {
		return next(s.Next(n.ID, "unavailable"))
	}
	target, err := s.Services.Flows.Load(ctx, ext)
	if err != nil || target == nil || !target.Enabled || target.ID == s.flow.ID {
		s.Services.Log.Warn("ivr goto flow unavailable", "call_id", s.Call.ID, "extension", ext, "err", err)
		return next(s.Next(n.ID, "unavailable"))
	}
	return jump(target)
}

func transferNode(ctx context.Context, n *Node, s *State) Outcome {
	d := decode[struct {
		Department  string `json:"department"`
		Extension   string `json:"extension"`
		RingSeconds int    `json:"ringSeconds"`
		Attended    bool   `json:"attended"`
		Number      string `json:"number"`
		Mailbox     string `json:"mailbox"`
	}](n)
	t := TransferTarget{
		Department: d.Department, Extension: strings.TrimSpace(d.Extension), RingSeconds: d.RingSeconds, Attended: d.Attended,
		Number: strings.TrimSpace(d.Number), Mailbox: strings.TrimSpace(d.Mailbox), BillTo: s.flow.Owner,
	}
	if s.Media.Transfer(ctx, t) {
		return end(Transferred)
	}
	if s.Media.HungUp() {
		return end(Hangup)
	}
	if fallback := s.Next(n.ID, "unavailable"); fallback != "" {
		return next(fallback)
	}
	return end(Announced)
}

// queueNode holds the caller in a call queue. The flow ends once an agent
// answers or the caller asks to be called back; "timeout" and "unavailable"
// (closed or nobody online) branch, falling back to the queue's overflow.
func queueNode(ctx context.Context, n *Node, s *State) Outcome {
	d := decode[struct {
		Queue       string `json:"queue"`
		Priority    int    `json:"priority"`
		Skills      string `json:"skills"`
		MaxWaitSecs int    `json:"maxWaitSecs"`
	}](n)
	timeout, unavailable := s.Next(n.ID, "timeout"), s.Next(n.ID, "unavailable")
	if unavailable == "" {
		unavailable = timeout
	}
	r := s.Media.Queue(ctx, QueueRequest{
		Queue:               strings.ToLower(strings.TrimSpace(d.Queue)),
		Priority:            min(max(d.Priority, 0), 9),
		Skills:              splitSkills(d.Skills),
		MaxWait:             time.Duration(max(d.MaxWaitSecs, 0)) * time.Second,
		OverflowTimeout:     timeout == "",
		OverflowUnavailable: unavailable == "",
	})
	s.SetVar("queue_result", string(r))
	switch {
	case r == QueueConnected || r == QueueOverflowed:
		return end(Transferred)
	case r == QueueCallback:
		return end(Completed)
	case s.Media.HungUp():
		return end(Hangup)
	case r == QueueTimeout && timeout != "":
		return next(timeout)
	case r == QueueUnavailable && unavailable != "":
		return next(unavailable)
	}
	return end(Announced)
}

func splitSkills(raw string) []string {
	var out []string
	for _, sk := range strings.Split(raw, ",") {
		if sk = strings.ToLower(strings.TrimSpace(sk)); sk != "" {
			out = append(out, sk)
		}
	}
	return out
}

func voicemailNode(ctx context.Context, n *Node, s *State) Outcome {
	d := decode[struct {
		Mailbox    string  `json:"mailbox"`
		MaxSeconds int     `json:"maxSeconds"`
		Greeting   *Prompt `json:"greeting"`
	}](n)
	mailbox := strings.TrimSpace(d.Mailbox)
	if mailbox == "" {
		mailbox = s.Call.Dialed
	}
	s.Media.Voicemail(ctx, mailbox, VoicemailOptions{Greeting: s.Prompt(d.Greeting), MaxSeconds: d.MaxSeconds})
	return end(Voicemail)
}

func aiAgentNode(ctx context.Context, n *Node, s *State) Outcome {
	d := decode[struct {
		AgentID string `json:"agentId"`
	}](n)
	agentID := strings.TrimSpace(d.AgentID)
	if agentID != "" && s.Media.AIAgent(ctx, agentID) {
		return end(Completed)
	}
	s.Services.Log.Warn("ivr ai agent unavailable", "call_id", s.Call.ID, "agent", agentID)
	if s.Media.HungUp() {
		return end(Hangup)
	}
	return next(s.Next(n.ID, "unavailable"))
}

type meetingProvider struct {
	Digit  string `json:"digit"`
	Domain string `json:"domain"`
}

type meetingData struct {
	JoinType       string            `json:"joinType"`
	Prompt         *Prompt           `json:"prompt"`
	APIURL         string            `json:"apiUrl"`
	Method         string            `json:"method"`
	ProviderPrompt *Prompt           `json:"providerPrompt"`
	IDPrompt       *Prompt           `json:"idPrompt"`
	Providers      []meetingProvider `json:"providers"`
}

func meetingJoinNode(ctx context.Context, n *Node, s *State) Outcome {
	d := decode[meetingData](n)
	fallback := next(s.Next(n.ID, ""))

	var target string
	var stop *Outcome
	if d.JoinType == "external" {
		target, stop = externalMeeting(ctx, d, s, fallback)
	} else {
		target, stop = internalMeeting(ctx, d, s, fallback)
	}
	if stop != nil {
		return *stop
	}
	if target == "" {
		s.Media.Play(ctx, s.Voiced(SayPrefix+"We could not verify that meeting ID."))
		return fallback
	}
	s.Media.Transfer(ctx, TransferTarget{Extension: target, ExternalSIP: true})
	return end(Transferred)
}

func internalMeeting(ctx context.Context, d meetingData, s *State, fallback Outcome) (string, *Outcome) {
	id := collectMeetingID(ctx, s, d.Prompt, "meeting_join_internal")
	if stop := stopOn(s, id, fallback); stop != nil {
		return "", stop
	}
	s.RecordInput(id)
	if d.APIURL == "" || s.Services.Meetings == nil {
		return "", nil
	}
	url := substitute(d.APIURL, map[string]string{"digits": id, "meetingId": id, "caller_id": s.Call.Caller}, nil)
	method := d.Method
	if method == "" {
		method = "GET"
	}
	target, err := s.Services.Meetings.Lookup(ctx, url, method)
	if err != nil {
		s.Services.Log.Warn("ivr meeting lookup failed", "call_id", s.Call.ID, "err", err)
	}
	return target, nil
}

func externalMeeting(ctx context.Context, d meetingData, s *State, fallback Outcome) (string, *Outcome) {
	choice := s.Media.Collect(ctx, s.PromptOr(d.ProviderPrompt, SayPrefix+"Please select a provider."),
		CollectOptions{Tries: 3, Wait: 5 * time.Second, Label: "meeting_provider"})
	if stop := stopOn(s, choice, fallback); stop != nil {
		return "", stop
	}
	var domain string
	for _, p := range d.Providers {
		if p.Digit == choice[:1] {
			domain = p.Domain
			break
		}
	}
	if domain == "" {
		s.Media.Play(ctx, s.Voiced(SayPrefix+"Invalid selection."))
		return "", &fallback
	}

	id := collectMeetingID(ctx, s, d.IDPrompt, "meeting_join_external")
	if stop := stopOn(s, id, fallback); stop != nil {
		return "", stop
	}
	s.RecordInput(id)
	return id + "@" + domain, nil
}

func collectMeetingID(ctx context.Context, s *State, p *Prompt, label string) string {
	prompt := s.PromptOr(p, SayPrefix+"Please enter the meeting ID, followed by the pound key.")
	for range 3 {
		id := s.Media.CollectDigits(ctx, prompt, DigitsOptions{
			MaxDigits:  20,
			Terminator: "#",
			FirstDigit: 10 * time.Second,
			InterDigit: 3 * time.Second,
			Label:      label,
		})
		if id != "" || s.Media.HungUp() {
			return id
		}
	}
	return ""
}

func stopOn(s *State, input string, fallback Outcome) *Outcome {
	if s.Media.HungUp() {
		o := end(Hangup)
		return &o
	}
	if input == "" {
		return &fallback
	}
	return nil
}
