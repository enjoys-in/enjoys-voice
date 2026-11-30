// Package push wakes the mobile app for an incoming call with a Firebase
// Cloud Messaging (HTTP v1) data message, the payload the Flutter app turns
// into its native incoming-call screen.
package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

const (
	fcmScope    = "https://www.googleapis.com/auth/firebase.messaging"
	sendTimeout = 5 * time.Second
	callTTL     = "30s"
)

// Platforms the app registers; ios_voip (APNs PushKit) has no sender yet.
const (
	Android = "android"
	IOS     = "ios"
	IOSVoIP = "ios_voip"
)

type Token struct {
	Value    string
	Platform string
}

// Tokens are the devices registered for an extension.
type Tokens interface {
	ForExtension(ctx context.Context, ext string) ([]Token, error)
	Remove(ctx context.Context, token string) error
}

// IncomingCall is what the app shows before the call reaches it over SIP.
type IncomingCall struct {
	CallID   string
	From     string
	FromName string
	To       string
}

type FCM struct {
	client   *http.Client
	endpoint string
	tokens   Tokens
	log      *slog.Logger
}

// NewFCM signs requests with the Google service account in credentialsJSON
// (the Firebase project's key file).
func NewFCM(ctx context.Context, credentialsJSON []byte, tokens Tokens, log *slog.Logger) (*FCM, error) {
	creds, err := google.CredentialsFromJSON(ctx, credentialsJSON, fcmScope)
	if err != nil {
		return nil, fmt.Errorf("push: service account: %w", err)
	}
	if creds.ProjectID == "" {
		return nil, errors.New("push: service account has no project_id")
	}
	return &FCM{
		client:   &http.Client{Transport: &oauth2.Transport{Source: creds.TokenSource}, Timeout: sendTimeout},
		endpoint: "https://fcm.googleapis.com/v1/projects/" + creds.ProjectID + "/messages:send",
		tokens:   tokens,
		log:      log.With("component", "push"),
	}, nil
}

// IncomingCall pushes to every device of ext, reporting how many accepted
// it. Tokens FCM no longer knows are removed.
func (f *FCM) IncomingCall(ctx context.Context, ext string, c IncomingCall) (int, error) {
	tokens, err := f.tokens.ForExtension(ctx, ext)
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, t := range tokens {
		if t.Platform == IOSVoIP {
			continue
		}
		err := f.send(ctx, t.Value, c)
		switch {
		case err == nil:
			sent++
		case errors.Is(err, errUnregistered):
			f.log.Info("removing stale push token", "ext", ext, "platform", t.Platform)
			if err := f.tokens.Remove(ctx, t.Value); err != nil {
				f.log.Warn("push token not removed", "ext", ext, "err", err)
			}
		default:
			f.log.Warn("push failed", "ext", ext, "platform", t.Platform, "err", err)
		}
	}
	return sent, nil
}

var errUnregistered = errors.New("push: token not registered")

type message struct {
	Message struct {
		Token   string            `json:"token"`
		Data    map[string]string `json:"data"`
		Android struct {
			Priority string `json:"priority"`
			TTL      string `json:"ttl"`
		} `json:"android"`
		APNS struct {
			Headers map[string]string `json:"headers"`
			Payload struct {
				APS struct {
					ContentAvailable int `json:"content-available"`
				} `json:"aps"`
			} `json:"payload"`
		} `json:"apns"`
	} `json:"message"`
}

func (f *FCM) send(ctx context.Context, token string, c IncomingCall) error {
	var m message
	m.Message.Token = token
	m.Message.Data = map[string]string{"type": "incoming_call", "callId": c.CallID, "from": c.From, "fromName": c.FromName, "to": c.To}
	m.Message.Android.Priority = "HIGH"
	m.Message.Android.TTL = callTTL
	m.Message.APNS.Headers = map[string]string{"apns-priority": "10", "apns-push-type": "background"}
	m.Message.APNS.Payload.APS.ContentAvailable = 1
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := f.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK {
		return nil
	}
	detail, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
	if res.StatusCode == http.StatusNotFound || strings.Contains(string(detail), "UNREGISTERED") {
		return errUnregistered
	}
	return fmt.Errorf("fcm HTTP %d: %s", res.StatusCode, bytes.TrimSpace(detail))
}
