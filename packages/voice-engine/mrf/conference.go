package mrf

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/esl"
	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/internal/uid"
)

// ErrConferenceExists is returned when creating a conference whose name is in use.
var ErrConferenceExists = errors.New("mrf: conference already exists")

// ConferenceOptions configures CreateConference.
type ConferenceOptions struct {
	// Profile is the mod_conference profile.
	Profile string
	// PIN protects the conference.
	PIN string
	// MaxMembers limits the conference size (0 = unlimited).
	MaxMembers int
	// Flags are extra member flags for the control leg; endconf, mute and
	// vmute are always set so the conference ends with its control leg.
	Flags []string
}

// Participant is a conference member seen through add-member events.
type Participant struct {
	MemberID    int
	Type        string
	Ghost       string
	ChannelUUID string
}

// ConfPlayResult reports conference-wide playback.
type ConfPlayResult struct {
	Seconds      int
	Milliseconds int
	Samples      int
}

// Conference is a FreeSWITCH conference controlled through a silent,
// muted "control leg" endpoint. Destroying the conference hangs up the
// control leg, which ends the conference (endconf).
type Conference struct {
	Name string
	UUID string
	// MemberID of the control leg.
	MemberID string

	endpoint *Endpoint

	mu           sync.Mutex
	locked       bool
	recordFile   string
	maxMembers   int
	participants map[int]Participant
	plays        map[string][]*confPlay
	listeners    map[string]*listeners[*esl.Event]
}

type confPlay struct {
	remaining []string // files still to finish after the current one
	result    ConfPlayResult
	done      chan ConfPlayResult
	current   string // file this play is waiting on ("" = none)
	queuing   bool   // Play is still queuing files
}

var notActiveRe = regexp.MustCompile(`^No active conferences|Conference.*not found`)

// CreateConference creates a conference on the media server. An empty name
// generates one ("anon-<uuid>"); a name already in use is an error.
func (ms *MediaServer) CreateConference(ctx context.Context, name string, o ConferenceOptions) (*Conference, error) {
	if name == "" {
		name = "anon-" + uid.New()
	} else {
		out, err := ms.API(ctx, "conference "+name+" list count")
		if !notActiveRe.MatchString(strings.TrimSpace(strings.TrimPrefix(out, "-ERR "))) {
			if err != nil {
				return nil, err
			}
			return nil, ErrConferenceExists
		}
	}

	ep, err := ms.CreateEndpoint(ctx, EndpointOptions{})
	if err != nil {
		return nil, err
	}
	flags := append([]string(nil), o.Flags...)
	for _, f := range []string{"endconf", "mute", "vmute"} {
		if !slices.Contains(flags, f) {
			flags = append(flags, f)
		}
	}
	member, err := ep.Join(ctx, name, JoinOptions{Profile: o.Profile, PIN: o.PIN, Flags: flags})
	if err != nil {
		ms.releaseEndpoint(ep)
		return nil, err
	}

	conf := &Conference{
		Name:         name,
		UUID:         member.ConfUUID,
		MemberID:     member.MemberID,
		endpoint:     ep,
		maxMembers:   o.MaxMembers,
		participants: make(map[int]Participant),
		plays:        make(map[string][]*confPlay),
	}
	// The control leg joined before we listened for add-member.
	if id, err := strconv.Atoi(member.MemberID); err == nil {
		conf.participants[id] = Participant{MemberID: id, ChannelUUID: ep.UUID}
	}
	// Receive events for every member, not just the control leg.
	if err := ep.conn.Filter(ctx, "Conference-Unique-ID", conf.UUID); err != nil {
		ms.releaseEndpoint(ep)
		return nil, err
	}
	if _, err := ep.OnCustomEvent(ctx, "conference::maintenance", conf.onEvent); err != nil {
		ms.releaseEndpoint(ep)
		return nil, err
	}
	if o.MaxMembers > 0 {
		if _, err := conf.Set(ctx, "max_members", strconv.Itoa(o.MaxMembers)); err != nil {
			ms.releaseEndpoint(ep)
			return nil, err
		}
	}
	return conf, nil
}

// Endpoint returns the control leg.
func (c *Conference) Endpoint() *Endpoint { return c.endpoint }

// Done is closed when the conference's control leg is gone.
func (c *Conference) Done() <-chan struct{} { return c.endpoint.Done() }

// Destroy ends the conference by hanging up the control leg.
func (c *Conference) Destroy(ctx context.Context) error { return c.endpoint.Destroy(ctx) }

// Locked reports the lock state seen through events.
func (c *Conference) Locked() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.locked }

// MaxMembers returns the configured size limit (0 = unlimited).
func (c *Conference) MaxMembers() int { c.mu.Lock(); defer c.mu.Unlock(); return c.maxMembers }

