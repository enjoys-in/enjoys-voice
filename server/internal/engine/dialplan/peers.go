package dialplan

import (
	"strconv"
	"strings"
)

// Peer is an external SIP domain registered users may dial (SIP_PEERS).
type Peer struct {
	Host      string
	Port      int
	Transport string
	Username  string
	Password  string
	Proxy     string
	FromUser  string
	FromHost  string
}

// ParsePeers reads SIP_PEERS: peers separated by ";", each a host followed
// by "|key=value" options, e.g. "sip.example.com|port=5080|transport=tcp".
func ParsePeers(raw string) []Peer {
	var peers []Peer
	for _, entry := range strings.Split(raw, ";") {
		var fields []string
		for _, f := range strings.Split(entry, "|") {
			if f = strings.TrimSpace(f); f != "" {
				fields = append(fields, f)
			}
		}
		if len(fields) == 0 || strings.Contains(fields[0], "=") {
			continue
		}
		peer := Peer{Host: strings.ToLower(fields[0])}
		for _, f := range fields[1:] {
			key, value, ok := strings.Cut(f, "=")
			key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
			if !ok || value == "" {
				continue
			}
			switch key {
			case "port":
				if n, err := strconv.Atoi(value); err == nil && n > 0 && n < 65536 {
					peer.Port = n
				}
			case "transport":
				if value == "udp" || value == "tcp" || value == "tls" {
					peer.Transport = value
				}
			case "user", "username":
				peer.Username = value
			case "pass", "password":
				peer.Password = value
			case "proxy":
				peer.Proxy = value
			case "fromuser":
				peer.FromUser = value
			case "fromhost":
				peer.FromHost = value
			}
		}
		peers = append(peers, peer)
	}
	return peers
}
