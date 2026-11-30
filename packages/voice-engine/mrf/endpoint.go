package mrf

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/drachtio"
	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/esl"
	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/internal/serial"
	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/sdp"
)

var (
	// ErrEndpointGone is returned for operations on a released endpoint.
	ErrEndpointGone = errors.New("mrf: endpoint no longer active")
	// ErrFileNotFound is returned by Play when FreeSWITCH cannot find a file.
	ErrFileNotFound = errors.New("mrf: file not found")
)

// eventsOfInterest are the events every endpoint subscribes to. "CUSTOM" must
// come last: every word after it is read as a CUSTOM subclass, which is how
// Config.CustomEvents are appended.
var eventsOfInterest = []string{
	"CHANNEL_EXECUTE", "CHANNEL_EXECUTE_COMPLETE", "CHANNEL_PROGRESS_MEDIA",
	"CHANNEL_CALLSTATE", "CHANNEL_ANSWER", "DTMF", "DETECTED_TONE",
	"PLAYBACK_START", "PLAYBACK_STOP", "CUSTOM", "conference::maintenance",
}

// MediaInfo describes one side of an endpoint's media.
type MediaInfo struct {
	SDP  string
	IP   string
	Port string
}

// DTMF is a digit detected on the channel.
type DTMF struct {
	Digit     string
	Duration  string
	Source    string
	SSRC      string
	Timestamp string
}

// ConfMember identifies an endpoint's membership of a conference.
type ConfMember struct {
	Name     string
	MemberID string
	ConfUUID string
}

// Endpoint is a FreeSWITCH channel under our control: it can play, record,
// collect digits, bridge and join conferences.
//
// Event callbacks run in order on a worker that exists only while events are
// pending; keep them short.
type Endpoint struct {
	// UUID is the FreeSWITCH channel UUID.
	UUID string
	// Secure is true when the media is SRTP.
	Secure bool

	ms     *MediaServer
	conn   *esl.Conn
	dialog *drachtio.Dialog
	events serial.Queue
	done   chan struct{}

	mu        sync.Mutex
	connected bool
	releasing bool          // Destroy in progress: the HANGUP it causes is not reported
	released  chan struct{} // closed when Destroy has finished
	local     MediaInfo
	remote    MediaInfo
	dtmfType  string
	sipCallID string
	conf      ConfMember
	joining   chan ConfMember
	muted     bool

	onDTMF          listeners[DTMF]
	onDestroy       listeners[string]
	onCallState     listeners[string]
	onTone          listeners[string]
	onPlaybackStart listeners[map[string]string]
	onPlaybackStop  listeners[map[string]string]
	customMu        sync.Mutex
	custom          map[string]*listeners[*esl.Event]
}

func newEndpoint(ctx context.Context, conn *esl.Conn, dialog *drachtio.Dialog, ms *MediaServer, codecs []string) (*Endpoint, error) {
	data := conn.ChannelData()
	ep := &Endpoint{
		UUID:      data.Get("Channel-Unique-ID"),
		Secure:    sdp.HasSecureAudio(data.Variable("switch_r_sdp")),
		ms:        ms,
		conn:      conn,
		dialog:    dialog,
		done:      make(chan struct{}),
		released:  make(chan struct{}),
		connected: true,
	}
	if ep.UUID == "" {
		ep.UUID = data.UniqueID()
	}
	ep.events.OnPanic = func(r any) { ms.log.Error("panic in endpoint event handler", "uuid", ep.UUID, "panic", r) }
	ep.applyVariables(data.Headers)

	conn.OnEvent(ep.onEvent)
	conn.OnClose(func(error) { ep.markGone("", true) })

	subs := append(append([]string{}, eventsOfInterest...), ms.cfg.CustomEvents...)
	if err := conn.Subscribe(ctx, subs...); err != nil {
		conn.Close()
		return nil, err
	}
	if err := conn.Filter(ctx, "Unique-ID", ep.UUID); err != nil {
		conn.Close()
		return nil, err
	}
	if len(codecs) > 0 {
		if _, err := ep.Execute(ctx, "set", "codec_string="+strings.Join(codecs, ",")); err != nil {
			conn.Close()
			return nil, err
		}
	}
	return ep, nil
}

