package sdp

import "strings"

// staticPayloadNames are the RTP/AVP static payload types (RFC 3551 §6) that
// may appear without an a=rtpmap line.
var staticPayloadNames = map[string]string{
	"0": "PCMU", "3": "GSM", "4": "G723", "5": "DVI4", "6": "DVI4",
	"7": "LPC", "8": "PCMA", "9": "G722", "10": "L16", "11": "L16",
	"12": "QCELP", "13": "CN", "15": "G728", "18": "G729",
}

// PreferCodecs reorders the payload formats of every audio stream so the
// named codecs (case-insensitive encoding names, e.g. "PCMU", "opus") come
// first, in the given order; the rest keep their relative order. In an offer
// the format order expresses preference (RFC 3264 §5.1).
func PreferCodecs(s string, codecs []string) string {
	if len(codecs) == 0 {
		return s
	}
	ls, nl := lines(s), newline(s)

	// Map payload type -> encoding name from a=rtpmap (session-wide is fine:
	// payload types are scoped per stream but names rarely conflict).
	names := make(map[string]string)
	for _, l := range ls {
		if rest, ok := strings.CutPrefix(l, "a=rtpmap:"); ok {
			pt, enc, _ := strings.Cut(rest, " ")
			name, _, _ := strings.Cut(enc, "/")
			names[pt] = strings.ToUpper(name)
		}
	}
	nameOf := func(pt string) string {
		if n, ok := names[pt]; ok {
			return n
		}
		return staticPayloadNames[pt]
	}

	for i, l := range ls {
		if !strings.HasPrefix(l, "m=audio ") {
			continue
		}
		f := strings.Fields(l)
		if len(f) <= 4 {
			continue // m=<media> <port> <proto> <fmt>...
		}
		formats := f[3:]
		ordered := make([]string, 0, len(formats))
		used := make([]bool, len(formats))
		for _, want := range codecs {
			for j, pt := range formats {
				if !used[j] && strings.EqualFold(nameOf(pt), want) {
					ordered = append(ordered, pt)
					used[j] = true
				}
			}
		}
		for j, pt := range formats {
			if !used[j] {
				ordered = append(ordered, pt)
			}
		}
		ls[i] = strings.Join(append(f[:3:3], ordered...), " ")
	}
	return join(ls, nl, s)
}
