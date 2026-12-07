package extension

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

type fakeMedia struct {
	vmEnabled bool
	vmSaved   bool
	mailbox   string
	announced string
	group     *store.RingGroup
	groupSays string
}

func (m *fakeMedia) VoicemailEnabled() bool { return m.vmEnabled }
func (m *fakeMedia) Voicemail(_ context.Context, _ ivr.Call, mailbox string, _ *drachtio.Request, _ *drachtio.Response) bool {
	m.mailbox = mailbox
	return m.vmSaved
}
func (m *fakeMedia) Announce(_ context.Context, _ ivr.Call, prompt string, _ *drachtio.Request, _ *drachtio.Response) {
	m.announced = prompt
}
func (m *fakeMedia) RingGroup(_ context.Context, _ ivr.Call, g store.RingGroup, _ bool, _ *drachtio.Request, _ *drachtio.Response) string {
	m.group = &g
	return m.groupSays
}

type fakeDir struct {
	users     map[string]bool
	regs      map[string]*store.Registration
	dnd       map[string]bool
	inHours   bool
	prompts   map[string]string
	voicemail map[string]bool
	followMe  map[string][]string
}

func (d *fakeDir) Exists(_ context.Context, ext string) (bool, error) { return d.users[ext], nil }
func (d *fakeDir) Get(_ context.Context, ext string) (*store.Registration, error) {
	return d.regs[ext], nil
}
func (d *fakeDir) DND(_ context.Context, ext string) (bool, error) { return d.dnd[ext], nil }
func (d *fakeDir) Voicemail(_ context.Context, ext string) (bool, error) {
	return d.voicemail[ext], nil
}
func (d *fakeDir) Forwarding(context.Context, string) (store.Forwarding, error) {
	return store.Forwarding{}, nil
}
func (d *fakeDir) Blocked(context.Context, string, string) (bool, error) { return false, nil }
func (d *fakeDir) WithinHours(context.Context, string, time.Time) (bool, error) {
	return d.inHours, nil
}
func (d *fakeDir) Prompt(_ context.Context, key string) (string, error) { return d.prompts[key], nil }
func (d *fakeDir) FollowMe(_ context.Context, ext string) ([]string, time.Duration, error) {
	return d.followMe[ext], 0, nil
}

type hours ivr.BusinessHours

func (h hours) Status(context.Context, time.Time) (ivr.BusinessHours, error) {
	return ivr.BusinessHours(h), nil
}

type calls map[string]string

func (c calls) SetStatus(_ context.Context, id, status string) error { c[id] = status; return nil }
func (c calls) End(_ context.Context, id, status string, _ time.Time) error {
	c[id] = status
	return nil
}

