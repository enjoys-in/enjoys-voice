package signal

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/rooms"
)

// Conferences port Node's ConferenceService and ConferenceTransfers: room
// state lives in Valkey (rooms.Store, shared with the engine), the
// FreeSWITCH side of controls runs on the engine, and permission checks,
// invite expiry and transfers are decided here.

// Rooms is the shared room store.
type Rooms interface {
	Create(ctx context.Context, host, hostName, name string, invitedBy *rooms.Inviter) (*rooms.Room, error)
	Invite(ctx context.Context, id, ext, name string, invitedBy *rooms.Inviter, note string, asHost bool) (bool, error)
	EndInvite(ctx context.Context, id, ext string) (bool, error)
	Left(ctx context.Context, id, ext string) error
	Get(ctx context.Context, id string) (*rooms.Room, error)
	SetMuted(ctx context.Context, id, ext string, on bool) error
	SetDeaf(ctx context.Context, id, ext string, on bool) error
	SetLocked(ctx context.Context, id string, locked bool) error
	SetRecording(ctx context.Context, id, file string) error
	SetOptions(ctx context.Context, id string, o rooms.Options) error
	Close(ctx context.Context, id string) error
	PendingInvites(ctx context.Context, ext string) ([]rooms.PendingInvite, error)
}

// ConferenceRecordings keeps a list of room recordings for playback.
type ConferenceRecordings interface {
	RecordingStarted(ctx context.Context, room, roomName, file, by string) error
	RecordingStopped(ctx context.Context, file string) error
}

// inviteTTL is how long an invitation rings before it is withdrawn.
const inviteTTL = 60 * time.Second

// maxRoomMembers bounds a room's own member cap.
const maxRoomMembers = 100

// phoneTarget is an invitee who is called through the trunk rather than
// rung in the app: not a user, and long enough to be a phone number.
var phoneTarget = regexp.MustCompile(`^\+?\d{7,15}$`)

type conferences struct {
	mu       sync.Mutex
	timers   map[string]*time.Timer
	transfer map[string]*transfer
	ttl      time.Duration
}

func newConferences() *conferences {
	return &conferences{timers: map[string]*time.Timer{}, transfer: map[string]*transfer{}, ttl: inviteTTL}
}

// transfer is a blind transfer: peer waits in a room while target rings.
type transfer struct {
	from, peer, target rooms.Inviter
	// returning: the target didn't answer, so the transferer is called back.
	returning bool
}

var memberIDPattern = regexp.MustCompile(`^\d+$`)

func (s *Server) conference(ctx context.Context, cl *client, m inbound) {
	if s.deps.Rooms == nil {
		cl.send(msg{"type": "conference_event", "event": "error", "message": "Conferencing unavailable"})
		return
	}
	var body struct {
		Action         string         `json:"action"`
		RoomID         string         `json:"roomId"`
		Target         string         `json:"target"`
		Peer           string         `json:"peer"`
		Name           string         `json:"name"`
		Invite         []any          `json:"invite"`
		TransferTarget string         `json:"transferTarget"`
		Muted          *bool          `json:"muted"`
		Deaf           *bool          `json:"deaf"`
		Locked         *bool          `json:"locked"`
		Recording      *bool          `json:"recording"`
		Options        *rooms.Options `json:"options"`
	}
	if err := json.Unmarshal(m.raw, &body); err != nil {
		cl.send(confError("Invalid conference control"))
		return
	}
	roomID, target := strings.TrimSpace(body.RoomID), strings.TrimSpace(body.Target)
	if err := s.conferenceAction(ctx, cl, body.Action, roomID, target, body.Peer, body.Name, body.TransferTarget, body.Invite,
		control{muted: body.Muted, deaf: body.Deaf, locked: body.Locked, recording: body.Recording, options: body.Options}); err != nil {
		s.log.Warn("conference action failed", "action", body.Action, "err", err)
		cl.send(confError("Conferencing unavailable"))
	}
}

// control holds the flag a mute / deaf / lock / record action sets.
type control struct {
	muted, deaf, locked, recording *bool
	options                        *rooms.Options
}

func confError(message string) msg {
	return msg{"type": "conference_event", "event": "error", "message": message}
}

