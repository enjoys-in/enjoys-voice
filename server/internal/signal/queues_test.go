package signal

import (
	"context"
	"errors"
	"testing"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/queues"
)

type fakeQueues struct {
	paused map[string]bool
	fail   bool
}

func (f *fakeQueues) Snapshot(_ context.Context, id string) (*queues.QueueSnapshot, error) {
	if f.fail {
		return nil, errors.New("valkey down")
	}
	if id != "sales" {
		return nil, nil
	}
	return &queues.QueueSnapshot{ID: "sales", Name: "Sales"}, nil
}
func (f *fakeQueues) SnapshotAll(ctx context.Context) ([]queues.QueueSnapshot, error) {
	s, err := f.Snapshot(ctx, "sales")
	if err != nil {
		return nil, err
	}
	return []queues.QueueSnapshot{*s}, nil
}
func (f *fakeQueues) SetPaused(_ context.Context, queueID, ext string, paused bool) (bool, error) {
	f.paused[queueID+":"+ext] = paused
	return queueID == "sales", nil
}
func (f *fakeQueues) SetPausedAll(_ context.Context, ext string, paused bool) ([]string, error) {
	f.paused["*:"+ext] = paused
	return []string{"sales"}, nil
}

func queueServer(t *testing.T) (*Server, *fakeQueues) {
	s := testServer(t)
	fq := &fakeQueues{paused: map[string]bool{}}
	s.deps.Queues = fq
	return s, fq
}

func TestSubscribeQueuesPaintsTheCurrentState(t *testing.T) {
	s, _ := queueServer(t)
	c := connect(s, "1001")
	send(s, c, `{"type":"subscribe_queues"}`)
	m := next(t, c)
	qs := m["queues"].([]any)
	if m["event"] != "snapshot" || len(qs) != 1 || qs[0].(map[string]any)["id"] != "sales" {
		t.Fatalf("got %v", m)
	}
}

func TestAgentsPauseOnlyThemselves(t *testing.T) {
	s, fq := queueServer(t)
	c := connect(s, "1002")
	send(s, c, `{"type":"queue","action":"pause","queueId":"sales","extension":"1001"}`)
	m := next(t, c)
	if m["event"] != "agent_state" || m["extension"] != "1002" || m["paused"] != true {
		t.Fatalf("got %v", m)
	}
	if !fq.paused["sales:1002"] || fq.paused["sales:1001"] {
		t.Fatalf("paused %v", fq.paused)
	}
	send(s, c, `{"type":"queue","action":"unpause"}`)
	if m := next(t, c); len(m["queues"].([]any)) != 1 || fq.paused["*:1002"] {
		t.Fatalf("unpause everywhere: %v %v", m, fq.paused)
	}
}

func TestQueueChangesReachSubscribersOnly(t *testing.T) {
	s, _ := queueServer(t)
	watcher, other := connect(s, "1001"), connect(s, "1002")
	send(s, watcher, `{"type":"subscribe_queues"}`)
	drain(watcher)
	s.relay("voice:queue-events", []byte("sales"))
	if m := next(t, watcher); m["event"] != "queue" || m["queueId"] != "sales" {
		t.Fatalf("got %v", m)
	}
	if len(other.out) != 0 {
		t.Fatal("non-subscriber got a queue update")
	}
}

func TestQueueErrors(t *testing.T) {
	s, fq := queueServer(t)
	c := connect(s, "1001")
	send(s, c, `{"type":"queue","action":"snapshot","queueId":"nope"}`)
	if m := next(t, c); m["message"] != "Unknown queue" {
		t.Fatalf("got %v", m)
	}
	fq.fail = true
	send(s, c, `{"type":"subscribe_queues"}`)
	if m := next(t, c); m["message"] != "Queues unavailable" {
		t.Fatalf("got %v", m)
	}
}
