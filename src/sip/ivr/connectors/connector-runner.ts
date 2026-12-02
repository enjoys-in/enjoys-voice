import type { ConnectorHandler, ConnectorLoader, ConnectorResult, Connectors } from './connector.types';

const FAILED: ConnectorResult<never> = { ok: false };

/**
 * Resolves a connector by id and dispatches to the handler for its type.
 * Best-effort: a missing, disabled or failing connector is logged and reported
 * as `{ ok: false }` so the call flow always continues.
 */
export class ConnectorRunner implements Connectors {
  private readonly handlers = new Map<string, ConnectorHandler>();

  constructor(private readonly load: ConnectorLoader, handlers: ConnectorHandler[]) {
    for (const h of handlers) this.handlers.set(h.type, h);
  }

  async run<R = unknown>(connectorId: string, type: string, payload: unknown, callId: string): Promise<ConnectorResult<R>> {
    const tag = `🔌 IVR ${type}`;
    const id = Number(connectorId);
    if (!Number.isFinite(id) || id <= 0) {
      console.warn(`${tag}: no connector selected — skipping [${callId}]`);
      return FAILED;
    }

    const handler = this.handlers.get(type);
    if (!handler) {
      console.warn(`${tag}: no handler registered for "${type}" [${callId}]`);
      return FAILED;
    }

    try {
      const connector = await this.load(id);
      if (!connector) {
        console.warn(`${tag}: connector ${id} not found [${callId}]`);
        return FAILED;
      }
      if (connector.type !== type) {
        console.warn(`${tag}: connector ${id} is "${connector.type}", not ${type} [${callId}]`);
        return FAILED;
      }
      if (!connector.enabled) {
        console.warn(`${tag}: connector "${connector.name}" disabled [${callId}]`);
        return FAILED;
      }
      const data = (await handler.send(connector.config, payload)) as R;
      console.log(`${tag} sent via "${connector.name}" [${callId}]`);
      return { ok: true, data };
    } catch (err: any) {
      console.warn(`⚠️ ${tag} failed (connector ${id}): ${err?.message} [${callId}]`);
      return FAILED;
    }
  }
}
