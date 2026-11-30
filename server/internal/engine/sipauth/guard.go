package sipauth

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
	// Bans holds offense counts and bans; nil keeps them in this process.
	// NewCacheBans shares them with other engines and the Node SIP server.
	Bans BanStore
}

// Guard rate-limits SIP requests per source IP and bans IPs that keep
// misbehaving (unknown users, failed authentication, floods), optionally
// running a firewall command with {ip} substituted. Rate windows are per
// process; offenses and bans live in the BanStore.
type Guard struct {
	cfg  GuardConfig
	bans BanStore
	log  *slog.Logger

	mu    sync.Mutex
	rates map[string]*window
	swept time.Time
}

type window struct {
	count   int
	resetAt time.Time
}

func NewGuard(cfg GuardConfig, log *slog.Logger) *Guard {
	bans := cfg.Bans
	if bans == nil {
		bans = NewMemoryBans()
	}
	return &Guard{cfg: cfg, bans: bans, log: log, rates: map[string]*window{}}
}

func (g *Guard) trusted(ip string) bool { return slices.Contains(g.cfg.TrustedIPs, ip) }

func (g *Guard) Banned(ip string) bool {
	banned, _ := g.bans.Banned(context.Background(), ip)
	return banned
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
	ctx := context.Background()
	n, _ := g.bans.Offense(ctx, ip, g.cfg.BanWindow)
	if n < int64(g.cfg.BanAfter) {
		return
	}
	_ = g.bans.Ban(ctx, ip, g.cfg.BanDuration)
	g.log.Warn("sip abuse: banning ip", "ip", ip, "offenses", n, "reason", reason, "for", g.cfg.BanDuration)
	g.firewall(ip)
}

// Success clears the IP's offense count (not an active ban), so a real user
// behind a NAT shared with a scanner isn't punished for it.
func (g *Guard) Success(ip string) {
	_ = g.bans.Reset(context.Background(), ip)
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
