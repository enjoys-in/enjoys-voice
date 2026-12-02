package rooms

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestManageRoom(t *testing.T) {
	addr := os.Getenv("ACD_TEST_VALKEY")
	if addr == "" {
		t.Skip("set ACD_TEST_VALKEY=host:port to run against Valkey")
	}
	ctx := context.Background()
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	defer rdb.Close()
	s := NewStore(rdb, cfg())
	sub := rdb.Subscribe(ctx, EventsChannel)
	defer sub.Close()
	if _, err := sub.Receive(ctx); err != nil {
		t.Fatal(err)
	}

	alice := &Inviter{Extension: "1001", Name: "Alice"}
	room, err := s.Create(ctx, "1001", "Alice", "  ", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(context.Background(), room.ID) })
	if len(room.ID) != 6 || len(room.PIN) != 6 || room.Name != "Conference" || !room.Members["1001"].IsHost {
		t.Fatalf("created %+v", room)
	}

	if ok, _ := s.Invite(ctx, room.ID, "1002", "Bob", alice, "join us", false); !ok {
		t.Fatal("invite")
	}
	s.Invite(ctx, room.ID, "1003", "", alice, "", false)
	got, _ := s.Get(ctx, room.ID)
	if inv, ok := got.InviteFor("1002"); !ok || inv.From != "1001" || inv.FromName != "Alice" || inv.Note != "join us" {
		t.Fatalf("invite for 1002: %+v %v", inv, ok)
	}
	if pending, _ := s.PendingInvites(ctx, "1003"); len(pending) != 1 || pending[0].RoomID != room.ID {
		t.Fatalf("pending %+v", pending)
	}

	s.Joined(ctx, room.ID, "1001", "Alice", "11")
	s.Joined(ctx, room.ID, "1002", "", "12")
	if ok, _ := s.Invite(ctx, room.ID, "1002", "Bob", alice, "", false); ok {
		t.Fatal("re-invited a joined member")
	}
	if ok, _ := s.EndInvite(ctx, room.ID, "1002"); ok {
		t.Fatal("ended the invite of a joined member")
	}
	if ok, _ := s.EndInvite(ctx, room.ID, "1003"); !ok {
		t.Fatal("end invite")
	}

	s.SetMuted(ctx, room.ID, "1002", true)
	s.SetDeaf(ctx, room.ID, "1002", true)
	s.SetLocked(ctx, room.ID, true)
	s.SetRecording(ctx, room.ID, "/rec/conf.wav")
	s.Invite(ctx, room.ID, "1004", "Dan", alice, "", true)
	got, _ = s.Get(ctx, room.ID)
	if m := got.Members["1002"]; !m.Muted || !m.Deaf {
		t.Fatalf("flags %+v", m)
	}
	if !got.Locked || got.Recording != "/rec/conf.wav" || got.Host != "1004" || got.Members["1001"].IsHost || !got.Members["1004"].IsHost {
		t.Fatalf("room %+v", got)
	}

	if err := s.Close(ctx, room.ID); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.Get(ctx, room.ID); r != nil {
		t.Fatal("not closed")
	}

	var events []string
	for {
		msg, err := sub.ReceiveTimeout(ctx, 500*time.Millisecond)
		if err != nil {
			break
		}
		var ev map[string]string
		json.Unmarshal([]byte(msg.(*redis.Message).Payload), &ev)
		if ev["roomId"] == room.ID {
			events = append(events, ev["type"]+":"+ev["ext"])
		}
	}
	want := "[updated: updated: invited:1002 updated: invited:1003 member_joined:1001 updated: member_joined:1002 updated: member_left:1003 updated: invite_ended:1003 updated: updated: updated: updated: updated: invited:1004 closed:]"
	if fmt.Sprint(events) != want {
		t.Fatalf("events %v", events)
	}
}
