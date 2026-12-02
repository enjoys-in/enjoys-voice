package drachtio

import (
	"fmt"
	"sort"
	"strings"

	"github.com/emiago/sipgo/sip"
)

// Helpers over sipgo's sip.Message. drachtio-server builds the full message
// on the wire, so messages the application creates are intentionally partial
// (no Via, Max-Forwards, tags, ...): only what we put in is sent, and drachtio
// fills in the rest.

// parseMessage parses a raw SIP message received from drachtio-server.
func parseMessage(raw string) (sip.Message, error) {
	return sip.ParseMessage([]byte(raw))
}

// headerValue returns the value of a header; multiple occurrences are joined
// with "," (equivalent to a single comma-separated header, RFC 3261 §7.3.1).
func headerValue(m sip.Message, name string) string {
	hs := m.GetHeaders(name)
	switch len(hs) {
	case 0:
		return ""
	case 1:
		return hs[0].Value()
	}
	vals := make([]string, len(hs))
	for i, h := range hs {
		vals[i] = h.Value()
	}
	return strings.Join(vals, ",")
}

// allHeaders returns every header of a request or response, in order.
func allHeaders(m sip.Message) []sip.Header {
	switch msg := m.(type) {
	case *sip.Request:
		return msg.Headers()
	case *sip.Response:
		return msg.Headers()
	}
	return nil
}

// hasHeader reports whether a header is present.
func hasHeader(m sip.Message, name string) bool {
	return len(m.GetHeaders(name)) > 0
}

// removeHeader removes every occurrence of a header (sipgo's RemoveHeader
// matches the exact name and removes a single entry).
func removeHeader(m sip.Message, name string) {
	for _, h := range m.GetHeaders(name) {
		switch msg := m.(type) {
		case *sip.Request:
			msg.RemoveHeader(h.Name())
		case *sip.Response:
			msg.RemoveHeader(h.Name())
		}
	}
}

// setHeader replaces a header with a single value.
func setHeader(m sip.Message, name, value string) {
	removeHeader(m, name)
	m.AppendHeader(sip.NewHeader(name, value))
}

// Headers is a set of SIP headers to put on an outgoing message. Names are
// case-insensitive and a value replaces any existing header of that name.
type Headers map[string]string

// applyTo sets the headers on m in a deterministic (sorted) order.
func (h Headers) applyTo(m sip.Message) {
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		setHeader(m, k, h[k])
	}
}

// Get returns a header value by case-insensitive name.
func (h Headers) Get(name string) (string, bool) {
	for k, v := range h {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return "", false
}

// Del removes a header by case-insensitive name.
func (h Headers) Del(name string) {
	for k := range h {
		if strings.EqualFold(k, name) {
			delete(h, k)
		}
	}
}

// Clone returns a copy that is safe to modify (nil stays usable).
func (h Headers) Clone() Headers {
	out := make(Headers, len(h))
	for k, v := range h {
		out[k] = v
	}
	return out
}

// copyFrom copies the named headers from m, when present.
func (h Headers) copyFrom(m sip.Message, names ...string) {
	for _, n := range names {
		if v := headerValue(m, n); v != "" {
			h[n] = v
		}
	}
}

// fromTag returns the From tag, or "".
func fromTag(m sip.Message) string {
	if f := m.From(); f != nil {
		t, _ := f.Params.Get("tag")
		return t
	}
	return ""
}

// toTag returns the To tag, or "".
func toTag(m sip.Message) string {
	if t := m.To(); t != nil {
		v, _ := t.Params.Get("tag")
		return v
	}
	return ""
}

// callID returns the Call-ID, or "".
func callID(m sip.Message) string {
	if c := m.CallID(); c != nil {
		return c.Value()
	}
	return ""
}

// firstContactURI returns the URI of the first Contact entry.
func firstContactURI(m sip.Message) (string, error) {
	var c *sip.ContactHeader
	switch msg := m.(type) {
	case *sip.Request:
		c = msg.Contact()
	case *sip.Response:
		c = msg.Contact()
	}
	if c == nil {
		return "", fmt.Errorf("drachtio: message has no Contact header")
	}
	return c.Address.String(), nil
}

// newRequestMessage builds a partial request for drachtio-server to complete.
func newRequestMessage(method, uri string, headers Headers, body string) (*sip.Request, error) {
	var u sip.Uri
	if err := sip.ParseUri(uri, &u); err != nil {
		return nil, fmt.Errorf("drachtio: invalid request-uri %q: %w", uri, err)
	}
	m := sip.NewRequest(sip.RequestMethod(strings.ToUpper(method)), u)
	headers.applyTo(m)
	m.SetBody([]byte(body)) // also sets Content-Length, as drachtio-srf does
	return m, nil
}

// userOf mirrors drachtio-srf's /sips?:(.*?)@/ then split(';')[0]: the user
// part of the first sip/sips URI in a header value.
func userOf(v string) string {
	i := strings.Index(v, "sip:")
	skip := len("sip:")
	if j := strings.Index(v, "sips:"); j >= 0 && (i < 0 || j < i) {
		i, skip = j, len("sips:")
	}
	if i < 0 {
		return ""
	}
	rest := v[i+skip:]
	at := strings.IndexByte(rest, '@')
	if at < 0 {
		return ""
	}
	user, _, _ := strings.Cut(rest[:at], ";")
	return user
}

// displayNameOf returns the quoted display name of a name-addr header value.
func displayNameOf(v string) string {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(v, `"`) {
		return ""
	}
	end := strings.IndexByte(v[1:], '"')
	if end <= 0 {
		return ""
	}
	return v[1 : end+1]
}
