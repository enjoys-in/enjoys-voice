// Package sdp holds the small SDP (RFC 4566 / RFC 8866) helpers needed for
// offer/answer handling (RFC 3264): reading the origin, comparing offers,
// and setting stream direction for hold and 3pcc.
package sdp

import "strings"

// Directions defined by RFC 3264 §5.1.
const (
	SendRecv = "sendrecv"
	SendOnly = "sendonly"
	RecvOnly = "recvonly"
	Inactive = "inactive"
)

// Origin returns the sess-id and sess-version of the o= line.
func Origin(s string) (sessionID, version string, ok bool) {
	for _, line := range lines(s) {
		if strings.HasPrefix(line, "o=") {
			f := strings.Fields(line[2:])
			if len(f) >= 3 {
				return f[1], f[2], true
			}
			return "", "", false
		}
	}
	return "", "", false
}

// RedactOrigin replaces the o= line so two descriptions can be compared
// ignoring the version bump every new offer carries (RFC 3264 §8).
func RedactOrigin(s string) string {
	ls, nl := lines(s), newline(s)
	for i, l := range ls {
		if strings.HasPrefix(l, "o=") {
			ls[i] = "o=REDACTED"
			break
		}
	}
	return join(ls, nl, s)
}

// SetMediaDirection sets the direction of every media stream (RFC 3264 §5.1,
// §8.4) and removes any session-level direction attribute, which would
// otherwise apply to streams without their own.
func SetMediaDirection(s, direction string) string {
	ls, nl := lines(s), newline(s)
	var out []string
	inMedia, wrote := false, false
	flush := func() {
		if inMedia && !wrote {
			out = append(out, "a="+direction)
		}
	}
	for _, l := range ls {
		if strings.HasPrefix(l, "m=") {
			flush()
			inMedia, wrote = true, false
			out = append(out, l)
			continue
		}
		if isDirection(l) {
			if inMedia && !wrote {
				out = append(out, "a="+direction)
				wrote = true
			}
			continue
		}
		out = append(out, l)
	}
	flush()
	return join(out, nl, s)
}

// SetSessionDirection sets a session-level direction and removes the
// session-level one previously present. Media-level attributes are kept.
// drachtio-srf uses this to answer a 3pcc INVITE with a "black hole" recvonly.
func SetSessionDirection(s, direction string) string {
	ls, nl := lines(s), newline(s)
	var out []string
	inSession, inserted := true, false
	for _, l := range ls {
		if strings.HasPrefix(l, "m=") {
			if !inserted {
				out = append(out, "a="+direction)
				inserted = true
			}
			inSession = false
		}
		if inSession && isDirection(l) {
			continue
		}
		out = append(out, l)
	}
	if !inserted {
		out = append(out, "a="+direction)
	}
	return join(out, nl, s)
}

// BlackHoleAnswer builds the answer drachtio-srf sends in the ACK of an
// offerless (3pcc) INVITE: the offer's streams, receive-only, so no media
// flows until the session is renegotiated. Unlike a plain echo it declines
// best-effort SDES keys on RTP/AVP streams: an answerer must never return
// the offerer's keys (RFC 4568 §5.1.2), and FreeSWITCH rejects a=crypto on
// RTP/AVP in an answer (RFC 3711).
func BlackHoleAnswer(offer string) string {
	ls, nl := lines(offer), newline(offer)
	out := make([]string, 0, len(ls))
	secure := false // current media section uses a SAVP profile
	for _, l := range ls {
		if strings.HasPrefix(l, "m=") {
			f := strings.Fields(l)
			secure = len(f) >= 3 && strings.Contains(f[2], "SAVP")
		}
		if !secure && strings.HasPrefix(l, "a=crypto:") {
			continue
		}
		out = append(out, l)
	}
	return SetSessionDirection(join(out, nl, offer), RecvOnly)
}

// HasSecureAudio reports whether an audio stream uses a secure RTP profile
// (RTP/SAVP, RTP/SAVPF, UDP/TLS/RTP/SAVP[F]; RFC 3711, RFC 5763). Answering
// such an offer may need a key exchange (DTLS handshake) with the offerer
// before media flows, which drachtio-fsmrf handles by answering the caller
// before the media endpoint is fully up.
func HasSecureAudio(s string) bool {
	for _, l := range lines(s) {
		if strings.HasPrefix(l, "m=audio ") {
			f := strings.Fields(l)
			if len(f) >= 3 && strings.Contains(f[2], "SAVP") {
				return true
			}
		}
	}
	return false
}

func isDirection(l string) bool {
	switch l {
	case "a=" + SendRecv, "a=" + SendOnly, "a=" + RecvOnly, "a=" + Inactive:
		return true
	}
	return false
}

// lines splits on CRLF or LF, dropping the trailing empty line.
func lines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// newline returns the line ending the description uses (RFC 8866 mandates
// CRLF, but LF-only bodies exist in the wild).
func newline(s string) string {
	if strings.Contains(s, "\r\n") || !strings.Contains(s, "\n") {
		return "\r\n"
	}
	return "\n"
}

func join(ls []string, nl, orig string) string {
	if len(ls) == 0 {
		return orig
	}
	return strings.Join(ls, nl) + nl
}