func setup(open ivr.BusinessHours, media *fakeMedia) (*Service, *fakeDir, calls) {
	dir := &fakeDir{
		users:     map[string]bool{"1002": true},
		regs:      map[string]*store.Registration{},
		dnd:       map[string]bool{},
		inHours:   true,
		prompts:   map[string]string{},
		voicemail: map[string]bool{},
	}
	c := calls{}
	s := New(Deps{Media: media, Users: dir, Registrations: dir, Profiles: dir, Hours: hours(open), Calls: c,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	return s, dir, c
}

func call() *dispatch.Call {
	return &dispatch.Call{ID: "c1", Caller: "1001", Dialed: "1002", Route: dialplan.Route{Type: dialplan.Internal, Target: "1002"}}
}

func TestScheduleGate(t *testing.T) {
	m := &fakeMedia{}
	s, dir, c := setup(ivr.Closed, m)
	s.Handle(context.Background(), call(), nil, nil)
	if m.announced != ivr.SayPrefix+defaultPrompts[promptCompanyClosed] || c["c1"] != "missed" {
		t.Fatalf("company closed: %q %q", m.announced, c["c1"])
	}

	s, dir, c = setup(ivr.Open, m)
	dir.inHours = false
	dir.prompts[promptUserOffSchedule] = "Back at nine."
	s.Handle(context.Background(), call(), nil, nil)
	if m.announced != "say:Back at nine." || c["c1"] != "missed" {
		t.Fatalf("user off schedule: %q %q", m.announced, c["c1"])
	}
}

func TestOfflineCallee(t *testing.T) {
	cases := []struct {
		media     fakeMedia
		userVM    bool
		status    string
		announced string
		toMailbox bool
	}{
		{fakeMedia{vmEnabled: true, vmSaved: true}, true, "voicemail", "", true},
		{fakeMedia{vmEnabled: true}, true, "unreachable", "", true},
		{fakeMedia{vmEnabled: true, vmSaved: true}, false, "unreachable", ivr.SayPrefix + announcements[offline], false},
		{fakeMedia{}, true, "unreachable", ivr.SayPrefix + announcements[offline], false},
	}
	for i, tc := range cases {
		m := tc.media
		s, dir, c := setup(ivr.Open, &m)
		dir.voicemail["1002"] = tc.userVM
		s.Handle(context.Background(), call(), nil, nil)
		if c["c1"] != tc.status || m.announced != tc.announced || (m.mailbox == "1002") != tc.toMailbox {
			t.Errorf("case %d: status %q announced %q mailbox %q", i, c["c1"], m.announced, m.mailbox)
		}
	}
}

func TestDoNotDisturbGoesToVoicemail(t *testing.T) {
	m := &fakeMedia{vmEnabled: true, vmSaved: true}
	s, dir, c := setup(ivr.Open, m)
	dir.regs["1002"] = &store.Registration{Contact: "<sip:1002@198.51.100.7>"}
	dir.dnd["1002"] = true
	dir.voicemail["1002"] = true
	s.Handle(context.Background(), call(), nil, nil)
	if m.mailbox != "1002" || c["c1"] != "voicemail" {
		t.Fatalf("dnd: mailbox %q status %q", m.mailbox, c["c1"])
	}
}

func TestVoicemailRoute(t *testing.T) {
	m := &fakeMedia{vmEnabled: true}
	s, _, c := setup(ivr.Open, m)
	cl := call()
	cl.Route = dialplan.Route{Type: dialplan.Voicemail, Target: "1005"}
	s.HandleVoicemail(context.Background(), cl, nil, nil)
	if m.mailbox != "1005" || c["c1"] != "missed" {
		t.Fatalf("mailbox %q status %q", m.mailbox, c["c1"])
	}
}

func TestDeclinedGoesToVoicemailOnlyWhenTheCalleeTakesIt(t *testing.T) {
	cases := []struct {
		name      string
		engineVM  bool
		userVM    bool
		sip       int
		status    string
		announced string
		toMailbox bool
	}{
		{"voicemail on", true, true, 603, "voicemail", "", true},
		{"user turned voicemail off", true, false, 603, "declined", ivr.SayPrefix + announcements[busy], false},
		{"engine voicemail off", false, true, 603, "declined", ivr.SayPrefix + announcements[busy], false},
		{"busy, not declined", true, false, 486, "missed", ivr.SayPrefix + announcements[busy], false},
	}
	for _, tc := range cases {
		m := &fakeMedia{vmEnabled: tc.engineVM, vmSaved: true}
		s, dir, c := setup(ivr.Open, m)
		dir.voicemail["1002"] = tc.userVM
		s.declined(context.Background(), call(), nil, nil, "1002", tc.sip, s.Log)
		if c["c1"] != tc.status || m.announced != tc.announced || (m.mailbox == "1002") != tc.toMailbox {
			t.Errorf("%s: status %q announced %q mailbox %q", tc.name, c["c1"], m.announced, m.mailbox)
		}
	}
}

type fakeAnchored struct {
	done   chan struct{}
	hungUp bool
}

func (a *fakeAnchored) Done() <-chan struct{}  { return a.done }
func (a *fakeAnchored) Hangup(context.Context) { a.hungUp = true }

type fakeAnchor struct {
	call  *fakeAnchored
	err   error
	tried bool
}

func (f *fakeAnchor) Connect(context.Context, *dispatch.Call, *drachtio.Request, string, time.Duration) (AnchoredCall, bool, error) {
	f.tried = true
	if f.err != nil {
		return nil, false, f.err
	}
	return f.call, false, nil
}

func ringWith(anchor *fakeAnchor, m *fakeMedia) (calls, *Service) {
	s, _, c := setup(ivr.Open, m)
	s.Anchor = anchor
	s.SIP = func() *drachtio.Client { return nil }
	reg := &store.Registration{Contact: "<sip:1002@abc.invalid;transport=ws>"}
	s.ring(context.Background(), call(), &drachtio.Request{}, nil, "1002", reg, s.Log)
	return c, s
}

func TestAnchoredCallIsHeldUntilHangup(t *testing.T) {
	ac := &fakeAnchored{done: make(chan struct{})}
	close(ac.done)
	c, _ := ringWith(&fakeAnchor{call: ac}, &fakeMedia{})
	if c["c1"] != "ended" || !ac.hungUp {
		t.Fatalf("status %q hung up %v", c["c1"], ac.hungUp)
	}
}

func TestAnchoredDeclineTakesTheBusyPath(t *testing.T) {
	m := &fakeMedia{}
	c, _ := ringWith(&fakeAnchor{err: &drachtio.SipError{Status: 603}}, m)
	if c["c1"] != "declined" || m.announced != ivr.SayPrefix+announcements[busy] {
		t.Fatalf("status %q announced %q", c["c1"], m.announced)
	}
}

func TestUnavailableAnchorFallsBackToRingingDirectly(t *testing.T) {
	m := &fakeMedia{}
	anchor := &fakeAnchor{err: ErrAnchorUnavailable}
	c, _ := ringWith(anchor, m)
	// The direct ring then fails (no SIP client in tests), proving it was tried.
	if !anchor.tried || c["c1"] != "unreachable" || m.announced != ivr.SayPrefix+announcements[offline] {
		t.Fatalf("tried %v status %q announced %q", anchor.tried, c["c1"], m.announced)
	}
}

func TestRingOut(t *testing.T) {
	if !ringOut(context.Background(), 10*time.Millisecond, make(chan struct{})) {
		t.Fatal("should ring out when the caller stays on")
	}
	hungUp := make(chan struct{})
	close(hungUp)
	start := time.Now()
	if ringOut(context.Background(), time.Hour, hungUp) || time.Since(start) > time.Second {
		t.Fatal("caller hanging up should stop the ringing at once")
	}
}

func TestContactURI(t *testing.T) {
	cases := map[string]string{
		`"Bob" <sip:1002@abc.invalid;transport=ws>;expires=600`: "sip:1002@abc.invalid;transport=ws",
		"<sip:1002@198.51.100.7:5060>":                          "sip:1002@198.51.100.7:5060",
		"sip:1002@198.51.100.7;expires=600":                     "sip:1002@198.51.100.7",
	}
	for in, want := range cases {
		if got := contactURI(in); got != want {
			t.Errorf("%q: got %q", in, got)
		}
	}
}

func TestFollowMe(t *testing.T) {
	m := &fakeMedia{vmEnabled: true, groupSays: "answered"}
	s, dir, c := setup(ivr.Open, m)
	dir.voicemail["1002"] = true
	dir.followMe = map[string][]string{"1002": {"+919876543210", "1003"}}
	s.Handle(context.Background(), call(), nil, nil)
	if m.group == nil || !m.group.Sequential || len(m.group.Members) != 2 || m.group.NoAnswer.Type != "voicemail" || c["c1"] != "answered" {
		t.Fatalf("group %+v status %q", m.group, c["c1"])
	}

	m = &fakeMedia{vmEnabled: true, vmSaved: true}
	s, dir, c = setup(ivr.Open, m)
	dir.voicemail["1002"] = true
	dir.followMe = map[string][]string{"1002": {"+919876543210"}}
	s.Handle(context.Background(), call(), nil, nil)
	if m.group == nil || c["c1"] != "voicemail" || m.mailbox != "1002" {
		t.Fatalf("not rung: status %q mailbox %q", c["c1"], m.mailbox)
	}
}
