package mrf

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// This file holds Endpoint operations that drive FreeSWITCH media modules:
// mod_say, record_session, set_mute, mod_dub (uuid_dub), the transcription
// and VAD modules (uuid_<vendor>_transcribe, uuid_vad_*), and mod_audio_fork.
// Each mirrors the corresponding drachtio-fsmrf Endpoint method.

// SayOptions configures Say (FreeSWITCH mod_say).
type SayOptions struct {
	// Lang is the say module language. Default "en".
	Lang string
	// Type is the say type: NUMBER, ITEMS, PERSONS, MESSAGES, CURRENCY,
	// TIME_MEASUREMENT, CURRENT_DATE, CURRENT_TIME, CURRENT_DATE_TIME,
	// TELEPHONE_NUMBER, TELEPHONE_EXTENSION, URL, IP_ADDRESS, EMAIL_ADDRESS,
	// POSTAL_ADDRESS, ACCOUNT_NUMBER, NAME_SPELLED, NAME_PHONETIC, SHORT_DATE_TIME.
	Type string
	// Method is "pronounced", "iterated" or "counted".
	Method string
	// Gender is optional: FEMININE, MASCULINE or NEUTER.
	Gender string
}

var (
	sayTypes = map[string]bool{
		"NUMBER": true, "ITEMS": true, "PERSONS": true, "MESSAGES": true, "CURRENCY": true,
		"TIME_MEASUREMENT": true, "CURRENT_DATE": true, "CURRENT_TIME": true, "CURRENT_DATE_TIME": true,
		"TELEPHONE_NUMBER": true, "TELEPHONE_EXTENSION": true, "URL": true, "IP_ADDRESS": true,
		"EMAIL_ADDRESS": true, "POSTAL_ADDRESS": true, "ACCOUNT_NUMBER": true, "NAME_SPELLED": true,
		"NAME_PHONETIC": true, "SHORT_DATE_TIME": true,
	}
	sayMethods = map[string]bool{"pronounced": true, "iterated": true, "counted": true}
	sayGenders = map[string]bool{"FEMININE": true, "MASCULINE": true, "NEUTER": true}
)

// Say speaks text with a FreeSWITCH say module (numbers, dates, digits, ...).
func (ep *Endpoint) Say(ctx context.Context, text string, o SayOptions) (PlayResult, error) {
	lang := o.Lang
	if lang == "" {
		lang = "en"
	}
	typ, method, gender := strings.ToUpper(o.Type), strings.ToLower(o.Method), strings.ToUpper(o.Gender)
	if !sayTypes[typ] {
		return PlayResult{}, fmt.Errorf("mrf: invalid say type %q", o.Type)
	}
	if !sayMethods[method] {
		return PlayResult{}, fmt.Errorf("mrf: invalid say method %q", o.Method)
	}
	if gender != "" && !sayGenders[gender] {
		return PlayResult{}, fmt.Errorf("mrf: invalid say gender %q", o.Gender)
	}
	args := []string{lang, typ, method}
	if gender != "" {
		args = append(args, gender)
	}
	args = append(args, text)
	ev, err := ep.Execute(ctx, "say", strings.Join(args, " "))
	if err != nil {
		return PlayResult{}, err
	}
	if app := ev.Get("Application"); app != "say" {
		return PlayResult{}, fmt.Errorf("mrf: unexpected application %q", app)
	}
	return PlayResult{Seconds: ev.Variable("playback_seconds"), Milliseconds: ev.Variable("playback_ms")}, nil
}

// RecordSession starts recording the whole call (both directions) to file.
// It runs in the background until the call ends or StopRecordSession.
func (ep *Endpoint) RecordSession(ctx context.Context, file string, args ...string) error {
	_, err := ep.Execute(ctx, "record_session", strings.Join(append([]string{file}, args...), " "))
	return err
}

// StopRecordSession stops a recording started with RecordSession.
func (ep *Endpoint) StopRecordSession(ctx context.Context, file string) error {
	_, err := ep.Execute(ctx, "stop_record_session", file)
	return err
}