// applyVariables reads media details from channel data or uuid_dump output.
func (ep *Endpoint) applyVariables(v map[string]string) {
	ep.mu.Lock()
	defer ep.mu.Unlock()
	ep.local = MediaInfo{SDP: v["variable_rtp_local_sdp_str"], IP: v["variable_local_media_ip"], Port: v["variable_local_media_port"]}
	ep.remote = MediaInfo{SDP: v["variable_switch_r_sdp"], IP: v["variable_remote_media_ip"], Port: v["variable_remote_media_port"]}
	ep.dtmfType = v["variable_dtmf_type"]
	if id := v["variable_sip_call_id"]; id != "" {
		ep.sipCallID = id
	}
}

// ---------------------------------------------------------------------------
// State

// Done is closed when the endpoint is released or its channel hangs up.
func (ep *Endpoint) Done() <-chan struct{} { return ep.done }

// Connected reports whether the channel is still up.
func (ep *Endpoint) Connected() bool {
	ep.mu.Lock()
	defer ep.mu.Unlock()
	return ep.connected
}

// Local returns FreeSWITCH's side of the media.
func (ep *Endpoint) Local() MediaInfo { ep.mu.Lock(); defer ep.mu.Unlock(); return ep.local }

// Remote returns the far side of the media.
func (ep *Endpoint) Remote() MediaInfo { ep.mu.Lock(); defer ep.mu.Unlock(); return ep.remote }

// DTMFType is the negotiated DTMF method (rfc2833, info, none).
func (ep *Endpoint) DTMFType() string { ep.mu.Lock(); defer ep.mu.Unlock(); return ep.dtmfType }

// Dialog is the SIP dialog between drachtio and FreeSWITCH for this endpoint.
func (ep *Endpoint) Dialog() *drachtio.Dialog { return ep.dialog }

// Conference returns the conference the endpoint has joined, if any.
func (ep *Endpoint) Conference() ConfMember { ep.mu.Lock(); defer ep.mu.Unlock(); return ep.conf }

// ---------------------------------------------------------------------------
// Events

// OnDTMF registers a DTMF listener; call the returned func to remove it.
func (ep *Endpoint) OnDTMF(fn func(DTMF)) (remove func()) { return ep.onDTMF.add(fn) }

// OnDestroy is called once when the channel goes away; reason is the
// FreeSWITCH Hangup-Cause when known.
func (ep *Endpoint) OnDestroy(fn func(reason string)) (remove func()) { return ep.onDestroy.add(fn) }

// OnCallState receives Channel-Call-State changes (RINGING, ACTIVE, HANGUP, ...).
func (ep *Endpoint) OnCallState(fn func(state string)) (remove func()) { return ep.onCallState.add(fn) }

// OnTone receives tones from tone detection (e.g. "fax").
func (ep *Endpoint) OnTone(fn func(tone string)) (remove func()) { return ep.onTone.add(fn) }

// OnPlaybackStart receives {"file": path} or, for TTS, the variable_tts_* values.
func (ep *Endpoint) OnPlaybackStart(fn func(map[string]string)) (remove func()) {
	return ep.onPlaybackStart.add(fn)
}

// OnPlaybackStop is the counterpart of OnPlaybackStart.
func (ep *Endpoint) OnPlaybackStop(fn func(map[string]string)) (remove func()) {
	return ep.onPlaybackStop.add(fn)
}

// OnCustomEvent subscribes to a CUSTOM event subclass for this channel.
func (ep *Endpoint) OnCustomEvent(ctx context.Context, subclass string, fn func(*esl.Event)) (remove func(), err error) {
	ep.customMu.Lock()
	if ep.custom == nil {
		ep.custom = make(map[string]*listeners[*esl.Event])
	}
	l, ok := ep.custom[subclass]
	if !ok {
		l = &listeners[*esl.Event]{}
		ep.custom[subclass] = l
	}
	ep.customMu.Unlock()
	if !ok {
		if err := ep.conn.Subscribe(ctx, "CUSTOM", subclass); err != nil {
			return nil, err
		}
	}
	return l.add(fn), nil
}