// Participants returns the current members (including the control leg).
func (c *Conference) Participants() []Participant {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Participant, 0, len(c.participants))
	for _, p := range c.participants {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b Participant) int { return a.MemberID - b.MemberID })
	return out
}

// OnEvent registers a listener for a conference::maintenance Action, e.g.
// "add-member", "del-member", "start-talking", "stop-talking", "play-file-done".
func (c *Conference) OnEvent(action string, fn func(*esl.Event)) (remove func()) {
	c.mu.Lock()
	if c.listeners == nil {
		c.listeners = make(map[string]*listeners[*esl.Event])
	}
	l, ok := c.listeners[action]
	if !ok {
		l = &listeners[*esl.Event]{}
		c.listeners[action] = l
	}
	c.mu.Unlock()
	return l.add(fn)
}

// onEvent runs on the control leg's ordered event queue.
func (c *Conference) onEvent(ev *esl.Event) {
	if ev.Get("Conference-Unique-ID") != c.UUID {
		return
	}
	action := ev.Get("Action")
	switch action {
	case "add-member":
		id, err := strconv.Atoi(ev.Get("Member-ID"))
		if err == nil {
			c.mu.Lock()
			c.participants[id] = Participant{
				MemberID: id, Type: ev.Get("Member-Type"), Ghost: ev.Get("Member-Ghost"),
				ChannelUUID: ev.Get("Channel-Call-UUID"),
			}
			c.mu.Unlock()
		}
	case "del-member":
		if id, err := strconv.Atoi(ev.Get("Member-ID")); err == nil {
			c.mu.Lock()
			delete(c.participants, id)
			c.mu.Unlock()
		}
	case "lock", "unlock":
		c.mu.Lock()
		c.locked = action == "lock"
		c.mu.Unlock()
	case "play-file-done":
		c.onPlayDone(ev)
	}
	c.mu.Lock()
	l := c.listeners[action]
	c.mu.Unlock()
	if l != nil {
		l.emit(ev)
	}
}

// ---------------------------------------------------------------------------
// Conference-wide operations ("conference <name> <op> ...")

func (c *Conference) api(ctx context.Context, args ...string) (string, error) {
	return c.endpoint.API(ctx, "conference", c.Name+" "+strings.Join(args, " "))
}

func (c *Conference) apiOK(ctx context.Context, args ...string) error {
	out, err := c.api(ctx, args...)
	if err != nil {
		return err
	}
	if !okBody.MatchString(out) {
		return fmt.Errorf("mrf: conference %s: %s", args[0], strings.TrimSpace(out))
	}
	return nil
}

// Lock prevents new members joining; Unlock allows them again.
func (c *Conference) Lock(ctx context.Context) error   { return c.apiOK(ctx, "lock") }
func (c *Conference) Unlock(ctx context.Context) error { return c.apiOK(ctx, "unlock") }

// Mute, Unmute, Deaf and Undeaf apply to target: a member id, "all",
// "last" or "non_moderator".
func (c *Conference) Mute(ctx context.Context, target string) error {
	return c.apiOK(ctx, "mute", target)
}
func (c *Conference) Unmute(ctx context.Context, target string) error {
	return c.apiOK(ctx, "unmute", target)
}
func (c *Conference) Deaf(ctx context.Context, target string) error {
	return c.apiOK(ctx, "deaf", target)
}
func (c *Conference) Undeaf(ctx context.Context, target string) error {
	return c.apiOK(ctx, "undeaf", target)
}

// AGC configures automatic gain control.
func (c *Conference) AGC(ctx context.Context, args ...string) (string, error) {
	return c.api(ctx, append([]string{"agc"}, args...)...)
}

// List returns the "conference <name> list" output (args e.g. "count").
func (c *Conference) List(ctx context.Context, args ...string) (string, error) {
	return c.api(ctx, append([]string{"list"}, args...)...)
}

// ChkRecord reports the conference's recording status.
func (c *Conference) ChkRecord(ctx context.Context) (string, error) { return c.api(ctx, "chkrecord") }

// Size returns the member count (including the control leg).
func (c *Conference) Size(ctx context.Context) (int, error) {
	out, err := c.List(ctx, "count")
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("mrf: unexpected conference count %q", out)
	}
	return n, nil
}

// Get reads a conference parameter.
func (c *Conference) Get(ctx context.Context, param string) (string, error) {
	out, err := c.api(ctx, "get", param)
	return strings.TrimSpace(out), err
}

