package rooms

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

type fakeSchedules map[string]*Schedule

func (f fakeSchedules) Active(_ context.Context, id string) (*Schedule, error) { return f[id], nil }
func (f fakeSchedules) Reserved(_ context.Context, id string) (bool, error) {
	_, ok := f[id]
	return ok, nil
}

func TestRoomCapOverridesEngineCap(t *testing.T) {
	s, id, _ := setup(t, Config{MaxMembers: 16})
	ctx := context.Background()
	if err := s.SetOptions(ctx, id, Options{MaxMembers: 1, WaitHost: true}); err != nil {
		t.Fatal(err)
	}
	r, _ := s.Get(ctx, id)
	if r.MaxMembers != 1 || !r.WaitHost || r.Announce {
		t.Fatalf("options %+v", r.Options)
	}
	if got, _ := s.Admit(ctx, id, "1002"); got != Full {
		t.Fatalf("admit with one joined of cap 1 = %s", got)
	}
}

func TestScheduledRoomOpensAndCloses(t *testing.T) {
	addr := os.Getenv("ACD_TEST_VALKEY")
	if addr == "" {
		t.Skip("set ACD_TEST_VALKEY=host:port to run against Valkey")
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	ctx := context.Background()
	id := fmt.Sprint(900000 + time.Now().UnixNano()%99_999)
	t.Cleanup(func() {
		rdb.Del(ctx, roomKey(id), membersKey(id))
		rdb.SRem(ctx, roomsKey, id)
		rdb.Close()
	})
	s := NewStore(rdb, Config{MaxMembers: -1, PINMaxFailures: 3, PINLockout: time.Minute}).WithSchedules(fakeSchedules{
		id: {ID: id, Name: "Weekly", Host: "1001", PIN: "4321", Invitees: []Inviter{{Extension: "1002"}}, Options: Options{Quiet: true}},
	})
	if got, _ := s.Admit(ctx, id, "1003"); got != NotInvited {
		t.Fatalf("stranger admit = %s", got)
	}
	r, _ := s.Get(ctx, id)
	if r == nil || !r.Scheduled || !r.Quiet || r.Members["1002"].State != "invited" || r.Members["1002"].InvitedBy.Extension != "1001" {
		t.Fatalf("opened room %+v", r)
	}
	if got, _ := s.AdmitGuest(ctx, id, "4321", "test-sched-"+id); got != Admitted {
		t.Fatalf("guest admit = %s", got)
	}
	_ = s.Joined(ctx, id, "1002", "", "5")
	_ = s.Left(ctx, id, "1002")
	if n, _ := rdb.Exists(ctx, roomKey(id)).Result(); n != 0 {
		t.Fatal("scheduled room stayed open with only the invited host left")
	}
}