// onEvent runs on the connection's reader goroutine: it updates state and
// hands callbacks to the ordered event queue.
func (ep *Endpoint) onEvent(ev *esl.Event) {
	switch ev.Name() {
	case "CHANNEL_CALLSTATE":
		state := ev.Get("Channel-Call-State")
		if state == "HANGUP" {
			ep.markGone(ev.Get("Hangup-Cause"), true)
		}
		ep.events.Go(func() { ep.onCallState.emit(state) })
	case "DTMF":
		d := DTMF{
			Digit: ev.Get("DTMF-Digit"), Duration: ev.Get("DTMF-Duration"), Source: ev.Get("DTMF-Source"),
			SSRC: ev.Get("DTMF-SSRC"), Timestamp: ev.Get("DTMF-Timestamp"),
		}
		ep.events.Go(func() { ep.onDTMF.emit(d) })
	case "DETECTED_TONE":
		tone := ev.Get("Detected-Tone")
		if tone == "" && ev.Get("Detected-Fax-Tone") == "true" {
			tone = "fax"
		}
		ep.events.Go(func() { ep.onTone.emit(tone) })
	case "PLAYBACK_START", "PLAYBACK_STOP":
		info := playbackInfo(ev)
		l := &ep.onPlaybackStart
		if ev.Name() == "PLAYBACK_STOP" {
			l = &ep.onPlaybackStop
		}
		ep.events.Go(func() { l.emit(info) })
	case "CUSTOM":
		subclass := ev.Get("Event-Subclass")
		if subclass == "conference::maintenance" && ev.Get("Action") == "add-member" {
			ep.mu.Lock()
			if ep.joining != nil {
				ep.joining <- ConfMember{Name: ev.Get("Conference-Name"), MemberID: ev.Get("Member-ID"), ConfUUID: ev.Get("Conference-Unique-ID")}
				ep.joining = nil
			}
			ep.mu.Unlock()
		}
		ep.customMu.Lock()
		l := ep.custom[subclass]
		ep.customMu.Unlock()
		if l != nil {
			ep.events.Go(func() { l.emit(ev) })
		}
	}
}

func playbackInfo(ev *esl.Event) map[string]string {
	if ev.Get("Playback-File-Type") != "tts_stream" {
		return map[string]string{"file": ev.Get("Playback-File-Path")}
	}
	out := make(map[string]string)
	for k, v := range ev.Headers {
		if strings.HasPrefix(k, "variable_tts_") {
			out[k] = v
		}
	}
	return out
}

// markGone records that the channel is gone. notify reports a far-end hangup
// to OnDestroy listeners; a local Destroy does not (as in drachtio-fsmrf).
func (ep *Endpoint) markGone(reason string, notify bool) {
	ep.mu.Lock()
	if !ep.connected {
		ep.mu.Unlock()
		return
	}
	ep.connected = false
	notify = notify && !ep.releasing
	close(ep.done)
	ep.mu.Unlock()
	if notify {
		ep.events.Go(func() { ep.onDestroy.emit(reason) })
	}
	ep.events.Close()
}

// ---------------------------------------------------------------------------
// Commands

// Execute runs a dialplan application and waits for it to complete.
func (ep *Endpoint) Execute(ctx context.Context, app, arg string) (*esl.Event, error) {
	if !ep.Connected() {
		return nil, ErrEndpointGone
	}
	return ep.conn.Execute(ctx, ep.UUID, app, arg)
}

// ExecuteAsync queues an application without waiting for it to complete.
func (ep *Endpoint) ExecuteAsync(ctx context.Context, app, arg string) error {
	if !ep.Connected() {
		return ErrEndpointGone
	}
	return ep.conn.ExecuteAsync(ctx, ep.UUID, app, arg)
}

// API runs a FreeSWITCH API command over this endpoint's connection.
func (ep *Endpoint) API(ctx context.Context, cmd string, args ...string) (string, error) {
	if !ep.Connected() {
		return "", ErrEndpointGone
	}
	if len(args) > 0 {
		cmd += " " + strings.Join(args, " ")
	}
	return ep.conn.API(ctx, cmd)
}

// Set sets channel variables. Several plain values are sent as one multiset.
func (ep *Endpoint) Set(ctx context.Context, vars map[string]string) error {
	return ep.setOrExport(ctx, "set", vars)
}