// Set changes a conference parameter (e.g. max_members, caller_id_name).
func (c *Conference) Set(ctx context.Context, param, value string) (string, error) {
	out, err := c.api(ctx, "set", param, value)
	if err == nil && param == "max_members" {
		if n, perr := strconv.Atoi(value); perr == nil {
			c.mu.Lock()
			c.maxMembers = n
			c.mu.Unlock()
		}
	}
	return strings.TrimSpace(out), err
}

// StartRecording records the conference mix to file.
func (c *Conference) StartRecording(ctx context.Context, file string) error {
	if err := c.recording(ctx, "start", file, "Record file "+file); err != nil {
		return err
	}
	c.mu.Lock()
	c.recordFile = file
	c.mu.Unlock()
	return nil
}

// PauseRecording / ResumeRecording / StopRecording control a recording.
func (c *Conference) PauseRecording(ctx context.Context, file string) error {
	return c.recording(ctx, "pause", file, "Pause recording file "+file)
}
func (c *Conference) ResumeRecording(ctx context.Context, file string) error {
	return c.recording(ctx, "resume", file, "Resume recording file "+file)
}
func (c *Conference) StopRecording(ctx context.Context, file string) error {
	if err := c.recording(ctx, "stop", file, "Stopped recording file "+file); err != nil {
		return err
	}
	c.mu.Lock()
	c.recordFile = ""
	c.mu.Unlock()
	return nil
}

// RecordFile returns the file currently being recorded, if any.
func (c *Conference) RecordFile() string { c.mu.Lock(); defer c.mu.Unlock(); return c.recordFile }

func (c *Conference) recording(ctx context.Context, action, file, want string) error {
	out, err := c.api(ctx, "recording", action, file)
	if err != nil {
		return err
	}
	if !strings.Contains(out, want) {
		return fmt.Errorf("mrf: conference recording %s: %s", action, strings.TrimSpace(out))
	}
	return nil
}

// Play plays files to the whole conference, one after another, and waits
// until playback ends. Files FreeSWITCH cannot find are skipped.
func (c *Conference) Play(ctx context.Context, files ...string) (ConfPlayResult, error) {
	// The wait is registered before each file is queued, so a file that ends
	// immediately cannot be missed.
	p := &confPlay{done: make(chan ConfPlayResult, 1), queuing: true}
	for _, f := range files {
		c.mu.Lock()
		if p.current == "" {
			c.plays[f] = append(c.plays[f], p)
			p.current = f
		} else {
			p.remaining = append(p.remaining, f)
		}
		c.mu.Unlock()

		out, err := c.api(ctx, "play", f)
		if err == nil && !strings.Contains(out, " not found.") {
			continue
		}
		// Not queued: f will never finish, so stop waiting for it.
		c.mu.Lock()
		if n := len(p.remaining); n > 0 && p.remaining[n-1] == f {
			p.remaining = p.remaining[:n-1]
		} else if p.current == f {
			c.dropPlayLocked(f, p)
			p.current = ""
		}
		c.mu.Unlock()
	}

	c.mu.Lock()
	p.queuing = false
	if p.current == "" {
		// Nothing was queued, or everything queued has already finished.
		c.mu.Unlock()
		return p.result, nil
	}
	c.mu.Unlock()

	select {
	case r := <-p.done:
		return r, nil
	case <-c.endpoint.Done():
		return p.result, ErrEndpointGone
	case <-ctx.Done():
		return p.result, ctx.Err()
	}
}

// dropPlayLocked removes p from the waiters for file. c.mu must be held.
func (c *Conference) dropPlayLocked(file string, p *confPlay) {
	q := slices.DeleteFunc(c.plays[file], func(x *confPlay) bool { return x == p })
	if len(q) == 0 {
		delete(c.plays, file)
	} else {
		c.plays[file] = q
	}
}

// onPlayDone advances the play command waiting on the finished file.
func (c *Conference) onPlayDone(ev *esl.Event) {
	file := ev.Get("File")
	atoi := func(h string) int { n, _ := strconv.Atoi(ev.Get(h)); return n }
	c.mu.Lock()
	defer c.mu.Unlock()
	q := c.plays[file]
	if len(q) == 0 {
		return
	}
	p := q[0]
	if len(q) == 1 {
		delete(c.plays, file)
	} else {
		c.plays[file] = q[1:]
	}
	p.result.Seconds += atoi("seconds")
	p.result.Milliseconds += atoi("milliseconds")
	p.result.Samples += atoi("samples")
	if len(p.remaining) == 0 {
		p.current = ""
		if !p.queuing {
			p.done <- p.result
		}
		return // while queuing, Play registers the next file it queues
	}
	next := p.remaining[0]
	p.remaining = p.remaining[1:]
	p.current = next
	c.plays[next] = append(c.plays[next], p)
}
