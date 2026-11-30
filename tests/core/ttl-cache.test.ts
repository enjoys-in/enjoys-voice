import { describe, expect, test } from 'bun:test';
import { TtlCache } from '@/core/ttl-cache';
import { PromptCache } from '@/services/tts/prompt-cache';

describe('TtlCache', () => {
  test('distinguishes a cached null from a miss', () => {
    const c = new TtlCache<string, string | null>({ maxEntries: 10, ttlMs: 1000 });
    c.set('none', null);
    expect(c.lookup('none')).toEqual({ hit: true, value: null });
    expect(c.lookup('other')).toEqual({ hit: false });
  });

  test('expires entries after their TTL', async () => {
    const c = new TtlCache<string, number>({ maxEntries: 10, ttlMs: 20 });
    c.set('a', 1);
    c.set('b', 2, 1000);
    await new Promise((r) => setTimeout(r, 40));
    expect(c.lookup('a').hit).toBe(false);
    expect(c.lookup('b')).toEqual({ hit: true, value: 2 });
    expect(c.size).toBe(1);
  });

  test('evicts the oldest entries beyond the cap; re-setting refreshes order', () => {
    const c = new TtlCache<number, number>({ maxEntries: 3, ttlMs: 1000 });
    for (let i = 1; i <= 3; i++) c.set(i, i);
    c.set(1, 1);
    c.set(4, 4);
    expect(c.size).toBe(3);
    expect(c.lookup(2).hit).toBe(false);
    expect(c.lookup(1).hit).toBe(true);
    expect(c.lookup(4).hit).toBe(true);
  });

  test('stays bounded under many unique keys', () => {
    const c = new TtlCache<string, null>({ maxEntries: 100, ttlMs: 60_000 });
    for (let i = 0; i < 10_000; i++) c.set(`+1555${i}`, null);
    expect(c.size).toBe(100);
  });
});

describe('PromptCache marker handling', () => {
  const disabled = new PromptCache({ enabled: false, renderUrl: '', internalKey: '', voice: 'af_heart', timeoutMs: 100 });

  test('never leaks say-once: to FreeSWITCH', async () => {
    expect(await disabled.resolve('say-once:Your balance is 42')).toBe('say:Your balance is 42');
    expect(await disabled.resolve('say:Welcome')).toBe('say:Welcome');
    expect(await disabled.resolve('/usr/share/freeswitch/sounds/ivr/x.wav')).toBe('/usr/share/freeswitch/sounds/ivr/x.wav');
  });
});
