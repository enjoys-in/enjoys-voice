package ivr

import (
	"context"
	"time"
)

const (
	conferenceRoomPrompt = SayPrefix + "Please enter the conference room number, followed by the pound key."
	conferencePINPrompt  = SayPrefix + "Please enter the conference PIN, followed by the pound key."
	conferenceBlocked    = SayPrefix + "Too many incorrect attempts. Please try again later."
	conferenceInvalid    = SayPrefix + "That room number or PIN is not valid."
	conferenceJoining    = SayPrefix + "Joining the conference."
	conferenceMaxTries   = 5
)

var conferenceRefusals = map[string]string{
	"locked":  SayPrefix + "This conference is locked.",
	"full":    SayPrefix + "This conference is full.",
	"blocked": conferenceBlocked,
}

// conferenceJoinNode asks a phone caller for a room number and PIN, then
// keeps them in that conference until they hang up. It takes "failed" after
// too many wrong entries, or when the room is locked, full or unavailable.
func conferenceJoinNode(ctx context.Context, n *Node, s *State) Outcome {
	d := decode[struct {
		RoomPrompt *Prompt `json:"roomPrompt"`
		PINPrompt  *Prompt `json:"pinPrompt"`
		Tries      int     `json:"tries"`
	}](n)
	failed := next(s.Next(n.ID, "failed"))
	rooms := s.Services.Conferences
	if rooms == nil {
		s.Services.Log.Warn("ivr conference join unavailable", "call_id", s.Call.ID)
		return failed
	}
	if blocked, _ := rooms.GuestBlocked(ctx, s.Call.Caller); blocked {
		s.Media.Play(ctx, s.Voiced(conferenceBlocked))
		return failed
	}

	tries := d.Tries
	if tries <= 0 {
		tries = 3
	}
	tries = min(tries, conferenceMaxTries)
	for attempt := 1; attempt <= tries; attempt++ {
		room := askConferenceDigits(ctx, s, s.PromptOr(d.RoomPrompt, conferenceRoomPrompt), "conference room")
		if s.Media.HungUp() {
			return end(Hangup)
		}
		pin := ""
		if room != "" {
			pin = askConferenceDigits(ctx, s, s.PromptOr(d.PINPrompt, conferencePINPrompt), "conference PIN")
			if s.Media.HungUp() {
				return end(Hangup)
			}
		}
		admission := "invalid"
		if room != "" && pin != "" {
			var err error
			if admission, err = rooms.AdmitGuest(ctx, room, pin, s.Call.Caller); err != nil {
				s.Services.Log.Warn("ivr conference admission failed", "call_id", s.Call.ID, "err", err)
				return failed
			}
		}
		switch admission {
		case "ok":
			s.SetVar("conference_room", room)
			s.Media.Play(ctx, s.Voiced(conferenceJoining))
			if s.Media.JoinConference(ctx, room) {
				return end(Completed)
			}
			if s.Media.HungUp() {
				return end(Hangup)
			}
			return failed
		case "invalid":
			s.Services.Log.Warn("ivr conference invalid room or pin", "call_id", s.Call.ID, "attempt", attempt, "tries", tries)
			s.Media.Play(ctx, s.Voiced(conferenceInvalid))
		default:
			s.Media.Play(ctx, s.Voiced(conferenceRefusals[admission]))
			return failed
		}
	}
	return failed
}

func askConferenceDigits(ctx context.Context, s *State, prompt, label string) string {
	return s.Media.CollectDigits(ctx, prompt, DigitsOptions{
		MaxDigits:  6,
		Terminator: "#",
		FirstDigit: 10 * time.Second,
		InterDigit: 4 * time.Second,
		Label:      label,
	})
}