func (s *Server) conferenceAction(ctx context.Context, cl *client, action, roomID, target, peer, name, transferTarget string, invite []any, c control) error {
	rs := s.deps.Rooms
	switch action {
	case "start":
		host := rooms.Inviter{Extension: cl.ext, Name: orDefault(cl.name, cl.ext)}
		room, err := rs.Create(ctx, cl.ext, host.Name, name, nil)
		if err != nil {
			return err
		}
		if o := c.options; o != nil {
			o.MaxMembers = min(max(o.MaxMembers, 0), maxRoomMembers)
			if err := rs.SetOptions(ctx, room.ID, *o); err != nil {
				return err
			}
			room.Options = *o
		}
		s.armInvite(room.ID, cl.ext)
		cl.send(msg{"type": "conference_event", "event": "created", "roomId": room.ID, "room": snapshotOf(room)})
		transferTarget = strings.TrimSpace(transferTarget)
		for _, raw := range invite {
			ext := strings.TrimSpace(fmt.Sprint(raw))
			if ext == "" || ext == cl.ext {
				continue
			}
			note := ""
			if ext == transferTarget {
				note = host.Name + " wants to hand a call over to you"
			}
			if err := s.inviteOrDial(ctx, cl, room.ID, ext, &host, note); err != nil {
				return err
			}
		}
	case "transfer":
		return s.startTransfer(ctx, cl, strings.TrimSpace(peer), target)
	case "invite":
		room, err := rs.Get(ctx, roomID)
		if err != nil {
			return err
		}
		if room == nil || target == "" {
			cl.send(confError("Unknown room or target"))
			return nil
		}
		if _, ok := room.Members[cl.ext]; !ok {
			cl.send(confError("Not a member"))
			return nil
		}
		if target == cl.ext {
			return nil
		}
		return s.inviteOrDial(ctx, cl, roomID, target, &rooms.Inviter{Extension: cl.ext, Name: orDefault(cl.name, cl.ext)}, "")
	case "decline", "leave":
		if roomID != "" {
			s.disarmInvite(roomID, cl.ext)
			return rs.Left(ctx, roomID, cl.ext)
		}
	case "roster":
		room, err := rs.Get(ctx, roomID)
		if err != nil {
			return err
		}
		if room != nil {
			if _, ok := room.Members[cl.ext]; ok {
				cl.send(msg{"type": "conference_event", "event": "roster", "roomId": roomID, "room": snapshotOf(room)})
				return nil
			}
		}
		cl.send(msg{"type": "conference_event", "event": "closed", "roomId": roomID})
	case "mute", "deaf", "kick", "lock", "record":
		if errMsg := s.controlRoom(ctx, roomID, cl.ext, action, target, c); errMsg != "" {
			cl.send(confError(errMsg))
		}
	default:
		cl.send(confError("Unknown action: " + action))
	}
	return nil
}

// inviteOrDial rings a user in the app, or calls a phone number that isn't
// one through the trunk.
func (s *Server) inviteOrDial(ctx context.Context, cl *client, roomID, target string, by *rooms.Inviter, note string) error {
	if phoneTarget.MatchString(target) {
		if u, err := s.deps.Users.GetByExtension(ctx, target); err != nil || u == nil {
			return s.dialIn(ctx, cl, roomID, target)
		}
	}
	return s.invite(ctx, roomID, target, by, note)
}

// dialIn calls a phone number into the room on the inviter's account.
func (s *Server) dialIn(ctx context.Context, cl *client, roomID, number string) error {
	if s.deps.ConfMedia == nil {
		cl.send(confError("Calling phone numbers is unavailable"))
		return nil
	}
	if err := s.deps.ConfMedia.Dial(ctx, roomID, number, cl.ext); err != nil {
		s.log.Warn("conference dial-out failed", "room", roomID, "err", err)
		cl.send(confError("Couldn't call that number"))
	}
	return nil
}

// invite adds a real user to a room and starts its expiry timer.
func (s *Server) invite(ctx context.Context, roomID, ext string, by *rooms.Inviter, note string) error {
	u, err := s.deps.Users.GetByExtension(ctx, ext)
	if err != nil || u == nil {
		return nil
	}
	ok, err := s.deps.Rooms.Invite(ctx, roomID, ext, orDefault(u.Name, ext), by, note, false)
	if ok {
		s.armInvite(roomID, ext)
	}
	return err
}

