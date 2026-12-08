// Package transfer moves parties of calls bridged on FreeSWITCH: SIP REFER
// (RFC 3515) for blind transfers, REFER with Replaces (RFC 3891) for
// attended ones, following the B2BUA call flows of RFC 5589, and call park.
package transfer

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/media"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

const teardownTimeout = 5 * time.Second

// Leg is one party of a call: their dialog with the engine and the
// FreeSWITCH endpoint carrying their audio.
type Leg struct {
	Dialog *drachtio.Dialog
	EP     *mrf.Endpoint
	// User is the party's extension when they are a user; only users may
	// transfer the call.
	User string
	// Number and Name are how the party is shown to whoever they reach.
	Number, Name string
	// OnRelease runs once when the leg is hung up, e.g. to bill a trunk leg.
	OnRelease func()

	once     sync.Once
	gone     chan struct{}
	released sync.Once
}

// Done closes when the party hangs up or their endpoint goes away.
func (l *Leg) Done() <-chan struct{} {
	l.once.Do(func() {
		l.gone = make(chan struct{})
		go func() {
			select {
			case <-l.Dialog.Done():
			case <-l.EP.Done():
			}
			close(l.gone)
		}()
	})
	return l.gone
}

// Release hangs the leg up and frees its endpoint.
func (l *Leg) Release() {
	l.released.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
		defer cancel()
		_ = l.Dialog.Destroy(ctx, nil)
		_ = l.EP.Destroy(ctx)
		if l.OnRelease != nil {
			l.OnRelease()
		}
	})
}

// Destinations reaches transfer targets the engine routes elsewhere.
type Destinations interface {
	// Resolve classifies a dialled number.
	Resolve(ctx context.Context, number string) (dialplan.Route, error)
	// Contact is where an extension is registered, "" when it is not.
	Contact(ctx context.Context, ext string) string
	// HandOff runs the transferee through an IVR flow, queue, ring group or
	// mailbox and returns the call's status once they leave it. ok is false
	// when route is none of those.
	HandOff(ctx context.Context, callID string, leg *Leg, route dialplan.Route) (status string, ok bool)
}

// Trunk places billed calls through the PSTN trunk (pstn.Service).
type Trunk interface {
	DialBilled(ctx context.Context, callID, payer, number, localSDP string) (*drachtio.Dialog, func(time.Duration), error)
}

type Calls interface {
	Start(ctx context.Context, c store.CallStart, status string) error
	SetStatus(ctx context.Context, callID, status string) error
	End(ctx context.Context, callID, status string, endedAt time.Time) error
}

// Notifier tells a user's apps about their calls.
type Notifier interface {
	Notify(ext, event string, data events.Data)
}

type Deps struct {
	SIP   func() *drachtio.Client
	Media func() *mrf.MediaServer
	Dest  Destinations
	// Trunk is nil when transfers to phone numbers are off.
	Trunk Trunk
	Calls Calls
	// Events is optional.
	Events      Notifier
	RingTimeout time.Duration
	NewID       func() string
	Log         *slog.Logger
}

// Service tracks the engine's bridged calls so a REFER with Replaces can
// find the call it names.
type Service struct {
	Deps
	park *Park

	mu       sync.Mutex
	byDialog map[string]*Bridge
}

func New(d Deps) *Service {
	d.Log = d.Log.With("component", "transfer")
	return &Service{Deps: d, byDialog: map[string]*Bridge{}}
}

// Bridge is a call between two legs whose audio is bridged on FreeSWITCH.
// Either user may transfer the other party away; the bridge then carries
// the new pair.
type Bridge struct {
	CallID string
	s      *Service
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	legs    [2]*Leg
	busy    bool
	gone    map[*Leg]bool
	changed chan struct{}
	handoff chan string
	over    bool
	status  string
	done    chan struct{}
}

// Bridge starts tracking a connected call; Run holds it.
func (s *Service) Bridge(callID string, a, b *Leg) *Bridge {
	br := &Bridge{CallID: callID, s: s, log: s.Log.With("call_id", callID), legs: [2]*Leg{a, b},
		gone: map[*Leg]bool{}, changed: make(chan struct{}), done: make(chan struct{})}
	br.ctx, br.cancel = context.WithCancel(context.Background())
	s.mu.Lock()
	for _, l := range br.legs {
		s.byDialog[l.Dialog.ID] = br
	}
	s.mu.Unlock()
	for _, l := range br.legs {
		br.listen(l)
	}
	return br
}

