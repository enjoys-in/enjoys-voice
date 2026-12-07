// Package acd holds the call-queue state in Valkey.
//
//	acd:ext:<ext>            HASH activity | call | queue | lease | idle_since
//	acd:<queue>:agent:<ext>  HASH paused | handled
//	acd:<queue>:callers      HASH callId -> JSON caller
//	acd:<queue>:seen         HASH callId -> epoch ms a waiting caller was last seen
//	acd:<queue>:rr           round-robin cursor (roster index)
//	acd:<queue>:aht          average handle time in ms (moving average)
//
// An agent's activity is shared by every queue they are on: idle, ringing,
// busy or wrapup. Anything but idle only counts until lease (epoch ms), so a
// crashed engine cannot leave an agent stuck. Presence is not stored: each
// engine passes the agents it sees registered.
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
	RingLease = 6 * time.Minute
	BusyLease = 8 * time.Hour
	CallerTTL = 8 * time.Hour
	// SeenTTL drops a waiting caller whose engine stopped polling.
	SeenTTL = 45 * time.Second
	// RingingTTL drops a ringing caller whose engine went away.
	RingingTTL = RingLease
)

type Activity string

const (
	Idle    Activity = "idle"
	Ringing Activity = "ringing"
	Busy    Activity = "busy"
	WrapUp  Activity = "wrapup"
)

type Agent struct {
	Paused    bool
	Activity  Activity
	IdleSince int64
	Handled   int64
}

// Caller states. A callback caller hung up and keeps their place to be
// called back; calling means that callback is being placed.
const (
	CallerWaiting   = "waiting"
	CallerRinging   = "ringing"
	CallerConnected = "connected"
	CallerCallback  = "callback"
	CallerCalling   = "calling"
)

type Caller struct {
	ID         string `json:"id"`
	From       string `json:"from"`
	FromName   string `json:"fromName"`
	EnqueuedAt int64  `json:"enqueuedAt"`
	State      string `json:"state"`
	Agent      string `json:"agent,omitempty"`
	Priority   int    `json:"priority,omitempty"`
	// ConnectedAt (epoch ms) starts the talk time.
	ConnectedAt int64    `json:"connectedAt,omitempty"`
	Skills      []string `json:"skills,omitempty"`
	// Row is the caller's queue_calls row, for history.
	Row int64 `json:"row,omitempty"`
	// Callback bookkeeping: tries so far, not before (epoch ms), and the
	// lease (epoch ms) of the engine placing it.
	Attempts  int   `json:"attempts,omitempty"`
	NotBefore int64 `json:"notBefore,omitempty"`
	Lease     int64 `json:"lease,omitempty"`
}

// Ahead reports whether c is served before o: higher priority first, then
// whoever joined earlier.
func (c Caller) Ahead(o Caller) bool {
	if c.Priority != o.Priority {
		return c.Priority > o.Priority
	}
	if c.EnqueuedAt != o.EnqueuedAt {
		return c.EnqueuedAt < o.EnqueuedAt
	}
	return c.ID < o.ID
}

// InLine reports whether the caller still waits for an agent.
func (c Caller) InLine(now int64) bool {
	return c.State == CallerWaiting || (c.State == CallerCallback && c.NotBefore <= now)
}

var claimScript = redis.NewScript(`
local p, strategy, now, call, lease, n, qid = ARGV[1], ARGV[2], tonumber(ARGV[3]), ARGV[4], tonumber(ARGV[5]), tonumber(ARGV[6]), ARGV[7]
local ok = {}
for i = 8 + n, #ARGV do ok[ARGV[i]] = true end
local function idle(ext)
  if not ok[ext] then return nil end
  if redis.call('HGET', p .. ':agent:' .. ext, 'paused') == '1' then return nil end
  local a = redis.call('HMGET', 'acd:ext:' .. ext, 'activity', 'lease', 'idle_since')
  if a[1] and a[1] ~= 'idle' and tonumber(a[2] or '0') > now then return nil end
  return tonumber(a[3] or '0')
end
local function take(ext)
  redis.call('HSET', 'acd:ext:' .. ext, 'activity', 'ringing', 'call', call, 'queue', qid, 'lease', now + lease)
end
local chosen = {}
if strategy == 'ring-all' then
  for i = 1, n do
    local ext = ARGV[7 + i]
    if idle(ext) then
      take(ext)
      chosen[#chosen + 1] = ext
    end
  end
  return chosen
end
local pick
if strategy == 'round-robin' then
  local cur = tonumber(redis.call('GET', p .. ':rr') or '0')
  for i = 1, n do
    local idx = (cur + i) % n
    if idle(ARGV[8 + idx]) then
      pick = ARGV[8 + idx]
      redis.call('SET', p .. ':rr', idx)
      break
    end
  end
else
  local best
  for i = 1, n do
    local ext = ARGV[7 + i]
    local since = idle(ext)
    if since then
      if strategy ~= 'longest-idle' then
        pick = ext
        break
      end
      if best == nil or since < best then best, pick = since, ext end
    end
  end
end
if pick then
  take(pick)
  chosen[1] = pick
end
return chosen
`)

