import crypto from 'crypto';
import { config } from '@/core';
import { getRedis } from '../redis';

const SAY_PREFIX = 'say:';
const KEY_PREFIX = 'tts:';

export function normalizeSpeech(text: string): string {
  return text.trim().split(/\s+/).filter(Boolean).join(' ');
}

/** Must match cache.TtsHash in the Go API. */
export function speechHash(voice: string, text: string): string {
  return crypto.createHash('sha256').update(`${voice}\0${text}`).digest('hex').slice(0, 32);
}

/**
 * Swaps `say:<text>` prompts for Kokoro-rendered WAVs cached by the Go API.
 * Any failure returns the original prompt so Piper still speaks it.
 */
export class PromptCache {
  constructor(private readonly opts = config.ttsCache) {}

  async resolve(file: string): Promise<string> {
    if (!this.opts.enabled || !file.startsWith(SAY_PREFIX)) return file;

    const text = normalizeSpeech(file.slice(SAY_PREFIX.length));
    if (!text) return file;

    const hash = speechHash(this.opts.voice, text);
    if ((await this.isCached(hash)) || (await this.render(text))) return this.pathFor(hash);
    return file;
  }

  async prewarm(prompts: string[]): Promise<void> {
    if (!this.opts.enabled) return;
    for (const prompt of prompts) await this.resolve(prompt);
  }

  private pathFor(hash: string): string {
    return `${config.sounds.basePath.replace(/\/$/, '')}/ivr/tts/${hash}.wav`;
  }

  private async isCached(hash: string): Promise<boolean> {
    try {
      const redis = await getRedis();
      return Boolean(await redis.get(KEY_PREFIX + hash));
    } catch {
      return false;
    }
  }

  private async render(text: string): Promise<boolean> {
    try {
      const res = await fetch(`${this.opts.renderUrl}/internal/tts/render`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-Internal-Key': this.opts.internalKey },
        body: JSON.stringify({ text, voice: this.opts.voice }),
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
