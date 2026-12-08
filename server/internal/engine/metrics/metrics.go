// Package metrics tracks live call concurrency and outbound calls per second
// across every engine instance in Valkey, publishing the same snapshot the
// Node engine's CallMetricsService produced.
package metrics

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// Channel carries each new snapshot; SnapshotKey holds the latest.
	Channel     = "voice:metrics"
	SnapshotKey = "voice:metrics:snapshot"

	activeKey    = "metrics:active:"
	cpsKey       = "metrics:cps"
	peakTotalKey = "metrics:peak:total"
	peakInKey    = "metrics:peak:inbound"
	peakCPSKey   = "metrics:peak:cps"
	sinceKey     = "metrics:since"

	// staleAfter drops calls that never ended (a crashed engine).
	staleAfter  = 4 * time.Hour
	cpsWindow   = time.Second
	publishTick = time.Second
	refreshTick = 3 * time.Second
	snapshotTTL = 30 * time.Second
)

// Snapshot mirrors Node's MetricsSnapshot.
type Snapshot struct {
	ActiveTotal           int64  `json:"activeTotal"`
	ActiveInbound         int64  `json:"activeInbound"`
	ActiveOutbound        int64  `json:"activeOutbound"`
	MaxConcurrent         int64  `json:"maxConcurrent"`
	PeakInboundConcurrent int64  `json:"peakInboundConcurrent"`
	OutboundCurrentCps    int64  `json:"outboundCurrentCps"`
	OutboundPeakCps       int64  `json:"outboundPeakCps"`
	Since                 string `json:"since"`
	UpdatedAt             string `json:"updatedAt"`
}

// startScript records a call start and raises the peaks. KEYS: active
// inbound, active outbound, cps window, peak total, peak inbound, peak cps.
// ARGV: direction, call id, now ms, cps window ms.
var startScript = redis.NewScript(`
local now = tonumber(ARGV[3])
if ARGV[1] == 'outbound' then
  redis.call('ZADD', KEYS[2], now, ARGV[2])
  redis.call('ZREMRANGEBYSCORE', KEYS[3], '-inf', now - tonumber(ARGV[4]))
  redis.call('ZADD', KEYS[3], now, ARGV[2])
  local cps = redis.call('ZCARD', KEYS[3])
  if cps > tonumber(redis.call('GET', KEYS[6]) or '0') then redis.call('SET', KEYS[6], cps) end
else
  redis.call('ZADD', KEYS[1], now, ARGV[2])
end
local inbound = redis.call('ZCARD', KEYS[1])
local total = inbound + redis.call('ZCARD', KEYS[2])
if total > tonumber(redis.call('GET', KEYS[4]) or '0') then redis.call('SET', KEYS[4], total) end
if inbound > tonumber(redis.call('GET', KEYS[5]) or '0') then redis.call('SET', KEYS[5], inbound) end
return total
`)

type Tracker struct {
	rdb   redis.UniversalClient
	log   *slog.Logger
	now   func() time.Time
	dirty atomic.Bool
	// prefix namespaces the keys (tests).
	prefix string
}

func (t *Tracker) key(k string) string { return t.prefix + k }

// New starts tracking; its publisher runs for the life of the process.
func New(rdb redis.UniversalClient, log *slog.Logger) *Tracker {
	t := &Tracker{rdb: rdb, log: log.With("component", "metrics"), now: time.Now}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = rdb.SetNX(ctx, t.key(sinceKey), t.now().UTC().Format(time.RFC3339Nano), 0).Err()
	go t.publishLoop()
	return t
}

// Started counts a call that began ringing.
func (t *Tracker) Started(ctx context.Context, callID, direction string) {
	keys := []string{t.key(activeKey + "inbound"), t.key(activeKey + "outbound"), t.key(cpsKey), t.key(peakTotalKey), t.key(peakInKey), t.key(peakCPSKey)}
	err := startScript.Run(ctx, t.rdb, keys, direction, callID, t.now().UnixMilli(), cpsWindow.Milliseconds()).Err()
	if err != nil {
		t.log.Warn("call start not counted", "call_id", callID, "err", err)
		return
	}
	t.dirty.Store(true)
}

// Ended stops counting a call.
func (t *Tracker) Ended(ctx context.Context, callID string) {
	pipe := t.rdb.Pipeline()
	pipe.ZRem(ctx, t.key(activeKey+"inbound"), callID)
	pipe.ZRem(ctx, t.key(activeKey+"outbound"), callID)
	if _, err := pipe.Exec(ctx); err != nil {
		t.log.Warn("call end not counted", "call_id", callID, "err", err)
		return
	}
	t.dirty.Store(true)
}

// Snapshot reads the live figures, pruning calls that never ended.
func (t *Tracker) Snapshot(ctx context.Context) (Snapshot, error) {
	now := t.now()
	stale := strconv.FormatInt(now.Add(-staleAfter).UnixMilli(), 10)
	window := strconv.FormatInt(now.Add(-cpsWindow).UnixMilli(), 10)
	pipe := t.rdb.Pipeline()
	pipe.ZRemRangeByScore(ctx, t.key(activeKey+"inbound"), "-inf", stale)
	pipe.ZRemRangeByScore(ctx, t.key(activeKey+"outbound"), "-inf", stale)
	pipe.ZRemRangeByScore(ctx, t.key(cpsKey), "-inf", window)
	in := pipe.ZCard(ctx, t.key(activeKey+"inbound"))
	out := pipe.ZCard(ctx, t.key(activeKey+"outbound"))
	cps := pipe.ZCard(ctx, t.key(cpsKey))
	peakTotal := pipe.Get(ctx, t.key(peakTotalKey))
	peakIn := pipe.Get(ctx, t.key(peakInKey))
	peakCPS := pipe.Get(ctx, t.key(peakCPSKey))
	since := pipe.Get(ctx, t.key(sinceKey))
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return Snapshot{}, err
	}
	s := Snapshot{
		ActiveInbound:      in.Val(),
		ActiveOutbound:     out.Val(),
		OutboundCurrentCps: cps.Val(),
		Since:              since.Val(),
		UpdatedAt:          now.UTC().Format(time.RFC3339Nano),
	}
	s.ActiveTotal = s.ActiveInbound + s.ActiveOutbound
	s.MaxConcurrent, _ = peakTotal.Int64()
	s.PeakInboundConcurrent, _ = peakIn.Int64()
	s.OutboundPeakCps, _ = peakCPS.Int64()
	if s.Since == "" {
		s.Since = s.UpdatedAt
	}
	return s, nil
}

// publishLoop publishes a snapshot shortly after changes, and regularly so
// the calls-per-second figure decays.
func (t *Tracker) publishLoop() {
	tick := time.NewTicker(publishTick)
	defer tick.Stop()
	last := time.Time{}
	for range tick.C {
		if !t.dirty.Swap(false) && time.Since(last) < refreshTick {
			continue
		}
		last = time.Now()
		t.publish()
	}
}

func (t *Tracker) publish() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s, err := t.Snapshot(ctx)
	if err != nil {
		t.log.Warn("metrics snapshot failed", "err", err)
		return
	}
	b, _ := json.Marshal(s)
	pipe := t.rdb.Pipeline()
	pipe.Set(ctx, SnapshotKey, b, snapshotTTL)
	pipe.Publish(ctx, Channel, b)
	if _, err := pipe.Exec(ctx); err != nil {
		t.log.Warn("metrics not published", "err", err)
	}
}
