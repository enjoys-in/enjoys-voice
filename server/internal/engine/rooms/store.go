// Package rooms holds the conference-room state shared with the Node engine
// in Valkey. The key layout and Lua scripts mirror src/services/rooms; change
// both together.
//
//	conf:rooms                SET of live room ids
//	conf:room:<id>            HASH id | name | host | createdAt | locked | recording | pin
//	                               | maxMembers | announce | waitHost | quiet | scheduled
//	conf:room:<id>:members    HASH extension -> JSON member
//
// Rooms are created and controlled from the apps (Node); the Go engine admits
// callers and records who joins and leaves.
package rooms

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// EventsChannel carries room events; every Node instance re-emits them.
const EventsChannel = "voice:conference-events"

// Inviter is who sent an invitation.
type Inviter struct {
	Extension string `json:"extension"`
	Name      string `json:"name"`
}

type Member struct {
	Extension string   `json:"extension"`
	Name      string   `json:"name"`
	State     string   `json:"state"`
	JoinedAt  float64  `json:"joinedAt,omitempty"`
	Muted     bool     `json:"muted"`
	Deaf      bool     `json:"deaf"`
	IsHost    bool     `json:"isHost"`
	MemberID  string   `json:"memberId,omitempty"`
	InvitedBy *Inviter `json:"invitedBy,omitempty"`
	Note      string   `json:"note,omitempty"`
}

type Room struct {
	ID        string
	Name      string
	Host      string
	CreatedAt int64
	Locked    bool
	// Recording is the FreeSWITCH path of the active recording, "" if none.
	Recording string
	PIN       string
	// Scheduled rooms are booked ahead and close once everyone has left.
	Scheduled bool
	Options
	Members map[string]Member
}

// Options are a room's settings; zero values keep the defaults.
type Options struct {
	// MaxMembers caps the room below the engine-wide cap; 0 keeps that cap.
	MaxMembers int `json:"maxMembers"`
	// Announce asks callers for their name and plays it as they join and leave.
	Announce bool `json:"announce"`
	// WaitHost holds members on music until the host is in.
	WaitHost bool `json:"waitHost"`
	// Quiet turns the join and leave tones off.
	Quiet bool `json:"quiet"`
}

// Schedule is a booked room: a fixed number and PIN, opened when someone
// dials in during its window.
type Schedule struct {
	ID, Name, Host, HostName, PIN string
	Invitees                      []Inviter
	// EndsAt bounds how long the room's state is kept if nobody comes.
	EndsAt time.Time
	Options
}

// Schedules finds booked rooms.
type Schedules interface {
	// Active is the booking for id whose window is open now, nil if none.
	Active(ctx context.Context, id string) (*Schedule, error)
	// Reserved reports a booked room number, which new rooms must not take.
	Reserved(ctx context.Context, id string) (bool, error)
}

func (r *Room) joined() int {
	n := 0
	for _, m := range r.Members {
		if m.State == "joined" {
			n++
		}
	}
	return n
}

var ringingScript = redis.NewScript(`
local raw = redis.call('HGET', KEYS[2], ARGV[1])
if not raw then return 0 end
local m = cjson.decode(raw)
if m.state == 'joined' then return 0 end
m.state = 'ringing'
redis.call('HSET', KEYS[2], ARGV[1], cjson.encode(m))
return 1
`)

var guestScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then return 0 end
local raw = redis.call('HGET', KEYS[2], ARGV[1])
if raw and cjson.decode(raw).state == 'joined' then return 0 end
redis.call('HSET', KEYS[2], ARGV[1], cjson.encode({extension = ARGV[1], name = ARGV[2], state = 'ringing', muted = false, deaf = false, isHost = false}))
return 1
`)

var joinedScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then return 0 end
local raw = redis.call('HGET', KEYS[2], ARGV[1])
local old = raw and cjson.decode(raw) or nil
local m = {extension = ARGV[1], state = 'joined', joinedAt = tonumber(ARGV[4]), muted = false, deaf = false}
m.name = ARGV[2]
if m.name == '' then m.name = (old and old.name) or ARGV[1] end
if old then m.isHost = old.isHost == true else m.isHost = redis.call('HLEN', KEYS[2]) == 0 end
if ARGV[3] ~= '' then m.memberId = ARGV[3] end
redis.call('HSET', KEYS[2], ARGV[1], cjson.encode(m))
return 1
`)

