import crypto from 'crypto';
import { config, SAY_ONCE_PREFIX } from '@/core';
import { getRedis } from '../redis';

const SAY_PREFIX = 'say:';
const KEY_PREFIX = 'tts:';
/** Renewed on every play of a static prompt; keep in sync with ttsStaticTTL in the Go API. */
const STATIC_TTL_SECONDS = 30 * 24 * 60 * 60;

export function normalizeSpeech(text: string): string {
  return text.trim().split(/\s+/).filter(Boolean).join(' ');
}

/** Must match cache.TtsHash in the Go API. */
export function speechHash(voice: string, text: string): string {
  return crypto.createHash('sha256').update(`${voice}\0${text}`).digest('hex').slice(0, 32);
}

/**
 * Swaps `say:` / `say-once:` prompts for Kokoro-rendered WAVs cached by the Go
 * API. `say-once:` (per-call text) is rendered short-lived. Any failure falls
 * back to a plain `say:` so Piper still speaks it.
 */
export class PromptCache {
  constructor(private readonly opts = config.ttsCache) {}

  async resolve(file: string): Promise<string> {
    const ephemeral = file.startsWith(SAY_ONCE_PREFIX);
    if (!ephemeral && !file.startsWith(SAY_PREFIX)) return file;

    const raw = file.slice(ephemeral ? SAY_ONCE_PREFIX.length : SAY_PREFIX.length);
    const fallback = SAY_PREFIX + raw;
    const text = normalizeSpeech(raw);
    if (!this.opts.enabled || !text) return fallback;

    const hash = speechHash(this.opts.voice, text);
    if ((await this.isCached(hash, ephemeral)) || (await this.render(text, ephemeral))) return this.pathFor(hash);
    return fallback;
  }

  async prewarm(prompts: string[]): Promise<void> {
    if (!this.opts.enabled) return;
    for (const prompt of prompts) await this.resolve(prompt);
  }

  private pathFor(hash: string): string {
    return `${config.sounds.basePath.replace(/\/$/, '')}/ivr/tts/${hash}.wav`;
  }

  private async isCached(hash: string, ephemeral: boolean): Promise<boolean> {
    try {
      const redis = await getRedis();
      const key = KEY_PREFIX + hash;
      if (!(await redis.get(key))) return false;
      if (!ephemeral) void redis.expire(key, STATIC_TTL_SECONDS).catch(() => {});
      return true;
    } catch {
      return false;
    }
  }

  private async render(text: string, ephemeral: boolean): Promise<boolean> {
    try {
      const res = await fetch(`${this.opts.renderUrl}/internal/tts/render`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-Internal-Key': this.opts.internalKey },
        body: JSON.stringify({ text, voice: this.opts.voice, ephemeral }),
        signal: AbortSignal.timeout(this.opts.timeoutMs),
      });
      if (!res.ok) console.warn(`⚠️ TTS render failed (${res.status}) — falling back to Piper`);
      return res.ok;
    } catch (err: any) {
      console.warn(`⚠️ TTS render unavailable: ${err?.message} — falling back to Piper`);
      return false;
    }
  }
}
