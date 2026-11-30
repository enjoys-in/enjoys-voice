package mrf

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/esl"
)

// newTestEndpoint returns an endpoint wired to a fake FreeSWITCH channel.
func newTestEndpoint(t *testing.T) (*Endpoint, *fakeChannel) {
	t.Helper()
	ms := newTestMediaServer(t)
	ch := ms.expect("ep")
	fc := dialChannel(t, ms.server.Addr().String(), userAgentPrefix+"ep", "U1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	conn, err := ms.awaitConn(ctx, ch)
	if err != nil {
		t.Fatal(err)
	}
	made := make(chan *Endpoint, 1)
	go func() {
		ep, err := newEndpoint(ctx, conn, nil, ms, nil)
		if err != nil {
			t.Error(err)
		}
		made <- ep
	}()
	fc.readCommand() // event json ...
	fc.reply("+OK")
	fc.readCommand() // filter Unique-ID U1
	fc.reply("+OK")
	return <-made, fc
}

func (fc *fakeChannel) reply(text string) {
	fc.write("Content-Type: command/reply\nReply-Text: " + text + "\n\n")
}

func (fc *fakeChannel) apiResponse(body string) {
	fc.write(fmt.Sprintf("Content-Type: api/response\nContent-Length: %d\n\n%s", len(body), body))
}

// expectAPI reads one api command, checks it, and answers it.
func (fc *fakeChannel) expectAPI(want, answer string) {
	fc.t.Helper()
	if got := fc.readCommand(); got != "api "+want {
		fc.t.Fatalf("api command\n got %q\nwant %q", got, "api "+want)
	}
	fc.apiResponse(answer)
}

// expectExecute reads a sendmsg, checks app/arg, and completes it.
func (fc *fakeChannel) expectExecute(app, arg string, extra map[string]string) {
	fc.t.Helper()
	cmd := fc.readCommand()
	if !strings.Contains(cmd, "execute-app-name: "+app) || !strings.Contains(cmd, "execute-app-arg: "+arg) {
		fc.t.Fatalf("sendmsg mismatch, want %s %q:\n%s", app, arg, cmd)
	}
	var id string
	for _, l := range strings.Split(cmd, "\n") {
		if v, ok := strings.CutPrefix(l, "Event-UUID: "); ok {
			id = v
		}
	}
	fc.reply("+OK")
	ev := map[string]string{"Event-Name": "CHANNEL_EXECUTE_COMPLETE", "Unique-ID": "U1", "Application-UUID": id, "Application": app}
	for k, v := range extra {
		ev[k] = v
	}
	fc.event(ev)
}

func run(t *testing.T, fn func(ctx context.Context) error) <-chan error {
	t.Helper()
	ch := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		ch <- fn(ctx)
	}()
	return ch
}

func mustOK(t *testing.T, ch <-chan error) {
	t.Helper()
	select {
	case err := <-ch:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("operation did not complete")
	}
}

func TestMediaCommands(t *testing.T) {
	ep, fc := newTestEndpoint(t)

	cases := []struct {
		name string
		call func(ctx context.Context) error
		want string
	}{
		{"fork start", func(ctx context.Context) error {
			return ep.ForkAudioStart(ctx, ForkOptions{WsURL: "wss://ai/stream", MixType: "stereo", Sampling: "16000", Bugname: "b1", Metadata: map[string]string{"call": "x"}})
		}, `uuid_audio_fork ^^|U1|start|wss://ai/stream|stereo|16000|b1|'{"call":"x"}'|true|false|`},
		{"fork send text", func(ctx context.Context) error { return ep.ForkAudioSendText(ctx, "b1", "hello") }, `uuid_audio_fork U1 send_text b1 'hello'`},
		{"fork pause", func(ctx context.Context) error { return ep.ForkAudioPause(ctx, "b1", true) }, `uuid_audio_fork U1 pause b1 silence`},
		{"fork resume", func(ctx context.Context) error { return ep.ForkAudioResume(ctx, "b1") }, `uuid_audio_fork U1 resume b1`},
		{"fork stop", func(ctx context.Context) error { return ep.ForkAudioStop(ctx, "b1", nil) }, `uuid_audio_fork U1 stop b1`},
		{"transcribe start", func(ctx context.Context) error {
			return ep.StartTranscription(ctx, TranscriptionOptions{Vendor: "microsoft", Locale: "en-IN", Interim: true})
		}, `uuid_azure_transcribe U1 start en-IN interim mono azure_transcribe`},
		{"transcribe custom with prompt", func(ctx context.Context) error {
			return ep.StartTranscription(ctx, TranscriptionOptions{Vendor: "custom:sarvam", Channels: 2, Prompt: "say a number"})
		}, `uuid_jambonz_transcribe ^^|U1|start|en-US|final|stereo|custom:sarvam_transcribe|say a number`},
		{"transcribe stop", func(ctx context.Context) error { return ep.StopTranscription(ctx, "google", "") }, `uuid_google_transcribe U1 stop google_transcribe`},
		{"vad native", func(ctx context.Context) error { return ep.StartVADDetection(ctx, VADOptions{}) }, `uuid_vad_detect U1 start continuous 2 100 250 vad_detection`},
		{"vad silero", func(ctx context.Context) error {
			return ep.StartVADDetection(ctx, VADOptions{Vendor: "silero", Threshold: 0.7})
		}, `uuid_vad_silero U1 start continuous 0.7 100 250 30 vad_detection_silero`},
		{"vad stop", func(ctx context.Context) error { return ep.StopVADDetection(ctx, "", "") }, `uuid_vad_detect U1 stop vad_detection`},
		{"dub play", func(ctx context.Context) error {
			return ep.Dub(ctx, DubOptions{Action: "playOnTrack", Track: "bg", Play: "music.wav", Loop: true, Gain: -6})
		}, `uuid_dub ^^|U1|playOnTrack|bg|music.wav|loop|-6`},
		{"gain", func(ctx context.Context) error { return ep.SetGain(ctx, 3) }, `uuid_dub U1 setGain 3`},
	}
	for _, tc := range cases {
		done := run(t, tc.call)
		fc.expectAPI(tc.want, "+OK\n")
		mustOK(t, done)
	}

	// A failing module reply surfaces as an error.
	done := run(t, func(ctx context.Context) error { return ep.ForkAudioResume(ctx, "") })
	fc.expectAPI("uuid_audio_fork U1 resume", "-ERR no bug\n")
	if err := <-done; err == nil {
		t.Fatal("expected an error for -ERR")
	}
}

