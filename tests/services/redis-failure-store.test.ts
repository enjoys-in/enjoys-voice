import { describe, expect, test } from 'bun:test';
import { FailureLimiter } from '@/core/failure-limiter';
import { RedisFailureStore } from '@/services/redis/failure-store';

/** Just enough of node-redis for the store: MULTI incr/pExpire/set/del, exists, del. */
function fakeRedis() {
  const data = new Map<string, { value: string; expiresAt: number }>();
  const live = (k: string) => {
    const e = data.get(k);
    if (e && Date.now() >= e.expiresAt) data.delete(k);
    return data.get(k);
  };
  const client = {
    data,
    multi() {
      const ops: (() => unknown)[] = [];
      const chain = {
        incr: (k: string) => { ops.push(() => {
          const e = live(k);
          const value = String(Number(e?.value ?? 0) + 1);
          data.set(k, { value, expiresAt: e?.expiresAt ?? Infinity });
          return Number(value);
        }); return chain; },
        pExpire: (k: string, ms: number, mode?: 'NX') => { ops.push(() => {
          const e = live(k);
          if (!e || (mode === 'NX' && e.expiresAt !== Infinity)) return 0;
          e.expiresAt = Date.now() + ms;
          return 1;
        }); return chain; },
        set: (k: string, v: string, o: { PX: number }) => { ops.push(() => { data.set(k, { value: v, expiresAt: Date.now() + o.PX }); return 'OK'; }); return chain; },
        del: (k: string) => { ops.push(() => (data.delete(k) ? 1 : 0)); return chain; },
        exec: async () => ops.map((op) => op()),
      };
      return chain;
    },
    exists: async (k: string) => (live(k) ? 1 : 0),
    del: async (k: string) => (data.delete(k) ? 1 : 0),
  };
  return client;
}

const limits = { maxFailures: 3, windowMs: 60_000, lockoutMs: 60_000 };

describe('RedisFailureStore', () => {
  test('counts failures in Redis and locks the key out at the limit', async () => {
    const redis = fakeRedis();
    const limiter = new FailureLimiter(limits, new RedisFailureStore('conf:pin', async () => redis as any));
    expect(await limiter.fail('+15550001')).toBe(false);
    expect(await limiter.fail('+15550001')).toBe(false);
    expect(redis.data.get('conf:pin:fail:+15550001')?.value).toBe('2');
    expect(await limiter.fail('+15550001')).toBe(true);
    expect(await limiter.isLocked('+15550001')).toBe(true);
    expect(redis.data.has('conf:pin:fail:+15550001')).toBe(false);
    expect(redis.data.has('conf:pin:lock:+15550001')).toBe(true);
  });

  test('two servers sharing Redis share the count', async () => {
    const redis = fakeRedis();
    const a = new FailureLimiter(limits, new RedisFailureStore('conf:pin', async () => redis as any));
    const b = new FailureLimiter(limits, new RedisFailureStore('conf:pin', async () => redis as any));
    await a.fail('+15550001');
    await b.fail('+15550001');
    expect(await a.fail('+15550001')).toBe(true);
    expect(await b.isLocked('+15550001')).toBe(true);
  });

  test('the window is fixed at the first failure, like the Go engine', async () => {
    const redis = fakeRedis();
    const store = new RedisFailureStore('sip:abuse', async () => redis as any);
    await store.incr('203.0.113.9', 60_000);
    const first = redis.data.get('sip:abuse:fail:203.0.113.9')!.expiresAt;
    await new Promise((r) => setTimeout(r, 5));
    await store.incr('203.0.113.9', 60_000);
    expect(redis.data.get('sip:abuse:fail:203.0.113.9')!.expiresAt).toBe(first);
  });

  test('a success clears the count', async () => {
    const redis = fakeRedis();
    const limiter = new FailureLimiter(limits, new RedisFailureStore('conf:pin', async () => redis as any));
    await limiter.fail('+15550001');
    await limiter.succeed('+15550001');
    expect(redis.data.has('conf:pin:fail:+15550001')).toBe(false);
  });

  test('falls back to memory when Redis is down', async () => {
    const limiter = new FailureLimiter(limits, new RedisFailureStore('conf:pin', () => Promise.reject(new Error('ECONNREFUSED'))));
    await limiter.fail('+15550001');
    await limiter.fail('+15550001');
    expect(await limiter.fail('+15550001')).toBe(true);
    expect(await limiter.isLocked('+15550001')).toBe(true);
  });

  test('after a failure it skips Redis for a while instead of retrying every call', async () => {
    let attempts = 0;
    const store = new RedisFailureStore('sip:abuse', () => { attempts++; return Promise.reject(new Error('down')); }, 1500, 30);
    await store.isLocked('203.0.113.9');
    await store.isLocked('203.0.113.9');
    await store.incr('203.0.113.9', 60_000);
    expect(attempts).toBe(1);
    await new Promise((r) => setTimeout(r, 50));
    await store.isLocked('203.0.113.9');
    expect(attempts).toBe(2);
  });

  test('falls back to memory when Redis hangs, without stalling', async () => {
    const store = new RedisFailureStore('conf:pin', () => new Promise(() => {}), 20);
    const started = Date.now();
    expect(await store.isLocked('+15550001')).toBe(false);
    expect(Date.now() - started).toBeLessThan(500);
  });
});
