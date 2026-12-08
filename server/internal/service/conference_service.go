package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/rooms"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

var (
	ErrConferenceNotFound = errors.New("conference not found")
	ErrConferenceInvalid  = errors.New("invalid conference request")
	ErrConferenceFailed   = errors.New("conference command failed")
	ErrConferenceOffline  = errors.New("conference controls are unavailable")
)

const (
	maxRoomMembers   = 100
	maxInvitees      = 50
	maxBooking       = 24 * time.Hour
	conferenceSubdir = "conference"
)

var (
	bookingPIN = regexp.MustCompile(`^\d{4,6}$`)
	dialNumber = regexp.MustCompile(`^\+?\d{7,15}$`)
)

func conferenceInvalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConferenceInvalid, fmt.Sprintf(format, args...))
}

// ConferenceMedia runs room controls and dial-outs on the engine.
type ConferenceMedia interface {
	Control(ctx context.Context, room, action, member, file string) (string, error)
	Dial(ctx context.Context, room, number, by string) error
}

// LiveRoom is a room in progress with its roster.
type LiveRoom struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Host      string         `json:"host"`
	CreatedAt int64          `json:"createdAt"`
	Locked    bool           `json:"locked"`
	Recording bool           `json:"recording"`
	Scheduled bool           `json:"scheduled"`
	PIN       string         `json:"pin"`
	Options   rooms.Options  `json:"options"`
	Members   []rooms.Member `json:"members"`
}

// ConferenceControl is an admin action on a live room. Member is the
// extension (or phone number) of the member it targets.
type ConferenceControl struct {
	Action string `json:"action"`
	Member string `json:"member"`
	Number string `json:"number"`
}

// ScheduledConferenceInput books or edits a room.
type ScheduledConferenceInput struct {
	Name          string    `json:"name"`
	HostExtension string    `json:"hostExtension"`
	PIN           string    `json:"pin"`
	Invitees      []string  `json:"invitees"`
	StartsAt      time.Time `json:"startsAt"`
	EndsAt        time.Time `json:"endsAt"`
	MaxMembers    int       `json:"maxMembers"`
	Announce      bool      `json:"announce"`
	WaitHost      bool      `json:"waitHost"`
	Quiet         bool      `json:"quiet"`
}

type ScheduledConferenceView struct {
	models.ScheduledConference
	Invitees []string `json:"invitees"`
}

type ConferenceService interface {
	Live(ctx context.Context) ([]LiveRoom, error)
	Control(ctx context.Context, actor, room string, in ConferenceControl) error
	ListScheduled(ctx context.Context) ([]ScheduledConferenceView, error)
	Schedule(ctx context.Context, actor string, in *ScheduledConferenceInput) (*ScheduledConferenceView, error)
	UpdateScheduled(ctx context.Context, id uint, in *ScheduledConferenceInput) (*ScheduledConferenceView, error)
	DeleteScheduled(ctx context.Context, id uint) error
	Recordings(ctx context.Context, room string) ([]models.ConferenceRecording, error)
	RecordingFile(ctx context.Context, id uint) (string, error)
	DeleteRecording(ctx context.Context, id uint) error
	RecordingStarted(ctx context.Context, room, roomName, file, by string) error
	RecordingStopped(ctx context.Context, file string) error
}

type conferenceService struct {
	db    *gorm.DB
	rooms *rooms.Store
	media ConferenceMedia
	// dir is where the API reads recordings FreeSWITCH wrote under its
	// recordings root's conference/ folder.
	dir string
}

// NewConferenceService serves the Conferences tab. media may be nil when the
// engine isn't configured; controls then report ErrConferenceOffline.
func NewConferenceService(db *gorm.DB, store *rooms.Store, media ConferenceMedia, recordingsDir string) ConferenceService {
	return &conferenceService{db: db, rooms: store, media: media, dir: recordingsDir}
}

