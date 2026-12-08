package sipauth

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
)

// BanStore keeps per-IP offense counts and bans. The Valkey store shares them
// with every engine instance and with the Node SIP server.
type BanStore interface {
	// Offense counts one more offense; the count expires window after the first.
	Offense(ctx context.Context, ip string, window time.Duration) (int64, error)
	Ban(ctx context.Context, ip string, d time.Duration) error
	Banned(ctx context.Context, ip string) (bool, error)
	// Reset forgets the IP's offenses (not an active ban).
	Reset(ctx context.Context, ip string) error
}

// AbuseKeyPrefix is shared with the Node SIP server: sip:abuse:fail:<ip> holds
// the offense count, sip:abuse:lock:<ip> marks a ban.
const AbuseKeyPrefix = "sip:abuse"

const (
	storeTimeout = 1500 * time.Millisecond
	retryAfter   = 30 * time.Second
	sweepEvery   = time.Minute
)

type memoryBans struct {
	mu     sync.Mutex
	counts map[string]*countWindow
	bans   map[string]time.Time
	swept  time.Time
}

type countWindow struct {
	n         int64
	expiresAt time.Time
}

// NewMemoryBans keeps offenses and bans in this process only.
func NewMemoryBans() BanStore {
	return &memoryBans{counts: map[string]*countWindow{}, bans: map[string]time.Time{}}
}

func (m *memoryBans) Offense(_ context.Context, ip string, window time.Duration) (int64, error) {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked(now)
	c := m.counts[ip]
	if c == nil || !c.expiresAt.After(now) {
		c = &countWindow{expiresAt: now.Add(window)}
		m.counts[ip] = c
	}
	c.n++
	return c.n, nil
}

func (m *memoryBans) Ban(_ context.Context, ip string, d time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.counts, ip)
	m.bans[ip] = time.Now().Add(d)
	return nil
}

func (m *memoryBans) Banned(_ context.Context, ip string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bans[ip].After(time.Now()), nil
}

func (m *memoryBans) Reset(_ context.Context, ip string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.counts, ip)
	return nil
}

func (m *memoryBans) sweepLocked(now time.Time) {
	if now.Sub(m.swept) < sweepEvery {
		return
	}
	m.swept = now
	for ip, c := range m.counts {
		if !c.expiresAt.After(now) {
			delete(m.counts, ip)
		}
	}
	for ip, until := range m.bans {
		if !until.After(now) {
			delete(m.bans, ip)
		}
	}
}

type cacheBans struct {
	c        cache.Cache
	fallback BanStore
	log      *slog.Logger

	mu               sync.Mutex
	unavailableUntil time.Time
}

// NewCacheBans keeps offenses and bans in Valkey under AbuseKeyPrefix, shared
// with other engines and the Node SIP server. If Valkey errors or is slow it
// uses memory and retries Valkey after a pause, so a check never stalls a
// SIP request.
func NewCacheBans(c cache.Cache, log *slog.Logger) BanStore {
	return &cacheBans{c: c, fallback: NewMemoryBans(), log: log}
}

func failKey(ip string) string { return AbuseKeyPrefix + ":fail:" + ip }
func lockKey(ip string) string { return AbuseKeyPrefix + ":lock:" + ip }

func (s *cacheBans) Offense(ctx context.Context, ip string, window time.Duration) (int64, error) {
	return run(s, ctx, func(ctx context.Context) (int64, error) {
		return s.c.IncrBy(ctx, failKey(ip), 1, window)
	}, func() (int64, error) { return s.fallback.Offense(ctx, ip, window) })
}

func (s *cacheBans) Ban(ctx context.Context, ip string, d time.Duration) error {
	_, err := run(s, ctx, func(ctx context.Context) (struct{}, error) {
		if err := s.c.Set(ctx, lockKey(ip), "1", d); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, s.c.Del(ctx, failKey(ip))
	}, func() (struct{}, error) { return struct{}{}, s.fallback.Ban(ctx, ip, d) })
	return err
}

func (s *cacheBans) Banned(ctx context.Context, ip string) (bool, error) {
	return run(s, ctx, func(ctx context.Context) (bool, error) {
		return s.c.Exists(ctx, lockKey(ip))
	}, func() (bool, error) { return s.fallback.Banned(ctx, ip) })
}

func (s *cacheBans) Reset(ctx context.Context, ip string) error {
	_, err := run(s, ctx, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, s.c.Del(ctx, failKey(ip))
	}, func() (struct{}, error) { return struct{}{}, s.fallback.Reset(ctx, ip) })
	return err
}

func run[T any](s *cacheBans, ctx context.Context, op func(context.Context) (T, error), fallback func() (T, error)) (T, error) {
	s.mu.Lock()
	skip := time.Now().Before(s.unavailableUntil)
	s.mu.Unlock()
	if skip {
		return fallback()
	}
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	v, err := op(ctx)
	if err == nil {
		return v, nil
	}
	s.mu.Lock()
	s.unavailableUntil = time.Now().Add(retryAfter)
	s.mu.Unlock()
	s.log.Warn("sip abuse: valkey unavailable, using memory", "retry_in", retryAfter, "err", err)
	return fallback()
}
