package ivrcall

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/agent"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

const (
	bargeInKeys    = "0123456789*#"
	voicemailKeys  = "0#"
	voicemailBeep  = "tone_stream://%(500,0,800)"
	defaultGreet   = "The person you are trying to reach is unavailable. Please leave a message after the tone. Press zero when you are finished."
	transferFailed = "Sorry, we are unable to transfer your call right now."
	companyClosed  = "Our company is currently closed. Please call us during business hours."
)

// media implements ivr.Media on one FreeSWITCH endpoint. Prompts are played
// with playback and digits read from DTMF events rather than
// play_and_get_digits, which splits "say:" text on spaces.
type media struct {
	svc    *Service
	ep     *mrf.Endpoint
	dlg    *drachtio.Dialog
	ms     *mrf.MediaServer
	call   ivr.Call
	hungUp *atomic.Bool
	log    *slog.Logger
	// overflows counts queue overflows taken, to stop overflow loops.
	overflows int
}

func (m *media) HungUp() bool { return m.hungUp.Load() }

func (m *media) Play(ctx context.Context, prompt string) {
	file := m.svc.prompts.Resolve(ctx, prompt)
	if _, err := m.ep.PlayFile(ctx, file); err != nil && !m.HungUp() {
		m.log.Warn("ivr play failed", "file", file, "err", err)
	}
}

func (m *media) PlayMessage(ctx context.Context, prompt string, bargeIn bool) string {
	if !bargeIn {
		if m.setTerminators(ctx, "none") {
			m.Play(ctx, prompt)
		}
		return ""
	}
	if !m.setTerminators(ctx, bargeInKeys) {
		return ""
	}
	return m.readDigit(ctx, m.ep, m.svc.prompts.Resolve(ctx, prompt), 0)
}

func (m *media) Collect(ctx context.Context, prompt string, o ivr.CollectOptions) string {
	file := m.svc.prompts.Resolve(ctx, prompt)
	if !m.setTerminators(ctx, bargeInKeys) {
		return ""
	}
	wait := o.Wait
	if wait <= 0 {
		wait = 7 * time.Second
	}
	for range max(1, o.Tries) {
		digit := m.readDigit(ctx, m.ep, file, wait)
		if m.HungUp() || ctx.Err() != nil {
			return ""
		}
		if digit != "" && (o.Valid == "" || strings.Contains(o.Valid, digit)) {
			return digit
		}
	}
	return ""
}

// readDigit plays file on ep and returns the first key pressed, waiting up to
// wait after the prompt ends.
func (m *media) readDigit(ctx context.Context, ep *mrf.Endpoint, file string, wait time.Duration) string {
	keys := make(chan string, 1)
	remove := ep.OnDTMF(func(d mrf.DTMF) {
		select {
		case keys <- d.Digit:
		default:
		}
	})
	defer remove()
	played := m.playAsync(ctx, ep, file)

	var timeout <-chan time.Time
	for {
		select {
		case d := <-keys:
			return d
		case <-played:
			played, timeout = nil, time.After(wait)
		case <-timeout:
			return ""
		case <-ep.Done():
			return ""
		case <-ctx.Done():
			return ""
		}
	}
}

func (m *media) CollectDigits(ctx context.Context, prompt string, o ivr.DigitsOptions) string {
	file := m.svc.prompts.Resolve(ctx, prompt)
	if !m.setTerminators(ctx, bargeInKeys) {
		return ""
	}
	keys := make(chan string, 32)
	remove := m.ep.OnDTMF(func(d mrf.DTMF) {
		select {
		case keys <- d.Digit:
		default:
		}
	})
	defer remove()
	played := m.playAsync(ctx, m.ep, file)

	var digits string
	var timer *time.Timer
	var timeout <-chan time.Time
	arm := func(d time.Duration) {
		if timer != nil {
			timer.Stop()
		}
		timer = time.NewTimer(d)
		timeout = timer.C
	}
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case d := <-keys:
			if o.Terminator != "" && d == o.Terminator {
				return digits
			}
			digits += d
			if len(digits) >= o.MaxDigits {
				return digits
			}
			arm(o.InterDigit)
		case <-played:
			played = nil
			if digits == "" {
				arm(o.FirstDigit)
			}
		case <-timeout:
			return digits
		case <-m.ep.Done():
			return digits
		case <-ctx.Done():
			return digits
		}
	}
}

