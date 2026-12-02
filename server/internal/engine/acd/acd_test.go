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
	rdb.HSet(ctx, agentKey(q.ID, "a"), "idle_since", 300)
	rdb.HSet(ctx, agentKey(q.ID, "b"), "idle_since", 100)
	rdb.HSet(ctx, agentKey(q.ID, "c"), "idle_since", 200)
	if got, _ := s.Claim(ctx, q, []string{"a", "b", "c"}, "call1"); got != "b" {
		t.Fatalf("longest idle: got %q", got)
	}
	if got, _ := s.Claim(ctx, q, []string{"a", "b", "c"}, "call2"); got != "c" {
		t.Fatalf("ringing agent must be skipped: got %q", got)
	}

	s, q, _ = storeForTest(t, RoundRobin, "a", "b", "c")
	var order []string
	for i := range 3 {
		ext, _ := s.Claim(ctx, q, q.Agents, fmt.Sprint("c", i))
		order = append(order, ext)
		s.Release(ctx, q.ID, ext, fmt.Sprint("c", i))
	}
	if fmt.Sprint(order) != "[b c a]" {
		t.Fatalf("round robin: %v", order)
	}

	s, q, _ = storeForTest(t, Sequential, "a", "b")
	if got, _ := s.Claim(ctx, q, []string{"b"}, "x"); got != "b" {
		t.Fatalf("only eligible agents: got %q", got)
	}
	if got, _ := s.Claim(ctx, q, []string{"a", "b"}, "y"); got != "a" {
		t.Fatalf("sequential: got %q", got)
	}
	if got, _ := s.Claim(ctx, q, []string{"a", "b"}, "z"); got != "" {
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
			if ext, _ := s.Claim(ctx, q, q.Agents, fmt.Sprint("call", i)); ext != "" {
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
	if got, _ := s.Claim(ctx, q, q.Agents, "c1"); got != "" {
		t.Fatal("paused agent claimed")
	}
	s.SetPaused(ctx, q.ID, "a", false)
	s.Claim(ctx, q, q.Agents, "c1")
	if ok, _ := s.Release(ctx, q.ID, "a", "other"); ok {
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
	if got, _ := s.Claim(ctx, q, q.Agents, "c2"); got != "a" {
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
