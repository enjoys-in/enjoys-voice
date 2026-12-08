// Package dialplan classifies a dialled number into a route, matching the
// Node engine's DialPlanService.
package dialplan

import (
	"regexp"
	"strings"
)

type Type string

const (
	Internal   Type = "internal"
	External   Type = "external"
	IVR        Type = "ivr"
	Emergency  Type = "emergency"
	Conference Type = "conference"
	Queue      Type = "queue"
	SipURI     Type = "sip_uri"
	// Voicemail is never dialled; routing rules send calls to a mailbox.
	Voicemail Type = "voicemail"
	// Teams joins a Microsoft Teams meeting; the INVITE carries its id.
	Teams Type = "teams"
	// RingGroup is a number that rings several phones.
	RingGroup Type = "ring_group"
	// Park parks the call (Target "" for the first free slot, else that
	// slot) when transferred there; dialling a slot picks its call up.
	Park Type = "park"
)

type Route struct {
	Type       Type
	Target     string
	Original   string
	Normalized string
}

var (
	internalPattern   = regexp.MustCompile(`^\d{4,7}$`)
	externalPattern   = regexp.MustCompile(`^\+?\d{7,15}$`)
	conferencePattern = regexp.MustCompile(`(?i)^conf([a-z0-9]{3,32})$`)
	queuePattern      = regexp.MustCompile(`(?i)^queue([a-z0-9]{2,32})$`)
	ivrPattern        = regexp.MustCompile(`^(5000|18\d{8}|1800\d+|800\d+|888\d+|877\d+|866\d+|855\d+|844\d+|833\d+)$`)
	separators        = strings.NewReplacer(" ", "", "\t", "", "-", "", "(", "", ")", "")
)

type Plan struct {
	emergency map[string]bool
	peers     map[string]Peer
	parkLot   int
	parkSlots int
}

// WithPark makes lot and the slots after it park numbers.
func (p *Plan) WithPark(lot, slots int) *Plan {
	if lot > 0 && slots > 0 {
		p.parkLot, p.parkSlots = lot, slots
	}
	return p
}

// ParkSlot reports whether n is the park lot ("" slot) or one of its slots.
func (p *Plan) ParkSlot(n string) (slot string, ok bool) {
	if p.parkLot == 0 || n == "" || len(n) > 7 {
		return "", false
	}
	v := 0
	for _, c := range n {
		if c < '0' || c > '9' {
			return "", false
		}
		v = v*10 + int(c-'0')
	}
	switch {
	case v == p.parkLot && n[0] != '0':
		return "", true
	case v > p.parkLot && v <= p.parkLot+p.parkSlots && n[0] != '0':
		return n, true
	}
	return "", false
}

func New(emergencyNumbers []string, peers []Peer) *Plan {
	p := &Plan{emergency: make(map[string]bool, len(emergencyNumbers)), peers: make(map[string]Peer, len(peers))}
	for _, n := range emergencyNumbers {
		p.emergency[n] = true
	}
	for _, peer := range peers {
		p.peers[peer.Host] = peer
	}
	return p
}

// Resolve classifies a dialled number.
func (p *Plan) Resolve(dialed string) Route {
	n := separators.Replace(dialed)
	route := func(t Type, target, normalized string) Route {
		return Route{Type: t, Target: target, Original: dialed, Normalized: normalized}
	}
	switch {
	case p.emergency[n]:
		return route(Emergency, n, n)
	case p.isPark(n):
		slot, _ := p.ParkSlot(n)
		return route(Park, slot, "park-"+n)
	case conferencePattern.MatchString(n):
		room := strings.ToLower(n[len("conf"):])
		return route(Conference, room, "conf-"+room)
	case queuePattern.MatchString(n):
		queue := strings.ToLower(n[len("queue"):])
		return route(Queue, queue, "queue-"+queue)
	case ivrPattern.MatchString(n):
		return route(IVR, n, n)
	case internalPattern.MatchString(n):
		return route(Internal, n, n)
	case externalPattern.MatchString(n):
		e164 := NormalizeE164(n)
		return route(External, e164, e164)
	}
	return route(Internal, n, n)
}

func (p *Plan) isPark(n string) bool {
	_, ok := p.ParkSlot(n)
	return ok
}

// ResolvePeer routes a request-URI whose host is an approved SIP peer.
func (p *Plan) ResolvePeer(user, host, uri string) (Route, bool) {
	host = strings.ToLower(host)
	if _, ok := p.peers[host]; !ok || host == "" {
		return Route{}, false
	}
	target := host
	if user = strings.TrimSpace(user); user != "" {
		target = user + "@" + host
	}
	return Route{Type: SipURI, Target: target, Original: uri, Normalized: "sip:" + target}, true
}

func (p *Plan) Peer(host string) (Peer, bool) {
	peer, ok := p.peers[strings.ToLower(host)]
	return peer, ok
}

// NormalizeE164 turns a dialled external number into E.164, assuming India
// for 10-digit mobile numbers starting 6-9 and North America for other
// 10-digit numbers.
func NormalizeE164(number string) string {
	var b strings.Builder
	for _, r := range number {
		if r == '+' || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	n := b.String()
	if strings.HasPrefix(n, "+") {
		return n
	}
	if len(n) == 10 {
		if n[0] >= '6' && n[0] <= '9' {
			return "+91" + n
		}
		return "+1" + n
	}
	return "+" + n
}
