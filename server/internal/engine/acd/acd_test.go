package acd

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestParseQueues(t *testing.T) {
	got := ParseQueues(" Sales:Sales Team:1001, 1002:round-robin ; support::1003 ; :x:1004 ; empty:E: ; vip:VIP:1005:bogus")
	want := []Queue{
		{ID: "sales", Name: "Sales Team", Strategy: RoundRobin, Agents: []string{"1001", "1002"}},
		{ID: "support", Name: "support", Strategy: LongestIdle, Agents: []string{"1003"}},
		{ID: "vip", Name: "VIP", Strategy: LongestIdle, Agents: []string{"1005"}},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %+v", got)
	}
}

// storeForTest connects to the Valkey in ACD_TEST_VALKEY (host:port) and
// gives each test its own queue id, removed afterwards.
func storeForTest(t *testing.T, strategy Strategy, agents ...string) (*Store, Queue, *redis.Client) {
	t.Helper()
	addr := os.Getenv("ACD_TEST_VALKEY")
	if addr == "" {
		t.Skip("set ACD_TEST_VALKEY=host:port to run against Valkey")
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	q := Queue{ID: fmt.Sprintf("test%d", time.Now().UnixNano()), Name: "Test", Strategy: strategy, Agents: agents}
	t.Cleanup(func() {
		keys, _ := rdb.Keys(context.Background(), prefix(q.ID)+":*").Result()
		for _, a := range agents {
			keys = append(keys, extKey(a))
		}
		if len(keys) > 0 {
			rdb.Del(context.Background(), keys...)
		}
		rdb.Close()
	})
	return NewStore(rdb), q, rdb
}

func TestClaimStrategies(t *testing.T) {
	ctx := context.Background()

	s, q, rdb := storeForTest(t, LongestIdle, "a", "b", "c")
	rdb.HSet(ctx, extKey("a"), "idle_since", 300)
	rdb.HSet(ctx, extKey("b"), "idle_since", 100)
	rdb.HSet(ctx, extKey("c"), "idle_since", 200)
	if got, _ := claim(s, ctx, q, []string{"a", "b", "c"}, "call1"); got != "b" {
		t.Fatalf("longest idle: got %q", got)
	}
	if got, _ := claim(s, ctx, q, []string{"a", "b", "c"}, "call2"); got != "c" {
		t.Fatalf("ringing agent must be skipped: got %q", got)
	}

	s, q, _ = storeForTest(t, RoundRobin, "r1", "r2", "r3")
	var order []string
	for i := range 3 {
		ext, _ := claim(s, ctx, q, q.Agents, fmt.Sprint("c", i))
		order = append(order, ext)
		s.Release(ctx, ext, fmt.Sprint("c", i))
	}
	if fmt.Sprint(order) != "[r2 r3 r1]" {
		t.Fatalf("round robin: %v", order)
	}

	s, q, _ = storeForTest(t, Sequential, "s1", "s2")
	if got, _ := claim(s, ctx, q, []string{"s2"}, "x"); got != "s2" {
		t.Fatalf("only eligible agents: got %q", got)
	}
	if got, _ := claim(s, ctx, q, []string{"s1", "s2"}, "y"); got != "s1" {
		t.Fatalf("sequential: got %q", got)
	}
	if got, _ := claim(s, ctx, q, []string{"s1", "s2"}, "z"); got != "" {
		t.Fatalf("everyone busy: got %q", got)
	}
}

func TestConcurrentClaimsNeverShareAnAgent(t *testing.T) {
	ctx := context.Background()
	s, q, _ := storeForTest(t, LongestIdle, "a", "b", "c")
	var mu sync.Mutex
	won := map[string]int{}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ext, _ := claim(s, ctx, q, q.Agents, fmt.Sprint("call", i)); ext != "" {
				mu.Lock()
				won[ext]++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(won) != 3 || won["a"] != 1 || won["b"] != 1 || won["c"] != 1 {
		t.Fatalf("claims: %v", won)
	}
}

func TestAgentLifecycle(t *testing.T) {
	ctx := context.Background()
	s, q, _ := storeForTest(t, LongestIdle, "a")

	if ok, _ := s.SetPaused(ctx, q.ID, "a", true); !ok {
		t.Fatal("pause")
	}
	if got, _ := claim(s, ctx, q, q.Agents, "c1"); got != "" {
		t.Fatal("paused agent claimed")
	}
	s.SetPaused(ctx, q.ID, "a", false)
	claim(s, ctx, q, q.Agents, "c1")
	if ok, _ := s.Release(ctx, "a", "other"); ok {
		t.Fatal("released by a different call")
	}
	if ok, _ := s.Connect(ctx, q.ID, "a", "c1"); !ok {
		t.Fatal("connect")
	}
	agents, _ := s.Agents(ctx, q.ID, q.Agents)
	if a := agents["a"]; a.Activity != Busy || a.Handled != 1 {
		t.Fatalf("busy agent: %+v", a)
	}

	s.now = func() time.Time { return time.Now().Add(BusyLease + time.Minute) }
	agents, _ = s.Agents(ctx, q.ID, q.Agents)
	if agents["a"].Activity != Idle {
		t.Fatal("expired lease must read idle")
	}
	if got, _ := claim(s, ctx, q, q.Agents, "c2"); got != "a" {
		t.Fatal("agent with expired lease not claimable")
	}
}

func TestCallers(t *testing.T) {
	ctx := context.Background()
	s, q, _ := storeForTest(t, LongestIdle, "a")
	now := time.Now().UnixMilli()
	s.PutCaller(ctx, q.ID, Caller{ID: "new", From: "1001", EnqueuedAt: now, State: "waiting"})
	s.PutCaller(ctx, q.ID, Caller{ID: "old", From: "1002", EnqueuedAt: now - CallerTTL.Milliseconds() - 1, State: "waiting"})
	callers, err := s.Callers(ctx, q.ID)
	if err != nil || len(callers) != 1 || callers[0].ID != "new" {
		t.Fatalf("callers %+v %v", callers, err)
	}
	if c, _ := s.GetCaller(ctx, q.ID, "old"); c != nil {
		t.Fatal("stale caller not dropped")
	}
}

func claim(s *Store, ctx context.Context, q Queue, eligible []string, callID string) (string, error) {
	got, err := s.Claim(ctx, q, eligible, callID)
	if len(got) == 0 {
		return "", err
	}
	return got[0], err
}

func TestRingAllAndWrapUp(t *testing.T) {
	ctx := context.Background()
	s, q, _ := storeForTest(t, RingAll, "ra1", "ra2", "ra3")
	s.SetPaused(ctx, q.ID, "ra2", true)
	got, err := s.Claim(ctx, q, q.Agents, "c1")
	if err != nil || fmt.Sprint(got) != "[ra1 ra3]" {
		t.Fatalf("ring all: %v %v", got, err)
	}
	s.Release(ctx, "ra3", "c1")
	s.Connect(ctx, q.ID, "ra1", "c1")
	if ok, _ := s.Finish(ctx, q.ID, "ra1", "c1", time.Minute, 90*time.Second); !ok {
		t.Fatal("finish")
	}
	agents, _ := s.Agents(ctx, q.ID, q.Agents)
	if agents["ra1"].Activity != WrapUp || agents["ra3"].Activity != Idle {
		t.Fatalf("after call: %+v", agents)
	}
	if aht, _ := s.AHT(ctx, q.ID); aht != 90*time.Second {
		t.Fatalf("aht %v", aht)
	}
	other := Queue{ID: q.ID + "x", Strategy: Sequential, Agents: []string{"ra1"}}
	if got, _ := claim(s, ctx, other, other.Agents, "c2"); got != "" {
		t.Fatal("an agent in wrap-up was offered by another queue")
	}
}

func TestCallbackTakeAndOrder(t *testing.T) {
	ctx := context.Background()
	s, q, _ := storeForTest(t, LongestIdle, "cb1")
	now := time.Now().UnixMilli()
	s.PutCaller(ctx, q.ID, Caller{ID: "late", EnqueuedAt: now, State: CallerWaiting, Priority: 5})
	s.PutCaller(ctx, q.ID, Caller{ID: "early", EnqueuedAt: now - 1000, State: CallerCallback})
	callers, _ := s.Callers(ctx, q.ID)
	if len(callers) != 2 || callers[0].ID != "late" {
		t.Fatalf("priority first: %+v", callers)
	}
	if ok, _ := s.TakeCallback(ctx, q.ID, "early", time.Minute); !ok {
		t.Fatal("take")
	}
	if ok, _ := s.TakeCallback(ctx, q.ID, "early", time.Minute); ok {
		t.Fatal("taken twice")
	}
	if ok, _ := s.TakeCallback(ctx, q.ID, "late", time.Minute); ok {
		t.Fatal("took a waiting caller")
	}
}
