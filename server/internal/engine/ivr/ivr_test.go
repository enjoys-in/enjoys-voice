package ivr

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type fakeMedia struct {
	played    []string
	digits    []string
	collected []string
	transfers []TransferTarget
	voicemail []string
	hungUp    bool
	transfer  bool
	joined    string
	joinOK    bool
	queued    []QueueRequest
	queue     QueueResult
}

func (m *fakeMedia) Play(_ context.Context, p string) { m.played = append(m.played, p) }
func (m *fakeMedia) PlayMessage(_ context.Context, p string, bargeIn bool) string {
	m.played = append(m.played, p)
	if !bargeIn {
		return ""
	}
	return m.pop()
}
func (m *fakeMedia) Collect(_ context.Context, p string, _ CollectOptions) string {
	m.played = append(m.played, p)
	return m.pop()
}
func (m *fakeMedia) CollectDigits(_ context.Context, p string, _ DigitsOptions) string {
	m.played = append(m.played, p)
	return m.pop()
}
func (m *fakeMedia) Voicemail(_ context.Context, mailbox string, _ VoicemailOptions) {
	m.voicemail = append(m.voicemail, mailbox)
}
func (m *fakeMedia) Transfer(_ context.Context, t TransferTarget) bool {
	m.transfers = append(m.transfers, t)
	return m.transfer
}
func (m *fakeMedia) Queue(_ context.Context, r QueueRequest) QueueResult {
	m.queued = append(m.queued, r)
	return m.queue
}
func (m *fakeMedia) AIAgent(context.Context, string) bool { return false }
func (m *fakeMedia) JoinConference(_ context.Context, room string) bool {
	m.joined = room
	return m.joinOK
}
func (m *fakeMedia) HungUp() bool { return m.hungUp }

func (m *fakeMedia) pop() string {
	if len(m.digits) == 0 {
		return ""
	}
	d := m.digits[0]
	m.digits = m.digits[1:]
	m.collected = append(m.collected, d)
	return d
}

type fakeFlows map[string]*Flow

func (f fakeFlows) Load(_ context.Context, ext string) (*Flow, error) { return f[ext], nil }

type fixedSchedule BusinessHours

func (s fixedSchedule) Status(context.Context, time.Time) (BusinessHours, error) {
	return BusinessHours(s), nil
}

type fakeConnectors struct{ result ConnectorResult }

func (c fakeConnectors) Run(context.Context, string, string, any, string) ConnectorResult {
	return c.result
}

func node(id, kind string, data map[string]any) Node {
	if data == nil {
		data = map[string]any{}
	}
	data["kind"] = kind
	b, _ := json.Marshal(data)
	return Node{ID: id, Data: b}
}

func edge(from, to, handle string) Edge { return Edge{Source: from, Target: to, SourceHandle: handle} }

func say(text string) map[string]any { return map[string]any{"mode": "tts", "text": text} }