var releaseScript = redis.NewScript(`
if redis.call('HGET', KEYS[1], 'call') ~= ARGV[1] then return 0 end
redis.call('HSET', KEYS[1], 'activity', 'idle', 'call', '', 'queue', '', 'lease', 0, 'idle_since', ARGV[2])
return 1
`)

var connectScript = redis.NewScript(`
if redis.call('HGET', KEYS[1], 'call') ~= ARGV[1] then return 0 end
redis.call('HSET', KEYS[1], 'activity', 'busy', 'lease', ARGV[2])
redis.call('HINCRBY', KEYS[2], 'handled', 1)
return 1
`)

// finishScript ends an agent's call: wrap-up until ARGV[3] when it is later
// than now, then idle; and folds the talk time into the queue's average.
var finishScript = redis.NewScript(`
if redis.call('HGET', KEYS[1], 'call') ~= ARGV[1] then return 0 end
local now, untl, talk = tonumber(ARGV[2]), tonumber(ARGV[3]), tonumber(ARGV[4])
if untl > now then
  redis.call('HSET', KEYS[1], 'activity', 'wrapup', 'call', '', 'lease', untl, 'idle_since', untl)
else
  redis.call('HSET', KEYS[1], 'activity', 'idle', 'call', '', 'queue', '', 'lease', 0, 'idle_since', now)
end
if talk > 0 then
  local old = tonumber(redis.call('GET', KEYS[2]) or '0')
  local avg = talk
  if old > 0 then avg = math.floor(old * 0.8 + talk * 0.2) end
  redis.call('SET', KEYS[2], avg)
end
return 1
`)

var pauseScript = redis.NewScript(`
if (redis.call('HGET', KEYS[1], 'paused') or '0') == ARGV[1] then return 0 end
redis.call('HSET', KEYS[1], 'paused', ARGV[1])
return 1
`)

