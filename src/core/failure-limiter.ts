import { TtlCache } from './ttl-cache';

export interface FailureLimiterOptions {
  /** Failures allowed before the key is locked out. */
  maxFailures: number;
  /** How long a failure is remembered after the last one. */
  windowMs: number;
  /** How long a locked-out key stays blocked. */
  lockoutMs: number;
  /** Bounds memory when keys are caller-controlled. */
  maxKeys?: number;
}

/** Counts failures per key; a key that reaches the limit is locked out for a while. */
export class FailureLimiter {
  private readonly failures: TtlCache<string, number>;
  private readonly lockouts: TtlCache<string, true>;

  constructor(private readonly opts: FailureLimiterOptions) {
    const maxEntries = opts.maxKeys ?? 10_000;
    this.failures = new TtlCache({ maxEntries, ttlMs: opts.windowMs });
    this.lockouts = new TtlCache({ maxEntries, ttlMs: opts.lockoutMs });
  }

  isLocked(key: string): boolean {
    return this.lockouts.lookup(key).hit;
  }

  /** Record a failure; true when it locks the key out. */
  fail(key: string): boolean {
    const prior = this.failures.lookup(key);
    const count = (prior.hit ? prior.value : 0) + 1;
    if (count < this.opts.maxFailures) {
      this.failures.set(key, count);
      return false;
    }
    this.failures.delete(key);
    this.lockouts.set(key, true);
    return true;
  }

  succeed(key: string): void {
    this.failures.delete(key);
  }
}
