package cloudtrunk

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	vonageVoiceAPI = "https://api.nexmo.com/v1/calls"
	vonageSMSAPI   = "https://rest.nexmo.com/sms/json"
	vonageJWTLife  = time.Minute
)

// Vonage uses the Voice API, signed with the application's private key, and
// the SMS API, signed with the account key and secret.
type Vonage struct {
	ApplicationID string
	PrivateKey    *rsa.PrivateKey
	APIKey        string
	APISecret     string
	Sip           SIP
	voiceURL      string
	smsURL        string
	client        *http.Client
}

// NewVonage parses the application's PEM private key, which env files often
// carry with literal \n sequences.
func NewVonage(appID, privateKeyPEM, apiKey, apiSecret string, sip SIP) (*Vonage, error) {
	v := &Vonage{ApplicationID: appID, APIKey: apiKey, APISecret: apiSecret, Sip: sip,
		voiceURL: vonageVoiceAPI, smsURL: vonageSMSAPI, client: client}
	if privateKeyPEM != "" {
		key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(strings.ReplaceAll(privateKeyPEM, `\n`, "\n")))
		if err != nil {
			return nil, fmt.Errorf("vonage private key: %w", err)
		}
		v.PrivateKey = key
	}
	return v, nil
}

func (v *Vonage) Name() string { return "vonage" }
func (v *Vonage) SIP() SIP     { return v.Sip }

func (v *Vonage) token() (string, error) {
	if v.ApplicationID == "" || v.PrivateKey == nil {
		return "", fmt.Errorf("vonage: application id and private key: %w", ErrMissing)
	}
	jti := make([]byte, 16)
	_, _ = rand.Read(jti)
	now := time.Now()
	return jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"application_id": v.ApplicationID,
		"iat":            now.Unix(),
		"exp":            now.Add(vonageJWTLife).Unix(),
		"jti":            hex.EncodeToString(jti),
	}).SignedString(v.PrivateKey)
}

func (v *Vonage) voice(ctx context.Context, method, url string, body, out any) error {
	tok, err := v.token()
	if err != nil {
		return err
	}
	r, err := jsonBody(body)
	if err != nil {
		return err
	}
	h := http.Header{"Authorization": {"Bearer " + tok}, "Content-Type": {"application/json"}}
	return call(ctx, v.client, "vonage", method, url, h, r, out, func(m map[string]any) string { return str(m, "title") })
}

func (v *Vonage) Originate(ctx context.Context, c Call) (Result, error) {
	if c.From == "" {
		return Result{}, fmt.Errorf("vonage: from: %w", ErrMissing)
	}
	body := map[string]any{
		"to":   []map[string]string{{"type": "phone", "number": strings.TrimPrefix(c.To, "+")}},
		"from": map[string]string{"type": "phone", "number": strings.TrimPrefix(c.From, "+")},
	}
	switch {
	case c.AnswerURL != "":
		body["answer_url"] = []string{c.AnswerURL}
	case c.Instructions != "":
		var ncco []any
		if err := json.Unmarshal([]byte(c.Instructions), &ncco); err != nil {
			return Result{}, fmt.Errorf("vonage: instructions must be an NCCO array: %w", err)
		}
		body["ncco"] = ncco
	default:
		return Result{}, fmt.Errorf("vonage: answer URL or NCCO: %w", ErrMissing)
	}
	var out struct{ UUID, Status string }
	if err := v.voice(ctx, http.MethodPost, v.voiceURL, body, &out); err != nil {
		return Result{}, err
	}
	return Result{ID: out.UUID, Status: first(out.Status, "started")}, nil
}

func (v *Vonage) SendSMS(ctx context.Context, to, from, text string) (Result, error) {
	if v.APIKey == "" || v.APISecret == "" {
		return Result{}, fmt.Errorf("vonage: api key and secret: %w", ErrMissing)
	}
	if from == "" {
		return Result{}, fmt.Errorf("vonage: from: %w", ErrMissing)
	}
	form := url.Values{"api_key": {v.APIKey}, "api_secret": {v.APISecret}, "from": {from}, "to": {strings.TrimPrefix(to, "+")}, "text": {text}}
	var out struct {
		Messages []struct {
			Status    string `json:"status"`
			MessageID string `json:"message-id"`
			ErrorText string `json:"error-text"`
		} `json:"messages"`
	}
	h := http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}
	if err := call(ctx, v.client, "vonage", http.MethodPost, v.smsURL, h, strings.NewReader(form.Encode()), &out, nil); err != nil {
		return Result{}, err
	}
	if len(out.Messages) == 0 || out.Messages[0].Status != "0" {
		msg := "no message sent"
		if len(out.Messages) > 0 {
			msg = out.Messages[0].ErrorText
		}
		return Result{}, &APIError{Provider: "vonage", Status: http.StatusOK, Message: msg}
	}
	return Result{ID: out.Messages[0].MessageID, Status: "sent"}, nil
}

// StartStream moves a live call onto an NCCO that connects it to wsURL.
func (v *Vonage) StartStream(ctx context.Context, callID string, s Stream) (Result, error) {
	ct := s.ContentType
	if ct == "" {
		ct = "audio/l16;rate=16000"
	}
	endpoint := map[string]any{"type": "websocket", "uri": s.WSURL, "content-type": ct}
	if len(s.Parameters) > 0 {
		endpoint["headers"] = s.Parameters
	}
	body := map[string]any{"action": "transfer", "destination": map[string]any{
		"type": "ncco", "ncco": []any{map[string]any{"action": "connect", "endpoint": []any{endpoint}}},
	}}
	if err := v.voice(ctx, http.MethodPut, v.voiceURL+"/"+url.PathEscape(callID), body, nil); err != nil {
		return Result{}, err
	}
	return Result{ID: callID, Status: "transferred"}, nil
}
