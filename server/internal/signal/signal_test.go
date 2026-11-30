package signal

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

type fakeUsers map[string]models.User

func (f fakeUsers) GetAll(context.Context) ([]models.User, error) {
	out := make([]models.User, 0, len(f))
	for _, u := range f {
		out = append(out, u)
	}
	return out, nil
}
func (f fakeUsers) GetByExtension(_ context.Context, ext string) (*models.User, error) {
	if u, ok := f[ext]; ok {
		return &u, nil
	}
	return nil, nil
}
func (f fakeUsers) GetByMobile(_ context.Context, mobile string) (*models.User, error) {
	for _, u := range f {
		if u.Mobile == mobile {
			return &u, nil
		}
	}
	return nil, nil
}

type fakeRegs map[string]bool

func (f fakeRegs) Get(_ context.Context, ext string) (*store.Registration, error) {
	if f[ext] {
		return &store.Registration{}, nil
	}
	return nil, nil
}

type fakeCalls map[string]models.CallRecord

func (f fakeCalls) GetByCallID(_ context.Context, id string) (*models.CallRecord, error) {
	if c, ok := f[id]; ok {
		return &c, nil
	}
	return nil, nil
}

func testServer(t *testing.T) *Server {
	t.Helper()
	users := fakeUsers{
		"1001": {Extension: "1001", Name: "Alice", Username: "alice", Mobile: "+911111111111"},
		"1002": {Extension: "1002", Name: "Bob", Username: "bob"},
	}
	return New(Config{AdminExtensions: []string{"1009"}, RecordingsDir: t.TempDir()}, Deps{
		Users: users, Registrations: fakeRegs{"1002": true},
		Calls: fakeCalls{"call-1": {FromExt: "1001", ToExt: "1002"}},
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

// connect registers a socket-less client whose outbound messages can be read.
func connect(s *Server, ext string) *client {
	c := newClient(nil, ext, 0, func() {})
	if u, _ := s.deps.Users.GetByExtension(context.Background(), ext); u != nil {
		c.name, c.username = u.Name, u.Username
	}
	s.hub.add(c)
	return c
}

func next(t *testing.T, c *client) map[string]any {
	t.Helper()
	select {
	case b := <-c.out:
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	default:
		t.Fatal("no message")
		return nil
	}
}

func drain(c *client) {
	for len(c.out) > 0 {
		<-c.out
	}
}

func TestPresenceListsOthersWithOnlineAndRegistered(t *testing.T) {
	s := testServer(t)
	alice := connect(s, "1001")
	s.dispatch(context.Background(), alice, []byte(`{"type":"presence"}`))
	m := next(t, alice)
	users := m["users"].([]any)
	if m["type"] != "online_users" || len(users) != 1 {
		t.Fatalf("got %v", m)
	}
	bob := users[0].(map[string]any)
	if bob["extension"] != "1002" || bob["online"] != false || bob["registered"] != true {
		t.Fatalf("bob entry %v", bob)
	}
}

func TestCallSignalReachesEveryTabOrReportsOffline(t *testing.T) {
	s := testServer(t)
	alice := connect(s, "1001")
	s.dispatch(context.Background(), alice, []byte(`{"type":"call","target":"1002","action":"ring"}`))
	if m := next(t, alice); m["event"] != "user_offline" || m["target"] != "1002" {
		t.Fatalf("offline: %v", m)
	}

	tab1, tab2 := connect(s, "1002"), connect(s, "1002")
	s.dispatch(context.Background(), alice, []byte(`{"type":"call","target":"1002","action":"ring","data":{"x":1}}`))
	for _, tab := range []*client{tab1, tab2} {
		m := next(t, tab)
		if m["type"] != "call_event" || m["event"] != "ring" || m["from"] != "1001" || m["fromName"] != "Alice" {
			t.Fatalf("tab got %v", m)
		}
	}
}

func TestLookupByExtensionThenPhone(t *testing.T) {
	s := testServer(t)
	c := connect(s, "1002")
	s.dispatch(context.Background(), c, []byte(`{"type":"lookup","target":"+911111111111"}`))
	if m := next(t, c); m["found"] != true || m["extension"] != "1001" || m["name"] != "Alice" {
		t.Fatalf("by phone: %v", m)
	}
	s.dispatch(context.Background(), c, []byte(`{"type":"lookup","target":"9999"}`))
	if m := next(t, c); m["found"] != false {
		t.Fatalf("unknown: %v", m)
	}
}

func TestTranscriptOnlyForAdminsAndParticipants(t *testing.T) {
	s := testServer(t)
	stranger, admin, caller := connect(s, "1005"), connect(s, "1009"), connect(s, "1001")
	for _, c := range []*client{stranger, admin, caller} {
		s.dispatch(context.Background(), c, []byte(`{"type":"subscribe_transcript","callId":"call-1"}`))
	}
	if m := next(t, stranger); m["message"] != "Not allowed to watch this call" {
		t.Fatalf("stranger: %v", m)
	}
	s.relay(ChannelTranscripts, []byte(`{"callId":"call-1","speaker":"caller","text":"hi"}`))
	for _, c := range []*client{admin, caller} {
		m := next(t, c)
		line := m["line"].(map[string]any)
		if m["type"] != "transcript_line" || line["text"] != "hi" || line["createdAt"] == nil {
			t.Fatalf("viewer got %v", m)
		}
	}
	if len(stranger.out) != 0 {
		t.Fatal("stranger received a line")
	}
}

func TestCallEventsSpreadDataForTheUserOnly(t *testing.T) {
	s := testServer(t)
	alice, bob := connect(s, "1001"), connect(s, "1002")
	s.relay(ChannelCallEvents, []byte(`{"ext":"1001","event":"voicemail","data":{"id":7}}`))
	m := next(t, alice)
	if m["type"] != "call_event" || m["event"] != "voicemail" || m["id"] != float64(7) {
		t.Fatalf("got %v", m)
	}
	if len(bob.out) != 0 {
		t.Fatal("event leaked to another user")
	}
}

func TestMetricsAndAuditOnlyForSubscribers(t *testing.T) {
	s := testServer(t)
	watcher, other := connect(s, "1001"), connect(s, "1002")
	s.relay(ChannelMetrics, []byte(`{"activeCalls":2}`))
	s.dispatch(context.Background(), watcher, []byte(`{"type":"subscribe_metrics"}`))
	if m := next(t, watcher); m["type"] != "metrics" || m["activeCalls"] != float64(2) {
		t.Fatalf("latest snapshot on subscribe: %v", m)
	}
	s.dispatch(context.Background(), watcher, []byte(`{"type":"subscribe_audit"}`))
	s.relay(ChannelAudit, []byte(`{"event":"register","extension":"1002"}`))
	if m := next(t, watcher); m["type"] != "audit_entry" {
		t.Fatalf("audit: %v", m)
	}
	if len(other.out) != 0 {
		t.Fatal("non-subscriber got a feed")
	}
}

func TestRecordingSavedUnderTheUsersFolder(t *testing.T) {
	s := testServer(t)
	c := connect(s, "1001")
	s.dispatch(context.Background(), c, []byte(`{"type":"recording","action":"save","callId":"call-1","ext":"we/bm","data":"aGVsbG8="}`))
	m := next(t, c)
	if m["event"] != "saved" || m["size"] != float64(5) {
		t.Fatalf("got %v", m)
	}
	b, err := os.ReadFile(filepath.Join(s.cfg.RecordingsDir, filepath.FromSlash(m["file"].(string))))
	if err != nil || string(b) != "hello" {
		t.Fatalf("file %q %v", b, err)
	}
	if filepath.Ext(m["file"].(string)) != ".webm" {
		t.Fatalf("extension not sanitised: %v", m["file"])
	}
}

func TestOriginPolicy(t *testing.T) {
	dev := New(Config{}, Deps{})
	prod := New(Config{AllowedOrigins: []string{"https://voice.enjoys.in"}}, Deps{})
	cases := []struct {
		s      *Server
		origin string
		ok     bool
	}{
		{dev, "", true},
		{dev, "http://localhost:4500", true},
		{dev, "https://evil.example", false},
		{prod, "https://voice.enjoys.in", true},
		{prod, "http://localhost:4500", false},
	}
	for _, tc := range cases {
		if tc.s.allowedOrigin(tc.origin) != tc.ok {
			t.Errorf("%q: want %v", tc.origin, tc.ok)
		}
	}
}

func TestPresenceBroadcastOnDisconnectExcludesTheGoneUser(t *testing.T) {
	s := testServer(t)
	alice, bob := connect(s, "1001"), connect(s, "1002")
	drain(alice)
	s.hub.remove(bob)
	s.broadcastPresence(context.Background())
	users := next(t, alice)["users"].([]any)
	if users[0].(map[string]any)["online"] != false {
		t.Fatalf("bob should be offline: %v", users)
	}
}