func TestSayMuteRecordSession(t *testing.T) {
	ep, fc := newTestEndpoint(t)

	res := make(chan PlayResult, 1)
	done := run(t, func(ctx context.Context) error {
		r, err := ep.Say(ctx, "1234", SayOptions{Type: "number", Method: "PRONOUNCED", Gender: "feminine"})
		res <- r
		return err
	})
	fc.expectExecute("say", "en NUMBER pronounced FEMININE 1234", map[string]string{"variable_playback_ms": "1500"})
	mustOK(t, done)
	if r := <-res; r.Milliseconds != "1500" {
		t.Fatalf("say result %+v", r)
	}
	if _, err := ep.Say(context.Background(), "x", SayOptions{Type: "BOGUS", Method: "iterated"}); err == nil {
		t.Fatal("invalid say type must be rejected")
	}

	done = run(t, func(ctx context.Context) error { return ep.Mute(ctx) })
	fc.expectExecute("set_mute", "read true", nil)
	mustOK(t, done)
	if !ep.Muted() {
		t.Fatal("not muted")
	}
	done = run(t, func(ctx context.Context) error { return ep.ToggleMute(ctx) })
	fc.expectExecute("set_mute", "read false", nil)
	mustOK(t, done)

	done = run(t, func(ctx context.Context) error { return ep.RecordSession(ctx, "/rec/call.wav") })
	fc.expectExecute("record_session", "/rec/call.wav", nil)
	mustOK(t, done)
}

func TestConferenceMemberCommands(t *testing.T) {
	ep, fc := newTestEndpoint(t)
	if err := ep.ConfMute(context.Background()); err != ErrNotInConference {
		t.Fatalf("expected ErrNotInConference, got %v", err)
	}

	// Join: conference app queued, add-member event resolves membership.
	members := make(chan ConfMember, 1)
	done := run(t, func(ctx context.Context) error {
		m, err := ep.Join(ctx, "room1", JoinOptions{Profile: "default", Flags: []string{"moderator"}})
		members <- m
		return err
	})
	cmd := fc.readCommand()
	if !strings.Contains(cmd, "execute-app-arg: room1@default++flags{moderator}") {
		t.Fatalf("bad join:\n%s", cmd)
	}
	fc.reply("+OK")
	fc.event(map[string]string{"Event-Name": "CUSTOM", "Event-Subclass": "conference::maintenance", "Unique-ID": "U1",
		"Action": "add-member", "Member-ID": "7", "Conference-Unique-ID": "C1", "Conference-Name": "room1"})
	mustOK(t, done)
	if m := <-members; m.MemberID != "7" || m.ConfUUID != "C1" {
		t.Fatalf("member %+v", m)
	}

	ops := []struct {
		call func(ctx context.Context) error
		want string
		resp string
	}{
		{ep.ConfMute, "conference room1 mute 7", "OK mute 7\n"},
		{ep.ConfDeaf, "conference room1 deaf 7", "OK deaf 7\n"},
		{func(ctx context.Context) error { return ep.ConfSendDTMF(ctx, "12") }, "conference room1 dtmf 7 12", "OK sent 12 to 7\n"},
		{func(ctx context.Context) error { return ep.ConfPlay(ctx, "beep.wav", ConfPlayOptions{Volume: 2}) }, "conference room1 play beep.wav vol=2 7", "Playing file beep.wav to member 7\n"},
		{func(ctx context.Context) error { return ep.ConfTransfer(ctx, "room2") }, "conference room1 transfer room2 7", "OK Member 7 sent to conference room2.\n"},
	}
	for _, op := range ops {
		done := run(t, op.call)
		fc.expectAPI(op.want, op.resp)
		mustOK(t, done)
	}
	if ep.Conference().Name != "room2" {
		t.Fatal("transfer should update the conference name")
	}

	ids := make(chan []int, 1)
	done = run(t, func(ctx context.Context) error {
		v, err := ep.NonMatchingConfParticipants(ctx, "room2", "agent")
		ids <- v
		return err
	})
	fc.expectAPI("conference room2 gettag agent nomatch", "3,5,9\n")
	mustOK(t, done)
	if fmt.Sprint(<-ids) != "[3 5 9]" {
		t.Fatal("bad participant ids")
	}
}

