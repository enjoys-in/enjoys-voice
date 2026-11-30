package mrf

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Conference member operations on an Endpoint that has joined a conference
// (mod_conference API: "conference <name> <op> <member-id> [args]").

// ErrNotInConference is returned for member operations before Join.
var ErrNotInConference = errors.New("mrf: endpoint is not in a conference")

var okBody = regexp.MustCompile(`OK\s+`)

// confMemberOp runs a member operation. checkOK requires an "OK" reply, as
// mod_conference prints for state changes.
func (ep *Endpoint) confMemberOp(ctx context.Context, op string, checkOK bool, args ...string) (string, error) {
	m := ep.Conference()
	if m.MemberID == "" {
		return "", ErrNotInConference
	}
	cmd := strings.Join(append([]string{m.Name, op, m.MemberID}, args...), " ")
	out, err := ep.API(ctx, "conference", cmd)
	if err != nil {
		return out, err
	}
	if checkOK && !okBody.MatchString(out) {
		return out, fmt.Errorf("mrf: conference %s: %s", op, strings.TrimSpace(out))
	}
	return out, nil
}

// ConfMute stops the member's audio reaching the conference.
func (ep *Endpoint) ConfMute(ctx context.Context) error { return ep.confOK(ctx, "mute") }

// ConfUnmute undoes ConfMute.
func (ep *Endpoint) ConfUnmute(ctx context.Context) error { return ep.confOK(ctx, "unmute") }

// ConfDeaf stops the member hearing the conference.
func (ep *Endpoint) ConfDeaf(ctx context.Context) error { return ep.confOK(ctx, "deaf") }

// ConfUndeaf undoes ConfDeaf.
func (ep *Endpoint) ConfUndeaf(ctx context.Context) error { return ep.confOK(ctx, "undeaf") }

// ConfToggleMute toggles the member's mute state.
func (ep *Endpoint) ConfToggleMute(ctx context.Context) error { return ep.confOK(ctx, "tmute") }

// ConfVideoMute / ConfVideoUnmute control the member's video.
func (ep *Endpoint) ConfVideoMute(ctx context.Context) error   { return ep.confOK(ctx, "vmute") }
func (ep *Endpoint) ConfVideoUnmute(ctx context.Context) error { return ep.confOK(ctx, "unvmute") }

// ConfVideoMuteSnapshot replaces the member's video with a still image.
func (ep *Endpoint) ConfVideoMuteSnapshot(ctx context.Context) error {
	return ep.confOK(ctx, "vmute-snap")
}

// ConfKick removes the member from the conference (the channel stays up).
func (ep *Endpoint) ConfKick(ctx context.Context) error { return ep.confOK(ctx, "kick") }

// Unjoin is an alias of ConfKick.
func (ep *Endpoint) Unjoin(ctx context.Context) error { return ep.ConfKick(ctx) }

// ConfHangup removes the member and hangs up its channel.
func (ep *Endpoint) ConfHangup(ctx context.Context) error {
	_, err := ep.confMemberOp(ctx, "hup", false)
	return err
}

// ConfSendDTMF plays DTMF digits to the member.
func (ep *Endpoint) ConfSendDTMF(ctx context.Context, digits string) error {
	_, err := ep.confMemberOp(ctx, "dtmf", true, digits)
	return err
}

// ConfSayMember speaks text to the member only (TTS configured on the conference).
func (ep *Endpoint) ConfSayMember(ctx context.Context, text string) error {
	_, err := ep.confMemberOp(ctx, "saymember", false, text)
	return err
}

func (ep *Endpoint) confOK(ctx context.Context, op string) error {
	_, err := ep.confMemberOp(ctx, op, true)
	return err
}

// ConfPlayOptions configures ConfPlay.
type ConfPlayOptions struct {
	Volume     int // volume adjustment (-4..4); 0 = unchanged
	FullScreen bool
	PngMs      int
}

var playingRe = regexp.MustCompile(`Playing file.*to member`)

// ConfPlay plays a file to this member only.
func (ep *Endpoint) ConfPlay(ctx context.Context, file string, o ConfPlayOptions) error {
	m := ep.Conference()
	if m.MemberID == "" {
		return ErrNotInConference
	}
	var opts []string
	if o.Volume != 0 {
		opts = append(opts, "vol="+strconv.Itoa(o.Volume))
	}
	if o.FullScreen {
		opts = append(opts, "full-screen=true")
	}
	if o.PngMs > 0 {
		opts = append(opts, "png_ms="+strconv.Itoa(o.PngMs))
	}
	args := []string{m.Name, "play", file}
	if len(opts) > 0 {
		args = append(args, strings.Join(opts, ","))
	}
	args = append(args, m.MemberID)
	out, err := ep.API(ctx, "conference", strings.Join(args, " "))
	if err != nil {
		return err
	}
	if !playingRe.MatchString(out) {
		return fmt.Errorf("mrf: conference play: %s", strings.TrimSpace(out))
	}
	return nil
}

var transferredRe = regexp.MustCompile(`OK Member.*sent to conference`)

// ConfTransfer moves the member to another conference.
func (ep *Endpoint) ConfTransfer(ctx context.Context, conference string) error {
	m := ep.Conference()
	if m.MemberID == "" {
		return ErrNotInConference
	}
	out, err := ep.API(ctx, "conference", m.Name+" transfer "+conference+" "+m.MemberID)
	if err != nil {
		return err
	}
	if !transferredRe.MatchString(out) {
		return fmt.Errorf("mrf: conference transfer: %s", strings.TrimSpace(out))
	}
	ep.mu.Lock()
	ep.conf.Name = conference
	ep.mu.Unlock()
	return nil
}

// NonMatchingConfParticipants returns the member ids in a conference whose
// tag does not match tag ("conference <name> gettag <tag> nomatch").
func (ep *Endpoint) NonMatchingConfParticipants(ctx context.Context, conference, tag string) ([]int, error) {
	out, err := ep.API(ctx, "conference", conference+" gettag "+tag+" nomatch")
	if err != nil {
		return nil, err
	}
	var ids []int
	for _, f := range strings.Split(strings.TrimSpace(out), ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(f)); err == nil {
			ids = append(ids, n)
		}
	}
	return ids, nil
}