func (m *media) playAsync(ctx context.Context, ep *mrf.Endpoint, file string) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := ep.PlayFile(ctx, file); err != nil && !m.HungUp() {
			m.log.Warn("ivr prompt failed", "file", file, "err", err)
		}
	}()
	return done
}

func (m *media) setTerminators(ctx context.Context, keys string) bool {
	if _, err := m.ep.Execute(ctx, "set", "playback_terminators="+keys); err != nil {
		if !m.HungUp() {
			m.log.Warn("ivr set terminators failed", "err", err)
		}
		return false
	}
	return true
}

func (m *media) Voicemail(ctx context.Context, mailbox string, o ivr.VoicemailOptions) {
	m.record(ctx, mailbox, o)
}

// record plays the greeting and a beep, records until the caller presses 0
// or # (or the limit), and saves the message, reporting whether it did.
func (m *media) record(ctx context.Context, mailbox string, o ivr.VoicemailOptions) bool {
	cfg := m.svc.cfg.Voicemail
	if !cfg.Enabled {
		return false
	}
	now := time.Now()
	rel := path.Join(mailbox, now.Format("20060102"), fmt.Sprintf("vm_%d.wav", now.UnixMilli()))
	if cfg.HostDir != "" {
		_ = os.MkdirAll(filepath.Join(cfg.HostDir, filepath.Dir(rel)), 0o755)
	}

	greeting := o.Greeting
	if greeting == "" {
		greeting = ivr.SayPrefix + defaultGreet
	}
	m.Play(ctx, greeting)
	m.Play(ctx, voicemailBeep)
	if !m.setTerminators(ctx, voicemailKeys) {
		return false
	}
	limit := o.MaxSeconds
	if limit <= 0 {
		limit = cfg.MaxSeconds
	}
	rec, err := m.ep.Record(ctx, path.Join(cfg.FSDir, rel), mrf.RecordOptions{TimeLimitSecs: limit, SilenceThresh: 200, SilenceHits: 5})
	if err != nil && ctx.Err() == nil && !m.HungUp() {
		m.log.Warn("ivr voicemail record failed", "mailbox", mailbox, "err", err)
		return false
	}
	seconds := int(time.Since(now).Seconds())
	if f, err := strconv.ParseFloat(rec.Seconds, 64); err == nil {
		seconds = int(f + 0.5)
	}
	id, err := m.svc.voicemails.Save(context.WithoutCancel(ctx), mailbox, m.call.Caller, rel, seconds, m.svc.transcriber != nil)
	if err != nil {
		m.log.Error("ivr voicemail not saved", "mailbox", mailbox, "err", err)
		return false
	}
	m.log.Info("ivr voicemail saved", "mailbox", mailbox, "seconds", seconds)
	if m.svc.transcriber != nil {
		m.svc.transcriber.Queue(id)
	}
	if m.svc.events != nil {
		name := m.call.CallerName
		if name == "" {
			name = m.call.Caller
		}
		m.svc.events.Notify(mailbox, events.Voicemail, events.Data{
			"id": strconv.FormatInt(id, 10), "from": m.call.Caller, "fromName": name,
			"duration": seconds, "createdAt": time.Now().UTC().Format(time.RFC3339Nano),
		})
	}
	return true
}

