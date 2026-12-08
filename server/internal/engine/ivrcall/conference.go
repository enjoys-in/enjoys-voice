package ivrcall

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	callmedia "github.com/enjoys-in/enjoys-voice/api/internal/engine/media"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/rooms"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/internal/uid"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

const (
	conferenceJoining  = "You are joining the conference."
	conferenceSayName  = "After the tone, please say your name."
	conferenceWaitHost = "The host has not joined yet. Please hold."
	conferenceClosed   = "The conference has ended."

	joinTone  = "tone_stream://%(120,40,600);%(120,0,900)"
	leaveTone = "tone_stream://%(120,40,900);%(120,0,600)"
	nameBeep  = "tone_stream://%(250,0,800)"

	nameSecs    = 3
	hostPoll    = 2 * time.Second
	dialOutRing = 60 * time.Second
	maxHostWait = time.Hour
)

var (
	errNoTrunk  = errors.New("no trunk for dial-out")
	errRoomGone = errors.New("conference room not found")
	errRoomFull = errors.New("conference room full")
)

type ConferenceConfig struct {
	// Profile is the FreeSWITCH conference profile rooms use.
	Profile string
	// NamesDir is where FreeSWITCH keeps callers' recorded names while they
	// are in a room.
	NamesDir string
	// MOH plays while members wait for the host; "" uses the queue's.
	MOH string
}