func (b *Bridge) listen(l *Leg) {
	l.Dialog.OnRequest("REFER", b.onRefer(l))
}

// Run holds the call until it is over and returns its status for the log:
// "ended", or the status of the destination it was handed to.
func (b *Bridge) Run(ctx context.Context) string {
	for {
		b.mu.Lock()
		a, c, changed, handoff, over := b.legs[0], b.legs[1], b.changed, b.handoff, b.over
		var ad, cd <-chan struct{}
		if a != nil && !b.gone[a] {
			ad = a.Done()
		}
		if c != nil && !b.gone[c] {
			cd = c.Done()
		}
		b.mu.Unlock()
		if over {
			<-b.done
			return b.status
		}
		if handoff != nil {
			select {
			case status := <-handoff:
				b.finish(status)
			case <-ctx.Done():
				b.finish("ended")
			}
			continue
		}
		select {
		case <-ctx.Done():
			b.finish("ended")
		case <-changed:
		case <-ad:
			b.left(a)
		case <-cd:
			b.left(c)
		}
	}
}

// left ends the call when a party hangs up, unless they are a transferor
// leaving while their transfer goes on.
func (b *Bridge) left(l *Leg) {
	b.mu.Lock()
	in := b.legs[0] == l || b.legs[1] == l
	if in && b.busy {
		b.gone[l] = true
	}
	stay := !in || b.busy
	b.mu.Unlock()
	if !stay {
		b.finish("ended")
	}
}

// finish hangs up both legs and ends the call.
func (b *Bridge) finish(status string) {
	b.mu.Lock()
	if b.over {
		b.mu.Unlock()
		return
	}
	b.over, b.status = true, status
	legs := b.legs
	b.legs = [2]*Leg{}
	b.mu.Unlock()
	b.s.mu.Lock()
	for _, l := range legs {
		if l != nil && b.s.byDialog[l.Dialog.ID] == b {
			delete(b.s.byDialog, l.Dialog.ID)
		}
	}
	b.s.mu.Unlock()
	for _, l := range legs {
		if l != nil {
			l.Release()
		}
	}
	b.cancel()
	close(b.done)
}

// rearm wakes Run to watch the current legs; b.mu is held.
func (b *Bridge) rearm() {
	close(b.changed)
	b.changed = make(chan struct{})
}

// swap replaces old with next in the call and bridges next to the other
// party, who must already be bridged to next.
func (b *Bridge) swap(old, next *Leg) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.over {
		return false
	}
	for i, l := range b.legs {
		if l == old {
			b.legs[i] = next
			b.rearm()
			b.s.mu.Lock()
			delete(b.s.byDialog, old.Dialog.ID)
			b.s.byDialog[next.Dialog.ID] = b
			b.s.mu.Unlock()
			b.listen(next)
			media.RelayReinvites(next.Dialog, media.EndpointOffer(next.EP), b.log)
			return true
		}
	}
	return false
}

// detach takes l out of the call without hanging it up, for a party moved
// to another call.
func (b *Bridge) detach(l *Leg) {
	b.mu.Lock()
	for i, x := range b.legs {
		if x == l {
			b.legs[i] = nil
		}
	}
	b.mu.Unlock()
	b.s.mu.Lock()
	if b.s.byDialog[l.Dialog.ID] == b {
		delete(b.s.byDialog, l.Dialog.ID)
	}
	b.s.mu.Unlock()
}

func (b *Bridge) other(l *Leg) *Leg {
	switch l {
	case b.legs[0]:
		return b.legs[1]
	case b.legs[1]:
		return b.legs[0]
	}
	return nil
}

// find returns the bridge and leg whose dialog is the one Replaces names.
func (s *Service) find(r replaces) (*Bridge, *Leg) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.byDialog {
		b.mu.Lock()
		for _, l := range b.legs {
			if l != nil && r.matches(l.Dialog) {
				b.mu.Unlock()
				return b, l
			}
		}
		b.mu.Unlock()
	}
	return nil, nil
}
