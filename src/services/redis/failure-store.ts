import { MemoryFailureStore, type FailureStore } from '@/core/failure-limiter';
import { getRedis, type RedisConnection } from './client';

const REDIS_TIMEOUT_MS = 1500;
const MAX_KEY_LENGTH = 64;

/**
 * Failure counts in Redis so every server shares them and they survive a
 * restart. `INCR` + `PEXPIRE` run in one MULTI, so concurrent failures from
 * several servers count correctly. If Redis is down or slow the in-memory
 * store takes over, so a check never stalls a call.
 */
export class RedisFailureStore implements FailureStore {
  private readonly fallback = new MemoryFailureStore();
  private warned = false;

  constructor(
    private readonly prefix: string,
    private readonly connect: () => Promise<RedisConnection> = getRedis,
    private readonly timeoutMs = REDIS_TIMEOUT_MS,
  ) {}

  incr(key: string, windowMs: number): Promise<number> {
    return this.run(
      async (redis) => {
        const k = this.failKey(key);
        const [count] = await redis.multi().incr(k).pExpire(k, windowMs).exec();
        return Number(count);
      },
      () => this.fallback.incr(key, windowMs),
    );
  }

  lock(key: string, lockoutMs: number): Promise<void> {
    return this.run(
      async (redis) => {
        await redis.multi().set(this.lockKey(key), '1', { PX: lockoutMs }).del(this.failKey(key)).exec();
      },
      () => this.fallback.lock(key, lockoutMs),
    );
  }

  isLocked(key: string): Promise<boolean> {
    return this.run(
      async (redis) => (await redis.exists(this.lockKey(key))) === 1,
      () => this.fallback.isLocked(key),
    );
  }

  reset(key: string): Promise<void> {
    return this.run(
      async (redis) => { await redis.del(this.failKey(key)); },
      () => this.fallback.reset(key),
    );
  }

  private failKey(key: string): string {
    return `${this.prefix}:fail:${key.slice(0, MAX_KEY_LENGTH)}`;
  }

  private lockKey(key: string): string {
    return `${this.prefix}:lock:${key.slice(0, MAX_KEY_LENGTH)}`;
  }

  private async run<T>(op: (redis: RedisConnection) => Promise<T>, fallback: () => Promise<T>): Promise<T> {
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      const timeout = new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new Error('timed out')), this.timeoutMs);
      });
      const result = await Promise.race([this.connect().then(op), timeout]);
      this.warned = false;
      return result;
    } catch (err: any) {
      if (!this.warned) {
        console.warn(`⚠️ Redis failure store (${this.prefix}) unavailable, using memory: ${err?.message}`);
        this.warned = true;
      }
      return fallback();
    } finally {
      clearTimeout(timer);
    }
  }
}