func (m *media) Transfer(ctx context.Context, t ivr.TransferTarget) bool {
	if t.ExternalSIP && t.Extension != "" {
		target := t.Extension
		if !strings.Contains(target, "sip:") {
			target = "sip:" + target
		}
		if _, err := m.ep.Execute(ctx, "bridge", "sofia/external/"+target); err != nil {
			m.log.Warn("ivr external bridge failed", "target", target, "err", err)
			return false
		}
		return true
	}
	if t.Mailbox != "" {
		return m.svc.cfg.Voicemail.Enabled && m.record(ctx, t.Mailbox, ivr.VoicemailOptions{})
	}
	if t.Number != "" {
		return m.transferToNumber(ctx, t)
	}
	if q, ok := m.queueFor(t.Department); ok {
		if m.closed(ctx) {
			m.log.Info("ivr transfer outside business hours", "department", t.Department)
			m.Play(ctx, ivr.SayPrefix+companyClosed)
			return false
		}
		outcome, agent := m.queue(ctx, q, ivr.QueueRequest{Queue: q.ID})
		m.log.Info("ivr department transfer finished", "department", t.Department, "outcome", outcome, "agent", agent)
		if outcome == QueueTimeout {
			m.Play(ctx, ivr.SayPrefix+queueTimedOut)
		}
		return outcome == QueueConnected
	}
	if t.Extension != "" {
		return m.transferToExtension(ctx, t)
	}
	m.log.Warn("ivr transfer target has no queue", "department", t.Department)
	m.Play(ctx, ivr.SayPrefix+transferFailed)
	return false
}

// closed reports the company outside business hours; lookup errors never
// block a transfer.
func (m *media) closed(ctx context.Context) bool {
	if m.svc.services.Schedule == nil {
		return false
	}
	status, err := m.svc.services.Schedule.Status(ctx, time.Now())
	return err == nil && status != ivr.Open
}

// queueFor maps an IVR department to the call queue with the same id.
func (m *media) queueFor(department string) (acd.Queue, bool) {
	if m.svc.agents == nil || department == "" {
		return acd.Queue{}, false
	}
	return m.svc.agents.Queue(department)
}

// AIAgent lets an AI voice agent talk with the caller until they hang up,
// reporting false when the agent cannot take the call.
func (m *media) AIAgent(ctx context.Context, agentID string) bool {
	if !m.svc.cfg.AIStream.Enabled || m.svc.ai == nil {
		return false
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-m.ep.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	err := m.svc.ai.Run(ctx, agent.Call{
		ID: m.call.ID, Channel: m.ep.UUID, AgentID: agentID, Voice: agentVoice{m},
		Stream: func(ctx context.Context) error { return m.stream(ctx, "ai", url.Values{"agentId": {agentID}}) },
	})
	if err != nil {
		m.log.Warn("ivr ai agent unavailable", "agent", agentID, "err", err)
		return false
	}
	return true
}

// agentVoice speaks an AI agent's replies on the channel.
type agentVoice struct{ m *media }

func (v agentVoice) Say(ctx context.Context, text string) { v.m.Play(ctx, ivr.SayOncePrefix+text) }

func (v agentVoice) Interrupt(ctx context.Context) {
	_, _ = v.m.ms.API(ctx, "uuid_break "+v.m.ep.UUID+" all")
}

// stream forks the caller's audio to the engine's media server in mode,
// replacing any stream already on the channel.
func (m *media) stream(ctx context.Context, mode string, params url.Values) error {
	cfg := m.svc.cfg.AIStream
	q := url.Values{"provider": {"freeswitch"}, "mode": {mode}, "callId": {m.call.ID}}
	for k, v := range params {
		q[k] = v
	}
	if cfg.Token != "" {
		q.Set("token", cfg.Token)
	}
	wsURL := fmt.Sprintf("ws://%s/%s?%s", cfg.Address, m.ep.UUID, q.Encode())
	_, _ = m.ms.API(ctx, "uuid_audio_stream "+m.ep.UUID+" stop")
	_, err := m.ms.API(ctx, "uuid_audio_stream "+m.ep.UUID+" start "+wsURL+" mono 8k")
	return err
}