// Export sets channel variables that are also exported to bridged legs.
func (ep *Endpoint) Export(ctx context.Context, vars map[string]string) error {
	return ep.setOrExport(ctx, "export", vars)
}

func (ep *Endpoint) setOrExport(ctx context.Context, app string, vars map[string]string) error {
	var multi []string
	for k, v := range vars {
		// multiset uses '^' as separator; values with these characters must
		// be set individually (as drachtio-fsmrf does).
		if app == "set" && len(vars) > 1 && !strings.ContainsAny(v, "^\n\"'") {
			multi = append(multi, k+"="+v)
			continue
		}
		if _, err := ep.Execute(ctx, app, k+"="+v); err != nil {
			return err
		}
	}
	if len(multi) > 0 {
		if _, err := ep.Execute(ctx, "multiset", "^^^"+strings.Join(multi, "^")); err != nil {
			return err
		}
	}
	return nil
}

// PlayOptions configures Play.
type PlayOptions struct {
	// Files to play in sequence (paths, URLs, "say:", "silence_stream://", ...).
	Files []string
	// SeekOffset starts the (single) file at this sample offset.
	SeekOffset int
	// TimeoutSecs stops playback after this many seconds.
	TimeoutSecs int
}

// PlayResult reports what was played.
type PlayResult struct {
	Seconds       string
	Milliseconds  string
	LastOffsetPos string
}

// Play plays one or more files and waits until playback ends.
func (ep *Endpoint) Play(ctx context.Context, opts PlayOptions) (PlayResult, error) {
	if len(opts.Files) == 0 {
		return PlayResult{}, errors.New("mrf: Play needs at least one file")
	}
	files := append([]string(nil), opts.Files...)
	if opts.SeekOffset > 0 && len(files) == 1 {
		files[0] += "@@" + strconv.Itoa(opts.SeekOffset)
	}
	if len(files) > 1 {
		if _, err := ep.Execute(ctx, "set", "playback_delimiter=!"); err != nil {
			return PlayResult{}, err
		}
	}
	if opts.TimeoutSecs > 0 {
		if _, err := ep.Execute(ctx, "set", "playback_timeout_sec="+strconv.Itoa(opts.TimeoutSecs)); err != nil {
			return PlayResult{}, err
		}
	}
	ev, err := ep.Execute(ctx, "playback", strings.Join(files, "!"))
	if err != nil {
		return PlayResult{}, err
	}
	if ev.Get("Application-Response") == "FILE NOT FOUND" {
		return PlayResult{}, ErrFileNotFound
	}
	return PlayResult{
		Seconds:       ev.Variable("playback_seconds"),
		Milliseconds:  ev.Variable("playback_ms"),
		LastOffsetPos: ev.Variable("playback_last_offset_pos"),
	}, nil
}

// PlayFile plays a single file.
func (ep *Endpoint) PlayFile(ctx context.Context, file string) (PlayResult, error) {
	return ep.Play(ctx, PlayOptions{Files: []string{file}})
}

// CollectOptions configures PlayCollect (FreeSWITCH play_and_get_digits).
type CollectOptions struct {
	File         string
	Min          int           // default 0
	Max          int           // default 128
	Tries        int           // default 1
	Timeout      time.Duration // default 120s
	Terminators  string        // default "#"
	InvalidFile  string        // default "silence_stream://250"
	VarName      string        // default "myDigitBuffer"
	Regexp       string        // default `\d+`
	DigitTimeout time.Duration // default 8s
}

// CollectResult reports collected digits.
type CollectResult struct {
	Digits          string
	InvalidDigits   string
	TerminatorUsed  string
	PlaybackSeconds string
	PlaybackMs      string
}

