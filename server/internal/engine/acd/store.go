// Package acd holds the call-queue state shared with the Node engine in
// Valkey. The key layout and Lua scripts mirror src/services/acd; change both
// together.
//
//	acd:<queue>:agent:<ext>  HASH paused | activity | call | lease | idle_since | handled
//	acd:<queue>:callers      HASH callId -> JSON caller
//	acd:<queue>:rr           round-robin cursor (roster index)
//
// activity is idle, ringing or busy; ringing and busy only count until lease
// (epoch ms), so a crashed engine cannot leave an agent stuck. Presence is not
// stored: each engine passes the agents it sees registered.
package acd

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// EventsChannel carries the id of a queue whose state changed.
const EventsChannel = "voice:queue-events"

const (
	RingLease = 2 * time.Minute
	BusyLease = 8 * time.Hour
	CallerTTL = 8 * time.Hour
)

type Activity string

const (
	Idle    Activity = "idle"
	Ringing Activity = "ringing"
	Busy    Activity = "busy"
)

type Agent struct {
	Paused    bool
	Activity  Activity
	IdleSince int64
	Handled   int64
}

type Caller struct {
	ID         string `json:"id"`
	From       string `json:"from"`
	FromName   string `json:"fromName"`
	EnqueuedAt int64  `json:"enqueuedAt"`
	State      string `json:"state"`
	Agent      string `json:"agent,omitempty"`
}

var claimScript = redis.NewScript(`
local p, strategy, now, call, lease = ARGV[1], ARGV[2], tonumber(ARGV[3]), ARGV[4], tonumber(ARGV[5])
local n = tonumber(ARGV[6])
local ok = {}
for i = 7 + n, #ARGV do ok[ARGV[i]] = true end
local function idle(ext)
  if not ok[ext] then return nil end
  local a = redis.call('HMGET', p .. ':agent:' .. ext, 'paused', 'activity', 'lease', 'idle_since')
  if a[1] == '1' then return nil end
  if a[2] and a[2] ~= 'idle' and tonumber(a[3] or '0') > now then return nil end
  return tonumber(a[4] or '0')
end
local chosen
if strategy == 'round-robin' then
  local cur = tonumber(redis.call('GET', p .. ':rr') or '0')
  for i = 1, n do
    local idx = (cur + i) % n
    if idle(ARGV[7 + idx]) then
      chosen = ARGV[7 + idx]
      redis.call('SET', p .. ':rr', idx)
      break
    end
  end
else
  local best
  for i = 1, n do
    local ext = ARGV[6 + i]
    local since = idle(ext)
    if since then
      if strategy ~= 'longest-idle' then
        chosen = ext
        break
      end
      if best == nil or since < best then best, chosen = since, ext end
    end
  end
end
if not chosen then return false end
redis.call('HSET', p .. ':agent:' .. chosen, 'activity', 'ringing', 'call', call, 'lease', now + lease)
return chosen
`)

var releaseScript = redis.NewScript(`
if redis.call('HGET', KEYS[1], 'call') ~= ARGV[1] then return 0 end
redis.call('HSET', KEYS[1], 'activity', 'idle', 'call', '', 'lease', 0, 'idle_since', ARGV[2])
return 1
`)

var connectScript = redis.NewScript(`
if redis.call('HGET', KEYS[1], 'call') ~= ARGV[1] then return 0 end
redis.call('HSET', KEYS[1], 'activity', 'busy', 'lease', ARGV[2])
redis.call('HINCRBY', KEYS[1], 'handled', 1)
return 1
`)

var pauseScript = redis.NewScript(`
if (redis.call('HGET', KEYS[1], 'paused') or '0') == ARGV[1] then return 0 end
redis.call('HSET', KEYS[1], 'paused', ARGV[1])
if ARGV[1] == '0' then
  local act = redis.call('HGET', KEYS[1], 'activity')
  if not act or act == 'idle' then redis.call('HSET', KEYS[1], 'idle_since', ARGV[2]) end
end
return 1
`)

// Client is the subset of go-redis the store uses.
type Client interface {
	redis.Scripter
	Publish(ctx context.Context, channel string, message any) *redis.IntCmd
	HGetAll(ctx context.Context, key string) *redis.MapStringStringCmd
	HGet(ctx context.Context, key, field string) *redis.StringCmd
	HSet(ctx context.Context, key string, values ...any) *redis.IntCmd
	HDel(ctx context.Context, key string, fields ...string) *redis.IntCmd
}

type Store struct {
	c   Client
	now func() time.Time
}

func NewStore(c Client) *Store { return &Store{c: c, now: time.Now} }

