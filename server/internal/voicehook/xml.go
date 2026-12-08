package voicehook

import (
	"encoding/xml"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

const xmlHeader = `<?xml version="1.0" encoding="UTF-8"?>`

// Dialect writes a cloud trunk's call-control XML: Twilio's TwiML or
// Plivo's XML.
type Dialect interface {
	// Stream connects the call to a two-way media stream at wsURL carrying
	// params, holding the call until the stream ends.
	Stream(wsURL string, params map[string]string) string
	Reject() string
	Forward(target, callerID string) string
	Voicemail(greeting string, maxSeconds int, callbackURL string) string
}

func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// TwiML is Twilio's dialect. Twilio stream URLs take no query string, so
// stream parameters travel as <Parameter> elements.
type TwiML struct{}

func (TwiML) Stream(wsURL string, params map[string]string) string {
	var b strings.Builder
	b.WriteString(xmlHeader + `<Response><Connect><Stream url="` + esc(wsURL) + `">`)
	for _, k := range sortedKeys(params) {
		b.WriteString(`<Parameter name="` + esc(k) + `" value="` + esc(params[k]) + `"/>`)
	}
	b.WriteString(`</Stream></Connect></Response>`)
	return b.String()
}

func (TwiML) Reject() string {
	return xmlHeader + `<Response><Reject reason="rejected"/></Response>`
}

func (TwiML) Forward(target, callerID string) string {
	cid := ""
	if callerID != "" {
		cid = ` callerId="` + esc(callerID) + `"`
	}
	return xmlHeader + `<Response><Dial answerOnBridge="true"` + cid + `>` + esc(target) + `</Dial></Response>`
}

func (TwiML) Voicemail(greeting string, maxSeconds int, callbackURL string) string {
	return xmlHeader + `<Response><Say>` + esc(greeting) + `</Say>` +
		`<Record maxLength="` + strconv.Itoa(maxSeconds) + `" playBeep="true" trim="trim-silence"` +
		` recordingStatusCallback="` + esc(callbackURL) + `" recordingStatusCallbackEvent="completed"/>` +
		`<Hangup/></Response>`
}

// PlivoXML is Plivo's dialect. Plivo streams have no custom parameters, so
// they ride on the stream URL's query.
type PlivoXML struct{}

func (PlivoXML) Stream(wsURL string, params map[string]string) string {
	u, err := url.Parse(wsURL)
	if err == nil {
		q := u.Query()
		for k, v := range params {
			q.Set(k, v)
		}
		q.Set("provider", "plivo")
		u.RawQuery = q.Encode()
		wsURL = u.String()
	}
	return xmlHeader + `<Response><Stream bidirectional="true" audioTrack="inbound" keepCallAlive="true"` +
		` contentType="audio/x-mulaw;rate=8000">` + esc(wsURL) + `</Stream></Response>`
}

func (PlivoXML) Reject() string {
	return xmlHeader + `<Response><Hangup reason="rejected"/></Response>`
}

func (PlivoXML) Forward(target, callerID string) string {
	cid := ""
	if callerID != "" {
		cid = ` callerId="` + esc(callerID) + `"`
	}
	return xmlHeader + `<Response><Dial` + cid + `><Number>` + esc(target) + `</Number></Dial></Response>`
}

func (PlivoXML) Voicemail(greeting string, maxSeconds int, callbackURL string) string {
	return xmlHeader + `<Response><Speak>` + esc(greeting) + `</Speak>` +
		`<Record maxLength="` + strconv.Itoa(maxSeconds) + `" playBeep="true" action="` + esc(callbackURL) + `"` +
		` method="POST" fileFormat="wav" recordSession="false" redirect="false"/>` +
		`<Hangup/></Response>`
}
