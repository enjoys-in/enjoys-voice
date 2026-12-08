package service

import (
	"path/filepath"
	"testing"
)

func TestConferenceRecordingHostPath(t *testing.T) {
	s := &conferenceService{dir: filepath.FromSlash("/data/conference")}
	cases := map[string]string{
		"/usr/local/freeswitch/recordings/conference/123456/1700.wav": filepath.FromSlash("/data/conference/123456/1700.wav"),
		"/rec/conference/../../etc/passwd":                            "",
		"/rec/voicemail/1.wav":                                        "",
		"/rec/conference/":                                            "",
	}
	for in, want := range cases {
		if got := s.hostPath(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}
