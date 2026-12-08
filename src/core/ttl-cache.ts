type Lookup<V> = { hit: true; value: V } | { hit: false };

const MISS: Lookup<never> = { hit: false };

/**
 * Size-capped map whose entries expire after a TTL. Inserting past the cap
 * evicts the oldest entry, so memory stays bounded even for caller-controlled
 * keys. `lookup` distinguishes a cached `null` (negative cache) from a miss.
 */
export class TtlCache<K, V> {
  private readonly entries = new Map<K, { value: V; expiresAt: number }>();

  constructor(private readonly opts: { maxEntries: number; ttlMs: number }) {}

  get size(): number {
    return this.entries.size;
  }

  lookup(key: K): Lookup<V> {
    const entry = this.entries.get(key);
    if (!entry) return MISS;
    if (Date.now() >= entry.expiresAt) {
      this.entries.delete(key);
      return MISS;
    }
    return { hit: true, value: entry.value };
  }

  set(key: K, value: V, ttlMs = this.opts.ttlMs): void {
    this.entries.delete(key);
    this.entries.set(key, { value, expiresAt: Date.now() + ttlMs });
    while (this.entries.size > this.opts.maxEntries) {
      const oldest = this.entries.keys().next();
      if (oldest.done) break;
      this.entries.delete(oldest.value);
    }
  }

  delete(key: K): void {
    this.entries.delete(key);
  }

  clear(): void {
    this.entries.clear();
  }
}
