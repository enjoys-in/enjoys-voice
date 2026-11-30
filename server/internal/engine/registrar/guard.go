package registrar

import (
	"context"
	"log/slog"
	"net/netip"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

type GuardConfig struct {
	RateLimit   int
	RateWindow  time.Duration
	BanAfter    int
	BanWindow   time.Duration
	BanDuration time.Duration
	FirewallCmd string
	TrustedIPs  []string
}

// Guard rate-limits SIP requests per source IP and bans IPs that keep
// misbehaving (unknown users, failed authentication, floods), optionally
// running a firewall command with {ip} substituted.
type Guard struct {
	cfg GuardConfig
	log *slog.Logger

	mu       sync.Mutex
	rates    map[string]*window
	offenses map[string]*offense
	swept    time.Time
}

type window struct {
	count   int
	resetAt time.Time
}

type offense struct {
	count       int
	windowStart time.Time
	lastSeen    time.Time
	bannedUntil time.Time
}

func NewGuard(cfg GuardConfig, log *slog.Logger) *Guard {
	return &Guard{cfg: cfg, log: log, rates: map[string]*window{}, offenses: map[string]*offense{}}
}

func (g *Guard) trusted(ip string) bool { return slices.Contains(g.cfg.TrustedIPs, ip) }

func (g *Guard) Banned(ip string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	o := g.offenses[ip]
	return o != nil && o.bannedUntil.After(time.Now())
}

// Allow counts a request against the IP's rate window.
func (g *Guard) Allow(ip string) bool {
	if g.trusted(ip) {
		return true
	}
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepLocked(now)
	w := g.rates[ip]
	if w == nil || now.After(w.resetAt) {
		g.rates[ip] = &window{count: 1, resetAt: now.Add(g.cfg.RateWindow)}
		return true
	}
	w.count++
	return w.count <= g.cfg.RateLimit
}

func (g *Guard) Offense(ip, reason string) {
	if ip == "" || g.trusted(ip) {
		return
	}
	now := time.Now()
	g.mu.Lock()
	o := g.offenses[ip]
	if o == nil || now.Sub(o.windowStart) > g.cfg.BanWindow {
		prev := time.Time{}
		if o != nil {
			prev = o.bannedUntil
		}
		o = &offense{windowStart: now, bannedUntil: prev}
		g.offenses[ip] = o
	}
	o.count++
	o.lastSeen = now
	ban := o.count >= g.cfg.BanAfter && !o.bannedUntil.After(now)
	if ban {
		o.bannedUntil = now.Add(g.cfg.BanDuration)
	}
	g.mu.Unlock()

	if ban {
		g.log.Warn("sip abuse: banning ip", "ip", ip, "offenses", o.count, "reason", reason, "for", g.cfg.BanDuration)
		g.firewall(ip)
	}
}

func (g *Guard) Success(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if o := g.offenses[ip]; o != nil && !o.bannedUntil.After(time.Now()) {
		delete(g.offenses, ip)
	}
}

func (g *Guard) sweepLocked(now time.Time) {
	if now.Sub(g.swept) < time.Minute {
		return
	}
	g.swept = now
	for ip, w := range g.rates {
		if now.After(w.resetAt) {
			delete(g.rates, ip)
		}
	}
	for ip, o := range g.offenses {
		if !o.bannedUntil.After(now) && now.Sub(o.lastSeen) > g.cfg.BanWindow {
			delete(g.offenses, ip)
		}
	}
}

func (g *Guard) firewall(ip string) {
	if g.cfg.FirewallCmd == "" {
		return
	}
	if _, err := netip.ParseAddr(ip); err != nil {
		g.log.Warn("sip abuse: refusing firewall ban for malformed ip", "ip", ip)
		return
	}
	parts := strings.Fields(g.cfg.FirewallCmd)
	for i, p := range parts {
		if p == "{ip}" {
			parts[i] = ip
		}
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := exec.CommandContext(ctx, parts[0], parts[1:]...).Run(); err != nil {
			g.log.Warn("sip abuse: firewall command failed", "ip", ip, "err", err)
		}
	}()
}
