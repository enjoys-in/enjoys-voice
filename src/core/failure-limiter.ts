import { TtlCache } from './ttl-cache';

export interface FailureLimiterOptions {
  /** Failures allowed before the key is locked out. */
  maxFailures: number;
  /** Failures count toward the limit within this long of the first one. */
  windowMs: number;
  /** How long a locked-out key stays blocked. */
  lockoutMs: number;
}

/**
 * Where failure counts and lockouts live (memory, or Redis to share them across
 * servers — and with the Go engine, which uses the same keys and fixed window).
 */
export interface FailureStore {
  /** Count one more failure; the count expires `windowMs` after the first. Resolves the new count. */
  incr(key: string, windowMs: number): Promise<number>;
  /** Block the key for `lockoutMs` and forget its failures. */
  lock(key: string, lockoutMs: number): Promise<void>;
  isLocked(key: string): Promise<boolean>;
  /** Forget the key's failures. */
  reset(key: string): Promise<void>;
}

/** In-process store; size-capped so caller-controlled keys can't grow it without bound. */
export class MemoryFailureStore implements FailureStore {
  private readonly failures: TtlCache<string, { count: number }>;
  private readonly lockouts: TtlCache<string, true>;

  constructor(maxKeys = 10_000) {
    this.failures = new TtlCache({ maxEntries: maxKeys, ttlMs: 60_000 });
    this.lockouts = new TtlCache({ maxEntries: maxKeys, ttlMs: 60_000 });
  }

  async incr(key: string, windowMs: number): Promise<number> {
    const prior = this.failures.lookup(key);
    if (prior.hit) return ++prior.value.count; // keeps the expiry set by the first failure
    this.failures.set(key, { count: 1 }, windowMs);
    return 1;
  }

  async lock(key: string, lockoutMs: number): Promise<void> {
    this.failures.delete(key);
    this.lockouts.set(key, true, lockoutMs);
  }

  async isLocked(key: string): Promise<boolean> {
    return this.lockouts.lookup(key).hit;
  }

  async reset(key: string): Promise<void> {
    this.failures.delete(key);
  }
}

/** Counts failures per key; a key that reaches the limit is locked out for a while. */
export class FailureLimiter {
  constructor(
    private readonly opts: FailureLimiterOptions,
    private readonly store: FailureStore = new MemoryFailureStore(),
  ) {}

  isLocked(key: string): Promise<boolean> {
    return this.store.isLocked(key);
  }

  /** Record a failure; resolves true when it locks the key out. */
  async fail(key: string): Promise<boolean> {
    const count = await this.store.incr(key, this.opts.windowMs);
    if (count < this.opts.maxFailures) return false;
    await this.store.lock(key, this.opts.lockoutMs);
    return true;
  }

  succeed(key: string): Promise<void> {
    return this.store.reset(key);
  }
}