func run(t *testing.T, f *Flow, m *fakeMedia, svc Services) Result {
	t.Helper()
	if svc.Log == nil {
		svc.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return NewRunner().Run(context.Background(), f, Call{ID: "c1", Caller: "5551234", Dialed: "6000"}, m, svc)
}

func TestMenuRoutesByDigit(t *testing.T) {
	f := &Flow{Name: "main", Nodes: []Node{
		node("s", "start", map[string]any{"greeting": say("Welcome")}),
		node("m", "menu", map[string]any{"prompt": say("Press 1 or 2"), "options": []map[string]any{
			{"id": "o1", "digit": "1"}, {"id": "o2", "digit": "2"},
		}}),
		node("sales", "play", map[string]any{"prompt": say("Sales")}),
		node("support", "play", map[string]any{"prompt": say("Support")}),
	}, Edges: []Edge{edge("s", "m", ""), edge("m", "sales", "o1"), edge("m", "support", "o2")}}

	m := &fakeMedia{digits: []string{"2"}}
	if r := run(t, f, m, Services{}); r != Completed {
		t.Fatalf("result %s", r)
	}
	want := "say:Welcome|say:Press 1 or 2|say:Support"
	if got := strings.Join(m.played, "|"); got != want {
		t.Fatalf("played %q, want %q", got, want)
	}
}

func TestMenuInvalidFallsThrough(t *testing.T) {
	f := &Flow{Nodes: []Node{
		node("s", "start", nil),
		node("m", "menu", map[string]any{"invalidPrompt": say("Invalid"), "options": []map[string]any{{"id": "o1", "digit": "1"}}}),
		node("bye", "hangup", nil),
	}, Edges: []Edge{edge("s", "m", ""), edge("m", "bye", "")}}
	m := &fakeMedia{digits: []string{"9"}}
	if r := run(t, f, m, Services{}); r != Hangup {
		t.Fatalf("result %s", r)
	}
	if m.played[len(m.played)-1] != "say:Invalid" {
		t.Fatalf("played %v", m.played)
	}
}

func TestCollectValidatesAndStoresVariable(t *testing.T) {
	f := &Flow{Nodes: []Node{
		node("s", "start", nil),
		node("c", "collect", map[string]any{"variable": "account", "minDigits": 4, "pattern": `^\d{4}$`, "tries": 2, "invalidPrompt": say("Try again")}),
		node("ok", "set_variable", map[string]any{"assignments": []map[string]any{{"variable": "msg", "value": "acct ${account} from ${caller_id}"}}}),
		node("bad", "hangup", nil),
	}, Edges: []Edge{edge("s", "c", ""), edge("c", "ok", "success"), edge("c", "bad", "invalid")}}

	m := &fakeMedia{digits: []string{"12", "4321"}}
	var captured *State
	r := NewRunner()
	r.executors["set_variable"] = func(ctx context.Context, n *Node, s *State) Outcome {
		captured = s
		return setVariableNode(ctx, n, s)
	}
	res := r.Run(context.Background(), f, Call{ID: "c", Caller: "555", Dialed: "6000"}, m,
		Services{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if res != Completed || captured == nil {
		t.Fatalf("result %s", res)
	}
	if captured.Vars["account"] != "4321" || captured.Vars["msg"] != "acct 4321 from 555" || captured.Vars["last_digit"] != "1" {
		t.Fatalf("vars %v", captured.Vars)
	}
	if !strings.Contains(strings.Join(m.played, "|"), "say:Try again") {
		t.Fatal("invalid prompt not played between attempts")
	}
}

func TestConditionBranches(t *testing.T) {
	f := &Flow{Nodes: []Node{
		node("s", "start", nil),
		node("c", "condition", map[string]any{"variable": "caller_id", "operator": "starts_with", "value": "555"}),
		node("yes", "voicemail", nil),
		node("no", "hangup", nil),
	}, Edges: []Edge{edge("s", "c", ""), edge("c", "yes", "true"), edge("c", "no", "false")}}
	m := &fakeMedia{}
	if r := run(t, f, m, Services{}); r != Voicemail || m.voicemail[0] != "6000" {
		t.Fatalf("result %s voicemail %v", r, m.voicemail)
	}
}

func TestPromptWithVariablesIsSayOnce(t *testing.T) {
	s := newState(&Flow{}, Call{Caller: "555"}, nil, Services{SoundsPath: "/snd/"})
	if got := s.Prompt(&Prompt{Mode: "tts", Text: "Hi ${caller_id} ${nope}"}); got != "say-once:Hi 555" {
		t.Fatalf("got %q", got)
	}
	if got := s.Prompt(&Prompt{Mode: "audio", AudioFile: "ext/1/welcome.wav"}); got != "/snd/ivr/ext/1/welcome.wav" {
		t.Fatalf("got %q", got)
	}
	if got := s.Prompt(&Prompt{Mode: "audio", AudioFile: "system:digits/1.wav"}); got != "/snd/digits/1.wav" {
		t.Fatalf("got %q", got)
	}
	if got := s.Prompt(&Prompt{Mode: "audio", AudioFile: "../../etc/passwd"}); got != "" {
		t.Fatalf("path traversal must be rejected, got %q", got)
	}
}

func TestGotoFlowJumpsAndKeepsVariables(t *testing.T) {
	other := &Flow{ID: "f2", Name: "other", Enabled: true, Nodes: []Node{
		node("s2", "start", nil),
		node("c", "condition", map[string]any{"variable": "custom", "customVariable": "lang", "operator": "eq", "value": "hi"}),
		node("t", "transfer", map[string]any{"department": "sales"}),
	}, Edges: []Edge{edge("s2", "c", ""), edge("c", "t", "true")}}
	main := &Flow{ID: "f1", Nodes: []Node{
		node("s", "start", nil),
		node("v", "set_variable", map[string]any{"assignments": []map[string]any{{"variable": "lang", "value": "hi"}}}),
		node("g", "goto_flow", map[string]any{"extension": "7000"}),
	}, Edges: []Edge{edge("s", "v", ""), edge("v", "g", "")}}

	m := &fakeMedia{transfer: true}
	if r := run(t, main, m, Services{Flows: fakeFlows{"7000": other}}); r != Transferred {
		t.Fatalf("result %s", r)
	}
	if len(m.transfers) != 1 || m.transfers[0].Department != "sales" {
		t.Fatalf("transfers %v", m.transfers)
	}
}

func TestLoopHitsHopLimit(t *testing.T) {
	f := &Flow{Nodes: []Node{node("s", "start", nil), node("p", "play", nil)},
		Edges: []Edge{edge("s", "p", ""), edge("p", "p", "")}}
	if r := run(t, f, &fakeMedia{}, Services{}); r != Failed {
		t.Fatalf("result %s", r)
	}
}

func TestBusinessHoursHolidayFallsBackToClosed(t *testing.T) {
	f := &Flow{Nodes: []Node{
		node("s", "start", nil),
		node("b", "business_hours", nil),
		node("closed", "voicemail", map[string]any{"mailbox": "100"}),
	}, Edges: []Edge{edge("s", "b", ""), edge("b", "closed", "closed")}}
	m := &fakeMedia{}
	if r := run(t, f, m, Services{Schedule: fixedSchedule(Holiday)}); r != Voicemail || m.voicemail[0] != "100" {
		t.Fatalf("result %s %v", r, m.voicemail)
	}
}

func TestHangupStopsTheFlow(t *testing.T) {
	f := &Flow{Nodes: []Node{node("s", "start", nil), node("p", "play", map[string]any{"prompt": say("x")})},
		Edges: []Edge{edge("s", "p", "")}}
	if r := run(t, f, &fakeMedia{hungUp: true}, Services{}); r != Hangup {
		t.Fatalf("result %s", r)
	}
}

func TestWebhookAssignsResponseFields(t *testing.T) {
	f := &Flow{Nodes: []Node{
		node("s", "start", nil),
		node("w", "webhook", map[string]any{"connectorId": "3", "body": `{"caller":"${caller_id}"}`,
			"assign": []map[string]any{{"variable": "tier", "path": "customer.tier"}, {"variable": "first", "path": "items.0"}}}),
		node("ok", "condition", map[string]any{"variable": "custom", "customVariable": "tier", "operator": "eq", "value": "gold"}),
		node("gold", "voicemail", nil),
	}, Edges: []Edge{edge("s", "w", ""), edge("w", "ok", "success"), edge("ok", "gold", "true")}}
	data := map[string]any{"customer": map[string]any{"tier": "gold"}, "items": []any{"a", "b"}}
	svc := Services{Connectors: fakeConnectors{ConnectorResult{OK: true, Data: WebhookResponse{Status: 200, Data: data}}}}
	if r := run(t, f, &fakeMedia{}, svc); r != Voicemail {
		t.Fatalf("result %s", r)
	}
}

func TestExternalMeetingTransfers(t *testing.T) {
	f := &Flow{Nodes: []Node{
		node("s", "start", nil),
		node("j", "meeting_join", map[string]any{"joinType": "external",
			"providers": []map[string]any{{"digit": "1", "domain": "zoomcrc.com"}}}),
	}, Edges: []Edge{edge("s", "j", "")}}
	m := &fakeMedia{digits: []string{"1", "98765"}, transfer: true}
	if r := run(t, f, m, Services{}); r != Transferred {
		t.Fatalf("result %s", r)
	}
	if got := m.transfers[0]; got.Extension != "98765@zoomcrc.com" || !got.ExternalSIP {
		t.Fatalf("transfer %+v", got)
	}
}

func TestConditionOperators(t *testing.T) {
	s := newState(&Flow{}, Call{Caller: "ABC123"}, nil, Services{})
	cases := []struct {
		c    conditionData
		want bool
	}{
		{conditionData{Variable: "caller_id", Operator: "contains", Value: "bc", IgnoreCase: true}, true},
		{conditionData{Variable: "caller_id", Operator: "regex", Value: `^abc\d+$`, IgnoreCase: true}, true},
		{conditionData{Variable: "caller_id", Operator: "regex", Value: `(`}, false},
		{conditionData{Variable: "caller_id", Operator: "neq", Value: "x"}, true},
		{conditionData{Variable: "time_of_day", Operator: "in_range", Value: "0,23"}, true},
		{conditionData{Variable: "unknown", Operator: "eq", Value: ""}, false},
		{conditionData{Variable: "business_hours", Operator: "eq", Value: "holiday"}, true},
		{conditionData{Variable: "holiday", Operator: "eq", Value: "true"}, true},
	}
	for i, tc := range cases {
		if got := evaluate(tc.c, s, time.Now(), func() BusinessHours { return Holiday }); got != tc.want {
			t.Errorf("case %d: got %v", i, got)
		}
	}
}

func TestPlayBargeInKeepsTheKey(t *testing.T) {
	f := &Flow{Nodes: []Node{
		node("s", "start", nil),
		node("p", "play", map[string]any{"prompt": say("Long message"), "bargeIn": true}),
		node("c", "condition", map[string]any{"variable": "last_digit", "operator": "eq", "value": "5"}),
		node("yes", "hangup", nil),
	}, Edges: []Edge{edge("s", "p", ""), edge("p", "c", ""), edge("c", "yes", "true")}}
	m := &fakeMedia{digits: []string{"5"}}
	if r := run(t, f, m, Services{}); r != Hangup {
		t.Fatalf("result %s", r)
	}
}

func TestPlayWithoutBargeInIgnoresKeys(t *testing.T) {
	f := &Flow{Nodes: []Node{
		node("s", "start", nil),
		node("p", "play", map[string]any{"prompt": say("Message")}),
	}, Edges: []Edge{edge("s", "p", "")}}
	m := &fakeMedia{digits: []string{"5"}}
	if r := run(t, f, m, Services{}); r != Completed || len(m.collected) != 0 {
		t.Fatalf("result %s collected %v", r, m.collected)
	}
}

func TestTransferPassesAttendedAndFallsBackWhenUnanswered(t *testing.T) {
	f := &Flow{Nodes: []Node{
		node("s", "start", nil),
		node("t", "transfer", map[string]any{"extension": " 1001 ", "attended": true, "ringSeconds": 20}),
		node("vm", "voicemail", map[string]any{"mailbox": "1001"}),
	}, Edges: []Edge{edge("s", "t", ""), edge("t", "vm", "unavailable")}}
	m := &fakeMedia{}
	if r := run(t, f, m, Services{}); r != Voicemail {
		t.Fatalf("result %s", r)
	}
	want := TransferTarget{Extension: "1001", RingSeconds: 20, Attended: true}
	if len(m.transfers) != 1 || m.transfers[0] != want || len(m.voicemail) != 1 {
		t.Fatalf("transfers %v voicemail %v", m.transfers, m.voicemail)
	}
}

func TestTransferWithoutFallbackEnds(t *testing.T) {
	f := &Flow{Nodes: []Node{node("s", "start", nil), node("t", "transfer", map[string]any{"extension": "1001"})},
		Edges: []Edge{edge("s", "t", "")}}
	if r := run(t, f, &fakeMedia{}, Services{}); r != Announced {
		t.Fatalf("result %s", r)
	}
}

func TestQueueNodeBranchesAndOverflow(t *testing.T) {
	flow := func(edges ...Edge) *Flow {
		return &Flow{Nodes: []Node{
			node("s", "start", nil),
			node("q", "queue", map[string]any{"queue": " Support ", "priority": 12, "skills": "Spanish, billing", "maxWaitSecs": 90}),
			node("vm", "voicemail", map[string]any{"mailbox": "1001"}),
		}, Edges: append([]Edge{edge("s", "q", "")}, edges...)}
	}

	m := &fakeMedia{queue: QueueTimeout}
	if r := run(t, flow(edge("q", "vm", "timeout")), m, Services{}); r != Voicemail {
		t.Fatalf("timeout branch: %s", r)
	}
	want := QueueRequest{Queue: "support", Priority: 9, Skills: []string{"spanish", "billing"}, MaxWait: 90 * time.Second}
	if len(m.queued) != 1 || fmt.Sprint(m.queued[0]) != fmt.Sprint(want) {
		t.Fatalf("request %+v", m.queued)
	}

	m = &fakeMedia{queue: QueueUnavailable}
	if r := run(t, flow(edge("q", "vm", "timeout")), m, Services{}); r != Voicemail {
		t.Fatalf("unavailable falls back to the timeout branch: %s", r)
	}

	m = &fakeMedia{queue: QueueOverflowed}
	if r := run(t, flow(), m, Services{}); r != Transferred || !m.queued[0].OverflowTimeout || !m.queued[0].OverflowUnavailable {
		t.Fatalf("no branches use the queue overflow: %s %+v", r, m.queued)
	}

	m = &fakeMedia{queue: QueueCallback}
	if r := run(t, flow(edge("q", "vm", "timeout")), m, Services{}); r != Completed {
		t.Fatalf("callback ends the flow: %s", r)
	}
}
