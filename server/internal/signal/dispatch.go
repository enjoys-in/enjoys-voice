package signal

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
)

// inbound is any message a browser sends; fields are read by type.
type inbound struct {
	Type   string          `json:"type"`
	Action string          `json:"action"`
	Target string          `json:"target"`
	Peer   string          `json:"peer"`
	CallID string          `json:"callId"`
	Ext    string          `json:"ext"`
	Data   json.RawMessage `json:"data"`
	raw    []byte
}

func (s *Server) dispatch(ctx context.Context, cl *client, data []byte) {
	var m inbound
	if err := json.Unmarshal(data, &m); err != nil {
		cl.send(msg{"type": "error", "message": "Invalid JSON"})
		return
	}
	m.raw = data
	switch m.Type {
	case "auth", "register":
		s.sendRegistered(cl)
	case "call":
		s.callSignal(ctx, cl, m)
	case "presence", "get_online_users":
		s.sendPresence(ctx, cl, s.presence(ctx))
	case "lookup":
		s.lookup(ctx, cl, m.Target)
	case "recording":
		s.recording(cl, m)
	case "subscribe_metrics":
		s.feed.subscribeMetrics(cl)
	case "unsubscribe_metrics":
		cl.setFlag(&cl.metrics, false)
	case "subscribe_audit":
		s.subscribeAudit(ctx, cl)
	case "unsubscribe_audit":
		cl.setFlag(&cl.audit, false)
	case "subscribe_transcript":
		s.subscribeTranscript(ctx, cl, m.CallID)
	case "unsubscribe_transcript":
		s.feed.unwatch(cl, m.CallID)
	case "conference":
		s.conference(ctx, cl, m)
	case "subscribe_queues", "queue":
		s.queues(ctx, cl, m)
	case "unsubscribe_queues":
		cl.setFlag(&cl.queues, false)
	default:
		cl.send(msg{"type": "error", "message": "Unknown type: " + m.Type})
	}
}

func (c *client) setFlag(flag *bool, on bool) {
	c.mu.Lock()
	*flag = on
	c.mu.Unlock()
}

// callSignal relays an app-level call signal to the target's connections.
func (s *Server) callSignal(ctx context.Context, cl *client, m inbound) {
	out := msg{"type": "call_event", "event": m.Action, "from": cl.ext, "fromName": s.nameOf(ctx, cl.ext)}
	if len(m.Data) > 0 {
		out["data"] = m.Data
	}
	if !s.hub.deliver(m.Target, out) {
		cl.send(msg{"type": "call_event", "event": "user_offline", "target": m.Target})
	}
}

// lookup resolves an extension, username or phone number to public profile
// fields, so a caller can show a name before the call connects.
func (s *Server) lookup(ctx context.Context, cl *client, target string) {
	target = strings.TrimSpace(target)
	if target == "" {
		cl.send(msg{"type": "lookup_result", "target": "", "found": false})
		return
	}
	u, err := s.deps.Users.GetByExtension(ctx, target)
	if err != nil || u == nil {
		u, err = s.deps.Users.GetByMobile(ctx, target)
	}
	if err != nil || u == nil {
		cl.send(msg{"type": "lookup_result", "target": target, "found": false})
		return
	}
	cl.send(msg{"type": "lookup_result", "target": target, "found": true, "extension": u.Extension, "name": u.Name, "mobile": u.Mobile})
}

// presence lists every user with online (connected here) and registered
// (live SIP registration) flags.
func (s *Server) presence(ctx context.Context) []msg {
	users, err := s.deps.Users.GetAll(ctx)
	if err != nil {
		s.log.Warn("presence: user list failed", "err", err)
		return nil
	}
	out := make([]msg, 0, len(users))
	for _, u := range users {
		reg, _ := s.deps.Registrations.Get(ctx, u.Extension)
		out = append(out, msg{
			"extension": u.Extension, "name": u.Name, "username": u.Username,
			"online": s.hub.online(u.Extension), "registered": reg != nil,
		})
	}
	return out
}

// sendPresence sends the list without the client's own entry.
func (s *Server) sendPresence(_ context.Context, cl *client, users []msg) {
	others := make([]msg, 0, len(users))
	for _, u := range users {
		if u["extension"] != cl.ext {
			others = append(others, u)
		}
	}
	cl.send(msg{"type": "online_users", "users": others})
}

func (s *Server) broadcastPresence(ctx context.Context) {
	clients := s.hub.all()
	if len(clients) == 0 {
		return
	}
	users := s.presence(ctx)
	for _, c := range clients {
		s.sendPresence(ctx, c, users)
	}
}

func (s *Server) nameOf(ctx context.Context, ext string) string {
	if u, err := s.deps.Users.GetByExtension(ctx, ext); err == nil && u != nil {
		return u.Name
	}
	return ""
}

var extSafe = regexp.MustCompile(`[^a-zA-Z0-9]`)