func (s *conferenceService) Live(ctx context.Context) ([]LiveRoom, error) {
	list, err := s.rooms.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]LiveRoom, 0, len(list))
	for _, r := range list {
		out = append(out, liveRoom(r))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

func liveRoom(r *rooms.Room) LiveRoom {
	members := make([]rooms.Member, 0, len(r.Members))
	for _, m := range r.Members {
		members = append(members, m)
	}
	sort.Slice(members, func(i, j int) bool {
		if members[i].IsHost != members[j].IsHost {
			return members[i].IsHost
		}
		return members[i].Extension < members[j].Extension
	})
	return LiveRoom{ID: r.ID, Name: r.Name, Host: r.Host, CreatedAt: r.CreatedAt, Locked: r.Locked, Recording: r.Recording != "",
		Scheduled: r.Scheduled, PIN: r.PIN, Options: r.Options, Members: members}
}

func (s *conferenceService) Control(ctx context.Context, actor, id string, in ConferenceControl) error {
	r, err := s.rooms.Get(ctx, id)
	if err != nil {
		return err
	}
	if r == nil {
		return ErrConferenceNotFound
	}
	if s.media == nil {
		return ErrConferenceOffline
	}
	run := func(action, member, file string) (string, error) {
		out, err := s.media.Control(ctx, id, action, member, file)
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrConferenceFailed, err)
		}
		return out, nil
	}
	switch in.Action {
	case "mute", "unmute", "deaf", "undeaf", "kick":
		m, ok := r.Members[in.Member]
		if !ok {
			return conferenceInvalid("not a member")
		}
		if in.Action == "kick" && m.State == "invited" {
			_, err := s.rooms.EndInvite(ctx, id, in.Member)
			return err
		}
		if m.State != "joined" || m.MemberID == "" {
			return conferenceInvalid("that member is not in the room")
		}
		action := in.Action
		if action == "kick" {
			action = "hup"
		}
		if _, err := run(action, m.MemberID, ""); err != nil {
			return err
		}
		switch in.Action {
		case "mute", "unmute":
			return s.rooms.SetMuted(ctx, id, in.Member, in.Action == "mute")
		case "deaf", "undeaf":
			return s.rooms.SetDeaf(ctx, id, in.Member, in.Action == "deaf")
		}
		return nil
	case "lock", "unlock":
		if _, err := run(in.Action, "", ""); err != nil {
			return err
		}
		return s.rooms.SetLocked(ctx, id, in.Action == "lock")
	case "record_start":
		if r.Recording != "" {
			return nil
		}
		file, err := run("record_start", "", "")
		if err != nil {
			return err
		}
		if err := s.rooms.SetRecording(ctx, id, file); err != nil {
			return err
		}
		return s.RecordingStarted(ctx, id, r.Name, file, actor)
	case "record_stop":
		if r.Recording == "" {
			return nil
		}
		if _, err := run("record_stop", "", r.Recording); err != nil {
			return err
		}
		if err := s.rooms.SetRecording(ctx, id, ""); err != nil {
			return err
		}
		return s.RecordingStopped(ctx, r.Recording)
	case "dial":
		number := strings.ReplaceAll(strings.TrimSpace(in.Number), " ", "")
		if !dialNumber.MatchString(number) {
			return conferenceInvalid("enter a phone number")
		}
		if err := s.media.Dial(ctx, id, number, actor); err != nil {
			return fmt.Errorf("%w: %v", ErrConferenceFailed, err)
		}
		return nil
	case "end":
		if r.Recording != "" {
			_, _ = run("record_stop", "", r.Recording)
			_ = s.RecordingStopped(ctx, r.Recording)
		}
		_, _ = run("hup_all", "", "")
		return s.rooms.Close(ctx, id)
	}
	return conferenceInvalid("unknown action %q", in.Action)
}

func (s *conferenceService) ListScheduled(ctx context.Context) ([]ScheduledConferenceView, error) {
	var rows []models.ScheduledConference
	if err := s.db.WithContext(ctx).Order("starts_at DESC").Limit(500).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]ScheduledConferenceView, 0, len(rows))
	for _, r := range rows {
		out = append(out, scheduledView(r))
	}
	return out, nil
}

func scheduledView(r models.ScheduledConference) ScheduledConferenceView {
	v := ScheduledConferenceView{ScheduledConference: r, Invitees: []string{}}
	for _, e := range strings.Split(r.Invitees, ",") {
		if e = strings.TrimSpace(e); e != "" {
			v.Invitees = append(v.Invitees, e)
		}
	}
	return v
}

func (s *conferenceService) Schedule(ctx context.Context, actor string, in *ScheduledConferenceInput) (*ScheduledConferenceView, error) {
	row := models.ScheduledConference{CreatedBy: actor}
	if err := s.apply(ctx, &row, in); err != nil {
		return nil, err
	}
	if row.PIN == "" {
		pin, err := randomDigits(6, 0)
		if err != nil {
			return nil, err
		}
		row.PIN = pin
	}
	for tries := 0; ; tries++ {
		room, err := randomDigits(6, 100_000)
		if err != nil {
			return nil, err
		}
		if live, err := s.rooms.Get(ctx, room); err != nil {
			return nil, err
		} else if live != nil {
			continue
		}
		row.Room = room
		err = s.db.WithContext(ctx).Create(&row).Error
		if err == nil {
			v := scheduledView(row)
			return &v, nil
		}
		dup := errors.Is(err, gorm.ErrDuplicatedKey) || strings.Contains(strings.ToLower(err.Error()), "duplicate")
		if !dup || tries > 5 {
			return nil, err
		}
		row.ID = 0
	}
}

func (s *conferenceService) UpdateScheduled(ctx context.Context, id uint, in *ScheduledConferenceInput) (*ScheduledConferenceView, error) {
	var row models.ScheduledConference
	if err := s.db.WithContext(ctx).First(&row, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrConferenceNotFound
		}
		return nil, err
	}
	pin := row.PIN
	if err := s.apply(ctx, &row, in); err != nil {
		return nil, err
	}
	if row.PIN == "" {
		row.PIN = pin
	}
	if err := s.db.WithContext(ctx).Save(&row).Error; err != nil {
		return nil, err
	}
	v := scheduledView(row)
	return &v, nil
}