func TestConferenceEventsAndPlay(t *testing.T) {
	ep, fc := newTestEndpoint(t)
	conf := &Conference{Name: "room1", UUID: "C1", endpoint: ep,
		participants: make(map[int]Participant), plays: make(map[string][]*confPlay)}
	done := run(t, func(ctx context.Context) error {
		_, err := ep.OnCustomEvent(ctx, "conference::maintenance", conf.onEvent)
		return err
	})
	if cmd := fc.readCommand(); cmd != "event json CUSTOM conference::maintenance" {
		t.Fatalf("subscription %q", cmd)
	}
	fc.reply("+OK")
	mustOK(t, done)

	confEvent := func(h map[string]string) {
		ev := map[string]string{"Event-Name": "CUSTOM", "Event-Subclass": "conference::maintenance",
			"Unique-ID": "U1", "Conference-Unique-ID": "C1", "Conference-Name": "room1"}
		for k, v := range h {
			ev[k] = v
		}
		fc.event(ev)
	}

	talking := make(chan string, 1)
	conf.OnEvent("start-talking", func(e *esl.Event) { talking <- e.Get("Member-ID") })

	confEvent(map[string]string{"Action": "add-member", "Member-ID": "1", "Member-Type": "moderator"})
	confEvent(map[string]string{"Action": "add-member", "Member-ID": "2"})
	confEvent(map[string]string{"Action": "start-talking", "Member-ID": "2"})
	confEvent(map[string]string{"Action": "del-member", "Member-ID": "1"})
	confEvent(map[string]string{"Action": "lock"})
	if id := <-talking; id != "2" {
		t.Fatalf("start-talking member %q", id)
	}
	// Events of another conference are ignored.
	fc.event(map[string]string{"Event-Name": "CUSTOM", "Event-Subclass": "conference::maintenance",
		"Unique-ID": "U1", "Conference-Unique-ID": "OTHER", "Action": "add-member", "Member-ID": "99"})

	deadline := time.Now().Add(2 * time.Second)
	for (len(conf.Participants()) != 1 || !conf.Locked()) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if p := conf.Participants(); len(p) != 1 || p[0].MemberID != 2 || !conf.Locked() {
		t.Fatalf("participants %+v locked=%v", p, conf.Locked())
	}

	// Play two files (one missing): resolves after play-file-done of the last
	// queued file, with summed durations.
	result := make(chan ConfPlayResult, 1)
	done = run(t, func(ctx context.Context) error {
		r, err := conf.Play(ctx, "a.wav", "missing.wav", "b.wav")
		result <- r
		return err
	})
	fc.expectAPI("conference room1 play a.wav", "Playing file a.wav\n")
	fc.expectAPI("conference room1 play missing.wav", "File missing.wav not found.\n")
	fc.expectAPI("conference room1 play b.wav", "Playing file b.wav\n")
	confEvent(map[string]string{"Action": "play-file-done", "File": "a.wav", "seconds": "2", "milliseconds": "2000", "samples": "16000"})
	confEvent(map[string]string{"Action": "play-file-done", "File": "b.wav", "seconds": "1", "milliseconds": "1000", "samples": "8000"})
	mustOK(t, done)
	if r := <-result; r.Seconds != 3 || r.Milliseconds != 3000 || r.Samples != 24000 {
		t.Fatalf("play result %+v", r)
	}

	// Conference-wide recording and size.
	done = run(t, func(ctx context.Context) error { return conf.StartRecording(ctx, "/rec/room1.wav") })
	fc.expectAPI("conference room1 recording start /rec/room1.wav", "Record file /rec/room1.wav\n")
	mustOK(t, done)
	sizes := make(chan int, 1)
	done = run(t, func(ctx context.Context) error {
		n, err := conf.Size(ctx)
		sizes <- n
		return err
	})
	fc.expectAPI("conference room1 list count", "2\n")
	mustOK(t, done)
	if <-sizes != 2 || conf.RecordFile() != "/rec/room1.wav" {
		t.Fatal("bad size or record file")
	}
}
