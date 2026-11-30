// Package esl is a FreeSWITCH Event Socket Library client, covering both
// inbound connections (we dial FreeSWITCH, mod_event_socket) and outbound
// ones (the dialplan "socket" application dials us, one per channel).
//
// Each connection runs exactly one reader goroutine and keeps no per-event
// channels, so thousands of concurrent channel connections stay cheap.
package esl

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
)

// Content types sent by mod_event_socket.
const (
	ctAuthRequest      = "auth/request"
	ctCommandReply     = "command/reply"
	ctAPIResponse      = "api/response"
	ctEventPlain       = "text/event-plain"
	ctEventJSON        = "text/event-json"
	ctDisconnectNotice = "text/disconnect-notice"
	ctRudeRejection    = "text/rude-rejection"
)

// Event is an ESL message: a reply, an API response or a FreeSWITCH event.
type Event struct {
	Headers map[string]string
	Body    string
}

// Get returns a header ("" if absent).
func (e *Event) Get(name string) string {
	if e == nil {
		return ""
	}
	return e.Headers[name]
}

// Name is the Event-Name header (e.g. CHANNEL_EXECUTE_COMPLETE).
func (e *Event) Name() string { return e.Get("Event-Name") }

// UniqueID is the channel UUID the event concerns.
func (e *Event) UniqueID() string { return e.Get("Unique-ID") }

// Variable returns a channel variable (the "variable_" prefixed header).
func (e *Event) Variable(name string) string { return e.Get("variable_" + name) }

// ReplyOK reports whether a command reply starts with "+OK".
func (e *Event) ReplyOK() bool { return strings.HasPrefix(e.Get("Reply-Text"), "+OK") }

// readMessage reads one ESL message: "Name: value" lines, a blank line, and
// Content-Length bytes of body.
func readMessage(r *bufio.Reader) (*Event, error) {
	headers := make(map[string]string, 4)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if len(headers) == 0 {
				continue // tolerate stray blank lines between messages
			}
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("esl: malformed header line %q", line)
		}
		headers[name] = decode(strings.TrimSpace(value))
	}
	ev := &Event{Headers: headers}
	if cl := headers["Content-Length"]; cl != "" {
		n, err := strconv.Atoi(cl)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("esl: bad Content-Length %q", cl)
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		ev.Body = string(buf)
	}
	return ev, nil
}

// parseEventBody turns the body of a text/event-* message into the event.
func parseEventBody(contentType, body string) (*Event, error) {
	switch contentType {
	case ctEventJSON:
		var raw map[string]any
		if err := json.Unmarshal([]byte(body), &raw); err != nil {
			return nil, fmt.Errorf("esl: bad JSON event: %w", err)
		}
		ev := &Event{Headers: make(map[string]string, len(raw))}
		for k, v := range raw {
			s, ok := v.(string)
			if !ok {
				s = fmt.Sprint(v)
			}
			if k == "_body" {
				ev.Body = s
				continue
			}
			ev.Headers[k] = s
		}
		return ev, nil
	case ctEventPlain:
		r := bufio.NewReader(strings.NewReader(body))
		return readMessage(r)
	}
	return nil, fmt.Errorf("esl: unsupported event content type %q", contentType)
}

// decode undoes the URL encoding FreeSWITCH applies to header values.
func decode(v string) string {
	if !strings.Contains(v, "%") {
		return v
	}
	if d, err := url.PathUnescape(v); err == nil {
		return d
	}
	return v
}