// ConferenceRooms records who is in a room (rooms.Store).
type ConferenceRooms interface {
	Get(ctx context.Context, room string) (*rooms.Room, error)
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

// DialOut calls number through the trunk on payer's account and puts whoever
// answers into room as a guest. The call runs in the background; the room's
// roster shows it connecting until it is answered.
func (s *Service) DialOut(ctx context.Context, room, number, payer string) error {
	if s.trunk == nil || s.rooms == nil {
		return errNoTrunk
	}
	r, err := s.rooms.Get(ctx, room)
	if err != nil {
		return err
	}
	if r == nil {
		return errRoomGone
	}
	if limit := r.MaxMembers; limit > 0 && joinedCount(r) >= limit {
		return errRoomFull
	}
	ms := s.media()
	if ms == nil || !ms.Connected() {
		return errNoMedia
	}
	if err := s.rooms.Guest(ctx, room, number, number); err != nil {
		return err
	}
	go s.dialRoom(uid.New(), room, number, payer, ms)
	return nil
}

func (s *Service) dialRoom(id, room, number, payer string, ms *mrf.MediaServer) {
	ctx := context.Background()
	log := s.log.With("call_id", id, "room", room, "to", number, "payer", payer)
	s.startCallLog(ctx, store.CallStart{ID: id, From: payer, FromExt: payer, To: number, Direction: "outbound", StartedAt: time.Now()}, log)
	fail := func(err error) {
		log.Info("conference dial-out not answered", "err", err)
		s.leaveRoom(ctx, room, number)
		s.finish(id, "failed")
	}
	ep, err := ms.CreateEndpoint(ctx, mrf.EndpointOptions{})
	if err != nil {
		fail(err)
		return
	}
	rctx, cancel := context.WithTimeout(ctx, dialOutRing)
	d, bill, err := s.trunk.DialBilled(rctx, id, payer, number, ep.Local().SDP)
	cancel()
	if err == nil {
		if _, err = ep.Modify(ctx, d.Remote().SDP); err != nil {
			tctx, tcancel := context.WithTimeout(ctx, teardownTimeout)
			_ = d.Destroy(tctx, nil)
			tcancel()
		}
	}
	if err != nil {
		tctx, tcancel := context.WithTimeout(ctx, teardownTimeout)
		_ = ep.Destroy(tctx)
		tcancel()
		fail(err)
		return
	}
	callmedia.RelayReinvites(d, callmedia.EndpointOffer(ep), log)
	m, callCtx, hangup := s.attach(ctx, ivr.Call{ID: id, Caller: number, CallerName: number}, d, ep, ms, log)
	at := time.Now()
	ok := m.joinRoom(callCtx, room, number, number)
	hangup()
	bill(time.Since(at))
	s.finish(id, map[bool]string{true: "ended", false: "failed"}[ok])
}

func joinedCount(r *rooms.Room) int {
	n := 0
	for _, m := range r.Members {
		if m.State == "joined" {
			n++
		}
	}
	return n
}

// joinRoom mixes the caller into the FreeSWITCH room and holds until they
// hang up, recording the membership for the apps. Depending on the room it
// first records the caller's name and holds them until the host is in, and
// plays tones (and the name) to the room as they join and leave.
func (m *media) joinRoom(ctx context.Context, room, member, name string) bool {
	log := m.log.With("room", room, "member", member)
	defer m.svc.leaveRoom(ctx, room, member)

	r, err := m.svc.rooms.Get(ctx, room)
	if err != nil || r == nil {
		log.Warn("conference room unavailable", "err", err)
		return false
	}
	nameFile := ""
	if r.Announce && m.svc.cfg.Conference.NamesDir != "" {
		nameFile = m.recordName(ctx, room)
	}
	if nameFile != "" {
		defer m.dropName(nameFile)
	}
	if r.WaitHost && member != r.Host && !m.waitForHost(ctx, room) {
		if ctx.Err() == nil && !m.HungUp() {
			m.Play(ctx, ivr.SayPrefix+conferenceClosed)
		}
		return false
	}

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
	m.playToRoom(ctx, room, nameFile, joinTone, r.Quiet)
	log.Info("joined conference", "member_id", cm.MemberID)
	select {
	case <-ctx.Done():
	case <-m.ep.Done():
	}
	m.playToRoom(context.WithoutCancel(ctx), room, nameFile, leaveTone, r.Quiet)
	log.Info("left conference")
	return true
}

// recordName asks the caller for their name and records it, returning the
// file or "" when nothing was recorded.
func (m *media) recordName(ctx context.Context, room string) string {
	file := path.Join(m.svc.cfg.Conference.NamesDir, room+"-"+m.ep.UUID+".wav")
	m.Play(ctx, ivr.SayPrefix+conferenceSayName)
	if _, err := m.ep.PlayFile(ctx, nameBeep); err != nil {
		return ""
	}
	res, err := m.ep.Record(ctx, file, mrf.RecordOptions{TimeLimitSecs: nameSecs})
	if err != nil || res.Milliseconds == "" || res.Milliseconds == "0" {
		if err != nil && !m.HungUp() {
			m.log.Warn("conference name not recorded", "err", err)
		}
		return ""
	}
	return file
}

func (m *media) dropName(file string) {
	ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
	defer cancel()
	_, _ = m.ms.API(ctx, "system rm -f "+file)
}

// playToRoom plays the member's name and a tone to everyone in the room.
func (m *media) playToRoom(ctx context.Context, room, nameFile, tone string, quiet bool) {
	var files []string
	if nameFile != "" {
		files = append(files, nameFile)
	}
	if !quiet {
		files = append(files, tone)
	}
	if len(files) == 0 {
		return
	}
	arg := files[0]
	if len(files) > 1 {
		arg = "file_string://" + strings.Join(files, "!")
	}
	pctx, cancel := context.WithTimeout(ctx, teardownTimeout)
	defer cancel()
	if _, err := m.ms.API(pctx, "conference conf-"+room+" play "+arg); err != nil {
		m.log.Debug("conference announcement failed", "room", room, "err", err)
	}
}

// waitForHost plays hold music until the room's host is in. It reports
// false when the caller hangs up or the room closes first.
func (m *media) waitForHost(ctx context.Context, room string) bool {
	hostIn := func() (bool, bool) {
		r, err := m.svc.rooms.Get(ctx, room)
		if err != nil {
			return false, true
		}
		if r == nil {
			return false, false
		}
		return r.Members[r.Host].State == "joined", true
	}
	if in, open := hostIn(); in || !open {
		return in
	}
	m.Play(ctx, ivr.SayPrefix+conferenceWaitHost)
	m.startMOH(ctx, m.svc.cfg.Conference.MOH)
	defer m.stopMOH(context.WithoutCancel(ctx))
	t := time.NewTicker(hostPoll)
	defer t.Stop()
	deadline := time.After(maxHostWait)
	for {
		select {
		case <-ctx.Done():
			return false
		case <-m.ep.Done():
			return false
		case <-deadline:
			return false
		case <-t.C:
			if in, open := hostIn(); in || !open {
				return in
			}
		}
	}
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
