package signal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// ConferenceMedia applies room and member controls on FreeSWITCH.
type ConferenceMedia interface {
	// Control runs one action (mute, unmute, deaf, undeaf, hup with member;
	// hup_all, lock, unlock, record_start, record_stop with file). It returns
	// the recording path for record_start.
	Control(ctx context.Context, room, action, member, file string) (string, error)
	// Dial calls a phone number into the room, billed to by.
	Dial(ctx context.Context, room, number, by string) error
}

// errControlFailed is FreeSWITCH refusing a command.
var errControlFailed = errors.New("conference command failed")

// EngineControl calls the call engine's POST /internal/conference, which owns
// the FreeSWITCH connection.
type EngineControl struct {
	BaseURL string
	Key     string
	Client  *http.Client
}

func (e *EngineControl) Control(ctx context.Context, room, action, member, file string) (string, error) {
	return e.post(ctx, map[string]string{"room": room, "action": action, "member": member, "file": file})
}

func (e *EngineControl) Dial(ctx context.Context, room, number, by string) error {
	_, err := e.post(ctx, map[string]string{"room": room, "action": "dial", "number": number, "by": by})
	return err
}

func (e *EngineControl) post(ctx context.Context, in map[string]string) (string, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(e.BaseURL, "/")+"/internal/conference", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Internal-Key", e.Key)
	client := e.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var out struct {
		OK    bool   `json:"ok"`
		File  string `json:"file"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK {
		return "", errors.New("engine: " + orDefault(out.Error, res.Status))
	}
	if !out.OK {
		return "", errControlFailed
	}
	return out.File, nil
}
