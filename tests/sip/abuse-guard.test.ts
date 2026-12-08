import { describe, expect, test } from 'bun:test';
import { MemoryFailureStore } from '@/core/failure-limiter';
import { SipAbuseGuard } from '@/sip/abuse-guard';

const guard = (store = new MemoryFailureStore(), isTrusted = (_ip: string) => false) =>
  new SipAbuseGuard({ threshold: 3, windowMs: 60_000, banMs: 60_000, isTrusted, store });

describe('SipAbuseGuard', () => {
  test('bans an IP after the threshold of offenses', async () => {
    const g = guard();
    await g.recordOffense('203.0.113.9', 'unknown_register');
    await g.recordOffense('203.0.113.9', 'unknown_register');
    expect(await g.isBanned('203.0.113.9')).toBe(false);
    await g.recordOffense('203.0.113.9', 'unknown_register');
    expect(await g.isBanned('203.0.113.9')).toBe(true);
    expect(await g.isBanned('203.0.113.10')).toBe(false);
  });

  test('a successful REGISTER clears the tally but not an active ban', async () => {
    const g = guard();
    await g.recordOffense('203.0.113.9', 'x');
    await g.recordOffense('203.0.113.9', 'x');
    await g.recordSuccess('203.0.113.9');
    await g.recordOffense('203.0.113.9', 'x');
    expect(await g.isBanned('203.0.113.9')).toBe(false);

    for (let i = 0; i < 3; i++) await g.recordOffense('198.51.100.1', 'x');
    await g.recordSuccess('198.51.100.1');
    expect(await g.isBanned('198.51.100.1')).toBe(true);
  });

  test('trusted sources are never banned', async () => {
    const g = guard(new MemoryFailureStore(), (ip) => ip === '192.0.2.1');
    for (let i = 0; i < 5; i++) await g.recordOffense('192.0.2.1', 'invite_flood');
    expect(await g.isBanned('192.0.2.1')).toBe(false);
  });

  test('two servers sharing a store share bans', async () => {
    const shared = new MemoryFailureStore();
    const a = guard(shared);
    const b = guard(shared);
    await a.recordOffense('203.0.113.9', 'x');
    await b.recordOffense('203.0.113.9', 'x');
    await a.recordOffense('203.0.113.9', 'x');
    expect(await b.isBanned('203.0.113.9')).toBe(true);
  });
});
