import fs from 'fs/promises';
import path from 'path';
import { config } from '@/core';

/** OpenAI-compatible transcription client for a faster-whisper (speaches) server. */
export class WhisperClient {
  private modelReady?: Promise<void>;

  constructor(private readonly opts = config.transcription) {}

  get enabled(): boolean {
    return this.opts.enabled;
  }

  async transcribe(filePath: string): Promise<string> {
    await this.ensureModel();

    const audio = await fs.readFile(filePath);
    const form = new FormData();
    form.append('file', new Blob([audio], { type: 'audio/wav' }), path.basename(filePath));
    form.append('model', this.opts.model);
    form.append('response_format', 'json');
    if (this.opts.language) form.append('language', this.opts.language);

    const res = await fetch(`${this.opts.url}/v1/audio/transcriptions`, {
      method: 'POST',
      body: form,
      signal: AbortSignal.timeout(this.opts.timeoutMs),
    });
    if (!res.ok) throw new Error(`whisper ${res.status}: ${(await res.text()).slice(0, 200)}`);

    const body = (await res.json()) as { text?: string };
    return (body.text ?? '').trim();
  }

  /** speaches serves only installed models; installing is idempotent. */
  private ensureModel(): Promise<void> {
    this.modelReady ??= fetch(`${this.opts.url}/v1/models/${this.opts.model}`, {
      method: 'POST',
      signal: AbortSignal.timeout(this.opts.timeoutMs),
    })
      .then(() => undefined)
      .catch((err) => {
        this.modelReady = undefined;
        throw err;
      });
    return this.modelReady;
  }
}
