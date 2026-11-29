import type { ConnectorRecord } from '@/services';

/** Sends a payload through one connector type (email, webhook, …). */
export interface ConnectorHandler<P = any> {
  readonly type: string;
  send(config: ConnectorRecord['config'], payload: P): Promise<void>;
}

/** What flow nodes see: run a connector by id, never throwing. */
export interface Connectors {
  run(connectorId: string, type: string, payload: unknown, callId: string): Promise<boolean>;
}

export type ConnectorLoader = (id: number) => Promise<ConnectorRecord | undefined>;
