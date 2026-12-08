import path from 'path';
import { config, type Voicemail } from '@/core';
import type { DatabaseService } from '../database.service';
import { WhisperClient } from './whisper.client';

type TranscribedListener = (vm: Voicemail, transcript: string) => void;

/**
 * Transcribes saved voicemails one at a time in the background so a burst of
 * messages never competes with live calls for CPU.
 */
export class VoicemailTranscriber {
  private readonly queue: Voicemail[] = [];
  private readonly queued = new Set<string>();
  private running = false;
  private listener?: TranscribedListener;

  constructor(
    private readonly db: DatabaseService,
    private readonly whisper = new WhisperClient(),
  ) {}

  get enabled(): boolean {
    return this.whisper.enabled;
  }

  onTranscribed(fn: TranscribedListener): void {
    this.listener = fn;
  }

  enqueue(vm: Voicemail): void {
    if (!this.enabled || this.queued.has(vm.id)) return;
    this.queued.add(vm.id);
    this.queue.push(vm);
    void this.drain();
  }

  async resumePending(): Promise<void> {
    if (!this.enabled) return;
    try {
      for (const vm of await this.db.pendingTranscripts()) this.enqueue(vm);
    } catch (err: any) {
      console.warn(`⚠️ Transcription: could not load pending voicemails: ${err?.message}`);
    }
  }

  private async drain(): Promise<void> {
    if (this.running) return;
    this.running = true;
    try {
      let vm: Voicemail | undefined;
      while ((vm = this.queue.shift())) {
        await this.process(vm);
        this.queued.delete(vm.id);
      }
    } finally {
      this.running = false;
    }
  }

  private async process(vm: Voicemail): Promise<void> {
    try {
      const transcript = await this.whisper.transcribe(path.resolve(config.voicemail.hostDir, vm.file));
      await this.db.setVoicemailTranscript(vm.id, 'done', transcript);
      console.log(`📝 Voicemail ${vm.id} transcribed (${transcript.length} chars)`);
      this.listener?.(vm, transcript);
    } catch (err: any) {
      console.warn(`⚠️ Transcription failed for voicemail ${vm.id}: ${err?.message}`);
      await this.db.setVoicemailTranscript(vm.id, 'failed').catch(() => {});
    }
  }
}