// armInvite withdraws the invitation if it is still unanswered after the TTL.
func (s *Server) armInvite(roomID, ext string) {
	key := roomID + ":" + ext
	s.conf.mu.Lock()
	defer s.conf.mu.Unlock()
	if t := s.conf.timers[key]; t != nil {
		t.Stop()
	}
	s.conf.timers[key] = time.AfterFunc(s.conf.ttl, func() {
		s.conf.mu.Lock()
		delete(s.conf.timers, key)
		s.conf.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := s.deps.Rooms.EndInvite(ctx, roomID, ext); err != nil {
			s.log.Warn("invite expiry failed", "room", roomID, "ext", ext, "err", err)
		}
	})
}

func (s *Server) disarmInvite(roomID, ext string) {
	key := roomID + ":" + ext
	s.conf.mu.Lock()
	defer s.conf.mu.Unlock()
	if t := s.conf.timers[key]; t != nil {
		t.Stop()
		delete(s.conf.timers, key)
	}
}

// controlRoom applies a room or member control as actor, returning a message
// for the actor when it isn't allowed or fails. Any member may mute or
// unmute themselves; the host may also mute (never unmute) others, and alone
// may deafen, remove, lock and record.
func (s *Server) controlRoom(ctx context.Context, roomID, actor, action, target string, c control) string {
	room, err := s.deps.Rooms.Get(ctx, roomID)
	if err != nil || room == nil {
		return "Not a member of this room"
	}
	if _, ok := room.Members[actor]; !ok {
		return "Not a member of this room"
	}
	if s.deps.ConfMedia == nil {
		return "Conference controls are unavailable"
	}
	isHost := room.Host == actor
	media := s.deps.ConfMedia

	switch action {
	case "mute":
		if target == "" || c.muted == nil {
			return "Invalid conference control"
		}
		if target != actor && !(isHost && *c.muted) {
			return "Only the host can mute others, and only members can unmute themselves"
		}
		member, ok := joinedMember(room, target)
		if !ok {
			return "That member is not in the room"
		}
		if _, err := media.Control(ctx, roomID, map[bool]string{true: "mute", false: "unmute"}[*c.muted], member.MemberID, ""); err != nil {
			return "Mute failed"
		}
		_ = s.deps.Rooms.SetMuted(ctx, roomID, target, *c.muted)
	case "deaf":
		if target == "" || c.deaf == nil {
			return "Invalid conference control"
		}
		if !isHost {
			return "Only the host can do that"
		}
		member, ok := joinedMember(room, target)
		if !ok {
			return "That member is not in the room"
		}
		if _, err := media.Control(ctx, roomID, map[bool]string{true: "deaf", false: "undeaf"}[*c.deaf], member.MemberID, ""); err != nil {
			return "Deafen failed"
		}
		_ = s.deps.Rooms.SetDeaf(ctx, roomID, target, *c.deaf)
	case "kick":
		if target == "" {
			return "Invalid conference control"
		}
		if !isHost || target == actor {
			return "Only the host can remove others"
		}
		switch room.Members[target].State {
		case "invited":
			s.disarmInvite(roomID, target)
			_, _ = s.deps.Rooms.EndInvite(ctx, roomID, target)
			return ""
		case "ringing":
			return "They are connecting, try again in a moment"
		}
		member, ok := joinedMember(room, target)
		if !ok {
			return "That member is not in the room"
		}
		if _, err := media.Control(ctx, roomID, "hup", member.MemberID, ""); err != nil {
			return "Remove failed"
		}
	case "lock":
		if c.locked == nil {
			return "Invalid conference control"
		}
		if !isHost {
			return "Only the host can do that"
		}
		if _, err := media.Control(ctx, roomID, map[bool]string{true: "lock", false: "unlock"}[*c.locked], "", ""); err != nil {
			return "Lock failed"
		}
		_ = s.deps.Rooms.SetLocked(ctx, roomID, *c.locked)
	case "record":
		if c.recording == nil {
			return "Invalid conference control"
		}
		if !isHost {
			return "Only the host can do that"
		}
		if *c.recording == (room.Recording != "") {
			return ""
		}
		if *c.recording {
			file, err := media.Control(ctx, roomID, "record_start", "", "")
			if err != nil || file == "" {
				return "Recording failed"
			}
			_ = s.deps.Rooms.SetRecording(ctx, roomID, file)
			if rec := s.deps.Recordings; rec != nil {
				if err := rec.RecordingStarted(ctx, roomID, room.Name, file, actor); err != nil {
					s.log.Warn("recording not listed", "room", roomID, "err", err)
				}
			}
		} else {
			if _, err := media.Control(ctx, roomID, "record_stop", "", room.Recording); err != nil {
				return "Recording failed"
			}
			_ = s.deps.Rooms.SetRecording(ctx, roomID, "")
			if rec := s.deps.Recordings; rec != nil {
				_ = rec.RecordingStopped(ctx, room.Recording)
			}
		}
	}
	return ""
}

