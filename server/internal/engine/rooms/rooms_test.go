package rooms

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/redis/go-redis/v9"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

// setup connects to ACD_TEST_VALKEY and creates a room the way the Node
// service does: host 1001 joined, 1002 invited.
func setup(t *testing.T, cfg Config) (*Store, string, *redis.Client) {
	t.Helper()
	addr := os.Getenv("ACD_TEST_VALKEY")
	if addr == "" {
		t.Skip("set ACD_TEST_VALKEY=host:port to run against Valkey")
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	ctx := context.Background()
	id := fmt.Sprint(time.Now().UnixNano() % 1_000_000_000)
	caller := "test-" + id
	t.Cleanup(func() {
		rdb.Del(ctx, roomKey(id), membersKey(id), pinKey("fail", caller), pinKey("lock", caller))
		rdb.SRem(ctx, roomsKey, id)
		rdb.Close()
	})
	rdb.SAdd(ctx, roomsKey, id)
	rdb.HSet(ctx, roomKey(id), "id", id, "name", "Standup", "host", "1001", "createdAt", "1", "locked", "0", "recording", "", "pin", "123456")
	put := func(m Member) {
		b, _ := json.Marshal(m)
		rdb.HSet(ctx, membersKey(id), m.Extension, string(b))
	}
	put(Member{Extension: "1001", Name: "Alice", State: "joined", JoinedAt: 1, IsHost: true, MemberID: "7"})
	put(Member{Extension: "1002", Name: "Bob", State: "invited"})
	return NewStore(rdb, cfg), id, rdb
}

func cfg() Config { return Config{MaxMembers: 16, PINMaxFailures: 2, PINLockout: time.Minute} }

func TestAdmit(t *testing.T) {
	ctx := context.Background()
	s, id, rdb := setup(t, cfg())
	cases := map[string]Admission{"1001": Admitted, "1002": Admitted, "1003": NotInvited}
	for ext, want := range cases {
		if got, _ := s.Admit(ctx, id, ext); got != want {
			t.Errorf("%s: %s", ext, got)
		}
	}
	if got, _ := s.Admit(ctx, "nope", "1001"); got != NotFound {
		t.Errorf("missing room: %s", got)
	}
	rdb.HSet(ctx, roomKey(id), "locked", "1")
	if got, _ := s.Admit(ctx, id, "1002"); got != Locked {
		t.Errorf("locked: %s", got)
	}
	if got, _ := s.Admit(ctx, id, "1001"); got != Admitted {
		t.Errorf("a member already in may rejoin a locked room: %s", got)
	}
	rdb.HSet(ctx, roomKey(id), "locked", "0")
	s.cfg.MaxMembers = 1
	if got, _ := s.Admit(ctx, id, "1002"); got != Full {
		t.Errorf("full: %s", got)
	}
}

func TestAdmitGuestLocksOutGuessers(t *testing.T) {
	ctx := context.Background()
	s, id, _ := setup(t, cfg())
	caller := "test-" + id
	if got, _ := s.AdmitGuest(ctx, id, "123456", caller); got != Admitted {
		t.Fatalf("right pin: %s", got)
	}
	if got, _ := s.AdmitGuest(ctx, id, "000000", caller); got != InvalidPIN {
		t.Fatalf("first wrong pin: %s", got)
	}
	if got, _ := s.AdmitGuest(ctx, "nope", "123456", caller); got != PINBlocked {
		t.Fatalf("unknown room counts as wrong and locks out: %s", got)
	}
	if blocked, _ := s.GuestBlocked(ctx, caller); !blocked {
		t.Fatal("not blocked")
	}
	if got, _ := s.AdmitGuest(ctx, id, "123456", caller); got != PINBlocked {
		t.Fatalf("blocked caller with right pin: %s", got)
	}
}

func TestJoinLeaveAndEvents(t *testing.T) {
	ctx := context.Background()
	s, id, rdb := setup(t, cfg())
	sub := rdb.Subscribe(ctx, EventsChannel)
	defer sub.Close()
	if _, err := sub.Receive(ctx); err != nil {
		t.Fatal(err)
	}

	s.Ringing(ctx, id, "1002")
	s.Joined(ctx, id, "1002", "", "8")
	s.Guest(ctx, id, "5551234", "Phone")
	s.Joined(ctx, id, "5551234", "Phone", "9")
	room, _ := s.Get(ctx, id)
	if m := room.Members["1002"]; m.State != "joined" || m.Name != "Bob" || m.MemberID != "8" || m.IsHost {
		t.Fatalf("joined member: %+v", m)
	}

	s.Left(ctx, id, "1001")
	room, _ = s.Get(ctx, id)
	if room.Host != "1002" || !room.Members["1002"].IsHost {
		t.Fatalf("host not handed to the longest-joined member: %+v", room)
	}
	s.Left(ctx, id, "1002")
	s.Left(ctx, id, "5551234")
	if room, _ := s.Get(ctx, id); room != nil {
		t.Fatal("room not closed")
	}
	if ok, _ := rdb.SIsMember(ctx, roomsKey, id).Result(); ok {
		t.Fatal("room id still listed")
	}

	var got []string
	for range 12 {
		msg, err := sub.ReceiveTimeout(ctx, time.Second)
		if err != nil {
			break
		}
		var ev map[string]string
		json.Unmarshal([]byte(msg.(*redis.Message).Payload), &ev)
		got = append(got, ev["type"]+":"+ev["ext"])
	}
	want := "updated: member_joined:1002 updated: updated: member_joined:5551234 updated: member_left:1001 updated: member_left:1002 updated: member_left:5551234 closed:"
	if fmt.Sprint(got) != "["+want+"]" {
		t.Fatalf("events %v", got)
	}
}

type fakeMedia struct{ room, member, name string }

func (m *fakeMedia) Conference(_ context.Context, _ ivr.Call, room, member, name string, _ *drachtio.Request, _ *drachtio.Response) bool {
	m.room, m.member, m.name = room, member, name
	return true
}

type calls map[string]string

func (c calls) Retarget(_ context.Context, _, to string) error { c["to"] = to; return nil }
func (c calls) End(_ context.Context, _, s string, _ time.Time) error {
	c["status"] = s
	return nil
}

func TestRoute(t *testing.T) {
	s, id, _ := setup(t, cfg())
	m, c := &fakeMedia{}, calls{}
	r := &Route{Store: s, Media: m, Calls: c, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	req := &drachtio.Request{Request: newInvite()}
	call := &dispatch.Call{ID: "c1", Caller: "1002", CallerName: "Bob", Route: dialplan.Route{Type: dialplan.Conference, Target: id}}
	r.Handle(context.Background(), call, req, nil)
	if m.room != id || m.member != "1002" || m.name != "Bob" || c["to"] != "conf:"+id || c["status"] != "ended" {
		t.Fatalf("media %+v calls %v", m, c)
	}
}

func newInvite() *sip.Request {
	var u sip.Uri
	_ = sip.ParseUri("sip:conf123456@voice.test", &u)
	return sip.NewRequest(sip.INVITE, u)
}
