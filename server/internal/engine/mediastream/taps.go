package mediastream

import (
	"context"
	"errors"
	"sync"
)

var errNotWaiting = errors.New("nothing is waiting for this channel's audio")

// Taps hands a channel's stream to whoever attached to that channel before
// asking FreeSWITCH to stream it, such as an AI agent in an IVR call.
type Taps struct {
	mu      sync.Mutex
	waiting map[string]Consumer
}

// Attach routes the channel's next stream to c until detach is called.
func (t *Taps) Attach(channel string, c Consumer) (detach func()) {
	t.mu.Lock()
	if t.waiting == nil {
		t.waiting = map[string]Consumer{}
	}
	t.waiting[channel] = c
	t.mu.Unlock()
	return func() {
		t.mu.Lock()
		if t.waiting[channel] == c {
			delete(t.waiting, channel)
		}
		t.mu.Unlock()
	}
}

func (t *Taps) Open(_ context.Context, s Stream) (Consumer, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	c, ok := t.waiting[s.UUID]
	if !ok {
		return nil, errNotWaiting
	}
	return c, nil
}