func (s *conferenceService) DeleteScheduled(ctx context.Context, id uint) error {
	res := s.db.WithContext(ctx).Delete(&models.ScheduledConference{}, id)
	if res.Error == nil && res.RowsAffected == 0 {
		return ErrConferenceNotFound
	}
	return res.Error
}

// apply checks a booking and copies it onto row.
func (s *conferenceService) apply(ctx context.Context, row *models.ScheduledConference, in *ScheduledConferenceInput) error {
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 100 {
		return conferenceInvalid("name is required (at most 100 characters)")
	}
	host := strings.TrimSpace(in.HostExtension)
	pin := strings.TrimSpace(in.PIN)
	if pin != "" && !bookingPIN.MatchString(pin) {
		return conferenceInvalid("PIN must be 4 to 6 digits")
	}
	if in.StartsAt.IsZero() || !in.EndsAt.After(in.StartsAt) || in.EndsAt.Sub(in.StartsAt) > maxBooking {
		return conferenceInvalid("end must be after start, at most 24 hours later")
	}
	if in.MaxMembers < 0 || in.MaxMembers > maxRoomMembers {
		return conferenceInvalid("member cap must be 0 to %d", maxRoomMembers)
	}
	var invitees []string
	for _, e := range in.Invitees {
		if e = strings.TrimSpace(e); e != "" && e != host && !slices.Contains(invitees, e) {
			invitees = append(invitees, e)
		}
	}
	if len(invitees) > maxInvitees {
		return conferenceInvalid("at most %d invitees", maxInvitees)
	}
	var known []string
	if err := s.db.WithContext(ctx).Table("users").Where("extension IN ?", append([]string{host}, invitees...)).Pluck("extension", &known).Error; err != nil {
		return err
	}
	if !slices.Contains(known, host) {
		return conferenceInvalid("host %q is not a user", host)
	}
	for _, e := range invitees {
		if !slices.Contains(known, e) {
			return conferenceInvalid("%q is not a user", e)
		}
	}
	row.Name, row.HostExtension, row.PIN = name, host, pin
	row.Invitees = strings.Join(invitees, ",")
	row.StartsAt, row.EndsAt = in.StartsAt.UTC(), in.EndsAt.UTC()
	row.MaxMembers, row.Announce, row.WaitHost, row.Quiet = in.MaxMembers, in.Announce, in.WaitHost, in.Quiet
	return nil
}

func (s *conferenceService) Recordings(ctx context.Context, room string) ([]models.ConferenceRecording, error) {
	q := s.db.WithContext(ctx).Order("started_at DESC").Limit(500)
	if room != "" {
		q = q.Where("room = ?", room)
	}
	var out []models.ConferenceRecording
	return out, q.Find(&out).Error
}

// RecordingFile is where the API reads a recording, "" when it isn't there.
func (s *conferenceService) RecordingFile(ctx context.Context, id uint) (string, error) {
	var row models.ConferenceRecording
	if err := s.db.WithContext(ctx).First(&row, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", ErrConferenceNotFound
		}
		return "", err
	}
	p := s.hostPath(row.File)
	if p == "" {
		return "", ErrConferenceNotFound
	}
	if info, err := os.Stat(p); err != nil || info.IsDir() {
		return "", ErrConferenceNotFound
	}
	return p, nil
}

func (s *conferenceService) DeleteRecording(ctx context.Context, id uint) error {
	var row models.ConferenceRecording
	if err := s.db.WithContext(ctx).First(&row, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrConferenceNotFound
		}
		return err
	}
	if row.EndedAt == nil {
		return conferenceInvalid("stop the recording first")
	}
	if p := s.hostPath(row.File); p != "" {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return s.db.WithContext(ctx).Delete(&row).Error
}

// hostPath maps FreeSWITCH's <root>/conference/<room>/<file>.wav onto the
// API's recordings folder, refusing anything outside it.
func (s *conferenceService) hostPath(fsPath string) string {
	i := strings.LastIndex(fsPath, "/"+conferenceSubdir+"/")
	if i < 0 || s.dir == "" {
		return ""
	}
	rel := filepath.Clean(filepath.FromSlash(fsPath[i+len(conferenceSubdir)+2:]))
	if rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return ""
	}
	return filepath.Join(s.dir, rel)
}

func (s *conferenceService) RecordingStarted(ctx context.Context, room, roomName, file, by string) error {
	return s.db.WithContext(ctx).Create(&models.ConferenceRecording{Room: room, RoomName: roomName, File: file, StartedBy: by, StartedAt: time.Now()}).Error
}

func (s *conferenceService) RecordingStopped(ctx context.Context, file string) error {
	now := time.Now()
	return s.db.WithContext(ctx).Model(&models.ConferenceRecording{}).Where("file = ? AND ended_at IS NULL", file).Update("ended_at", &now).Error
}

// randomDigits is n random digits, at least min.
func randomDigits(n int, min int64) (string, error) {
	limit := int64(1)
	for range n {
		limit *= 10
	}
	v, err := rand.Int(rand.Reader, big.NewInt(limit-min))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", n, v.Int64()+min), nil
}
