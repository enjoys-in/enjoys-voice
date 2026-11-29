import { ConnectorRunner } from './connector-runner';
import { emailConnector } from './email.connector';
import { webhookConnector } from './webhook.connector';
import type { ConnectorHandler, ConnectorLoader } from './connector.types';

/** Every connector type flow nodes can use. Add a new integration here. */
export const builtinConnectors: ConnectorHandler[] = [emailConnector, webhookConnector];

export function createConnectors(load: ConnectorLoader, extra: ConnectorHandler[] = []): ConnectorRunner {
  return new ConnectorRunner(load, [...builtinConnectors, ...extra]);
}

export { ConnectorRunner };
export type { ConnectorHandler, ConnectorLoader, ConnectorResult, Connectors } from './connector.types';
export type { WebhookRequest, WebhookResponse } from './webhook.connector';
