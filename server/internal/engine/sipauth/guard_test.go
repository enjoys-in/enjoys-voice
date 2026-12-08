package sipauth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeCache is an in-memory cache.Cache with Valkey's expiry semantics
// (IncrBy sets the TTL only when the key is created).
type fakeCache struct {
	mu   sync.Mutex
	data map[string]entry
	err  error
	hits int
}

type entry struct {
	value     string
	n         int64
	expiresAt time.Time
}

func newFakeCache() *fakeCache { return &fakeCache{data: map[string]entry{}} }

func (f *fakeCache) live(key string) (entry, bool) {
	e, ok := f.data[key]
	if ok && !e.expiresAt.IsZero() && !e.expiresAt.After(time.Now()) {
		delete(f.data, key)
		return entry{}, false
	}
	return e, ok
}

func (f *fakeCache) Get(_ context.Context, key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits++
	if f.err != nil {
		return "", f.err
	}
	e, _ := f.live(key)
	return e.value, nil
}

func (f *fakeCache) Set(_ context.Context, key, value string, ttl time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits++
	if f.err != nil {
		return f.err
	}
	f.data[key] = entry{value: value, expiresAt: time.Now().Add(ttl)}
	return nil
}

func (f *fakeCache) Del(_ context.Context, keys ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits++
	if f.err != nil {
		return f.err
	}
	for _, k := range keys {
		delete(f.data, k)
	}
	return nil
}

func (f *fakeCache) Exists(_ context.Context, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits++
	if f.err != nil {
		return false, f.err
	}
	_, ok := f.live(key)
	return ok, nil
}

func (f *fakeCache) IncrBy(_ context.Context, key string, delta int64, ttl time.Duration) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits++
	if f.err != nil {
		return 0, f.err
	}
	e, ok := f.live(key)
	if !ok {
		e = entry{expiresAt: time.Now().Add(ttl)}
	}
	e.n += delta
	f.data[key] = e
	return e.n, nil
}

func guardCfg(bans BanStore) GuardConfig {
	return GuardConfig{RateLimit: 100, RateWindow: time.Minute, BanAfter: 3, BanWindow: time.Minute, BanDuration: time.Hour, TrustedIPs: []string{"192.0.2.1"}, Bans: bans}
}

func TestGuardBansAfterThreshold(t *testing.T) {
	g := NewGuard(guardCfg(nil), quiet)
	g.Offense("203.0.113.9", "unknown_register")
	g.Offense("203.0.113.9", "unknown_register")
	if g.Banned("203.0.113.9") {
		t.Fatal("banned too early")
	}
	g.Offense("203.0.113.9", "unknown_register")
	if !g.Banned("203.0.113.9") || g.Banned("203.0.113.10") {
		t.Fatal("ban should apply to the offending ip only")
	}
}

func TestGuardSuccessClearsCountButNotBan(t *testing.T) {
	g := NewGuard(guardCfg(nil), quiet)
	g.Offense("203.0.113.9", "x")
	g.Offense("203.0.113.9", "x")
	g.Success("203.0.113.9")
	g.Offense("203.0.113.9", "x")
	if g.Banned("203.0.113.9") {
		t.Fatal("success should have cleared the count")
	}
	for range 3 {
		g.Offense("198.51.100.1", "x")
	}
	g.Success("198.51.100.1")
	if !g.Banned("198.51.100.1") {
		t.Fatal("success must not lift an active ban")
	}
}

func TestGuardNeverBansTrusted(t *testing.T) {
	g := NewGuard(guardCfg(nil), quiet)
	for range 5 {
		g.Offense("192.0.2.1", "invite_flood")
	}
	if g.Banned("192.0.2.1") {
		t.Fatal("trusted ip was banned")
	}
}

func TestCacheBansSharedAcrossGuardsWithNodeKeys(t *testing.T) {
	c := newFakeCache()
	a := NewGuard(guardCfg(NewCacheBans(c, quiet)), quiet)
	b := NewGuard(guardCfg(NewCacheBans(c, quiet)), quiet)
	a.Offense("203.0.113.9", "register_auth")
	b.Offense("203.0.113.9", "register_auth")
	if e, _ := c.live("sip:abuse:fail:203.0.113.9"); e.n != 2 {
		t.Fatalf("shared count = %d, want 2", e.n)
	}
	a.Offense("203.0.113.9", "register_auth")
	if !b.Banned("203.0.113.9") {
		t.Fatal("ban not shared")
	}
	if _, ok := c.live("sip:abuse:lock:203.0.113.9"); !ok {
		t.Fatal("missing sip:abuse:lock key")
	}
	if _, ok := c.live("sip:abuse:fail:203.0.113.9"); ok {
		t.Fatal("fail key should be cleared on ban")
	}
}

func TestCacheBansFallBackToMemoryAndPauseRetries(t *testing.T) {
	c := newFakeCache()
	c.err = errors.New("connection refused")
	g := NewGuard(guardCfg(NewCacheBans(c, quiet)), quiet)
	for range 3 {
		g.Offense("203.0.113.9", "x")
	}
	if !g.Banned("203.0.113.9") {
		t.Fatal("memory fallback should still ban")
	}
	if c.hits != 1 {
		t.Fatalf("valkey tried %d times, want 1 before the retry pause", c.hits)
	}
}
