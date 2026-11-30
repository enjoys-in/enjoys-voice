package ivr

import (
	"context"
	"strings"
	"testing"
)

type fakeRooms struct {
	pins    map[string]string
	locked  map[string]bool
	blocked bool
	asked   []string
}

func (r *fakeRooms) AdmitGuest(_ context.Context, room, pin, _ string) (string, error) {
	r.asked = append(r.asked, room+"/"+pin)
	switch {
	case r.pins[room] != pin:
		return "invalid", nil
	case r.locked[room]:
		return "locked", nil
	}
	return "ok", nil
}

func (r *fakeRooms) GuestBlocked(context.Context, string) (bool, error) { return r.blocked, nil }

func conferenceFlow(tries int) *Flow {
	return &Flow{Nodes: []Node{
		node("s", "start", nil),
		node("c", "conference_join", map[string]any{"tries": tries}),
		node("sorry", "play", map[string]any{"prompt": say("Sorry")}),
	}, Edges: []Edge{edge("s", "c", ""), edge("c", "sorry", "failed")}}
}

func TestConferenceJoinAfterWrongPIN(t *testing.T) {
	rooms := &fakeRooms{pins: map[string]string{"123456": "000111"}}
	m := &fakeMedia{digits: []string{"123456", "999999", "123456", "000111"}, joinOK: true}
	if r := run(t, conferenceFlow(3), m, Services{Conferences: rooms}); r != Completed {
		t.Fatalf("result %s", r)
	}
	if m.joined != "123456" || strings.Join(rooms.asked, ",") != "123456/999999,123456/000111" {
		t.Fatalf("joined %q asked %v", m.joined, rooms.asked)
	}
	if !strings.Contains(strings.Join(m.played, "|"), conferenceInvalid) {
		t.Fatalf("invalid prompt missing: %v", m.played)
	}
}

func TestConferenceJoinRefusals(t *testing.T) {
	locked := &fakeRooms{pins: map[string]string{"123456": "000111"}, locked: map[string]bool{"123456": true}}
	m := &fakeMedia{digits: []string{"123456", "000111"}}
	run(t, conferenceFlow(3), m, Services{Conferences: locked})
	if m.joined != "" || !strings.Contains(strings.Join(m.played, "|"), conferenceRefusals["locked"]) || m.played[len(m.played)-1] != "say:Sorry" {
		t.Fatalf("locked room: %v", m.played)
	}

	m = &fakeMedia{}
	run(t, conferenceFlow(3), m, Services{Conferences: &fakeRooms{blocked: true}})
	if len(m.played) != 2 || m.played[0] != conferenceBlocked {
		t.Fatalf("blocked caller: %v", m.played)
	}

	m = &fakeMedia{digits: []string{"1", "2", "3", "4"}}
	run(t, conferenceFlow(2), m, Services{Conferences: &fakeRooms{}})
	if m.joined != "" || m.played[len(m.played)-1] != "say:Sorry" {
		t.Fatalf("out of tries: %v", m.played)
	}

	m = &fakeMedia{}
	run(t, conferenceFlow(3), m, Services{})
	if len(m.played) != 1 || m.played[0] != "say:Sorry" {
		t.Fatalf("no conferencing: %v", m.played)
	}
}