// PlayCollect plays a prompt and collects DTMF digits.
func (ep *Endpoint) PlayCollect(ctx context.Context, o CollectOptions) (CollectResult, error) {
	if o.File == "" {
		return CollectResult{}, errors.New("mrf: PlayCollect needs a file")
	}
	if o.Max == 0 {
		o.Max = 128
	}
	if o.Tries == 0 {
		o.Tries = 1
	}
	if o.Timeout == 0 {
		o.Timeout = 120 * time.Second
	}
	if o.Terminators == "" {
		o.Terminators = "#"
	}
	if o.InvalidFile == "" {
		o.InvalidFile = "silence_stream://250"
	}
	if o.VarName == "" {
		o.VarName = "myDigitBuffer"
	}
	if o.Regexp == "" {
		o.Regexp = `\d+`
	}
	if o.DigitTimeout == 0 {
		o.DigitTimeout = 8 * time.Second
	}
	arg := fmt.Sprintf("%d %d %d %d %s %s %s %s %s %d", o.Min, o.Max, o.Tries, o.Timeout.Milliseconds(),
		o.Terminators, o.File, o.InvalidFile, o.VarName, o.Regexp, o.DigitTimeout.Milliseconds())
	ev, err := ep.Execute(ctx, "play_and_get_digits", arg)
	if err != nil {
		return CollectResult{}, err
	}
	if app := ev.Get("Application"); app != "play_and_get_digits" {
		return CollectResult{}, fmt.Errorf("mrf: unexpected application %q", app)
	}
	return CollectResult{
		Digits:          ev.Variable(o.VarName),
		InvalidDigits:   ev.Variable(o.VarName + "_invalid"),
		TerminatorUsed:  ev.Variable("read_terminator_used"),
		PlaybackSeconds: ev.Variable("playback_seconds"),
		PlaybackMs:      ev.Variable("playback_ms"),
	}, nil
}

// Speak synthesises text with a FreeSWITCH TTS engine.
func (ep *Endpoint) Speak(ctx context.Context, engine, voice, text string) error {
	ev, err := ep.Execute(ctx, "speak", engine+"|"+voice+"|"+text)
	if err != nil {
		return err
	}
	if app := ev.Get("Application"); app != "speak" {
		return fmt.Errorf("mrf: unexpected application %q", app)
	}
	return nil
}

// RecordOptions configures Record.
type RecordOptions struct {
	TimeLimitSecs int
	SilenceThresh int
	SilenceHits   int
}

// RecordResult reports a finished recording.
type RecordResult struct {
	TerminatorUsed string
	Seconds        string
	Milliseconds   string
	Samples        string
}

// Record records the caller's audio to file until a terminator, silence or
// the time limit.
func (ep *Endpoint) Record(ctx context.Context, file string, o RecordOptions) (RecordResult, error) {
	arg := file
	for _, n := range []int{o.TimeLimitSecs, o.SilenceThresh, o.SilenceHits} {
		if n > 0 {
			arg += " " + strconv.Itoa(n)
		}
	}
	ev, err := ep.Execute(ctx, "record", arg)
	if err != nil {
		return RecordResult{}, err
	}
	if app := ev.Get("Application"); app != "record" {
		return RecordResult{}, fmt.Errorf("mrf: unexpected application %q", app)
	}
	return RecordResult{
		TerminatorUsed: ev.Variable("playback_terminator_used"),
		Seconds:        ev.Variable("record_seconds"),
		Milliseconds:   ev.Variable("record_ms"),
		Samples:        ev.Variable("record_samples"),
	}, nil
}

// Bridge connects this endpoint's media to another channel.
func (ep *Endpoint) Bridge(ctx context.Context, other *Endpoint) error {
	return ep.BridgeUUID(ctx, other.UUID)
}

// BridgeUUID connects this endpoint's media to the channel with this UUID.
func (ep *Endpoint) BridgeUUID(ctx context.Context, otherUUID string) error {
	return ep.apiOK(ctx, "uuid_bridge", ep.UUID, otherUUID)
}

// Unbridge parks both legs of a bridge.
func (ep *Endpoint) Unbridge(ctx context.Context) error {
	return ep.apiOK(ctx, "uuid_transfer", ep.UUID, "-both", "park", "inline")
}

func (ep *Endpoint) apiOK(ctx context.Context, cmd string, args ...string) error {
	out, err := ep.API(ctx, cmd, args...)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(out, "+OK") {
		return fmt.Errorf("mrf: %s: %s", cmd, strings.TrimSpace(out))
	}
	return nil
}

// JoinOptions configures Join.
type JoinOptions struct {
	Profile string
	PIN     string
	// Flags are FreeSWITCH member flags, e.g. "moderator", "mute", "endconf".
	Flags []string
}

