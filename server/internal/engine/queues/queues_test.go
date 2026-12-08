package queues

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivrcall"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

type regs map[string]string

func (r regs) Get(_ context.Context, ext string) (*store.Registration, error) {
	if c, ok := r[ext]; ok {
		return &store.Registration{Contact: c}, nil
	}
	return nil, nil
}

func setup(t *testing.T, reg regs, agents ...string) (*Agents, acd.Queue, *redis.Client) {
	t.Helper()
	addr := os.Getenv("ACD_TEST_VALKEY")
	if addr == "" {
		t.Skip("set ACD_TEST_VALKEY=host:port to run against Valkey")
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	q := acd.Queue{ID: fmt.Sprintf("qt%d", time.Now().UnixNano()), Name: "Test", Strategy: acd.Sequential, Agents: agents}
	t.Cleanup(func() {
		keys, _ := rdb.Keys(context.Background(), "acd:"+q.ID+"*").Result()
		for _, a := range agents {
			keys = append(keys, "acd:ext:"+a)
		}
		if len(keys) > 0 {
			rdb.Del(context.Background(), keys...)
		}
		rdb.Close()
	})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewAgents(acd.NewStore(rdb), StaticCatalog(q), reg, log), q, rdb
}

func TestClaimSkipsAgentsWithoutContact(t *testing.T) {
	ctx := context.Background()
	a, q, _ := setup(t, regs{"1001": "", "1002": `"B" <sip:1002@b.invalid;transport=ws>;expires=600`}, "1001", "1002", "1003")
	a.Enqueue(ctx, q, acd.Caller{ID: "c1", From: "5551234", FromName: "Caller"})
	got, err := a.Claim(ctx, q, "c1")
	if err != nil || len(got) != 1 || got[0] != (acd.Target{Ext: "1002", Contact: "sip:1002@b.invalid;transport=ws"}) {
		t.Fatalf("claim %+v %v", got, err)
	}
	if online, available, _ := a.Availability(ctx, q); online != 2 || available != 1 {
		t.Fatalf("availability %d %d", online, available)
	}
	a.NoAnswer(ctx, q, "c1", "1002")
	if got, _ := a.Claim(ctx, q, "c1"); len(got) != 1 || got[0].Ext != "1002" {
		t.Fatalf("agent not freed after no answer: %+v", got)
	}
	a.Connected(ctx, q, "c1", "1002")
	a.Leave(ctx, q, "c1")
	if _, available, _ := a.Availability(ctx, q); available != 2 {
		t.Fatalf("agent not freed after leaving: %d", available)
	}
}

func TestPresenceChangedPublishes(t *testing.T) {
	a, q, rdb := setup(t, regs{}, "1001")
	sub := rdb.Subscribe(context.Background(), acd.EventsChannel)
	defer sub.Close()
	if _, err := sub.Receive(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.PresenceChanged("9999")
	a.PresenceChanged("1001")
	msg, err := sub.ReceiveTimeout(context.Background(), 2*time.Second)
	if err != nil || msg.(*redis.Message).Payload != q.ID {
		t.Fatalf("got %v %v", msg, err)
	}
}

type fakeMedia struct {
	announced string
	outcome   ivrcall.QueueOutcome
	agent     string
}

func (m *fakeMedia) Announce(_ context.Context, _ ivr.Call, prompt string, _ *drachtio.Request, _ *drachtio.Response) {
	m.announced = prompt
}
func (m *fakeMedia) Queue(context.Context, ivr.Call, acd.Queue, *drachtio.Request, *drachtio.Response) (ivrcall.QueueOutcome, string) {
	return m.outcome, m.agent
}

type hours ivr.BusinessHours

func (h hours) Status(context.Context, time.Time) (ivr.BusinessHours, error) {
	return ivr.BusinessHours(h), nil
}

type noPrompts struct{}

func (noPrompts) Prompt(context.Context, string) (string, error) { return "", nil }

type calls map[string]string

func (c calls) SetStatus(_ context.Context, id, s string) error { c[id+":status"] = s; return nil }
func (c calls) Retarget(_ context.Context, id, to string) error { c[id+":to"] = to; return nil }
func (c calls) End(_ context.Context, id, s string, _ time.Time) error {
	c[id+":status"] = s
	return nil
}

func TestRoute(t *testing.T) {
	ctx := context.Background()
	a, q, _ := setup(t, regs{"1001": "<sip:1001@h>"}, "1001")
	call := func() *dispatch.Call {
		return &dispatch.Call{ID: "c", Caller: "5551234", Route: dialplan.Route{Type: dialplan.Queue, Target: q.ID}}
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	m := &fakeMedia{}
	c := calls{}
	(&Route{Agents: a, Media: m, Hours: hours(ivr.Closed), Prompts: noPrompts{}, Calls: c, Log: log}).Handle(ctx, call(), nil, nil)
	if m.announced != ivr.SayPrefix+defaultPrompts["company_closed"] || c["c:status"] != "missed" {
		t.Fatalf("closed: %q %v", m.announced, c)
	}

	empty, eq, _ := setup(t, regs{}, "1001")
	m, c = &fakeMedia{}, calls{}
	cl := call()
	cl.Route.Target = eq.ID
	(&Route{Agents: empty, Media: m, Hours: hours(ivr.Open), Prompts: noPrompts{}, Calls: c, Log: log}).Handle(ctx, cl, nil, nil)
	if m.announced != ivr.SayPrefix+defaultPrompts["no_agents_online"] || c["c:status"] != "missed" {
		t.Fatalf("no agents: %q %v", m.announced, c)
	}

	m, c = &fakeMedia{outcome: ivrcall.QueueConnected, agent: "1001"}, calls{}
	(&Route{Agents: a, Media: m, Hours: hours(ivr.Open), Prompts: noPrompts{}, Calls: c, Log: log}).Handle(ctx, call(), nil, nil)
	if c["c:to"] != "agent:1001" || c["c:status"] != "ended" {
		t.Fatalf("connected: %v", c)
	}
}

type names map[string]string

func (n names) Name(_ context.Context, ext string) (string, error) { return n[ext], nil }

func TestSnapshot(t *testing.T) {
	ctx := context.Background()
	a, q, _ := setup(t, regs{"1001": "<sip:1001@h>", "1002": "<sip:1002@h>", "1003": "<sip:1003@h>"}, "1001", "1002", "1003", "1004")
	a.WithNames(names{"1001": "Alice"})
	a.Enqueue(ctx, q, acd.Caller{ID: "c1", From: "5551234", FromName: "Caller One"})
	a.Enqueue(ctx, q, acd.Caller{ID: "c2", From: "5559999"})
	got, _ := a.Claim(ctx, q, "c1")
	a.Connected(ctx, q, "c1", got[0].Ext)
	a.Claim(ctx, q, "c2")
	if changed, _ := a.SetPausedAll(ctx, "1003", true); len(changed) != 1 || changed[0] != q.ID {
		t.Fatalf("pause all: %v", changed)
	}
	if changed, _ := a.SetPaused(ctx, q.ID, "9999", true); changed {
		t.Fatal("paused an agent not on the roster")
	}

	snap, err := a.Snapshot(ctx, q.ID)
	if err != nil || snap == nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, ag := range snap.Agents {
		states[ag.Extension] = ag.State
	}
	want := map[string]string{"1001": "busy", "1002": "ringing", "1003": "paused", "1004": "offline"}
	if fmt.Sprint(states) != fmt.Sprint(want) || snap.Agents[0].Name != "Alice" || snap.Agents[1].Name != "1002" || snap.Agents[0].CallsHandled != 1 {
		t.Fatalf("agents %+v", snap.Agents)
	}
	if len(snap.Callers) != 2 || snap.Callers[0].ID != "c1" || snap.Callers[0].State != "connected" || snap.Callers[1].FromName != "5559999" {
		t.Fatalf("callers %+v", snap.Callers)
	}
	if snap.Stats != (QueueStats{Waiting: 1, Connected: 1, AgentsAvailable: 0, AgentsTotal: 4}) {
		t.Fatalf("stats %+v", snap.Stats)
	}
	if all, _ := a.SnapshotAll(ctx); len(all) != 1 || all[0].ID != q.ID {
		t.Fatalf("all %+v", all)
	}
	if s, _ := a.Snapshot(ctx, "nope"); s != nil {
		t.Fatal("unknown queue")
	}
}

func TestClaimServesLineInOrder(t *testing.T) {
	ctx := context.Background()
	a, q, _ := setup(t, regs{"1001": "<sip:1001@h>", "1002": "<sip:1002@h>"}, "1001", "1002")
	q.Skills = map[string][]string{"1002": {"spanish"}}
	a.cat = StaticCatalog(q)
	a.Enqueue(ctx, q, acd.Caller{ID: "first", From: "1"})
	a.Enqueue(ctx, q, acd.Caller{ID: "vip", From: "2", Priority: 5})
	a.Enqueue(ctx, q, acd.Caller{ID: "es", From: "3", Skills: []string{"spanish"}})

	if got, _ := a.Claim(ctx, q, "es"); len(got) != 0 {
		t.Fatalf("callers ahead can take 1002 first: %+v", got)
	}
	if got, _ := a.Claim(ctx, q, "vip"); len(got) != 1 {
		t.Fatalf("vip goes first: %+v", got)
	}
	if pos, _, _ := a.Wait(ctx, q, "es"); pos != 2 {
		t.Fatalf("position %d", pos)
	}
	got, _ := a.Claim(ctx, q, "first")
	if len(got) != 1 {
		t.Fatalf("first: %+v", got)
	}
	if got, _ := a.Claim(ctx, q, "es"); len(got) != 0 {
		t.Fatalf("nobody free: %+v", got)
	}
}