var leftScript = redis.NewScript(`
local raw = redis.call('HGET', KEYS[2], ARGV[1])
if not raw then return 0 end
if ARGV[2] == '1' and cjson.decode(raw).state ~= 'invited' then return 0 end
redis.call('HDEL', KEYS[2], ARGV[1])
local all = redis.call('HGETALL', KEYS[2])
local active, best, bestAt = false, nil, nil
for i = 2, #all, 2 do
  local m = cjson.decode(all[i])
  if m.state == 'joined' or m.state == 'ringing' or (m.isHost == true and redis.call('HGET', KEYS[1], 'scheduled') ~= '1') then active = true end
  if m.state == 'joined' and (bestAt == nil or (m.joinedAt or 0) < bestAt) then best, bestAt = m, (m.joinedAt or 0) end
end
if not active then
  redis.call('DEL', KEYS[1], KEYS[2])
  redis.call('SREM', KEYS[3], ARGV[3])
  return 2
end
if redis.call('HGET', KEYS[1], 'host') == ARGV[1] and best then
  best.isHost = true
  redis.call('HSET', KEYS[2], best.extension, cjson.encode(best))
  redis.call('HSET', KEYS[1], 'host', best.extension)
end
return 1
`)

const roomsKey = "conf:rooms"

func roomKey(id string) string    { return "conf:room:" + id }
func membersKey(id string) string { return roomKey(id) + ":members" }

type Admission string

const (
	Admitted   Admission = "ok"
	NotFound   Admission = "not_found"
	NotInvited Admission = "not_invited"
	Locked     Admission = "locked"
	Full       Admission = "full"
	InvalidPIN Admission = "invalid"
	PINBlocked Admission = "blocked"
)

// Results of the left script.
const (
	leaveNone   = 0
	leaveClosed = 2
)

type Config struct {
	MaxMembers     int
	PINMaxFailures int
	PINLockout     time.Duration
}

type Store struct {
	c         redis.UniversalClient
	cfg       Config
	now       func() time.Time
	schedules Schedules
}

// WithSchedules opens booked rooms on demand and keeps new rooms off their
// numbers.
func (s *Store) WithSchedules(sc Schedules) *Store {
	s.schedules = sc
	return s
}

func NewStore(c redis.UniversalClient, cfg Config) *Store {
	return &Store{c: c, cfg: cfg, now: time.Now}
}

func (s *Store) Get(ctx context.Context, id string) (*Room, error) {
	hash, err := s.c.HGetAll(ctx, roomKey(id)).Result()
	if err != nil || hash["id"] == "" {
		return nil, err
	}
	raw, err := s.c.HGetAll(ctx, membersKey(id)).Result()
	if err != nil {
		return nil, err
	}
	created, _ := strconv.ParseInt(hash["createdAt"], 10, 64)
	maxMembers, _ := strconv.Atoi(hash["maxMembers"])
	r := &Room{ID: hash["id"], Name: hash["name"], Host: hash["host"], CreatedAt: created, Locked: hash["locked"] == "1",
		Recording: hash["recording"], PIN: hash["pin"], Scheduled: hash["scheduled"] == "1",
		Options: Options{MaxMembers: maxMembers, Announce: hash["announce"] == "1", WaitHost: hash["waitHost"] == "1", Quiet: hash["quiet"] == "1"},
		Members: make(map[string]Member, len(raw))}
	for ext, j := range raw {
		var m Member
		if json.Unmarshal([]byte(j), &m) == nil {
			r.Members[ext] = m
		}
	}
	return r, nil
}

// Admit reports whether ext may enter: only invited members and the host,
// and not once the room is locked or full (members already in may rejoin).
func (s *Store) Admit(ctx context.Context, id, ext string) (Admission, error) {
	r, err := s.getOrOpen(ctx, id)
	if err != nil || r == nil {
		return NotFound, err
	}
	m, ok := r.Members[ext]
	switch {
	case !ok:
		return NotInvited, nil
	case m.State == "joined":
		return Admitted, nil
	case r.Locked:
		return Locked, nil
	case s.full(r):
		return Full, nil
	}
	return Admitted, nil
}

// full reports a room at its cap: its own, or the engine-wide one if lower.
func (s *Store) full(r *Room) bool {
	limit := s.cfg.MaxMembers
	if r.MaxMembers > 0 && (limit < 0 || r.MaxMembers < limit) {
		limit = r.MaxMembers
	}
	return limit >= 0 && r.joined() >= limit
}