// Join puts the endpoint into a conference and returns its membership once
// FreeSWITCH reports the member added.
func (ep *Endpoint) Join(ctx context.Context, conference string, o JoinOptions) (ConfMember, error) {
	arg := conference
	if o.Profile != "" {
		arg += "@" + o.Profile
	}
	if o.PIN != "" || len(o.Flags) > 0 {
		arg += "+"
	}
	arg += o.PIN
	if len(o.Flags) > 0 {
		arg += "+flags{" + strings.Join(o.Flags, "|") + "}"
	}

	ch := make(chan ConfMember, 1)
	ep.mu.Lock()
	if ep.joining != nil {
		ep.mu.Unlock()
		return ConfMember{}, errors.New("mrf: join already in progress")
	}
	ep.joining = ch
	ep.mu.Unlock()
	clear := func() {
		ep.mu.Lock()
		if ep.joining == ch {
			ep.joining = nil
		}
		ep.mu.Unlock()
	}

	// The conference application runs for as long as the member stays in.
	if err := ep.ExecuteAsync(ctx, "conference", arg); err != nil {
		clear()
		return ConfMember{}, err
	}
	select {
	case m := <-ch:
		m.Name = conference
		ep.mu.Lock()
		ep.conf = m
		ep.mu.Unlock()
		return m, nil
	case <-ep.done:
		clear()
		return ConfMember{}, ErrEndpointGone
	case <-ctx.Done():
		clear()
		return ConfMember{}, ctx.Err()
	}
}

// ChannelVariables returns the channel's variables (uuid_dump); includeMedia
// first refreshes RTP statistics.
func (ep *Endpoint) ChannelVariables(ctx context.Context, includeMedia bool) (map[string]string, error) {
	if includeMedia {
		if _, err := ep.API(ctx, "uuid_set_media_stats", ep.UUID); err != nil {
			return nil, err
		}
	}
	out, err := ep.API(ctx, "uuid_dump", ep.UUID)
	if err != nil {
		return nil, err
	}
	vars := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimRight(line, "\r"), ": "); ok {
			vars[k] = decodeValue(v)
		}
	}
	return vars, nil
}

// Refresh re-reads SDP and media addresses from the channel.
func (ep *Endpoint) Refresh(ctx context.Context) error {
	vars, err := ep.ChannelVariables(ctx, false)
	if err != nil {
		return err
	}
	ep.applyVariables(vars)
	return nil
}

// Modify re-INVITEs FreeSWITCH with a new remote SDP and returns its answer.
func (ep *Endpoint) Modify(ctx context.Context, remoteSDP string) (string, error) {
	answer, err := ep.dialog.Modify(ctx, remoteSDP)
	if err != nil {
		return "", err
	}
	if err := ep.Refresh(ctx); err != nil {
		return answer, err
	}
	return answer, nil
}

// Destroy hangs up the channel and waits for FreeSWITCH to end the dialog.
// Releasing an endpoint that is already gone is a no-op.
func (ep *Endpoint) Destroy(ctx context.Context) error {
	ep.mu.Lock()
	if ep.releasing {
		// Another Destroy is in progress: wait for it rather than racing it.
		ep.mu.Unlock()
		select {
		case <-ep.released:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ep.releasing = true
	ep.mu.Unlock()
	defer close(ep.released)

	if !ep.Connected() {
		ep.conn.Close()
		return nil
	}
	// uuid_kill acts immediately; a queued "hangup" application would wait
	// behind a running one (e.g. conference) on an async socket.
	err := ep.apiOK(ctx, "uuid_kill", ep.UUID, "NORMAL_CLEARING")
	if err != nil && !ep.Connected() {
		err = nil // the channel went away on its own meanwhile
	}
	if err == nil {
		// FreeSWITCH ends the SIP dialog with BYE once the channel hangs up.
		select {
		case <-ep.dialog.Done():
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if err != nil || ep.dialog.Connected() {
		// Make sure the SIP side is released even if FreeSWITCH did not.
		dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = ep.dialog.Destroy(dctx, nil)
		cancel()
	}
	ep.markGone("", false)
	ep.conn.Close()
	return err
}

// decodeValue undoes the URL encoding of uuid_dump values.
func decodeValue(v string) string {
	if !strings.Contains(v, "%") {
		return v
	}
	if d, err := url.PathUnescape(v); err == nil {
		return d
	}
	return v
}