func joinedMember(room *rooms.Room, ext string) (rooms.Member, bool) {
	m, ok := room.Members[ext]
	return m, ok && m.State == "joined" && memberIDPattern.MatchString(m.MemberID)
}

// startTransfer moves the caller's 1:1 peer into a room hosted by the peer
// and rings the target; the transferer drops out.
func (s *Server) startTransfer(ctx context.Context, cl *client, peer, target string) error {
	peerUser, _ := s.deps.Users.GetByExtension(ctx, peer)
	targetUser, _ := s.deps.Users.GetByExtension(ctx, target)
	if peerUser == nil || targetUser == nil || peer == cl.ext || target == cl.ext || peer == target {
		cl.send(confError("Transfer needs another user on the call and a different target"))
		return nil
	}
	from := rooms.Inviter{Extension: cl.ext, Name: orDefault(cl.name, cl.ext)}
	p := rooms.Inviter{Extension: peer, Name: orDefault(peerUser.Name, peer)}
	t := rooms.Inviter{Extension: target, Name: orDefault(targetUser.Name, target)}

	room, err := s.deps.Rooms.Create(ctx, peer, p.Name, "Call from "+from.Name, &from)
	if err != nil {
		return err
	}
	s.armInvite(room.ID, peer)
	s.conf.mu.Lock()
	s.conf.transfer[room.ID] = &transfer{from: from, peer: p, target: t}
	s.conf.mu.Unlock()
	if ok, err := s.deps.Rooms.Invite(ctx, room.ID, target, t.Name, &from, fmt.Sprintf("%s is transferring %s to you", from.Name, p.Name), false); err != nil {
		return err
	} else if ok {
		s.armInvite(room.ID, target)
	}
	cl.send(msg{"type": "conference_event", "event": "transfer_started", "roomId": room.ID, "target": target})
	return nil
}

// transferJoined completes a transfer once the target (or, after a failed
// one, the transferer) is in.
func (s *Server) transferJoined(roomID, ext string) {
	s.conf.mu.Lock()
	defer s.conf.mu.Unlock()
	t := s.conf.transfer[roomID]
	if t == nil {
		return
	}
	if (!t.returning && ext == t.target.Extension) || (t.returning && ext == t.from.Extension) {
		delete(s.conf.transfer, roomID)
	}
}

// transferLeft moves a transfer on when someone leaves: the caller hanging up
// ends the room; the target not answering calls the transferer back; the
// transferer not returning ends the room.
func (s *Server) transferLeft(ctx context.Context, roomID, ext string) {
	s.conf.mu.Lock()
	t := s.conf.transfer[roomID]
	if t == nil {
		s.conf.mu.Unlock()
		return
	}
	switch {
	case ext == t.peer.Extension, t.returning && ext == t.from.Extension:
		delete(s.conf.transfer, roomID)
		s.conf.mu.Unlock()
		s.endRoom(ctx, roomID)
	case !t.returning && ext == t.target.Extension:
		t.returning = true
		from, peer, target := t.from, t.peer, t.target
		s.conf.mu.Unlock()
		ok, err := s.deps.Rooms.Invite(ctx, roomID, from.Extension, from.Name, &peer,
			fmt.Sprintf("Transfer to %s failed. %s is waiting", target.Name, peer.Name), true)
		if err != nil {
			s.log.Warn("transfer call-back invite failed", "room", roomID, "err", err)
		} else if ok {
			s.armInvite(roomID, from.Extension)
		}
	default:
		s.conf.mu.Unlock()
	}
}

// endRoom hangs up everyone still in the room, then closes it.
func (s *Server) endRoom(ctx context.Context, roomID string) {
	if s.deps.ConfMedia != nil {
		_, _ = s.deps.ConfMedia.Control(ctx, roomID, "hup_all", "", "")
	}
	if err := s.deps.Rooms.Close(ctx, roomID); err != nil {
		s.log.Warn("closing room failed", "room", roomID, "err", err)
	}
}

