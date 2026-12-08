package rooms

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Operations the apps drive (create, invite, controls, close), mirroring
// src/services/rooms. Permission checks, invite expiry and the FreeSWITCH
// commands behind controls belong to the caller, as in Node's
// ConferenceService.

const pinLength = 6

// ScheduleOverrun is how long past its booking a room's state may outlive
// a call still in it.
const ScheduleOverrun = 2 * time.Hour

var createScript = redis.NewScript(`
if redis.call('SADD', KEYS[3], ARGV[1]) == 0 then return 0 end
redis.call('HSET', KEYS[1], 'id', ARGV[1], 'name', ARGV[2], 'host', ARGV[3], 'createdAt', ARGV[4], 'locked', '0', 'recording', '', 'pin', ARGV[5])
redis.call('HSET', KEYS[2], ARGV[3], ARGV[6])
return 1
`)

var inviteScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then return 0 end
local raw = redis.call('HGET', KEYS[2], ARGV[1])
local old = raw and cjson.decode(raw) or nil
if old and old.state == 'joined' then return 0 end
local asHost = ARGV[5] == '1'
local m = {extension = ARGV[1], name = ARGV[2], state = 'invited', muted = false, deaf = false, isHost = asHost}
if old then
  m.muted = old.muted == true
  m.deaf = old.deaf == true
  m.isHost = asHost or old.isHost == true
end
if ARGV[3] ~= '' then m.invitedBy = cjson.decode(ARGV[3]) end
if ARGV[4] ~= '' then m.note = ARGV[4] end
if asHost then
  local all = redis.call('HGETALL', KEYS[2])
  for i = 1, #all, 2 do
    local other = cjson.decode(all[i + 1])
    if other.isHost then
      other.isHost = false
      redis.call('HSET', KEYS[2], all[i], cjson.encode(other))
    end
  end
  redis.call('HSET', KEYS[1], 'host', ARGV[1])
end
redis.call('HSET', KEYS[2], ARGV[1], cjson.encode(m))
return 1
`)

var flagScript = redis.NewScript(`
local raw = redis.call('HGET', KEYS[2], ARGV[1])
if not raw then return 0 end
local m = cjson.decode(raw)
m[ARGV[2]] = ARGV[3] == '1'
redis.call('HSET', KEYS[2], ARGV[1], cjson.encode(m))
return 1
`)

var optionsScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then return 0 end
redis.call('HSET', KEYS[1], 'maxMembers', ARGV[1], 'announce', ARGV[2], 'waitHost', ARGV[3], 'quiet', ARGV[4])
return 1
`)

var roomSetScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then return 0 end
redis.call('HSET', KEYS[1], ARGV[1], ARGV[2])
return 1
`)

// Create makes a room hosted by host, who is invited to dial in. A non-nil
// invitedBy means someone else is pulling the host in (they get an invite).
// Room ids are 6 digits, dialable from a phone keypad.
func (s *Store) Create(ctx context.Context, host, hostName, name string, invitedBy *Inviter) (*Room, error) {
	if hostName == "" {
		hostName = host
	}
	if name = strings.TrimSpace(name); name == "" {
		name = "Conference"
	}
	m := Member{Extension: host, Name: hostName, State: "invited", IsHost: true, InvitedBy: invitedBy}
	hostJSON, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	pin, err := randomInt(0, 1_000_000)
	if err != nil {
		return nil, err
	}
	pinText := fmt.Sprintf("%0*d", pinLength, pin)
	created := s.now().UnixMilli()
	for {
		n, err := randomInt(100_000, 1_000_000)
		if err != nil {
			return nil, err
		}
		id := strconv.FormatInt(n, 10)
		if s.schedules != nil {
			reserved, err := s.schedules.Reserved(ctx, id)
			if err != nil {
				return nil, err
			}
			if reserved {
				continue
			}
		}
		ok, err := createScript.Run(ctx, s.c, []string{roomKey(id), membersKey(id), roomsKey},
			id, name, host, strconv.FormatInt(created, 10), pinText, string(hostJSON)).Int()
		if err != nil {
			return nil, err
		}
		if ok == 0 {
			continue
		}
		if invitedBy != nil {
			s.publish(ctx, "invited", id, host)
		}
		s.publish(ctx, "updated", id, "")
		return &Room{ID: id, Name: name, Host: host, CreatedAt: created, PIN: pinText, Members: map[string]Member{host: m}}, nil
	}
}

// Open makes a booked room live with its own number and PIN, inviting its
// host and invitees. It is a no-op when the room is already live.
func (s *Store) Open(ctx context.Context, sc *Schedule) error {
	hostName := sc.HostName
	if hostName == "" {
		hostName = sc.Host
	}
	hostJSON, err := json.Marshal(Member{Extension: sc.Host, Name: hostName, State: "invited", IsHost: true})
	if err != nil {
		return err
	}
	ok, err := createScript.Run(ctx, s.c, []string{roomKey(sc.ID), membersKey(sc.ID), roomsKey},
		sc.ID, sc.Name, sc.Host, strconv.FormatInt(s.now().UnixMilli(), 10), sc.PIN, string(hostJSON)).Int()
	if err != nil || ok == 0 {
		return err
	}
	pipe := s.c.TxPipeline()
	pipe.HSet(ctx, roomKey(sc.ID), "scheduled", "1")
	if !sc.EndsAt.IsZero() {
		pipe.ExpireAt(ctx, roomKey(sc.ID), sc.EndsAt.Add(ScheduleOverrun))
		pipe.ExpireAt(ctx, membersKey(sc.ID), sc.EndsAt.Add(ScheduleOverrun))
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}
	if err := s.SetOptions(ctx, sc.ID, sc.Options); err != nil {
		return err
	}
	host := &Inviter{Extension: sc.Host, Name: hostName}
	for _, inv := range sc.Invitees {
		if inv.Extension == sc.Host {
			continue
		}
		if _, err := s.run(ctx, inviteScript, sc.ID, inv.Extension, orName(inv), mustJSON(host), "", "0"); err != nil {
			return err
		}
	}
	s.publish(ctx, "updated", sc.ID, "")
	return nil
}

// SetOptions stores a room's settings.
func (s *Store) SetOptions(ctx context.Context, id string, o Options) error {
	return s.update(ctx, optionsScript, id, strconv.Itoa(max(o.MaxMembers, 0)), flag(o.Announce), flag(o.WaitHost), flag(o.Quiet))
}

func orName(i Inviter) string {
	if i.Name == "" {
		return i.Extension
	}
	return i.Name
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Invite adds or refreshes an invited member; asHost also hands them the
// host role. It reports false when the room is gone or ext is already in.
func (s *Store) Invite(ctx context.Context, id, ext, name string, invitedBy *Inviter, note string, asHost bool) (bool, error) {
	if name == "" {
		name = ext
	}
	by := ""
	if invitedBy != nil {
		b, err := json.Marshal(invitedBy)
		if err != nil {
			return false, err
		}
		by = string(b)
	}
	ok, err := s.run(ctx, inviteScript, id, ext, name, by, note, flag(asHost))
	if ok {
		s.publish(ctx, "updated", id, "")
		s.publish(ctx, "invited", id, ext)
	}
	return ok, err
}

// EndInvite withdraws an unanswered invitation (expired or cancelled),
// reporting false when ext is no longer invited.
func (s *Store) EndInvite(ctx context.Context, id, ext string) (bool, error) {
	n, err := leftScript.Run(ctx, s.c, []string{roomKey(id), membersKey(id), roomsKey}, ext, "1", id).Int()
	if err != nil || n == leaveNone {
		return false, err
	}
	s.publish(ctx, "member_left", id, ext)
	if n == leaveClosed {
		s.publish(ctx, "closed", id, "")
	} else {
		s.publish(ctx, "updated", id, "")
	}
	s.publish(ctx, "invite_ended", id, ext)
	return true, nil
}

// SetMuted and SetDeaf record a member control applied on FreeSWITCH.
func (s *Store) SetMuted(ctx context.Context, id, ext string, on bool) error {
	return s.update(ctx, flagScript, id, ext, "muted", flag(on))
}

func (s *Store) SetDeaf(ctx context.Context, id, ext string, on bool) error {
	return s.update(ctx, flagScript, id, ext, "deaf", flag(on))
}

// SetLocked records a room lock applied on FreeSWITCH.
func (s *Store) SetLocked(ctx context.Context, id string, locked bool) error {
	return s.update(ctx, roomSetScript, id, "locked", flag(locked))
}

// SetRecording records the active recording's path ("" when stopped).
func (s *Store) SetRecording(ctx context.Context, id, file string) error {
	return s.update(ctx, roomSetScript, id, "recording", file)
}

// Close destroys a room (e.g. the host ended it for everyone).
func (s *Store) Close(ctx context.Context, id string) error {
	pipe := s.c.TxPipeline()
	pipe.Del(ctx, roomKey(id), membersKey(id))
	pipe.SRem(ctx, roomsKey, id)
	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}
	s.publish(ctx, "closed", id, "")
	return nil
}

// List returns every live room.
func (s *Store) List(ctx context.Context) ([]*Room, error) {
	ids, err := s.c.SMembers(ctx, roomsKey).Result()
	if err != nil {
		return nil, err
	}
	out := make([]*Room, 0, len(ids))
	for _, id := range ids {
		r, err := s.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		if r != nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// PendingInvite is an unanswered invitation, as sent to the invitee.
type PendingInvite struct {
	RoomID   string `json:"roomId"`
	Name     string `json:"name"`
	From     string `json:"from"`
	FromName string `json:"fromName"`
	Note     string `json:"note,omitempty"`
}

// InviteFor is the invitation waiting for ext in r, if any.
func (r *Room) InviteFor(ext string) (PendingInvite, bool) {
	m, ok := r.Members[ext]
	if !ok || m.State != "invited" || m.InvitedBy == nil {
		return PendingInvite{}, false
	}
	return PendingInvite{RoomID: r.ID, Name: r.Name, From: m.InvitedBy.Extension, FromName: m.InvitedBy.Name, Note: m.Note}, true
}

// PendingInvites lists the invitations still waiting for ext.
func (s *Store) PendingInvites(ctx context.Context, ext string) ([]PendingInvite, error) {
	rooms, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []PendingInvite
	for _, r := range rooms {
		if inv, ok := r.InviteFor(ext); ok {
			out = append(out, inv)
		}
	}
	return out, nil
}

// update runs a script and announces the room changed when it applied.
func (s *Store) update(ctx context.Context, script *redis.Script, id string, args ...any) error {
	ok, err := s.run(ctx, script, id, args...)
	if ok {
		s.publish(ctx, "updated", id, "")
	}
	return err
}

func flag(on bool) string {
	if on {
		return "1"
	}
	return "0"
}

func randomInt(min, max int64) (int64, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(max-min))
	if err != nil {
		return 0, err
	}
	return n.Int64() + min, nil
}