// recording coordinates in-call recording: the browser records locally,
// the peer is told (consent), and the finished audio is uploaded to save.
func (s *Server) recording(cl *client, m inbound) {
	callID := orDefault(m.CallID, "unknown")
	switch m.Action {
	case "start", "stop":
		event := map[string]string{"start": "recording_started", "stop": "recording_stopped"}[m.Action]
		if m.Peer != "" {
			s.hub.deliver(m.Peer, msg{"type": "call_event", "event": event, "from": cl.ext, "callId": callID})
		}
		cl.send(msg{"type": "recording_event", "event": map[string]string{"start": "started", "stop": "stopped"}[m.Action], "callId": callID})
	case "save":
		s.saveRecording(cl, m)
	default:
		cl.send(msg{"type": "error", "message": "Unknown recording action: " + m.Action})
	}
}

func (s *Server) saveRecording(cl *client, m inbound) {
	var body struct {
		Data string `json:"data"`
		Ext  string `json:"ext"`
	}
	if err := json.Unmarshal(m.raw, &body); err != nil || body.Data == "" {
		cl.send(msg{"type": "recording_event", "event": "error", "message": "No audio data"})
		return
	}
	audio, err := base64.StdEncoding.DecodeString(body.Data)
	if err != nil {
		cl.send(msg{"type": "recording_event", "event": "error", "message": "No audio data"})
		return
	}
	ext := extSafe.ReplaceAllString(body.Ext, "")
	if len(ext) > 5 {
		ext = ext[:5]
	}
	if ext == "" {
		ext = "webm"
	}
	now := time.Now()
	relDir := filepath.Join(extSafe.ReplaceAllString(cl.ext, ""), now.Format("20060102"))
	dir := filepath.Join(s.cfg.RecordingsDir, relDir)
	name := fmt.Sprintf("call_%d.%s", now.UnixMilli(), ext)
	if err := os.MkdirAll(dir, 0o755); err != nil || os.WriteFile(filepath.Join(dir, name), audio, 0o644) != nil {
		s.log.Warn("recording save failed", "ext", cl.ext, "err", err)
		cl.send(msg{"type": "recording_event", "event": "error", "message": "Failed to save recording"})
		return
	}
	rel := filepath.ToSlash(filepath.Join(relDir, name))
	s.log.Info("call recording saved", "file", rel, "bytes", len(audio))
	cl.send(msg{"type": "recording_event", "event": "saved", "file": rel, "callId": m.CallID, "size": len(audio)})
}

// subscribeTranscript lets admins and the call's own participants watch its
// live transcript.
func (s *Server) subscribeTranscript(ctx context.Context, cl *client, callID string) {
	if callID == "" {
		cl.send(msg{"type": "error", "message": "Not authenticated"})
		return
	}
	if !s.canWatch(ctx, cl.ext, callID) {
		cl.send(msg{"type": "error", "message": "Not allowed to watch this call"})
		return
	}
	s.feed.watch(cl, callID)
}

func (s *Server) canWatch(ctx context.Context, ext, callID string) bool {
	if slices.Contains(s.cfg.AdminExtensions, ext) {
		return true
	}
	call, err := s.deps.Calls.GetByCallID(ctx, callID)
	return err == nil && call != nil && slices.Contains([]string{call.FromExt, call.ToExt, call.From, call.To}, ext)
}

// subscribeAudit joins the live audit feed and paints recent history first.
func (s *Server) subscribeAudit(ctx context.Context, cl *client) {
	cl.setFlag(&cl.audit, true)
	if s.deps.Audit == nil {
		return
	}
	logs, err := s.deps.Audit.Query(ctx, repository.AuditQuery{Limit: 50})
	if err != nil {
		s.log.Warn("audit history failed", "err", err)
		return
	}
	entries := make([]msg, 0, len(logs))
	for _, l := range logs {
		entries = append(entries, auditEntry(l))
	}
	cl.send(msg{"type": "audit_history", "entries": entries})
}

// auditEntry maps a stored audit row onto the dashboard's entry shape.
func auditEntry(l models.AuditLog) msg {
	e := msg{"id": fmt.Sprint(l.ID), "timestamp": l.CreatedAt.Format(time.RFC3339Nano), "userId": "", "extension": l.Extension, "event": l.Event}
	var meta map[string]any
	if json.Unmarshal([]byte(l.Detail), &meta) == nil {
		e["metadata"] = meta
	} else if l.Detail != "" {
		e["metadata"] = msg{"detail": l.Detail}
	}
	return e
}

// conference is filled in by the conference part; until then rooms report
// unavailable, as Node does without a conference service.
func (s *Server) conference(_ context.Context, cl *client, _ inbound) {
	cl.send(msg{"type": "conference_event", "event": "error", "message": "Conferencing unavailable"})
}

// queues is filled in by the queue part.
func (s *Server) queues(_ context.Context, cl *client, _ inbound) {
	cl.send(msg{"type": "queue_event", "event": "error", "message": "Queues unavailable"})
}