// getOrOpen returns a live room, opening a booked one whose window is open.
func (s *Store) getOrOpen(ctx context.Context, id string) (*Room, error) {
	r, err := s.Get(ctx, id)
	if err != nil || r != nil || s.schedules == nil {
		return r, err
	}
	sc, err := s.schedules.Active(ctx, id)
	if err != nil || sc == nil {
		return nil, err
	}
	if err := s.Open(ctx, sc); err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// AdmitGuest checks a phone caller's room id and PIN. An unknown room reads
// as a wrong PIN, and too many wrong entries lock the caller's number out.
func (s *Store) AdmitGuest(ctx context.Context, id, pin, caller string) (Admission, error) {
	if blocked, err := s.GuestBlocked(ctx, caller); err != nil || blocked {
		return PINBlocked, err
	}
	r, err := s.getOrOpen(ctx, id)
	if err != nil {
		return InvalidPIN, err
	}
	if r == nil || subtle.ConstantTimeCompare([]byte(r.PIN), []byte(pin)) != 1 {
		if locked, err := s.pinFailed(ctx, caller); err != nil || locked {
			return PINBlocked, err
		}
		return InvalidPIN, nil
	}
	_ = s.c.Del(ctx, pinKey("fail", caller)).Err()
	if r.Locked {
		return Locked, nil
	}
	if s.full(r) {
		return Full, nil
	}
	return Admitted, nil
}

// GuestBlocked reports a caller number locked out of PIN entry.
func (s *Store) GuestBlocked(ctx context.Context, caller string) (bool, error) {
	n, err := s.c.Exists(ctx, pinKey("lock", caller)).Result()
	return n == 1, err
}

// Ringing marks an invited member as dialling in.
func (s *Store) Ringing(ctx context.Context, id, ext string) error {
	ok, err := s.run(ctx, ringingScript, id, ext)
	if ok {
		s.publish(ctx, "updated", id, "")
	}
	return err
}

// Guest adds an admitted phone caller as connecting.
func (s *Store) Guest(ctx context.Context, id, key, name string) error {
	ok, err := s.run(ctx, guestScript, id, key, name)
	if ok {
		s.publish(ctx, "updated", id, "")
	}
	return err
}

// Joined records a member mixed into the room with their FreeSWITCH
// member id, which the apps use to mute or remove them.
func (s *Store) Joined(ctx context.Context, id, ext, name, memberID string) error {
	ok, err := s.run(ctx, joinedScript, id, ext, name, memberID, strconv.FormatInt(s.now().UnixMilli(), 10))
	if ok {
		s.publish(ctx, "member_joined", id, ext)
		s.publish(ctx, "updated", id, "")
	}
	return err
}

// Left removes a member; the room closes once nobody is in or on the way,
// and the host role passes on when the host leaves.
func (s *Store) Left(ctx context.Context, id, ext string) error {
	n, err := leftScript.Run(ctx, s.c, []string{roomKey(id), membersKey(id), roomsKey}, ext, "0", id).Int()
	if err != nil || n == leaveNone {
		return err
	}
	s.publish(ctx, "member_left", id, ext)
	if n == leaveClosed {
		s.publish(ctx, "closed", id, "")
	} else {
		s.publish(ctx, "updated", id, "")
	}
	return nil
}

func (s *Store) publish(ctx context.Context, event, id, ext string) {
	_ = s.Publish(ctx, event, id, ext)
}

func (s *Store) Publish(ctx context.Context, event, id, ext string) error {
	msg := map[string]string{"type": event, "roomId": id}
	if ext != "" {
		msg["ext"] = ext
	}
	b, _ := json.Marshal(msg)
	return s.c.Publish(ctx, EventsChannel, b).Err()
}

func (s *Store) run(ctx context.Context, script *redis.Script, id string, args ...any) (bool, error) {
	n, err := script.Run(ctx, s.c, []string{roomKey(id), membersKey(id)}, args...).Int()
	return n == 1, err
}

// pinFailed counts a wrong entry, locking the caller out at the limit. The
// keys match Node's RedisFailureStore("conf:pin").
func (s *Store) pinFailed(ctx context.Context, caller string) (bool, error) {
	fail := pinKey("fail", caller)
	pipe := s.c.TxPipeline()
	incr := pipe.Incr(ctx, fail)
	pipe.Do(ctx, "PEXPIRE", fail, s.cfg.PINLockout.Milliseconds(), "NX")
	if _, err := pipe.Exec(ctx); err != nil {
		return false, err
	}
	if incr.Val() < int64(s.cfg.PINMaxFailures) {
		return false, nil
	}
	pipe = s.c.TxPipeline()
	pipe.Set(ctx, pinKey("lock", caller), "1", s.cfg.PINLockout)
	pipe.Del(ctx, fail)
	_, err := pipe.Exec(ctx)
	return true, err
}

func pinKey(kind, caller string) string {
	if caller == "" {
		caller = "unknown"
	}
	if len(caller) > 64 {
		caller = caller[:64]
	}
	return "conf:pin:" + kind + ":" + caller
}
