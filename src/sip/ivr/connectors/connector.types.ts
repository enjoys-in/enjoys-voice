import type { ConnectorRecord } from '@/services';

/**
 * One connector type (email, webhook, …). Implement this and add it to
 * `builtinConnectors` to make a new integration available to flow nodes.
 * `send` resolves with any response data and throws on failure.
 */
export interface ConnectorHandler<P = any, R = unknown> {
  readonly type: string;
  send(config: ConnectorRecord['config'], payload: P): Promise<R>;
}

export interface ConnectorResult<R = unknown> {
  ok: boolean;
  data?: R;
}

/** What flow nodes see: run a connector by id, never throwing. */
export interface Connectors {
  run<R = unknown>(connectorId: string, type: string, payload: unknown, callId: string): Promise<ConnectorResult<R>>;
}

export type ConnectorLoader = (id: number) => Promise<ConnectorRecord | undefined>;
