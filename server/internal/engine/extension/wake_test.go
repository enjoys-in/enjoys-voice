package extension

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/push"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

type pusher struct {
	mu      sync.Mutex
	devices int
	pushed  []push.IncomingCall
}

func (p *pusher) IncomingCall(_ context.Context, _ string, c push.IncomingCall) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pushed = append(p.pushed, c)
	return p.devices, nil
}

func (p *pusher) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.pushed)
}

type lateRegs struct {
	mu  sync.Mutex
	reg *store.Registration
}

func (r *lateRegs) Get(context.Context, string) (*store.Registration, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reg, nil
}

func (r *lateRegs) set(reg *store.Registration) {
	r.mu.Lock()
	r.reg = reg
	r.mu.Unlock()
}

func TestWakeDecisions(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	reg := &store.Registration{Contact: "<sip:1002@h>"}

	s, dir, _ := setup(ivr.Open, &fakeMedia{})
	p := &pusher{devices: 1}
	s.Push, s.WakeWait = p, time.Second
	if got, left := s.wake(ctx, call(), nil, nil, "1002", reg, log); got != reg || left || p.count() != 0 {
		t.Fatal("a registered callee must not be pushed unless PushAlways")
	}

	s.PushAlways = true
	if got, _ := s.wake(ctx, call(), nil, nil, "1002", reg, log); got != reg {
		t.Fatal("PushAlways must still ring the registration right away")
	}
	waitFor(t, func() bool { return p.count() == 1 })
	if c := p.pushed[0]; c.CallID != "c1" || c.From != "1001" || c.To != "1002" {
		t.Fatalf("payload %+v", c)
	}

	dir.dnd["1002"] = true
	if s.wake(ctx, call(), nil, nil, "1002", nil, log); p.count() != 1 {
		t.Fatal("a callee on Do Not Disturb must not be woken")
	}
	dir.dnd["1002"] = false

	p.devices = 0
	if got, left := s.wake(ctx, call(), nil, nil, "1002", nil, log); got != nil || left {
		t.Fatal("without devices there is nothing to wait for")
	}

	s.Push = nil
	if got, _ := s.wake(ctx, call(), nil, nil, "1002", nil, log); got != nil {
		t.Fatal("push disabled")
	}
}

func TestAwaitRegistration(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s, _, _ := setup(ivr.Open, &fakeMedia{})
	regs := &lateRegs{}
	s.Registrations, s.WakeWait = regs, 3*time.Second
	req := &drachtio.Request{}

	time.AfterFunc(700*time.Millisecond, func() { regs.set(&store.Registration{Contact: "<sip:1002@woken>"}) })
	start := time.Now()
	if got := s.awaitRegistration(context.Background(), req, "1002", log); got == nil || got.Contact != "<sip:1002@woken>" {
		t.Fatalf("got %+v", got)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %s", d)
	}

	s.Registrations, s.WakeWait = &lateRegs{}, 600*time.Millisecond
	if got := s.awaitRegistration(context.Background(), req, "1002", log); got != nil {
		t.Fatal("must give up after WakeWait")
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for range 50 {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not met")
}
