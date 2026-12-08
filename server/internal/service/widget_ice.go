package service

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// IceServer is one RTCIceServer entry; URLs is a string or a list.
type IceServer struct {
	URLs       json.RawMessage `json:"urls"`
	Username   string          `json:"username,omitempty"`
	Credential string          `json:"credential,omitempty"`
}

var defaultIceServers = []IceServer{{URLs: json.RawMessage(`"stun:stun.l.google.com:19302"`)}}

// parseIceServers reads PUBLIC_ICE_SERVERS, falling back to public STUN when
// it is unset or malformed.
func parseIceServers(raw string) []IceServer {
	var servers []IceServer
	if strings.TrimSpace(raw) == "" || json.Unmarshal([]byte(raw), &servers) != nil || len(servers) == 0 {
		return defaultIceServers
	}
	return servers
}

// iceServers hands the browser its ICE servers. With a TURN secret, each TURN
// entry gets a credential minted for this request (coturn use-auth-secret:
// username is the expiry, credential is base64 HMAC-SHA1 of it).
func iceServers(servers []IceServer, secret string, ttl time.Duration, now time.Time) []IceServer {
	if secret == "" {
		return servers
	}
	user := strconv.FormatInt(now.Add(max(ttl, time.Second)).Unix(), 10)
	mac := hmac.New(sha1.New, []byte(secret))
	mac.Write([]byte(user))
	cred := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	out := make([]IceServer, len(servers))
	for i, s := range servers {
		if isTurn(s.URLs) {
			s.Username, s.Credential = user, cred
		}
		out[i] = s
	}
	return out
}

func isTurn(urls json.RawMessage) bool {
	var list []string
	var one string
	if json.Unmarshal(urls, &one) == nil {
		list = []string{one}
	} else if json.Unmarshal(urls, &list) != nil {
		return false
	}
	for _, u := range list {
		u = strings.ToLower(u)
		if strings.HasPrefix(u, "turn:") || strings.HasPrefix(u, "turns:") {
			return true
		}
	}
	return false
}