// takeCallbackScript moves a due callback to calling under a lease, so only
// one engine places it.
var takeCallbackScript = redis.NewScript(`
local raw = redis.call('HGET', KEYS[1], ARGV[1])
if not raw then return 0 end
local c = cjson.decode(raw)
local now = tonumber(ARGV[2])
local due = c.state == 'callback' and (tonumber(c.notBefore or 0) <= now)
local stale = c.state == 'calling' and (tonumber(c.lease or 0) < now)
if not due and not stale then return 0 end
c.state = 'calling'
c.lease = now + tonumber(ARGV[3])
redis.call('HSET', KEYS[1], ARGV[1], cjson.encode(c))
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
	Get(ctx context.Context, key string) *redis.StringCmd
}

type Store struct {
	c   Client
	now func() time.Time
}

func NewStore(c Client) *Store { return &Store{c: c, now: time.Now} }

func prefix(queue string) string         { return "acd:" + queue }
func extKey(ext string) string           { return "acd:ext:" + ext }
func agentKey(queue, ext string) string  { return prefix(queue) + ":agent:" + ext }
func callersKey(queue string) string     { return prefix(queue) + ":callers" }
func seenKey(queue string) string        { return prefix(queue) + ":seen" }
func ahtKey(queue string) string         { return prefix(queue) + ":aht" }
func millis(t time.Time) string          { return strconv.FormatInt(t.UnixMilli(), 10) }
func leaseMillis(d time.Duration) string { return strconv.FormatInt(d.Milliseconds(), 10) }

// Publish announces that queue changed, so every instance refreshes it.
func (s *Store) Publish(ctx context.Context, queue string) error {
	return s.c.Publish(ctx, EventsChannel, queue).Err()
}

// Claim atomically picks the next free agent by strategy among eligible
// (online, not yet tried) and marks them ringing for callID. With ring-all
// it takes every free eligible agent. It returns nothing when nobody is free.
func (s *Store) Claim(ctx context.Context, q Queue, eligible []string, callID string) ([]string, error) {
	if len(q.Agents) == 0 || len(eligible) == 0 {
		return nil, nil
	}
	args := make([]any, 0, 7+len(q.Agents)+len(eligible))
	args = append(args, prefix(q.ID), string(q.Strategy), millis(s.now()), callID, leaseMillis(RingLease), len(q.Agents), q.ID)
	for _, a := range q.Agents {
		args = append(args, a)
	}
	for _, a := range eligible {
		args = append(args, a)
	}
	out, err := claimScript.Run(ctx, s.c, nil, args...).StringSlice()
	if err == redis.Nil {
		return nil, nil
	}
	return out, err
}

// Release frees the agent if they are still on callID.
func (s *Store) Release(ctx context.Context, ext, callID string) (bool, error) {
	n, err := releaseScript.Run(ctx, s.c, []string{extKey(ext)}, callID, millis(s.now())).Int()
	return n == 1, err
}

func (s *Store) Connect(ctx context.Context, queue, ext, callID string) (bool, error) {
	until := millis(s.now().Add(BusyLease))
	n, err := connectScript.Run(ctx, s.c, []string{extKey(ext), agentKey(queue, ext)}, callID, until).Int()
	return n == 1, err
}

// Finish ends the agent's call on callID: they rest for wrap and talk feeds
// the queue's average handle time.
func (s *Store) Finish(ctx context.Context, queue, ext, callID string, wrap, talk time.Duration) (bool, error) {
	now := s.now()
	n, err := finishScript.Run(ctx, s.c, []string{extKey(ext), ahtKey(queue)},
		callID, millis(now), millis(now.Add(wrap)), strconv.FormatInt(talk.Milliseconds(), 10)).Int()
	return n == 1, err
}

func (s *Store) SetPaused(ctx context.Context, queue, ext string, paused bool) (bool, error) {
	flag := "0"
	if paused {
		flag = "1"
	}
	n, err := pauseScript.Run(ctx, s.c, []string{agentKey(queue, ext)}, flag).Int()
	return n == 1, err
}

// Agents reads the roster's state; an expired lease reads idle.
func (s *Store) Agents(ctx context.Context, queue string, roster []string) (map[string]Agent, error) {
	now := s.now().UnixMilli()
	out := make(map[string]Agent, len(roster))
	for _, ext := range roster {
		g, err := s.c.HGetAll(ctx, extKey(ext)).Result()
		if err != nil {
			return nil, err
		}
		q, err := s.c.HGetAll(ctx, agentKey(queue, ext)).Result()
		if err != nil {
			return nil, err
		}
		lease, _ := strconv.ParseInt(g["lease"], 10, 64)
		a := Agent{Paused: q["paused"] == "1", Activity: Idle}
		if act := Activity(g["activity"]); act != Idle && act != "" && lease > now {
			a.Activity = act
		}
		a.IdleSince, _ = strconv.ParseInt(g["idle_since"], 10, 64)
		a.Handled, _ = strconv.ParseInt(q["handled"], 10, 64)
		out[ext] = a
	}
	return out, nil
}

// AHT is the queue's average handle time, 0 until a call has ended.
func (s *Store) AHT(ctx context.Context, queue string) (time.Duration, error) {
	v, err := s.c.Get(ctx, ahtKey(queue)).Int64()
	if err == redis.Nil {
		return 0, nil
	}
	return time.Duration(v) * time.Millisecond, err
}

func (s *Store) PutCaller(ctx context.Context, queue string, c Caller) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := s.c.HSet(ctx, callersKey(queue), c.ID, string(b)).Err(); err != nil {
		return err
	}
	return s.Touch(ctx, queue, c.ID)
}

// Touch marks a caller as still on the line.
func (s *Store) Touch(ctx context.Context, queue, callID string) error {
	return s.c.HSet(ctx, seenKey(queue), callID, millis(s.now())).Err()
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
	if err := s.c.HDel(ctx, callersKey(queue), callID).Err(); err != nil {
		return err
	}
	return s.c.HDel(ctx, seenKey(queue), callID).Err()
}

// TakeCallback claims a due callback (or one whose placer went away) for
// lease; false means another engine has it or it is not due.
func (s *Store) TakeCallback(ctx context.Context, queue, callID string, lease time.Duration) (bool, error) {
	n, err := takeCallbackScript.Run(ctx, s.c, []string{callersKey(queue)}, callID, millis(s.now()), leaseMillis(lease)).Int()
	return n == 1, err
}

// Callers lists the queue's callers in service order (priority, then
// arrival), dropping entries whose call is gone.
func (s *Store) Callers(ctx context.Context, queue string) ([]Caller, error) {
	all, err := s.c.HGetAll(ctx, callersKey(queue)).Result()
	if err != nil {
		return nil, err
	}
	seen, err := s.c.HGetAll(ctx, seenKey(queue)).Result()
	if err != nil {
		return nil, err
	}
	now := s.now().UnixMilli()
	var out []Caller
	var stale []string
	for id, raw := range all {
		var c Caller
		if json.Unmarshal([]byte(raw), &c) != nil || gone(c, seen[id], now) {
			stale = append(stale, id)
			continue
		}
		out = append(out, c)
	}
	if len(stale) > 0 {
		_ = s.c.HDel(ctx, callersKey(queue), stale...).Err()
		_ = s.c.HDel(ctx, seenKey(queue), stale...).Err()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ahead(out[j]) })
	return out, nil
}

func gone(c Caller, seenRaw string, now int64) bool {
	if c.EnqueuedAt < now-CallerTTL.Milliseconds() {
		return true
	}
	seen, err := strconv.ParseInt(seenRaw, 10, 64)
	if err != nil {
		seen = c.EnqueuedAt
	}
	switch c.State {
	case CallerWaiting:
		return seen < now-SeenTTL.Milliseconds()
	case CallerRinging:
		return seen < now-RingingTTL.Milliseconds()
	}
	return false
}