// Mute stops the caller's audio reaching FreeSWITCH (read direction).
func (ep *Endpoint) Mute(ctx context.Context) error { return ep.setMute(ctx, true) }

// Unmute undoes Mute.
func (ep *Endpoint) Unmute(ctx context.Context) error { return ep.setMute(ctx, false) }

// ToggleMute flips the mute state.
func (ep *Endpoint) ToggleMute(ctx context.Context) error { return ep.setMute(ctx, !ep.Muted()) }

// Muted reports the mute state set through this endpoint.
func (ep *Endpoint) Muted() bool {
	ep.mu.Lock()
	defer ep.mu.Unlock()
	return ep.muted
}

func (ep *Endpoint) setMute(ctx context.Context, on bool) error {
	if _, err := ep.Execute(ctx, "set_mute", "read "+strconv.FormatBool(on)); err != nil {
		return err
	}
	ep.mu.Lock()
	ep.muted = on
	ep.mu.Unlock()
	return nil
}

// SetGain sets the audio gain of the dub track, in decibels.
func (ep *Endpoint) SetGain(ctx context.Context, db int) error {
	return ep.apiOK(ctx, "uuid_dub", ep.UUID, "setGain", strconv.Itoa(db))
}

// DubOptions configures Dub (mod_dub: mix extra audio tracks into the call).
type DubOptions struct {
	// Action: addTrack, removeTrack, silenceTrack, playOnTrack or sayOnTrack.
	Action string
	// Track names the dub track.
	Track string
	// Play is the file/URL for playOnTrack.
	Play string
	// Say is the text for sayOnTrack.
	Say string
	// Loop repeats the audio.
	Loop bool
	// Gain in dB for the track's audio (0 = unchanged).
	Gain int
}

// Dub controls mod_dub audio tracks mixed into the channel.
func (ep *Endpoint) Dub(ctx context.Context, o DubOptions) error {
	if o.Action == "" || o.Track == "" {
		return fmt.Errorf("mrf: Dub needs Action and Track")
	}
	args := []string{ep.UUID, o.Action, o.Track}
	switch o.Action {
	case "playOnTrack", "sayOnTrack":
		content := o.Play
		if o.Action == "sayOnTrack" {
			content = o.Say
		}
		args = append(args, content, choose(o.Loop, "loop", "once"))
		if o.Gain != 0 {
			args = append(args, strconv.Itoa(o.Gain))
		}
	}
	// "^^|" makes '|' the argument separator so text may contain spaces.
	return ep.apiOK(ctx, "uuid_dub", "^^|"+strings.Join(args, "|"))
}

// TranscriptionOptions configures StartTranscription.
type TranscriptionOptions struct {
	// Vendor selects the FreeSWITCH module: google, aws (or polly), azure (or
	// microsoft), deepgram, nuance, ... or "custom:<name>" for
	// uuid_jambonz_transcribe.
	Vendor string
	// Locale, default "en-US".
	Locale string
	// Interim requests interim (partial) results.
	Interim bool
	// Channels: 1 (mono, default) or 2 (stereo).
	Channels int
	// Bugname overrides the media bug name (default "<vendor>_transcribe").
	Bugname string
	// Hostport is used by vendors that need a server address.
	Hostport string
	// Prompt is passed to vendors supporting a recognition prompt.
	Prompt string
}

// transcribeAPI returns the API command and default bug name for a vendor.
func transcribeAPI(vendor string) (api, bug string) {
	if strings.HasPrefix(vendor, "custom:") {
		return "uuid_jambonz_transcribe", vendor + "_transcribe"
	}
	switch vendor {
	case "microsoft":
		vendor = "azure"
	case "polly":
		vendor = "aws"
	}
	return "uuid_" + vendor + "_transcribe", vendor + "_transcribe"
}

