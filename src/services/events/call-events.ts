import { createRedisConnection, type RedisConnection } from '../redis';

/** Pub/sub channel the Go call engine publishes per-user call events on. */
export const CALL_EVENTS_CHANNEL = 'voice:call-events';

export type CallEventSink = (extension: string, event: string, data: Record<string, unknown>) => void;

interface CallEventMessage {
  ext?: unknown;
  event?: unknown;
  data?: unknown;
}

/**
 * Relays call events published by the Go engine to this instance's WebSocket
 * clients, in the same shape as events raised by the Node SIP stack. Every
 * Node instance subscribes; each delivers only to the users connected to it.
 */
export class CallEventSubscriber {
  private conn: RedisConnection | null = null;

  constructor(private readonly deliver: CallEventSink) {}

  async start(): Promise<void> {
    const conn = await createRedisConnection('call-events');
    await conn.subscribe(CALL_EVENTS_CHANNEL, (raw) => this.handle(raw));
    this.conn = conn;
  }

  async stop(): Promise<void> {
    const conn = this.conn;
    this.conn = null;
    if (!conn) return;
    try {
      await conn.quit();
    } catch {
      /* already closed */
    }
  }

  private handle(raw: string): void {
    let msg: CallEventMessage;
    try {
      msg = JSON.parse(raw);
    } catch {
      return;
    }
    if (typeof msg.ext !== 'string' || !msg.ext || typeof msg.event !== 'string' || !msg.event) return;
    const data = msg.data && typeof msg.data === 'object' && !Array.isArray(msg.data)
      ? (msg.data as Record<string, unknown>)
      : {};
    this.deliver(msg.ext, msg.event, data);
  }
}
