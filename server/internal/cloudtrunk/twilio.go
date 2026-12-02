package cloudtrunk

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

const twilioAPI = "https://api.twilio.com/2010-04-01"

// Twilio uses the Programmable Voice and Messaging REST APIs.
type Twilio struct {
	AccountSID string
	AuthToken  string
	Sip        SIP
	base       string
	client     *http.Client
}

func NewTwilio(sid, token string, sip SIP) *Twilio {
	return &Twilio{AccountSID: sid, AuthToken: token, Sip: sip, base: twilioAPI, client: client}
}

func (t *Twilio) Name() string { return "twilio" }
func (t *Twilio) SIP() SIP     { return t.Sip }

func (t *Twilio) post(ctx context.Context, path string, form url.Values, out any) error {
	h := http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}
	req := t.base + "/Accounts/" + url.PathEscape(t.AccountSID) + path
	return call(ctx, t.withAuth(), "twilio", http.MethodPost, req, h, strings.NewReader(form.Encode()), out,
		func(m map[string]any) string { return str(m, "message") })
}

// withAuth returns a client that signs requests with the account's
// credentials.
func (t *Twilio) withAuth() *http.Client {
	c := *t.client
	c.Transport = basicAuth{t.AccountSID, t.AuthToken, c.Transport}
	return &c
}

func (t *Twilio) Originate(ctx context.Context, c Call) (Result, error) {
	if c.From == "" {
		return Result{}, fmt.Errorf("twilio: from: %w", ErrMissing)
	}
	form := url.Values{"To": {c.To}, "From": {c.From}}
	switch {
	case c.AnswerURL != "":
		form.Set("Url", c.AnswerURL)
	case c.Instructions != "":
		form.Set("Twiml", c.Instructions)
	default:
		return Result{}, fmt.Errorf("twilio: answer URL or TwiML: %w", ErrMissing)
	}
	var out struct{ Sid, Status string }
	if err := t.post(ctx, "/Calls.json", form, &out); err != nil {
		return Result{}, err
	}
	return Result{ID: out.Sid, Status: out.Status}, nil
}

func (t *Twilio) SendSMS(ctx context.Context, to, from, text string) (Result, error) {
	if from == "" {
		return Result{}, fmt.Errorf("twilio: from: %w", ErrMissing)
	}
	var out struct{ Sid, Status string }
	if err := t.post(ctx, "/Messages.json", url.Values{"To": {to}, "From": {from}, "Body": {text}}, &out); err != nil {
		return Result{}, err
	}
	return Result{ID: out.Sid, Status: out.Status}, nil
}

// StartStream forks a live call's audio. Streams started this way are one
// way; two-way audio needs <Connect><Stream> when the call is answered.
func (t *Twilio) StartStream(ctx context.Context, callID string, s Stream) (Result, error) {
	if s.Bidirectional {
		return Result{}, fmt.Errorf("twilio: two-way streams start from TwiML: %w", ErrUnsupported)
	}
	form := url.Values{"Url": {s.WSURL}, "Track": {trackOf(s.Track)}}
	if s.Name != "" {
		form.Set("Name", s.Name)
	}
	keys := make([]string, 0, len(s.Parameters))
	for k := range s.Parameters {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, k := range keys {
		n := strconv.Itoa(i + 1)
		form.Set("Parameter"+n+".Name", k)
		form.Set("Parameter"+n+".Value", s.Parameters[k])
	}
	var out struct{ Sid, Status string }
	if err := t.post(ctx, "/Calls/"+url.PathEscape(callID)+"/Streams.json", form, &out); err != nil {
		return Result{}, err
	}
	return Result{ID: out.Sid, Status: out.Status}, nil
}

type basicAuth struct {
	user, pass string
	next       http.RoundTripper
}

func (b basicAuth) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.SetBasicAuth(b.user, b.pass)
	next := b.next
	if next == nil {
		next = http.DefaultTransport
	}
	return next.RoundTrip(r)
}