// StartTranscription starts streaming speech recognition on the channel.
// Results arrive as CUSTOM events (subscribe with OnCustomEvent).
func (ep *Endpoint) StartTranscription(ctx context.Context, o TranscriptionOptions) error {
	if o.Vendor == "" {
		return fmt.Errorf("mrf: StartTranscription needs a vendor")
	}
	api, bug := transcribeAPI(o.Vendor)
	if o.Bugname != "" {
		bug = o.Bugname
	}
	locale := o.Locale
	if locale == "" {
		locale = "en-US"
	}
	args := []string{ep.UUID, "start"}
	if o.Hostport != "" {
		args = append(args, o.Hostport)
	}
	args = append(args, locale, choose(o.Interim, "interim", "final"), choose(o.Channels == 2, "stereo", "mono"), bug)
	if o.Prompt != "" {
		return ep.apiOK(ctx, api, "^^|"+strings.Join(append(args, o.Prompt), "|"))
	}
	return ep.apiOK(ctx, api, args...)
}

// StopTranscription stops recognition started with StartTranscription.
func (ep *Endpoint) StopTranscription(ctx context.Context, vendor, bugname string) error {
	api, bug := transcribeAPI(vendor)
	if bugname != "" {
		bug = bugname
	}
	return ep.apiOK(ctx, api, ep.UUID, "stop", bug)
}

// StartTranscriptionTimers starts recognition timers (Nuance only).
func (ep *Endpoint) StartTranscriptionTimers(ctx context.Context, bugname string) error {
	if bugname == "" {
		bugname = "nuance_transcribe"
	}
	return ep.apiOK(ctx, "uuid_nuance_transcribe", ep.UUID, "start_timers", bugname)
}

// VADOptions configures voice activity detection.
type VADOptions struct {
	// Vendor: "native" (uuid_vad_detect, default) or "silero" (uuid_vad_silero).
	Vendor string
	// Strategy, default "continuous".
	Strategy string
	// Mode (native aggressiveness 0-3), default 2.
	Mode int
	// SilenceMs, default 100.
	SilenceMs int
	// VoiceMs, default 250.
	VoiceMs int
	// Threshold (silero), default 0.5.
	Threshold float64
	// SpeechPadMs (silero), default 30.
	SpeechPadMs int
	// Bugname overrides the media bug name.
	Bugname string
}

func vadAPI(vendor, bugname string) (api, bug string) {
	if vendor == "" || vendor == "native" {
		api, bug = "uuid_vad_detect", "vad_detection"
	} else {
		api, bug = "uuid_vad_silero", "vad_detection_silero"
	}
	if bugname != "" {
		bug = bugname
	}
	return api, bug
}

// StartVADDetection starts voice activity detection; detections arrive as
// CUSTOM events.
func (ep *Endpoint) StartVADDetection(ctx context.Context, o VADOptions) error {
	api, bug := vadAPI(o.Vendor, o.Bugname)
	strategy := o.Strategy
	if strategy == "" {
		strategy = "continuous"
	}
	silence, voice := orInt(o.SilenceMs, 100), orInt(o.VoiceMs, 250)
	if api == "uuid_vad_detect" {
		return ep.apiOK(ctx, api, ep.UUID, "start", strategy, strconv.Itoa(orInt(o.Mode, 2)),
			strconv.Itoa(silence), strconv.Itoa(voice), bug)
	}
	threshold := o.Threshold
	if threshold == 0 {
		threshold = 0.5
	}
	return ep.apiOK(ctx, api, ep.UUID, "start", strategy, strconv.FormatFloat(threshold, 'f', -1, 64),
		strconv.Itoa(silence), strconv.Itoa(voice), strconv.Itoa(orInt(o.SpeechPadMs, 30)), bug)
}

// StopVADDetection stops voice activity detection.
func (ep *Endpoint) StopVADDetection(ctx context.Context, vendor, bugname string) error {
	api, bug := vadAPI(vendor, bugname)
	return ep.apiOK(ctx, api, ep.UUID, "stop", bug)
}

// BidirectionalAudio configures audio flowing back from the fork server.
type BidirectionalAudio struct {
	Enabled    bool
	Streaming  bool
	SampleRate int
}

