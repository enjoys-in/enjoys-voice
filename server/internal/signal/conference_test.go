package signal

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/rooms"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

// fakeRooms is an in-memory rooms store recording the calls made to it.
type fakeRooms struct {
	mu    sync.Mutex
	rooms map[string]*rooms.Room
	next  int
	log   []string
}

func newFakeRooms() *fakeRooms { return &fakeRooms{rooms: map[string]*rooms.Room{}, next: 100000} }

func (f *fakeRooms) record(format string, args ...any) {
	f.log = append(f.log, fmt.Sprintf(format, args...))
}

func (f *fakeRooms) Create(_ context.Context, host, hostName, name string, by *rooms.Inviter) (*rooms.Room, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	id := fmt.Sprint(f.next)
	r := &rooms.Room{ID: id, Name: orDefault(name, "Conference"), Host: host, PIN: "123456",
		Members: map[string]rooms.Member{host: {Extension: host, Name: hostName, State: "invited", IsHost: true, InvitedBy: by}}}
	f.rooms[id] = r
	f.record("create %s host=%s", id, host)
	return r, nil
}

func (f *fakeRooms) Invite(_ context.Context, id, ext, name string, by *rooms.Inviter, note string, asHost bool) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.rooms[id]
	if r == nil || r.Members[ext].State == "joined" {
		return false, nil
	}
	r.Members[ext] = rooms.Member{Extension: ext, Name: name, State: "invited", IsHost: asHost, InvitedBy: by, Note: note}
	if asHost {
		r.Host = ext
	}
	f.record("invite %s %s note=%q host=%v", id, ext, note, asHost)
	return true, nil
}

func (f *fakeRooms) EndInvite(_ context.Context, id, ext string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("endinvite %s %s", id, ext)
	if r := f.rooms[id]; r != nil && r.Members[ext].State == "invited" {
		delete(r.Members, ext)
		return true, nil
	}
	return false, nil
}

func (f *fakeRooms) Left(_ context.Context, id, ext string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("left %s %s", id, ext)
	if r := f.rooms[id]; r != nil {
		delete(r.Members, ext)
	}
	return nil
}

func (f *fakeRooms) Get(_ context.Context, id string) (*rooms.Room, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.rooms[id]
	if r == nil {
		return nil, nil
	}
	cp := *r
	cp.Members = map[string]rooms.Member{}
	for k, v := range r.Members {
		cp.Members[k] = v
	}
	return &cp, nil
}

func (f *fakeRooms) setMember(id, ext string, fn func(*rooms.Member)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.rooms[id].Members[ext]
	fn(&m)
	f.rooms[id].Members[ext] = m
}

func (f *fakeRooms) SetMuted(_ context.Context, id, ext string, on bool) error {
	f.setMember(id, ext, func(m *rooms.Member) { m.Muted = on })
	return nil
}
func (f *fakeRooms) SetDeaf(_ context.Context, id, ext string, on bool) error {
	f.setMember(id, ext, func(m *rooms.Member) { m.Deaf = on })
	return nil
}
func (f *fakeRooms) SetLocked(_ context.Context, id string, locked bool) error {
	f.mu.Lock()
	f.rooms[id].Locked = locked
	f.mu.Unlock()
	return nil
}
func (f *fakeRooms) SetRecording(_ context.Context, id, file string) error {
	f.mu.Lock()
	f.rooms[id].Recording = file
	f.mu.Unlock()
	return nil
}
func (f *fakeRooms) SetOptions(_ context.Context, id string, o rooms.Options) error {
	f.mu.Lock()
	f.rooms[id].Options = o
	f.mu.Unlock()
	return nil
}
func (f *fakeRooms) Close(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("close %s", id)
	delete(f.rooms, id)
	return nil
}
func (f *fakeRooms) PendingInvites(_ context.Context, ext string) ([]rooms.PendingInvite, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []rooms.PendingInvite
	for _, r := range f.rooms {
		if inv, ok := r.InviteFor(ext); ok {
			out = append(out, inv)
		}
	}
	return out, nil
}

type fakeMedia struct {
	calls []string
	fail  bool
}

func (m *fakeMedia) Control(_ context.Context, room, action, member, file string) (string, error) {
	m.calls = append(m.calls, strings.TrimSpace(fmt.Sprintf("%s %s %s %s", room, action, member, file)))
	if m.fail {
		return "", errControlFailed
	}
	if action == "record_start" {
		return "/rec/" + room + ".wav", nil
	}
	return "", nil
}

func (m *fakeMedia) Dial(_ context.Context, room, number, by string) error {
	m.calls = append(m.calls, fmt.Sprintf("%s dial %s %s", room, number, by))
	if m.fail {
		return errControlFailed
	}
	return nil
}

func confServer(t *testing.T) (*Server, *fakeRooms, *fakeMedia) {
	s := testServer(t)
	fr, fm := newFakeRooms(), &fakeMedia{}
	s.deps.Rooms, s.deps.ConfMedia = fr, fm
	return s, fr, fm
}

