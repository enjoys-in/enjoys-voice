package metrics

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestTracker(t *testing.T) {
	addr := os.Getenv("ACD_TEST_VALKEY")
	if addr == "" {
		t.Skip("set ACD_TEST_VALKEY=host:port to run against Valkey")
	}
	ctx := context.Background()
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	defer rdb.Close()
	prefix := fmt.Sprintf("test%d:", time.Now().UnixNano())
	t.Cleanup(func() {
		keys, _ := rdb.Keys(ctx, prefix+"*").Result()
		if len(keys) > 0 {
			rdb.Del(ctx, keys...)
		}
	})
	now := time.Now()
	tr := &Tracker{rdb: rdb, log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: func() time.Time { return now }, prefix: prefix}

	tr.Started(ctx, "in1", "inbound")
	tr.Started(ctx, "in2", "inbound")
	tr.Started(ctx, "out1", "outbound")
	tr.Started(ctx, "out2", "outbound")
	tr.Ended(ctx, "in1")
	s, err := tr.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := Snapshot{ActiveTotal: 3, ActiveInbound: 1, ActiveOutbound: 2, MaxConcurrent: 4, PeakInboundConcurrent: 2, OutboundCurrentCps: 2, OutboundPeakCps: 2}
	s.Since, s.UpdatedAt = "", ""
	if s != want {
		t.Fatalf("snapshot %+v", s)
	}

	now = now.Add(2 * time.Second)
	if s, _ := tr.Snapshot(ctx); s.OutboundCurrentCps != 0 || s.OutboundPeakCps != 2 {
		t.Fatalf("cps window: %+v", s)
	}
	now = now.Add(staleAfter + time.Minute)
	if s, _ := tr.Snapshot(ctx); s.ActiveTotal != 0 || s.MaxConcurrent != 4 {
		t.Fatalf("stale calls not pruned: %+v", s)
	}
}
