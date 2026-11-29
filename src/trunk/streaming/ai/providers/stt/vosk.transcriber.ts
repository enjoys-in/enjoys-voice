// Vosk real-time speech-to-text adapter (concrete Transcriber, provider "vosk").
// Talks to a self-hosted vosk-server over its WebSocket protocol: a config
// message, then PCM16 audio frames, then {"eof":1}.

import { WebSocket } from "ws";
import type { Transcriber } from "../../brain";
import { muLawToPcm16 } from "../../../audio.codec";

export interface VoskTranscriberOptions {
  url: string;
}

const SAMPLE_RATE = 8000;

export class VoskTranscriber implements Transcriber {
  private ws?: WebSocket;
  private open = false;
  private readonly pending: Buffer[] = [];

  constructor(private readonly opts: VoskTranscriberOptions) {}

  async start(onFinal: (text: string) => void): Promise<void> {
    if (!this.opts.url) throw new Error("VOSK_URL is not set");

    await new Promise<void>((resolve, reject) => {
      const socket = new WebSocket(this.opts.url);
      this.ws = socket;

      socket.on("open", () => {
        this.open = true;
        socket.send(JSON.stringify({ config: { sample_rate: SAMPLE_RATE } }));
        for (const buf of this.pending) socket.send(buf);
        this.pending.length = 0;
        resolve();
      });

      socket.on("message", (raw: Buffer) => {
        try {
          const text = (JSON.parse(raw.toString()).text ?? "").trim();
          if (text) onFinal(text);
        } catch {
          /* ignore malformed frames */
        }
      });

      socket.on("error", (err: Error) => {
        if (!this.open) reject(err);
        else console.error(`❌ Vosk STT: ${err.message}`);
      });
      socket.on("close", () => {
        this.open = false;
      });
    });
  }

  pushAudio(mulaw: Buffer): void {
    const pcm = muLawToPcm16(mulaw);
    if (this.open && this.ws) this.ws.send(pcm);
    else this.pending.push(pcm);
  }

  async stop(): Promise<void> {
    if (!this.ws) return;
    const socket = this.ws;
    this.ws = undefined;
    this.open = false;
    try {
      socket.send(JSON.stringify({ eof: 1 }));
    } catch {
      /* socket may already be closing */
    }
    setTimeout(() => socket.close(), 1000);
  }
}