// relayConference turns room events into what each browser should see.
func (s *Server) relayConference(payload []byte) {
	var ev struct {
		Type   string `json:"type"`
		RoomID string `json:"roomId"`
		Ext    string `json:"ext"`
	}
	if json.Unmarshal(payload, &ev) != nil || ev.RoomID == "" || s.deps.Rooms == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	switch ev.Type {
	case "updated":
		room, err := s.deps.Rooms.Get(ctx, ev.RoomID)
		if err != nil || room == nil {
			return
		}
		out := msg{"type": "conference_event", "event": "roster", "roomId": ev.RoomID, "room": snapshotOf(room)}
		for ext := range room.Members {
			s.hub.deliver(ext, out)
		}
	case "invited":
		room, err := s.deps.Rooms.Get(ctx, ev.RoomID)
		if err != nil || room == nil {
			return
		}
		if inv, ok := room.InviteFor(ev.Ext); ok {
			s.hub.deliver(ev.Ext, invitedMessage(inv))
		}
	case "invite_ended":
		s.disarmInvite(ev.RoomID, ev.Ext)
		s.hub.deliver(ev.Ext, msg{"type": "conference_event", "event": "invite_cancelled", "roomId": ev.RoomID})
	case "member_joined":
		s.disarmInvite(ev.RoomID, ev.Ext)
		s.transferJoined(ev.RoomID, ev.Ext)
	case "member_left":
		s.disarmInvite(ev.RoomID, ev.Ext)
		s.transferLeft(ctx, ev.RoomID, ev.Ext)
	case "closed":
		s.conf.mu.Lock()
		delete(s.conf.transfer, ev.RoomID)
		for key, t := range s.conf.timers {
			if strings.HasPrefix(key, ev.RoomID+":") {
				t.Stop()
				delete(s.conf.timers, key)
			}
		}
		s.conf.mu.Unlock()
		out := msg{"type": "conference_event", "event": "closed", "roomId": ev.RoomID}
		for _, c := range s.hub.all() {
			c.send(out)
		}
	}
}

// deliverPendingInvites re-sends invitations still waiting for a user who
// just connected (e.g. after a page reload).
func (s *Server) deliverPendingInvites(ctx context.Context, cl *client) {
	if s.deps.Rooms == nil {
		return
	}
	invites, err := s.deps.Rooms.PendingInvites(ctx, cl.ext)
	if err != nil {
		s.log.Warn("pending invites unavailable", "ext", cl.ext, "err", err)
		return
	}
	for _, inv := range invites {
		cl.send(invitedMessage(inv))
	}
}

func invitedMessage(inv rooms.PendingInvite) msg {
	out := msg{"type": "conference_event", "event": "invited", "roomId": inv.RoomID, "name": inv.Name, "from": inv.From, "fromName": inv.FromName}
	if inv.Note != "" {
		out["note"] = inv.Note
	}
	return out
}

// snapshotOf is the roster the web app renders (Node's ConferenceSnapshot).
func snapshotOf(r *rooms.Room) msg {
	members := make([]rooms.Member, 0, len(r.Members))
	for _, m := range r.Members {
		members = append(members, m)
	}
	sort.Slice(members, func(i, j int) bool {
		a, b := members[i], members[j]
		if a.IsHost != b.IsHost {
			return a.IsHost
		}
		if a.JoinedAt != b.JoinedAt {
			return a.JoinedAt != 0 && (b.JoinedAt == 0 || a.JoinedAt < b.JoinedAt)
		}
		return a.Extension < b.Extension
	})
	participants := make([]msg, 0, len(members))
	for _, m := range members {
		participants = append(participants, msg{
			"extension": m.Extension, "name": m.Name, "state": m.State,
			"muted": m.Muted, "deaf": m.Deaf, "isHost": m.IsHost,
		})
	}
	return msg{
		"roomId": r.ID, "name": r.Name, "hostExtension": r.Host, "locked": r.Locked,
		"recording": r.Recording != "", "pin": r.PIN, "participants": participants,
		"maxMembers": r.MaxMembers, "announce": r.Announce, "waitHost": r.WaitHost, "quiet": r.Quiet,
	}
}
