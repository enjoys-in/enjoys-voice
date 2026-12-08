package voicehook

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
)

const (
	downloadWait  = 60 * time.Second
	maxRecording  = 50 << 20
	recordingType = "wav"
)

var errRecordingHost = errors.New("recording is not hosted by the provider")

type recording struct {
	mailbox string
	from    string
	url     string
	seconds int
}

// store downloads a voicemail the provider recorded into the voicemail
// folder, so the apps can play it like any other, then tells the owner.
func (h *Handler) store(rec recording) {
	log := h.log.With("mailbox", rec.mailbox, "from", rec.from)
	ctx, cancel := context.WithTimeout(context.Background(), downloadWait)
	defer cancel()
	now := time.Now()
	rel := path.Join(rec.mailbox, now.Format("20060102"), fmt.Sprintf("vm_%d.%s", now.UnixMilli(), recordingType))
	if err := h.download(ctx, rec.url, filepath.Join(h.cfg.VoicemailDir, filepath.FromSlash(rel))); err != nil {
		log.Warn("voicemail recording not downloaded", "err", err)
		return
	}
	id, err := h.voicemails.Save(ctx, rec.mailbox, rec.from, rel, rec.seconds, false)
	if err != nil {
		log.Error("voicemail not saved", "err", err)
		return
	}
	log.Info("cloud voicemail saved", "seconds", rec.seconds)
	if h.events != nil {
		h.events.Notify(rec.mailbox, events.Voicemail, events.Data{
			"id": strconv.FormatInt(id, 10), "from": rec.from, "fromName": rec.from,
			"duration": rec.seconds, "createdAt": now.UTC().Format(time.RFC3339Nano),
		})
	}
}

// download fetches a recording, only from the provider's own hosts so a
// forged callback cannot make the server fetch anything else.
func (h *Handler) download(ctx context.Context, rawURL, dest string) error {
	u, err := url.Parse(rawURL)
	if err != nil || !h.hosts(u) {
		return errRecordingHost
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	if h.cfg.Provider != "plivo" && h.cfg.AccountID != "" && h.cfg.AuthToken != "" {
		req.SetBasicAuth(h.cfg.AccountID, h.cfg.AuthToken)
	}
	res, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("recording download: HTTP %d", res.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".vm-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, io.LimitReader(res.Body, maxRecording+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n > maxRecording {
		return errors.New("recording too large")
	}
	return os.Rename(tmp.Name(), dest)
}

func (h *Handler) recordingHost(u *url.URL) bool {
	if u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if h.cfg.Provider == "plivo" {
		return host == "plivo.com" || strings.HasSuffix(host, ".plivo.com")
	}
	return host == "api.twilio.com"
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return max(n, 0)
}
