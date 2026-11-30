package ivrcall

import (
	"context"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

const conferenceJoining = "You are joining the conference."

type ConferenceConfig struct {
	// Profile is the FreeSWITCH conference profile rooms use.
	Profile string
}

// ConferenceRooms records who is in a room (rooms.Store).
type ConferenceRooms interface {
	Guest(ctx context.Context, room, key, name string) error
	Joined(ctx context.Context, room, ext, name, memberID string) error
	Left(ctx context.Context, room, ext string) error
}

// Conference answers the caller and keeps them in room as member until they
// hang up. It reports whether they got into the room.
func (s *Service) Conference(ctx context.Context, call ivr.Call, room, member, name string, req *drachtio.Request, res *drachtio.Response) bool {
	log := s.log.With("call_id", call.ID, "from", call.Caller, "room", room)
	m, callCtx, hangup, err := s.connect(ctx, call, req, res, log)
	if err != nil {
		s.leaveRoom(ctx, room, member)
		return false
	}
	defer hangup()
	m.Play(callCtx, ivr.SayPrefix+conferenceJoining)
	return m.joinRoom(callCtx, room, member, name)
}

// JoinConference puts a phone caller from an IVR flow into room as a guest.
func (m *media) JoinConference(ctx context.Context, room string) bool {
	if m.svc.rooms == nil {
		return false
	}
	key := m.call.Caller
	if key == "" || key == "unknown" {
		key = "guest-" + m.ep.UUID
	}
	name := m.call.CallerName
	if name == "" {
		name = key
	}
	if err := m.svc.rooms.Guest(ctx, room, key, name); err != nil {
		m.log.Warn("conference guest not recorded", "room", room, "err", err)
	}
	return m.joinRoom(ctx, room, key, name)
}

// joinRoom mixes the caller into the FreeSWITCH room and holds until they
// hang up, recording the membership for the apps.
func (m *media) joinRoom(ctx context.Context, room, member, name string) bool {
	log := m.log.With("room", room, "member", member)
	defer m.svc.leaveRoom(ctx, room, member)

	cm, err := m.ep.Join(ctx, "conf-"+room, mrf.JoinOptions{Profile: m.svc.cfg.Conference.Profile})
	if err != nil {
		log.Warn("conference join failed", "err", err)
		return false
	}
	if err := m.svc.rooms.Joined(ctx, room, member, name, cm.MemberID); err != nil {
		log.Warn("conference join not recorded", "err", err)
	}
	if err := m.svc.calls.SetStatus(ctx, m.call.ID, "answered"); err != nil {
		log.Warn("call log failed", "err", err)
	}
	log.Info("joined conference", "member_id", cm.MemberID)
	select {
	case <-ctx.Done():
	case <-m.ep.Done():
	}
	log.Info("left conference")
	return true
}

func (s *Service) leaveRoom(ctx context.Context, room, member string) {
	if s.rooms == nil {
		return
	}
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
	defer cancel()
	if err := s.rooms.Left(lctx, room, member); err != nil {
		s.log.Warn("conference leave not recorded", "room", room, "member", member, "err", err)
	}
}
