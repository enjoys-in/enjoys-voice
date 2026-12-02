package signal

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/rooms"
)

// Valkey channels relayed to browsers. Publishers: the call engine (call
// events), live transcription (transcript lines), the metrics and audit
// services. A browser only receives what it is entitled to.
const (
	ChannelCallEvents  = "voice:call-events"
	ChannelTranscripts = "voice:transcript-lines"
	ChannelMetrics     = "voice:metrics"
	ChannelAudit       = "voice:audit-events"
)

// feeds tracks transcript viewers and the latest metrics snapshot.
type feeds struct {
	mu       sync.Mutex
	watchers map[string]map[*client]struct{}
	metrics  json.RawMessage
}

func newFeeds() *feeds { return &feeds{watchers: map[string]map[*client]struct{}{}} }

func (f *feeds) watch(c *client, callID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	set := f.watchers[callID]
	if set == nil {
		set = map[*client]struct{}{}
		f.watchers[callID] = set
	}
	set[c] = struct{}{}
}

// unwatch stops one call's feed, or every call's when callID is empty.
func (f *feeds) unwatch(c *client, callID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, set := range f.watchers {
		if callID != "" && id != callID {
			continue
		}
		delete(set, c)
		if len(set) == 0 {
			delete(f.watchers, id)
		}
	}
}

func (f *feeds) drop(c *client) { f.unwatch(c, "") }

func (f *feeds) viewers(callID string) []*client {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*client, 0, len(f.watchers[callID]))
	for c := range f.watchers[callID] {
		out = append(out, c)
	}
	return out
}

// subscribeMetrics joins the metrics feed and paints the latest snapshot.
func (f *feeds) subscribeMetrics(c *client) {
	c.setFlag(&c.metrics, true)
	f.mu.Lock()
	last := f.metrics
	f.mu.Unlock()
	if last != nil {
		if out := withType("metrics", last); out != nil {
			c.sendRaw(out)
		}
	}
}

// Run relays the Valkey feeds until ctx ends; go-redis resubscribes after a
// dropped connection.
func (s *Server) Run(ctx context.Context) {
	if s.deps.PubSub == nil {
		return
	}
	sub := s.deps.PubSub.Subscribe(ctx, ChannelCallEvents, ChannelTranscripts, ChannelMetrics, ChannelAudit,
		rooms.EventsChannel, acd.EventsChannel)
	defer sub.Close()
	ch := sub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case m, ok := <-ch:
			if !ok {
				return
			}
			s.relay(m.Channel, []byte(m.Payload))
		}
	}
}

func (s *Server) relay(channel string, payload []byte) {
	switch channel {
	case ChannelCallEvents:
		s.relayCallEvent(payload)
	case ChannelTranscripts:
		s.relayTranscript(payload)
	case ChannelMetrics:
		s.relayMetrics(payload)
	case ChannelAudit:
		s.relayAudit(payload)
	case rooms.EventsChannel:
		s.relayConference(payload)
	case acd.EventsChannel:
		s.relayQueue(string(payload))
	}
}

// relayCallEvent turns {ext, event, data} into the user's call_event, with
// data's fields spread into the message as Node does.
func (s *Server) relayCallEvent(payload []byte) {
	var ev struct {
		Ext   string         `json:"ext"`
		Event string         `json:"event"`
		Data  map[string]any `json:"data"`
	}
	if json.Unmarshal(payload, &ev) != nil || ev.Ext == "" || ev.Event == "" {
		return
	}
	out := msg{}
	for k, v := range ev.Data {
		out[k] = v
	}
	out["type"], out["event"] = "call_event", ev.Event
	s.hub.deliver(ev.Ext, out)
}

func (s *Server) relayTranscript(payload []byte) {
	var line map[string]any
	if json.Unmarshal(payload, &line) != nil {
		return
	}
	callID, _ := line["callId"].(string)
	if callID == "" {
		return
	}
	if _, ok := line["createdAt"]; !ok {
		line["createdAt"] = time.Now().UTC().Format(time.RFC3339Nano)
	}
	b, err := marshal(msg{"type": "transcript_line", "line": line})
	if err != nil {
		return
	}
	for _, c := range s.feed.viewers(callID) {
		c.sendRaw(b)
	}
}

func (s *Server) relayMetrics(payload []byte) {
	out := withType("metrics", payload)
	if out == nil {
		return
	}
	s.feed.mu.Lock()
	s.feed.metrics = append(json.RawMessage(nil), payload...)
	s.feed.mu.Unlock()
	for _, c := range s.hub.all() {
		if c.flag(&c.metrics) {
			c.sendRaw(out)
		}
	}
}

func (s *Server) relayAudit(payload []byte) {
	var entry json.RawMessage
	if json.Unmarshal(payload, &entry) != nil {
		return
	}
	b, err := marshal(msg{"type": "audit_entry", "entry": entry})
	if err != nil {
		return
	}
	for _, c := range s.hub.all() {
		if c.flag(&c.audit) {
			c.sendRaw(b)
		}
	}
}

func (c *client) flag(f *bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return *f
}

// withType merges {"type": t} into a JSON object payload.
func withType(t string, payload []byte) []byte {
	var obj map[string]any
	if json.Unmarshal(payload, &obj) != nil {
		return nil
	}
	obj["type"] = t
	b, err := marshal(obj)
	if err != nil {
		return nil
	}
	return b
}