// ForkOptions configures ForkAudioStart (mod_audio_fork).
type ForkOptions struct {
	// WsURL is the websocket server receiving the audio.
	WsURL string
	// MixType: "mono" (caller only, default), "mixed" or "stereo".
	MixType string
	// Sampling rate, e.g. "8000" (default), "16000", "16k".
	Sampling string
	// Bugname names the fork (needed to run several at once).
	Bugname string
	// Metadata is sent to the server as the initial text frame: a string, or
	// any value encoded as JSON.
	Metadata any
	// Bidirectional controls audio played back from the server. nil means
	// enabled, not streaming (the module default).
	Bidirectional *BidirectionalAudio
}

// ForkAudioStart streams the channel's audio to a websocket server.
func (ep *Endpoint) ForkAudioStart(ctx context.Context, o ForkOptions) error {
	if o.WsURL == "" {
		return fmt.Errorf("mrf: ForkAudioStart needs WsURL")
	}
	mix := o.MixType
	if mix == "" {
		mix = "mono"
	}
	if mix != "mono" && mix != "mixed" && mix != "stereo" {
		return fmt.Errorf("mrf: MixType must be mono, mixed or stereo")
	}
	sampling := o.Sampling
	if sampling == "" {
		sampling = "8000"
	}
	meta, err := quoteMetadata(o.Metadata)
	if err != nil {
		return err
	}
	bi := BidirectionalAudio{Enabled: true}
	if o.Bidirectional != nil {
		bi = *o.Bidirectional
	}
	rate := ""
	if bi.SampleRate > 0 {
		rate = strconv.Itoa(bi.SampleRate)
	}
	args := []string{ep.UUID, "start", o.WsURL, mix, sampling, o.Bugname, meta,
		strconv.FormatBool(bi.Enabled), strconv.FormatBool(bi.Streaming), rate}
	return ep.apiOK(ctx, "uuid_audio_fork", "^^|"+strings.Join(args, "|"))
}

// ForkAudioSendText sends a text frame to the fork server.
func (ep *Endpoint) ForkAudioSendText(ctx context.Context, bugname string, metadata any) error {
	return ep.forkCommand(ctx, "send_text", bugname, metadata)
}

// ForkAudioStop stops a fork, optionally sending a final text frame.
func (ep *Endpoint) ForkAudioStop(ctx context.Context, bugname string, metadata any) error {
	return ep.forkCommand(ctx, "stop", bugname, metadata)
}

// ForkAudioPause pauses a fork; silence sends silence instead of nothing.
func (ep *Endpoint) ForkAudioPause(ctx context.Context, bugname string, silence bool) error {
	args := []string{ep.UUID, "pause"}
	if bugname != "" {
		args = append(args, bugname, choose(silence, "silence", "blank"))
	}
	return ep.apiOK(ctx, "uuid_audio_fork", args...)
}

// ForkAudioResume resumes a paused fork.
func (ep *Endpoint) ForkAudioResume(ctx context.Context, bugname string) error {
	args := []string{ep.UUID, "resume"}
	if bugname != "" {
		args = append(args, bugname)
	}
	return ep.apiOK(ctx, "uuid_audio_fork", args...)
}

func (ep *Endpoint) forkCommand(ctx context.Context, cmd, bugname string, metadata any) error {
	meta, err := quoteMetadata(metadata)
	if err != nil {
		return err
	}
	args := []string{ep.UUID, cmd}
	if bugname != "" {
		args = append(args, bugname)
	}
	if meta != "" {
		args = append(args, meta)
	}
	return ep.apiOK(ctx, "uuid_audio_fork", args...)
}

// quoteMetadata renders fork metadata as the module expects: single-quoted
// text, JSON-encoding non-string values.
func quoteMetadata(v any) (string, error) {
	switch m := v.(type) {
	case nil:
		return "", nil
	case string:
		if m == "" {
			return "", nil
		}
		return "'" + m + "'", nil
	default:
		b, err := json.Marshal(m)
		if err != nil {
			return "", fmt.Errorf("mrf: encoding fork metadata: %w", err)
		}
		return "'" + string(b) + "'", nil
	}
}

func choose(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}

func orInt(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}