func prefix(queue string) string         { return "acd:" + queue }
func agentKey(queue, ext string) string  { return prefix(queue) + ":agent:" + ext }
func callersKey(queue string) string     { return prefix(queue) + ":callers" }
func millis(t time.Time) string          { return strconv.FormatInt(t.UnixMilli(), 10) }
func leaseMillis(d time.Duration) string { return strconv.FormatInt(d.Milliseconds(), 10) }

// Publish announces that queue changed, so every instance refreshes it.
func (s *Store) Publish(ctx context.Context, queue string) error {
	return s.c.Publish(ctx, EventsChannel, queue).Err()
}

// Claim atomically picks the next free agent by strategy among eligible
// (online, not yet tried) and marks them ringing for callID. It returns ""
// when nobody is free.
func (s *Store) Claim(ctx context.Context, q Queue, eligible []string, callID string) (string, error) {
	if len(q.Agents) == 0 || len(eligible) == 0 {
		return "", nil
	}
	args := make([]any, 0, 6+len(q.Agents)+len(eligible))
	args = append(args, prefix(q.ID), string(q.Strategy), millis(s.now()), callID, leaseMillis(RingLease), len(q.Agents))
	for _, a := range q.Agents {
		args = append(args, a)
	}
	for _, a := range eligible {
		args = append(args, a)
	}
	out, err := claimScript.Run(ctx, s.c, nil, args...).Text()
	if err == redis.Nil {
		return "", nil
	}
	return out, err
}

// Release frees the agent if they are still on callID.
func (s *Store) Release(ctx context.Context, queue, ext, callID string) (bool, error) {
	n, err := releaseScript.Run(ctx, s.c, []string{agentKey(queue, ext)}, callID, millis(s.now())).Int()
	return n == 1, err
}

func (s *Store) Connect(ctx context.Context, queue, ext, callID string) (bool, error) {
	until := millis(s.now().Add(BusyLease))
	n, err := connectScript.Run(ctx, s.c, []string{agentKey(queue, ext)}, callID, until).Int()
	return n == 1, err
}

func (s *Store) SetPaused(ctx context.Context, queue, ext string, paused bool) (bool, error) {
	flag := "0"
	if paused {
		flag = "1"
	}
	n, err := pauseScript.Run(ctx, s.c, []string{agentKey(queue, ext)}, flag, millis(s.now())).Int()
	return n == 1, err
}

// Agents reads the roster's state; an expired ringing/busy lease reads idle.
func (s *Store) Agents(ctx context.Context, queue string, roster []string) (map[string]Agent, error) {
	now := s.now().UnixMilli()
	out := make(map[string]Agent, len(roster))
	for _, ext := range roster {
		r, err := s.c.HGetAll(ctx, agentKey(queue, ext)).Result()
		if err != nil {
			return nil, err
		}
		lease, _ := strconv.ParseInt(r["lease"], 10, 64)
		a := Agent{Paused: r["paused"] == "1", Activity: Idle}
		if act := Activity(r["activity"]); (act == Ringing || act == Busy) && lease > now {
			a.Activity = act
		}
		a.IdleSince, _ = strconv.ParseInt(r["idle_since"], 10, 64)
		a.Handled, _ = strconv.ParseInt(r["handled"], 10, 64)
		out[ext] = a
	}
	return out, nil
}

func (s *Store) PutCaller(ctx context.Context, queue string, c Caller) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.c.HSet(ctx, callersKey(queue), c.ID, string(b)).Err()
}

func (s *Store) GetCaller(ctx context.Context, queue, callID string) (*Caller, error) {
	raw, err := s.c.HGet(ctx, callersKey(queue), callID).Result()
	if err == redis.Nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Caller
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return nil, nil
	}
	return &c, nil
}

func (s *Store) RemoveCaller(ctx context.Context, queue, callID string) error {
	return s.c.HDel(ctx, callersKey(queue), callID).Err()
}

// Callers lists the queue's callers oldest first, dropping entries older
// than CallerTTL.
func (s *Store) Callers(ctx context.Context, queue string) ([]Caller, error) {
	all, err := s.c.HGetAll(ctx, callersKey(queue)).Result()
	if err != nil {
		return nil, err
	}
	cutoff := s.now().Add(-CallerTTL).UnixMilli()
	var out []Caller
	var stale []string
	for id, raw := range all {
		var c Caller
		if json.Unmarshal([]byte(raw), &c) != nil || c.EnqueuedAt < cutoff {
			stale = append(stale, id)
			continue
		}
		out = append(out, c)
	}
	if len(stale) > 0 {
		_ = s.c.HDel(ctx, callersKey(queue), stale...).Err()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EnqueuedAt < out[j].EnqueuedAt })
	return out, nil
}
