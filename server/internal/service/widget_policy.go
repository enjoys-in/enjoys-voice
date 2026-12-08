package service

import (
	"net/netip"
	"net/url"
	"strings"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

// originAllowed fails closed: a key without allowed origins admits no browser.
func originAllowed(allowed []string, origin string) bool {
	if origin == "" {
		return false
	}
	want := normalizeOrigin(origin)
	for _, a := range allowed {
		if normalizeOrigin(a) == want {
			return true
		}
	}
	return false
}

// ipAllowed admits any IP when the key has no IP allow-list.
func ipAllowed(allowed []string, ip string) bool {
	if len(allowed) == 0 {
		return true
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, entry := range allowed {
		if strings.Contains(entry, "/") {
			if p, err := netip.ParsePrefix(entry); err == nil && p.Contains(addr) {
				return true
			}
			continue
		}
		if a, err := netip.ParseAddr(entry); err == nil && a.Unmap() == addr {
			return true
		}
	}
	return false
}

// isLocalRequest reports a loopback client IP or a localhost Origin; it gates
// a key's dev mode, so anything else is remote.
func isLocalRequest(origin, ip string) bool {
	if addr, err := netip.ParseAddr(ip); err == nil && addr.Unmap().IsLoopback() {
		return true
	}
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// normalizeOrigin reduces an origin to lowercase scheme://host[:port].
func normalizeOrigin(origin string) string {
	o := strings.TrimRight(strings.TrimSpace(origin), "/")
	if u, err := url.Parse(o); err == nil && u.Scheme != "" && u.Host != "" {
		return strings.ToLower(u.Scheme + "://" + u.Host)
	}
	return strings.ToLower(o)
}

// widgetRoute is the key's route type; anything unknown is the trunk.
func widgetRoute(k *models.APIKey) string {
	switch k.RouteType {
	case models.RouteTypeIVR, models.RouteTypeExtension:
		return k.RouteType
	}
	return models.RouteTypeTrunk
}