func send(s *Server, c *client, body string) { s.dispatch(context.Background(), c, []byte(body)) }

// joinedRoom makes a room with 1001 (host) and 1002 joined.
func joinedRoom(t *testing.T, s *Server, fr *fakeRooms, host *client) string {
	t.Helper()
	send(s, host, `{"type":"conference","action":"start","invite":["1002"]}`)
	id := next(t, host)["roomId"].(string)
	fr.setMember(id, "1001", func(m *rooms.Member) { m.State, m.MemberID = "joined", "1" })
	fr.setMember(id, "1002", func(m *rooms.Member) { m.State, m.MemberID = "joined", "2" })
	return id
}

func TestStartCreatesRoomAndInvitesRealUsersOnly(t *testing.T) {
	s, fr, _ := confServer(t)
	host := connect(s, "1001")
	send(s, host, `{"type":"conference","action":"start","invite":["1001","1002","9999"],"transferTarget":"1002"}`)
	m := next(t, host)
	room := m["room"].(map[string]any)
	if m["event"] != "created" || room["hostExtension"] != "1001" || room["pin"] != "123456" {
		t.Fatalf("created: %v", m)
	}
	want := []string{"create 100001 host=1001", `invite 100001 1002 note="Alice wants to hand a call over to you" host=false`}
	if strings.Join(fr.log, "|") != strings.Join(want, "|") {
		t.Fatalf("store calls %v", fr.log)
	}
}

func TestUnansweredInvitesExpire(t *testing.T) {
	s, fr, _ := confServer(t)
	s.conf.ttl = 10 * time.Millisecond
	host := connect(s, "1001")
	send(s, host, `{"type":"conference","action":"start","invite":["1002"]}`)
	time.Sleep(60 * time.Millisecond)
	fr.mu.Lock()
	defer fr.mu.Unlock()
	if !strings.Contains(strings.Join(fr.log, "|"), "endinvite 100001 1002") {
		t.Fatalf("invite not withdrawn: %v", fr.log)
	}
}

func TestControlPermissions(t *testing.T) {
	s, fr, fm := confServer(t)
	host, bob := connect(s, "1001"), connect(s, "1002")
	id := joinedRoom(t, s, fr, host)
	drain(bob)

	send(s, bob, fmt.Sprintf(`{"type":"conference","action":"deaf","roomId":"%s","target":"1001","deaf":true}`, id))
	if m := next(t, bob); m["message"] != "Only the host can do that" {
		t.Fatalf("non-host deaf: %v", m)
	}
	send(s, host, fmt.Sprintf(`{"type":"conference","action":"mute","roomId":"%s","target":"1002","muted":true}`, id))
	send(s, host, fmt.Sprintf(`{"type":"conference","action":"mute","roomId":"%s","target":"1002","muted":false}`, id))
	if m := next(t, host); m["message"] != "Only the host can mute others, and only members can unmute themselves" {
		t.Fatalf("host unmuting others: %v", m)
	}
	send(s, bob, fmt.Sprintf(`{"type":"conference","action":"mute","roomId":"%s","target":"1002","muted":false}`, id))
	send(s, host, fmt.Sprintf(`{"type":"conference","action":"record","roomId":"%s","recording":true}`, id))
	send(s, host, fmt.Sprintf(`{"type":"conference","action":"lock","roomId":"%s","locked":true}`, id))

	want := []string{id + " mute 2", id + " unmute 2", id + " record_start", id + " lock"}
	if strings.Join(fm.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("media calls %v", fm.calls)
	}
	room, _ := fr.Get(context.Background(), id)
	if room.Members["1002"].Muted || room.Recording != "/rec/"+id+".wav" || !room.Locked {
		t.Fatalf("room state %+v", room)
	}
}

func TestKickCancelsAnInviteAndHangsUpAMember(t *testing.T) {
	s, fr, fm := confServer(t)
	host := connect(s, "1001")
	id := joinedRoom(t, s, fr, host)
	if _, err := fr.Invite(context.Background(), id, "1003", "Carol", nil, "", false); err != nil {
		t.Fatal(err)
	}
	send(s, host, fmt.Sprintf(`{"type":"conference","action":"kick","roomId":"%s","target":"1003"}`, id))
	send(s, host, fmt.Sprintf(`{"type":"conference","action":"kick","roomId":"%s","target":"1002"}`, id))
	if !strings.Contains(strings.Join(fr.log, "|"), "endinvite "+id+" 1003") || strings.Join(fm.calls, "|") != id+" hup 2" {
		t.Fatalf("store %v media %v", fr.log, fm.calls)
	}
}

func TestFailedMediaCommandLeavesStateAlone(t *testing.T) {
	s, fr, fm := confServer(t)
	host := connect(s, "1001")
	id := joinedRoom(t, s, fr, host)
	fm.fail = true
	send(s, host, fmt.Sprintf(`{"type":"conference","action":"lock","roomId":"%s","locked":true}`, id))
	if m := next(t, host); m["message"] != "Lock failed" {
		t.Fatalf("got %v", m)
	}
	if room, _ := fr.Get(context.Background(), id); room.Locked {
		t.Fatal("room marked locked")
	}
}

func TestBlindTransferFallsBackToTheTransferer(t *testing.T) {
	s, fr, fm := confServer(t)
	alice := connect(s, "1001")
	send(s, alice, `{"type":"conference","action":"transfer","peer":"1002","target":"1003"}`)
	if m := next(t, alice); m["message"] != "Transfer needs another user on the call and a different target" {
		t.Fatalf("unknown target accepted: %v", m)
	}
	s.deps.Users.(fakeUsers)["1003"] = models.User{Extension: "1003", Name: "Carol", Username: "carol"}
	send(s, alice, `{"type":"conference","action":"transfer","peer":"1002","target":"1003"}`)
	m := next(t, alice)
	id := m["roomId"].(string)
	if m["event"] != "transfer_started" {
		t.Fatalf("got %v", m)
	}
	room, _ := fr.Get(context.Background(), id)
	if room.Host != "1002" || room.Members["1003"].Note != "Alice is transferring Bob to you" {
		t.Fatalf("room %+v", room)
	}

	s.relayConference([]byte(fmt.Sprintf(`{"type":"member_left","roomId":"%s","ext":"1003"}`, id)))
	room, _ = fr.Get(context.Background(), id)
	if room.Host != "1001" || room.Members["1001"].Note != "Transfer to Carol failed. Bob is waiting" {
		t.Fatalf("call-back not sent: %+v", room.Members["1001"])
	}

	s.relayConference([]byte(fmt.Sprintf(`{"type":"member_left","roomId":"%s","ext":"1001"}`, id)))
	if len(fm.calls) != 1 || fm.calls[0] != id+" hup_all" || !strings.Contains(strings.Join(fr.log, "|"), "close "+id) {
		t.Fatalf("room not ended: media %v store %v", fm.calls, fr.log)
	}
}

func TestRoomEventsReachTheRightBrowsers(t *testing.T) {
	s, fr, _ := confServer(t)
	host, bob, outsider := connect(s, "1001"), connect(s, "1002"), connect(s, "1005")
	id := joinedRoom(t, s, fr, host)
	drain(bob)

	s.relayConference([]byte(fmt.Sprintf(`{"type":"updated","roomId":"%s"}`, id)))
	for _, c := range []*client{host, bob} {
		if m := next(t, c); m["event"] != "roster" {
			t.Fatalf("member got %v", m)
		}
	}
	if len(outsider.out) != 0 {
		t.Fatal("roster leaked to a non-member")
	}
	s.relayConference([]byte(fmt.Sprintf(`{"type":"invite_ended","roomId":"%s","ext":"1002"}`, id)))
	if m := next(t, bob); m["event"] != "invite_cancelled" {
		t.Fatalf("got %v", m)
	}
	s.relayConference([]byte(fmt.Sprintf(`{"type":"closed","roomId":"%s"}`, id)))
	if m := next(t, outsider); m["event"] != "closed" {
		t.Fatalf("closed goes to everyone: %v", m)
	}
}

func TestPendingInvitesAreResentOnConnect(t *testing.T) {
	s, fr, _ := confServer(t)
	room, _ := fr.Create(context.Background(), "1001", "Alice", "", nil)
	_, _ = fr.Invite(context.Background(), room.ID, "1002", "Bob", &rooms.Inviter{Extension: "1001", Name: "Alice"}, "", false)
	bob := connect(s, "1002")
	s.onConnect(context.Background(), bob)
	if m := next(t, bob); m["event"] != "invited" || m["roomId"] != room.ID || m["fromName"] != "Alice" {
		t.Fatalf("got %v", m)
	}
}

func TestInvitingAPhoneNumberDialsIt(t *testing.T) {
	s, fr, fm := confServer(t)
	host := connect(s, "1001")
	id := joinedRoom(t, s, fr, host)

	send(s, host, fmt.Sprintf(`{"type":"conference","action":"invite","roomId":"%s","target":"+919876543210"}`, id))
	send(s, host, fmt.Sprintf(`{"type":"conference","action":"invite","roomId":"%s","target":"1005"}`, id))
	if strings.Join(fm.calls, "|") != id+" dial +919876543210 1001" {
		t.Fatalf("media calls %v", fm.calls)
	}
}

func TestStartStoresRoomOptions(t *testing.T) {
	s, fr, _ := confServer(t)
	host := connect(s, "1001")
	send(s, host, `{"type":"conference","action":"start","options":{"maxMembers":500,"announce":true}}`)
	id := next(t, host)["roomId"].(string)
	room, _ := fr.Get(context.Background(), id)
	if room.MaxMembers != maxRoomMembers || !room.Announce {
		t.Fatalf("options %+v", room.Options)
	}
}
